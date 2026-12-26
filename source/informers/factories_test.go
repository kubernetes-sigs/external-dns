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

package informers

import (
	"context"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime/schema"
	kubeinformers "k8s.io/client-go/informers"
	coreinformers "k8s.io/client-go/informers/core/v1"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/tools/cache"
)

// startableFactory records the namespace it was built for and whether it was started.
type startableFactory struct {
	namespace   string
	started     bool
	syncResults map[reflect.Type]bool
	barrier     *syncBarrier
}

// syncBarrier lets every factory sync only once all of them are waiting, which never
// happens when caches are waited for one after another.
type syncBarrier struct {
	wg   sync.WaitGroup
	done chan struct{}
}

// startableDynamicFactory is the dynamic counterpart of startableFactory.
type startableDynamicFactory struct {
	namespace   string
	syncResults map[schema.GroupVersionResource]bool
}

func (f *startableFactory) Start(_ <-chan struct{}) {
	f.started = true
}

func (f *startableFactory) WaitForCacheSync(stopCh <-chan struct{}) map[reflect.Type]bool {
	if f.barrier != nil && !f.barrier.arrive(stopCh) {
		return map[reflect.Type]bool{reflect.TypeFor[string](): false}
	}
	return f.syncResults
}

func newSyncBarrier(n int) *syncBarrier {
	b := &syncBarrier{done: make(chan struct{})}
	b.wg.Add(n)
	go func() {
		b.wg.Wait()
		close(b.done)
	}()
	return b
}

func (b *syncBarrier) arrive(stopCh <-chan struct{}) bool {
	b.wg.Done()
	select {
	case <-b.done:
		return true
	case <-stopCh:
		return false
	}
}

func (f *startableDynamicFactory) Start(_ <-chan struct{}) {}

func (f *startableDynamicFactory) WaitForCacheSync(_ <-chan struct{}) map[schema.GroupVersionResource]bool {
	return f.syncResults
}

func newStartableFactories(namespaces []string) *Factories[*startableFactory] {
	return NewFactories(namespaces, func(namespace string) *startableFactory {
		return &startableFactory{
			namespace:   namespace,
			syncResults: map[reflect.Type]bool{reflect.TypeFor[string](): true},
		}
	})
}

func TestNewFactoriesBuildsOnePerNamespace(t *testing.T) {
	tests := []struct {
		name       string
		namespaces []string
		want       []string
	}{
		{name: "one per namespace", namespaces: []string{"team-a", "team-b"}, want: []string{"team-a", "team-b"}},
		{name: "cluster wide", namespaces: nil, want: []string{corev1.NamespaceAll}},
		{name: "duplicates dropped", namespaces: []string{"team-a", "team-b", "team-a"}, want: []string{"team-a", "team-b"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := make([]string, 0, len(tt.want))
			for _, factory := range newStartableFactories(tt.namespaces).All() {
				got = append(got, factory.namespace)
			}
			assert.Equal(t, tt.want, got, "each factory must be built for its own namespace")
		})
	}
}

func TestFactoriesAllIsOrderedByNamespaces(t *testing.T) {
	factories := newStartableFactories([]string{"team-c", "team-a", "team-b"})

	got := make([]string, 0, 3)
	for _, factory := range factories.All() {
		got = append(got, factory.namespace)
	}

	assert.Equal(t, []string{"team-c", "team-a", "team-b"}, got)
}

func TestFactoriesStartStartsEveryFactory(t *testing.T) {
	factories := newStartableFactories([]string{"team-a", "team-b"})

	factories.Start(t.Context().Done())

	for _, factory := range factories.All() {
		assert.True(t, factory.started, "factory of namespace %q must be started", factory.namespace)
	}
}

func TestWaitForCacheSyncAll(t *testing.T) {
	tests := []struct {
		name        string
		namespaces  []string
		unsynced    string
		expectedErr string
	}{
		{
			name:       "all namespaces synced",
			namespaces: []string{"team-a", "team-b"},
		},
		{
			name:       "cluster wide synced",
			namespaces: nil,
		},
		{
			name:        "namespace is reported when its cache does not sync",
			namespaces:  []string{"team-a", "team-b"},
			unsynced:    "team-b",
			expectedErr: "namespace team-b: failed to sync string",
		},
		{
			name:        "cluster wide is reported when its cache does not sync",
			namespaces:  nil,
			unsynced:    corev1.NamespaceAll,
			expectedErr: "namespace (all): failed to sync string",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			factories := newStartableFactories(tt.namespaces)
			for _, factory := range factories.All() {
				if tt.expectedErr != "" && factory.namespace == tt.unsynced {
					factory.syncResults = map[reflect.Type]bool{reflect.TypeFor[string](): false}
				}
			}

			err := WaitForCacheSyncAll(t.Context(), factories, DefaultCacheSyncTimeout)

			if tt.expectedErr == "" {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.expectedErr)
		})
	}
}

func TestWaitForDynamicCacheSyncAll(t *testing.T) {
	newFactories := func(synced bool) *Factories[*startableDynamicFactory] {
		return NewFactories([]string{"team-a", "team-b"}, func(namespace string) *startableDynamicFactory {
			return &startableDynamicFactory{
				namespace:   namespace,
				syncResults: map[schema.GroupVersionResource]bool{{}: synced},
			}
		})
	}

	require.NoError(t, WaitForDynamicCacheSyncAll(t.Context(), newFactories(true), DefaultCacheSyncTimeout))

	err := WaitForDynamicCacheSyncAll(t.Context(), newFactories(false), DefaultCacheSyncTimeout)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to sync")
}

func TestWaitForCacheSyncAllWaitsInParallel(t *testing.T) {
	namespaces := []string{"team-a", "team-b", "team-c"}
	barrier := newSyncBarrier(len(namespaces))
	factories := newStartableFactories(namespaces)
	for _, factory := range factories.All() {
		factory.barrier = barrier
	}

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	require.NoError(t, WaitForCacheSyncAll(ctx, factories, DefaultCacheSyncTimeout))
}

func TestInformersForNilCollection(t *testing.T) {
	var serviceInformers *Informers[coreinformers.ServiceInformer]

	informer, ok := serviceInformers.For("team-a")

	assert.False(t, ok)
	assert.Nil(t, informer)
}

func TestInformersFor(t *testing.T) {
	tests := []struct {
		name       string
		namespaces []string
		lookup     string
		wantFound  bool
		wantSource string
	}{
		{
			name:       "exact namespace match",
			namespaces: []string{"team-a", "team-b"},
			lookup:     "team-b",
			wantFound:  true,
			wantSource: "team-b",
		},
		{
			name:       "unwatched namespace is not found",
			namespaces: []string{"team-a", "team-b"},
			lookup:     "team-c",
			wantFound:  false,
		},
		{
			name:       "cluster wide informer serves every namespace",
			namespaces: nil,
			lookup:     "team-c",
			wantFound:  true,
			wantSource: corev1.NamespaceAll,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := fake.NewClientset()
			factories := NewFactories(tt.namespaces, func(namespace string) kubeinformers.SharedInformerFactory {
				return kubeinformers.NewSharedInformerFactoryWithOptions(client, 0, kubeinformers.WithNamespace(namespace))
			})
			built := map[coreinformers.ServiceInformer]string{}
			serviceInformers := Map(factories, func(namespace string, factory kubeinformers.SharedInformerFactory) coreinformers.ServiceInformer {
				informer := factory.Core().V1().Services()
				built[informer] = namespace
				return informer
			})

			informer, ok := serviceInformers.For(tt.lookup)

			assert.Equal(t, tt.wantFound, ok)
			if !tt.wantFound {
				assert.Nil(t, informer)
				return
			}
			assert.Equal(t, tt.wantSource, built[informer])
		})
	}
}

func TestInformersListIndexedAllAcrossNamespaces(t *testing.T) {
	ctx := t.Context()
	client := fake.NewClientset()
	for _, ns := range []string{"team-a", "team-b", "team-c"} {
		svc := fakeService()
		svc.Namespace = ns
		_, err := client.CoreV1().Services(ns).Create(ctx, svc, metav1.CreateOptions{})
		require.NoError(t, err)
	}

	factories := NewFactories([]string{"team-a", "team-b"}, func(namespace string) kubeinformers.SharedInformerFactory {
		return kubeinformers.NewSharedInformerFactoryWithOptions(client, 0, kubeinformers.WithNamespace(namespace))
	})
	serviceInformers := Map(factories, func(_ string, factory kubeinformers.SharedInformerFactory) coreinformers.ServiceInformer {
		return factory.Core().V1().Services()
	})
	serviceInformers.MustAddIndexers(IndexerWithOptions[*corev1.Service](
		IndexSelectorWithLabelSelector(labels.SelectorFromSet(labels.Set{"env": "prod"})),
	))
	serviceInformers.MustSetTransform(TransformerWithOptions[*corev1.Service](
		TransformRemoveManagedFields(),
	))

	factories.Start(ctx.Done())
	require.NoError(t, WaitForCacheSyncAll(ctx, factories, DefaultCacheSyncTimeout))

	services := ListIndexedAll[*corev1.Service](serviceInformers.Indexers()...)

	got := make([]string, 0, len(services))
	for _, svc := range services {
		got = append(got, svc.Namespace)
		assert.Empty(t, svc.ManagedFields, "transformer must be set on every informer")
	}
	assert.ElementsMatch(t, []string{"team-a", "team-b"}, got, "services of unwatched namespaces must not be listed")
}

func TestInformersMustAddEventHandlerOnEveryInformer(t *testing.T) {
	ctx := t.Context()
	client := fake.NewClientset()

	factories := NewFactories([]string{"team-a", "team-b"}, func(namespace string) kubeinformers.SharedInformerFactory {
		return kubeinformers.NewSharedInformerFactoryWithOptions(client, 0, kubeinformers.WithNamespace(namespace))
	})
	serviceInformers := Map(factories, func(_ string, factory kubeinformers.SharedInformerFactory) coreinformers.ServiceInformer {
		return factory.Core().V1().Services()
	})
	serviceInformers.MustAddEventHandler(cache.ResourceEventHandlerFuncs{})

	factories.Start(ctx.Done())
	require.NoError(t, WaitForCacheSyncAll(ctx, factories, DefaultCacheSyncTimeout))

	for _, informer := range serviceInformers.All() {
		assert.True(t, informer.Informer().HasSynced())
	}
}

func TestListIndexedAllWithoutIndexers(t *testing.T) {
	assert.Empty(t, ListIndexedAll[*corev1.Service]())
}
