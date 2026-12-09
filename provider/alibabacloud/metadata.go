/*
Copyright 2026 The Kubernetes Authors.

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

package alibabacloud

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

type ecsMetadataClient struct {
	baseURL      string
	httpClient   *http.Client
	token        string
	tokenChecked bool
}

const (
	defaultECSMetadataEndpoint = "http://100.100.100.200"
	ecsMetadataTimeout         = 3 * time.Second
	// 21600s (6h) is the maximum TTL accepted by Alibaba Cloud ECS IMDSv2.
	ecsMetadataTokenTTLSeconds = "21600"
	ecsMetadataTokenTTLHeader  = "X-aliyun-ecs-metadata-token-ttl-seconds"
	ecsMetadataTokenHeader     = "X-aliyun-ecs-metadata-token"
	maxMetadataResponseBytes   = 1 << 20
)

func newECSMetadataClient(baseURL string) *ecsMetadataClient {
	if baseURL == "" {
		baseURL = defaultECSMetadataEndpoint
	}
	return &ecsMetadataClient{
		baseURL: strings.TrimRight(baseURL, "/"),
		httpClient: &http.Client{
			Timeout: ecsMetadataTimeout,
		},
	}
}

func (m *ecsMetadataClient) RegionID(ctx context.Context) (string, error) {
	return m.getMetadata(ctx, "region-id")
}

func (m *ecsMetadataClient) VPCID(ctx context.Context) (string, error) {
	return m.getMetadata(ctx, "vpc-id")
}

func (m *ecsMetadataClient) getMetadata(ctx context.Context, item string) (string, error) {
	if strings.EqualFold(os.Getenv("ALIBABA_CLOUD_ECS_METADATA_DISABLED"), "true") {
		return "", errors.New("ECS metadata service is disabled via ALIBABA_CLOUD_ECS_METADATA_DISABLED")
	}

	token, err := m.getToken(ctx)
	if err != nil {
		return "", err
	}

	url := fmt.Sprintf("%s/latest/meta-data/%s", m.baseURL, item)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	if token != "" {
		req.Header.Set(ecsMetadataTokenHeader, token)
	}

	resp, err := m.httpClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("metadata service returned status %d for %s", resp.StatusCode, item)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxMetadataResponseBytes))
	if err != nil {
		return "", err
	}
	value := strings.TrimSpace(string(body))
	if value == "" {
		return "", fmt.Errorf("empty metadata response for %s", item)
	}
	return value, nil
}

// getToken fetches an IMDSv2 session token so reads succeed on security-hardened
// ECS instances. Unless IMDSv1 is explicitly disabled, failures return an empty
// token so callers fall back to IMDSv1.
func (m *ecsMetadataClient) getToken(ctx context.Context) (string, error) {
	if m.tokenChecked {
		return m.token, nil
	}

	disableIMDSv1 := strings.EqualFold(os.Getenv("ALIBABA_CLOUD_IMDSV1_DISABLED"), "true")
	tokenURL := m.baseURL + "/latest/api/token"
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, tokenURL, nil)
	if err != nil {
		if disableIMDSv1 {
			return "", fmt.Errorf("building IMDSv2 token request: %w", err)
		}
		m.tokenChecked = true
		return "", nil
	}
	req.Header.Set(ecsMetadataTokenTTLHeader, ecsMetadataTokenTTLSeconds)

	resp, err := m.httpClient.Do(req)
	if err != nil {
		if disableIMDSv1 {
			return "", fmt.Errorf("fetching IMDSv2 token: %w", err)
		}
		m.tokenChecked = true
		return "", nil
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		if disableIMDSv1 {
			return "", fmt.Errorf("fetching IMDSv2 token returned status %d", resp.StatusCode)
		}
		m.tokenChecked = true
		return "", nil
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxMetadataResponseBytes))
	if err != nil {
		if disableIMDSv1 {
			return "", fmt.Errorf("reading IMDSv2 token: %w", err)
		}
		m.tokenChecked = true
		return "", nil
	}

	m.token = strings.TrimSpace(string(body))
	m.tokenChecked = true
	if m.token == "" && disableIMDSv1 {
		return "", errors.New("fetching IMDSv2 token returned empty token")
	}
	return m.token, nil
}
