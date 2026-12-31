/*
Copyright 2025 The Kubernetes Authors.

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

package informers

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

type mockInformerFactory struct {
	syncResults map[reflect.Type]bool
	waitForStop bool
}

type mockDynamicInformerFactory struct {
	syncResults map[schema.GroupVersionResource]bool
	waitForStop bool
}

func (m *mockInformerFactory) WaitForCacheSync(stopCh <-chan struct{}) map[reflect.Type]bool {
	if m.waitForStop {
		<-stopCh
	}
	return m.syncResults
}

func (m *mockDynamicInformerFactory) WaitForCacheSync(stopCh <-chan struct{}) map[schema.GroupVersionResource]bool {
	if m.waitForStop {
		<-stopCh
	}
	return m.syncResults
}

func TestWaitForCacheSync(t *testing.T) {
	tests := []struct {
		name        string
		timeout     time.Duration
		waitForStop bool
		syncResults map[reflect.Type]bool
		wantErr     string
		wantTimeout bool
	}{
		{
			name:        "all caches synced",
			timeout:     DefaultCacheSyncTimeout,
			syncResults: map[reflect.Type]bool{reflect.TypeFor[string](): true},
		},
		{
			name:        "some caches not synced",
			timeout:     DefaultCacheSyncTimeout,
			syncResults: map[reflect.Type]bool{reflect.TypeFor[string](): false},
			wantErr:     "failed to sync string",
		},
		{
			name:        "custom timeout expires",
			timeout:     20 * time.Millisecond,
			waitForStop: true,
			syncResults: map[reflect.Type]bool{reflect.TypeFor[string](): false},
			wantErr:     "failed to sync string after 20ms",
			wantTimeout: true,
		},
		{
			name:        "zero timeout rejected",
			timeout:     0,
			syncResults: map[reflect.Type]bool{reflect.TypeFor[string](): true},
			wantErr:     "cache sync timeout must be greater than 0, got 0s",
		},
		{
			name:        "negative timeout rejected",
			timeout:     -5 * time.Second,
			syncResults: map[reflect.Type]bool{reflect.TypeFor[string](): true},
			wantErr:     "cache sync timeout must be greater than 0, got -5s",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			factory := &mockInformerFactory{
				syncResults: tt.syncResults,
				waitForStop: tt.waitForStop,
			}
			err := WaitForCacheSync(t.Context(), factory, tt.timeout)

			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				if tt.wantTimeout {
					require.ErrorIs(t, err, context.DeadlineExceeded)
				}
				return
			}
			require.NoError(t, err)
		})
	}
}

func TestWaitForDynamicCacheSync(t *testing.T) {
	tests := []struct {
		name        string
		timeout     time.Duration
		waitForStop bool
		syncResults map[schema.GroupVersionResource]bool
		wantErr     string
		wantTimeout bool
	}{
		{
			name:        "all caches synced",
			timeout:     DefaultCacheSyncTimeout,
			syncResults: map[schema.GroupVersionResource]bool{{}: true},
		},
		{
			name:        "some caches not synced",
			timeout:     DefaultCacheSyncTimeout,
			syncResults: map[schema.GroupVersionResource]bool{{}: false},
			wantErr:     "failed to sync",
		},
		{
			name:        "custom timeout expires",
			timeout:     20 * time.Millisecond,
			waitForStop: true,
			syncResults: map[schema.GroupVersionResource]bool{{}: false},
			wantErr:     "after 20ms",
			wantTimeout: true,
		},
		{
			name:        "zero timeout rejected",
			timeout:     0,
			syncResults: map[schema.GroupVersionResource]bool{{}: true},
			wantErr:     "cache sync timeout must be greater than 0, got 0s",
		},
		{
			name:        "negative timeout rejected",
			timeout:     -time.Second,
			syncResults: map[schema.GroupVersionResource]bool{{}: true},
			wantErr:     "cache sync timeout must be greater than 0, got -1s",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			factory := &mockDynamicInformerFactory{
				syncResults: tt.syncResults,
				waitForStop: tt.waitForStop,
			}
			err := WaitForDynamicCacheSync(t.Context(), factory, tt.timeout)

			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				if tt.wantTimeout {
					require.ErrorIs(t, err, context.DeadlineExceeded)
				}
				return
			}
			require.NoError(t, err)
		})
	}
}

func TestDefaultCacheSyncTimeout(t *testing.T) {
	assert.Equal(t, 60*time.Second, DefaultCacheSyncTimeout)
}
