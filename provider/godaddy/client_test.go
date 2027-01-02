/*
Copyright 2017 The Kubernetes Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package godaddy

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/time/rate"
)

// Tests that
func TestClient_DoWhenQuotaExceeded(t *testing.T) {
	assert := assert.New(t)

	// Mock server to return 429 with a JSON payload
	mockServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTooManyRequests)
		_, err := w.Write([]byte(`{"code": "QUOTA_EXCEEDED", "message": "rate limit exceeded"}`))
		if err != nil {
			t.Fatalf("Failed to write response: %v", err)
		}
	}))
	defer mockServer.Close()

	client := Client{
		APIKey:      "",
		APISecret:   "",
		APIEndPoint: mockServer.URL,
		Client:      &http.Client{},
		// Add one token every second
		Ratelimiter: rate.NewLimiter(rate.Every(time.Second), 60),
		Timeout:     DefaultTimeout,
	}

	req, err := client.NewRequest("GET", "/v1/domains/example.net/records", nil)
	if err != nil {
		t.Fatalf("Failed to create request: %v", err)
	}

	resp, err := client.Do(req)
	require.NoError(t, err, "A CODE_EXCEEDED response should not return an error")
	assert.Equal(http.StatusTooManyRequests, resp.StatusCode, "Expected a 429 response")

	respContents := GDErrorResponse{}
	err = client.UnmarshalResponse(resp, &respContents)
	require.Error(t, err)
	var apiErr *APIError
	require.ErrorAs(t, err, &apiErr)
	assert.Equal("QUOTA_EXCEEDED", apiErr.Code)
	assert.Equal("rate limit exceeded", apiErr.Message)
}

type trackingReadCloser struct {
	io.Reader
	closed atomic.Bool
}

func (tr *trackingReadCloser) Close() error {
	tr.closed.Store(true)
	return nil
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestClient_DoRetryClosesResponseBodyAndResetsRequestBody(t *testing.T) {
	firstBody := &trackingReadCloser{Reader: strings.NewReader("rate limited")}
	payload := map[string]string{"name": "example"}
	var attempts atomic.Int32
	var firstBodyClosedBeforeRetry bool
	var retriedReqBody string

	client := Client{
		APIEndPoint: "https://api.godaddy.example",
		Client: &http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				attempt := attempts.Add(1)
				if req.Body != nil {
					b, err := io.ReadAll(req.Body)
					require.NoError(t, err)
					require.NoError(t, req.Body.Close())
					if attempt == 2 {
						retriedReqBody = string(b)
					}
				}
				if attempt == 1 {
					return &http.Response{
						StatusCode: http.StatusTooManyRequests,
						Header:     http.Header{"Retry-After": []string{"1"}},
						Body:       firstBody,
						Request:    req,
					}, nil
				}
				firstBodyClosedBeforeRetry = firstBody.closed.Load()
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{},
					Body:       io.NopCloser(strings.NewReader(`{}`)),
					Request:    req,
				}, nil
			}),
		},
		Ratelimiter: rate.NewLimiter(rate.Every(time.Second), 60),
		Timeout:     DefaultTimeout,
	}

	req, err := client.NewRequest(http.MethodPost, "/v1/domains/example.net/records", payload)
	require.NoError(t, err)

	resp, err := client.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()

	assert.Equal(t, int32(2), attempts.Load())
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.True(t, firstBodyClosedBeforeRetry, "expected first 429 response body to be closed before retry")
	assert.JSONEq(t, `{"name":"example"}`, retriedReqBody)
}
