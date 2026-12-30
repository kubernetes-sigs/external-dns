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
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/time/rate"
)

// closeCountingTransport counts how many response bodies were closed by the caller.
// It opens a new connection per request: on a reused connection net/http rewinds the
// request body on its own, which would hide a missing rewind in Do.
type closeCountingTransport struct {
	base   http.Transport
	closed atomic.Int32
}

type closeCountingBody struct {
	io.ReadCloser
	closed *atomic.Int32
}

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

func newCloseCountingTransport() *closeCountingTransport {
	return &closeCountingTransport{base: http.Transport{DisableKeepAlives: true}}
}

func (t *closeCountingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.base.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	resp.Body = &closeCountingBody{ReadCloser: resp.Body, closed: &t.closed}
	return resp, nil
}

func (b *closeCountingBody) Close() error {
	b.closed.Add(1)
	return b.ReadCloser.Close()
}

func TestClient_DoWhenRateLimited(t *testing.T) {
	tests := []struct {
		name         string
		method       string
		body         any
		headers      map[string]string
		wantStatus   int
		wantAttempts int32
	}{
		{
			name:         "falls back to RateLimit-Reset",
			method:       http.MethodGet,
			headers:      map[string]string{"RateLimit-Reset": "1"},
			wantStatus:   http.StatusOK,
			wantAttempts: 2,
		},
		{
			name:         "retries at once when Retry-After is zero",
			method:       http.MethodGet,
			headers:      map[string]string{"Retry-After": "0"},
			wantStatus:   http.StatusOK,
			wantAttempts: 2,
		},
		{
			name:         "sends the body again on retry",
			method:       http.MethodPatch,
			body:         []gdRecordField{{Name: "www", Type: "A", Data: "192.0.2.1", TTL: 600}},
			headers:      map[string]string{"RateLimit-Reset": "0"},
			wantStatus:   http.StatusOK,
			wantAttempts: 2,
		},
		{
			name:         "prefers Retry-After when both headers are present",
			method:       http.MethodGet,
			headers:      map[string]string{"Retry-After": "0", "RateLimit-Reset": "1399"},
			wantStatus:   http.StatusOK,
			wantAttempts: 2,
		},
		{
			name:         "fails fast when Retry-After is above the cap",
			method:       http.MethodGet,
			headers:      map[string]string{"Retry-After": "30", "RateLimit-Reset": "0"},
			wantStatus:   http.StatusTooManyRequests,
			wantAttempts: 1,
		},
		{
			name:         "fails fast when the reset is above the cap",
			method:       http.MethodGet,
			headers:      map[string]string{"RateLimit-Reset": "1399"},
			wantStatus:   http.StatusTooManyRequests,
			wantAttempts: 1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var attempts atomic.Int32
			var bodies []string
			mockServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				assert.NoError(t, err)
				bodies = append(bodies, string(body))
				if attempts.Add(1) == 1 {
					for name, value := range tt.headers {
						w.Header().Set(name, value)
					}
					w.WriteHeader(http.StatusTooManyRequests)
					_, _ = w.Write([]byte(`{"code": "TOO_MANY_REQUESTS", "message": "slow down"}`))
					return
				}
				_, _ = w.Write([]byte(`[]`))
			}))
			defer mockServer.Close()

			transport := newCloseCountingTransport()
			client := Client{
				APIEndPoint: mockServer.URL,
				Client:      &http.Client{Transport: transport},
				Ratelimiter: rate.NewLimiter(rate.Every(time.Second), 60),
				Timeout:     DefaultTimeout,
			}

			req, err := client.NewRequest(tt.method, "/v1/domains/example.net/records", tt.body)
			require.NoError(t, err)

			start := time.Now()
			resp, err := client.Do(req)
			require.NoError(t, err)
			defer resp.Body.Close()

			assert.Equal(t, tt.wantStatus, resp.StatusCode)
			assert.Equal(t, tt.wantAttempts, attempts.Load())
			assert.Less(t, time.Since(start), maxRateLimitWait)
			assert.Equal(t, tt.wantAttempts-1, transport.closed.Load(), "rate-limited responses must be closed before retrying")
			for _, body := range bodies {
				assert.Equal(t, bodies[0], body)
			}
			if tt.body != nil {
				assert.NotEmpty(t, bodies[0])
			}
		})
	}
}

func TestClient_DoStopsWaitingWhenContextIsDone(t *testing.T) {
	mockServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("RateLimit-Reset", "3")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer mockServer.Close()

	client := Client{
		APIEndPoint: mockServer.URL,
		Client:      &http.Client{},
		Ratelimiter: rate.NewLimiter(rate.Every(time.Second), 60),
		Timeout:     DefaultTimeout,
	}

	req, err := client.NewRequest(http.MethodGet, "/v1/domains/example.net/records", nil)
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()

	start := time.Now()
	_, err = client.Do(req.WithContext(ctx)) //nolint:bodyclose // no response is returned with the error
	require.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Less(t, time.Since(start), 2*time.Second)
}
