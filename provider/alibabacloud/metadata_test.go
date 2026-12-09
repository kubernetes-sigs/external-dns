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
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestECSMetadataClient_IMDSv2(t *testing.T) {
	var tokenRequests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/latest/api/token":
			assert.Equal(t, http.MethodPut, r.Method)
			assert.Equal(t, "21600", r.Header.Get(ecsMetadataTokenTTLHeader))
			tokenRequests.Add(1)
			_, _ = w.Write([]byte("imds-v2-secret-token"))
		case "/latest/meta-data/region-id":
			if r.Header.Get(ecsMetadataTokenHeader) != "imds-v2-secret-token" {
				http.Error(w, "forbidden without IMDSv2 token", http.StatusForbidden)
				return
			}
			_, _ = w.Write([]byte("cn-hangzhou\n"))
		case "/latest/meta-data/vpc-id":
			if r.Header.Get(ecsMetadataTokenHeader) != "imds-v2-secret-token" {
				http.Error(w, "forbidden without IMDSv2 token", http.StatusForbidden)
				return
			}
			_, _ = w.Write([]byte("vpc-123456"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client := newECSMetadataClient(srv.URL)
	regionID, err := client.RegionID(t.Context())
	require.NoError(t, err)
	assert.Equal(t, "cn-hangzhou", regionID)

	vpcID, err := client.VPCID(t.Context())
	require.NoError(t, err)
	assert.Equal(t, "vpc-123456", vpcID)
	assert.Equal(t, int32(1), tokenRequests.Load())
}

func TestECSMetadataClient_IMDSv1Fallback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/latest/api/token":
			http.NotFound(w, r)
		case "/latest/meta-data/region-id":
			assert.Empty(t, r.Header.Get(ecsMetadataTokenHeader))
			_, _ = w.Write([]byte("cn-shanghai"))
		case "/latest/meta-data/vpc-id":
			assert.Empty(t, r.Header.Get(ecsMetadataTokenHeader))
			_, _ = w.Write([]byte("vpc-abcdef"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client := newECSMetadataClient(srv.URL)
	regionID, err := client.RegionID(t.Context())
	require.NoError(t, err)
	assert.Equal(t, "cn-shanghai", regionID)

	vpcID, err := client.VPCID(t.Context())
	require.NoError(t, err)
	assert.Equal(t, "vpc-abcdef", vpcID)
}

func TestECSMetadataClient_IMDSv1Disabled(t *testing.T) {
	t.Setenv("ALIBABA_CLOUD_IMDSV1_DISABLED", "true")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/latest/api/token" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte("cn-shanghai"))
	}))
	defer srv.Close()

	client := newECSMetadataClient(srv.URL)
	_, err := client.RegionID(t.Context())
	require.Error(t, err)
	assert.ErrorContains(t, err, "IMDSv2 token")
}

func TestECSMetadataClient_MetadataDisabled(t *testing.T) {
	t.Setenv("ALIBABA_CLOUD_ECS_METADATA_DISABLED", "true")

	var called atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		called.Store(true)
		_, _ = w.Write([]byte("cn-hangzhou"))
	}))
	defer srv.Close()

	client := newECSMetadataClient(srv.URL)
	_, err := client.RegionID(t.Context())
	require.Error(t, err)
	assert.False(t, called.Load())
}
