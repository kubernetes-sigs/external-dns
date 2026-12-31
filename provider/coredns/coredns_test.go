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

package coredns

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"reflect"
	"strings"
	"testing"

	log "github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"go.etcd.io/etcd/api/v3/mvccpb"
	etcdcv3 "go.etcd.io/etcd/client/v3"

	"sigs.k8s.io/external-dns/endpoint"
	"sigs.k8s.io/external-dns/internal/testutils"
	logtest "sigs.k8s.io/external-dns/internal/testutils/log"
	"sigs.k8s.io/external-dns/pkg/apis/externaldns"
	"sigs.k8s.io/external-dns/plan"
	"sigs.k8s.io/external-dns/provider"
	"sigs.k8s.io/external-dns/registry/txt"
)

type fakeETCDClient struct {
	services    map[string]Service
	deletedKeys []string
	getServices func(string) ([]*Service, error)
}

type MockEtcdKV struct {
	etcdcv3.KV
	mock.Mock
}

const defaultCoreDNSPrefix = "/skydns/"

func (c *fakeETCDClient) GetServices(_ context.Context, prefix string) ([]*Service, error) {
	if c.getServices != nil {
		return c.getServices(prefix)
	}
	var result []*Service
	for key, value := range c.services {
		if strings.HasPrefix(key, prefix) {
			valueCopy := value
			valueCopy.Key = key
			result = append(result, &valueCopy)
		}
	}
	return result, nil
}

func (c *fakeETCDClient) SaveService(_ context.Context, service *Service) error {
	c.services[service.Key] = *service
	return nil
}

// DeleteService mirrors real etcd DeleteService semantics:
// exact=false uses WithPrefix (range delete of all keys byte-prefixed by key),
// exact=true deletes only the single key.
// Also records all keys passed to DeleteService for test assertions.
func (c *fakeETCDClient) DeleteService(_ context.Context, key string, exact bool) error {
	c.deletedKeys = append(c.deletedKeys, key)
	if exact {
		delete(c.services, key)
		return nil
	}
	for k := range c.services {
		if strings.HasPrefix(k, key) {
			delete(c.services, k)
		}
	}
	return nil
}

func (m *MockEtcdKV) Put(ctx context.Context, key, input string, _ ...etcdcv3.OpOption) (*etcdcv3.PutResponse, error) {
	args := m.Called(ctx, key, input)
	return args.Get(0).(*etcdcv3.PutResponse), args.Error(1)
}

func (m *MockEtcdKV) Get(ctx context.Context, key string, opts ...etcdcv3.OpOption) (*etcdcv3.GetResponse, error) {
	if len(opts) == 0 {
		args := m.Called(ctx, key)
		return args.Get(0).(*etcdcv3.GetResponse), args.Error(1)
	} else {
		args := m.Called(ctx, key, opts[0])
		return args.Get(0).(*etcdcv3.GetResponse), args.Error(1)
	}
}

func (m *MockEtcdKV) Delete(ctx context.Context, key string, opts ...etcdcv3.OpOption) (*etcdcv3.DeleteResponse, error) {
	if len(opts) == 0 {
		args := m.Called(ctx, key)
		return args.Get(0).(*etcdcv3.DeleteResponse), args.Error(1)
	} else {
		args := m.Called(ctx, key, opts[0])
		return args.Get(0).(*etcdcv3.DeleteResponse), args.Error(1)
	}
}

func TestETCDConfig(t *testing.T) {
	tests := []struct {
		name  string
		input map[string]string
		want  *etcdcv3.Config
	}{
		{
			"default config",
			map[string]string{},
			&etcdcv3.Config{Endpoints: []string{"http://localhost:2379"}},
		},
		{
			"config with ETCD_URLS",
			map[string]string{"ETCD_URLS": "http://example.com:2379"},
			&etcdcv3.Config{Endpoints: []string{"http://example.com:2379"}},
		},
		{
			"config with ETCD_USERNAME and ETCD_PASSWORD",
			map[string]string{"ETCD_USERNAME": "root", "ETCD_PASSWORD": "test"},
			&etcdcv3.Config{
				Endpoints: []string{"http://localhost:2379"},
				Username:  "root",
				Password:  "test",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			testutils.TestHelperEnvSetter(t, tt.input)
			cfg, _ := getETCDConfig()
			if !reflect.DeepEqual(cfg, tt.want) {
				t.Errorf("unexpected config. Got %v, want %v", cfg, tt.want)
			}
		})
	}
}

func TestEtcdHttpsProtocol(t *testing.T) {
	envs := map[string]string{
		"ETCD_URLS": "https://example.com:2379",
	}
	testutils.TestHelperEnvSetter(t, envs)

	cfg, err := getETCDConfig()
	require.NoError(t, err)
	require.NotNil(t, cfg)
}

func TestEtcdHttpsIncorrectConfigError(t *testing.T) {
	envs := map[string]string{
		"ETCD_URLS":     "https://example.com:2379",
		"ETCD_KEY_FILE": "incorrect-path-to-etcd-tls-key",
	}
	testutils.TestHelperEnvSetter(t, envs)

	_, err := getETCDConfig()
	assert.Errorf(t, err, "Error creating TLS config: either both cert and key or none must be provided")
}

func TestEtcdUnsupportedProtocolError(t *testing.T) {
	envs := map[string]string{
		"ETCD_URLS": "jdbc:ftp:RemoteHost=MyFTPServer",
	}
	testutils.TestHelperEnvSetter(t, envs)

	_, err := getETCDConfig()
	assert.Errorf(t, err, "etcd URLs must start with either http:// or https://")
}

func TestAServiceTranslation(t *testing.T) {
	expectedTarget := "1.2.3.4"
	expectedDNSName := "example.com"
	expectedRecordType := endpoint.RecordTypeA

	client := &fakeETCDClient{services: map[string]Service{
		"/skydns/com/example": {Host: expectedTarget},
	},
	}
	provider := coreDNSProvider{
		client:        client,
		coreDNSPrefix: defaultCoreDNSPrefix,
	}
	endpoints, err := provider.Records(t.Context())
	require.NoError(t, err)
	if len(endpoints) != 1 {
		t.Fatalf("got unexpected number of endpoints: %d", len(endpoints))
	}
	if endpoints[0].DNSName != expectedDNSName {
		t.Errorf("got unexpected DNS name: %s != %s", endpoints[0].DNSName, expectedDNSName)
	}
	if endpoints[0].Targets[0] != expectedTarget {
		t.Errorf("got unexpected DNS target: %s != %s", endpoints[0].Targets[0], expectedTarget)
	}
	if endpoints[0].RecordType != expectedRecordType {
		t.Errorf("got unexpected DNS record type: %s != %s", endpoints[0].RecordType, expectedRecordType)
	}
}

func TestGuessRecordType(t *testing.T) {
	tests := []struct {
		target   string
		expected string
	}{
		{"1.2.3.4", endpoint.RecordTypeA},
		{"2001:db8::1", endpoint.RecordTypeAAAA},
		{"::1", endpoint.RecordTypeAAAA},
		{"::ffff:1.2.3.4", endpoint.RecordTypeAAAA}, // IPv4-mapped IPv6 is typed AAAA, matching endpoint.SuitableType
		{"other.example.com", endpoint.RecordTypeCNAME},
	}

	for _, tt := range tests {
		t.Run(tt.target, func(t *testing.T) {
			assert.Equal(t, tt.expected, guessRecordType(tt.target))
		})
	}
}

// It asserts both record types survive an apply + read round-trip with the correct
// type (A stays A, AAAA stays AAAA), and that a second reconcile is a no-op.
func TestCoreDNSRoundTrip(t *testing.T) {
	client := &fakeETCDClient{services: map[string]Service{}}
	coredns := coreDNSProvider{
		client:        client,
		coreDNSPrefix: defaultCoreDNSPrefix,
	}

	desired := []*endpoint.Endpoint{
		endpoint.NewEndpoint("a.example.org", endpoint.RecordTypeA, "172.18.0.2"),
		endpoint.NewEndpoint("aa.example.org", endpoint.RecordTypeAAAA, "2001:db8::1"),
	}

	// Write the records (controller's ApplyChanges with the source's desired state).
	err := coredns.ApplyChanges(t.Context(), &plan.Changes{Create: desired})
	require.NoError(t, err)

	// Read them back from etcd.
	current, err := coredns.Records(t.Context())
	require.NoError(t, err)
	require.Len(t, current, 2)

	byName := map[string]*endpoint.Endpoint{}
	for _, ep := range current {
		byName[ep.DNSName] = ep
	}

	require.Contains(t, byName, "a.example.org")
	assert.Equal(t, endpoint.RecordTypeA, byName["a.example.org"].RecordType)
	assert.Equal(t, "172.18.0.2", byName["a.example.org"].Targets[0])

	require.Contains(t, byName, "aa.example.org")
	assert.Equal(t, endpoint.RecordTypeAAAA, byName["aa.example.org"].RecordType, "IPv6 target must read back as AAAA, not A")
	assert.Equal(t, "2001:db8::1", byName["aa.example.org"].Targets[0])

	// Second reconcile: desired vs read-back state must produce no changes.
	managed := []string{endpoint.RecordTypeA, endpoint.RecordTypeAAAA, endpoint.RecordTypeCNAME, endpoint.RecordTypeTXT}
	changes := (&plan.Plan{
		Current:        current,
		Desired:        desired,
		ManagedRecords: managed,
	}).Calculate().Changes
	assert.Empty(t, changes.Create, "no records to create on second sync")
	assert.Empty(t, changes.UpdateNew, "no records to update on second sync (no churn)")
	assert.Empty(t, changes.Delete, "no records to delete on second sync")
}

func TestCNAMEServiceTranslation(t *testing.T) {
	expectedTarget := "example.net"
	expectedDNSName := "example.com"
	expectedRecordType := endpoint.RecordTypeCNAME

	client := &fakeETCDClient{services: map[string]Service{
		"/skydns/com/example": {Host: expectedTarget},
	},
	}
	provider := coreDNSProvider{
		client:        client,
		coreDNSPrefix: defaultCoreDNSPrefix,
	}
	endpoints, err := provider.Records(t.Context())
	require.NoError(t, err)
	if len(endpoints) != 1 {
		t.Fatalf("got unexpected number of endpoints: %d", len(endpoints))
	}
	if endpoints[0].DNSName != expectedDNSName {
		t.Errorf("got unexpected DNS name: %s != %s", endpoints[0].DNSName, expectedDNSName)
	}
	if endpoints[0].Targets[0] != expectedTarget {
		t.Errorf("got unexpected DNS target: %s != %s", endpoints[0].Targets[0], expectedTarget)
	}
	if endpoints[0].RecordType != expectedRecordType {
		t.Errorf("got unexpected DNS record type: %s != %s", endpoints[0].RecordType, expectedRecordType)
	}
}

func TestTXTServiceTranslation(t *testing.T) {
	expectedTarget := "string"
	expectedDNSName := "example.com"
	expectedRecordType := endpoint.RecordTypeTXT

	client := &fakeETCDClient{services: map[string]Service{
		"/skydns/com/example": {Text: expectedTarget},
	},
	}
	provider := coreDNSProvider{
		client:        client,
		coreDNSPrefix: defaultCoreDNSPrefix,
	}
	endpoints, err := provider.Records(t.Context())
	require.NoError(t, err)
	if len(endpoints) != 1 {
		t.Fatalf("got unexpected number of endpoints: %d", len(endpoints))
	}
	if endpoints[0].DNSName != expectedDNSName {
		t.Errorf("got unexpected DNS name: %s != %s", endpoints[0].DNSName, expectedDNSName)
	}
	if endpoints[0].Targets[0] != expectedTarget {
		t.Errorf("got unexpected DNS target: %s != %s", endpoints[0].Targets[0], expectedTarget)
	}
	if endpoints[0].RecordType != expectedRecordType {
		t.Errorf("got unexpected DNS record type: %s != %s", endpoints[0].RecordType, expectedRecordType)
	}
}

func TestAWithTXTServiceTranslation(t *testing.T) {
	expectedTargets := map[string]string{
		endpoint.RecordTypeA:   "1.2.3.4",
		endpoint.RecordTypeTXT: "string",
	}
	expectedDNSName := "example.com"

	client := &fakeETCDClient{services: map[string]Service{
		"/skydns/com/example": {Host: "1.2.3.4", Text: "string"},
	},
	}
	provider := coreDNSProvider{
		client:        client,
		coreDNSPrefix: defaultCoreDNSPrefix,
	}
	endpoints, err := provider.Records(t.Context())
	require.NoError(t, err)
	if len(endpoints) != len(expectedTargets) {
		t.Fatalf("got unexpected number of endpoints: %d", len(endpoints))
	}

	for _, ep := range endpoints {
		expectedTarget := expectedTargets[ep.RecordType]
		if expectedTarget == "" {
			t.Errorf("got unexpected DNS record type: %s", ep.RecordType)
			continue
		}
		delete(expectedTargets, ep.RecordType)

		if ep.DNSName != expectedDNSName {
			t.Errorf("got unexpected DNS name: %s != %s", ep.DNSName, expectedDNSName)
		}

		if ep.Targets[0] != expectedTarget {
			t.Errorf("got unexpected DNS target: %s != %s", ep.Targets[0], expectedTarget)
		}
	}
}

func TestCNAMEWithTXTServiceTranslation(t *testing.T) {
	expectedTargets := map[string]string{
		endpoint.RecordTypeCNAME: "example.net",
		endpoint.RecordTypeTXT:   "string",
	}
	expectedDNSName := "example.com"

	client := &fakeETCDClient{services: map[string]Service{
		"/skydns/com/example": {Host: "example.net", Text: "string"},
	},
	}
	provider := coreDNSProvider{
		client:        client,
		coreDNSPrefix: defaultCoreDNSPrefix,
	}
	endpoints, err := provider.Records(t.Context())
	require.NoError(t, err)
	if len(endpoints) != len(expectedTargets) {
		t.Fatalf("got unexpected number of endpoints: %d", len(endpoints))
	}

	for _, ep := range endpoints {
		expectedTarget := expectedTargets[ep.RecordType]
		if expectedTarget == "" {
			t.Errorf("got unexpected DNS record type: %s", ep.RecordType)
			continue
		}
		delete(expectedTargets, ep.RecordType)

		if ep.DNSName != expectedDNSName {
			t.Errorf("got unexpected DNS name: %s != %s", ep.DNSName, expectedDNSName)
		}

		if ep.Targets[0] != expectedTarget {
			t.Errorf("got unexpected DNS target: %s != %s", ep.Targets[0], expectedTarget)
		}
	}
}

// Deleting a TXT ownership marker must NOT delete the sibling A record that
// shares the same dnsName. TXT keys (e.g. /skydns/local/domain1) are byte-
// prefixes of A keys (/skydns/local/domain1/<random>); WithPrefix delete on
// the TXT key would range-delete the A key too.
func TestDeleteTXTDoesNotOverDeleteARecord(t *testing.T) {
	client := &fakeETCDClient{services: map[string]Service{}}
	coredns := coreDNSProvider{client: client, coreDNSPrefix: defaultCoreDNSPrefix}

	// Create A + TXT for domain1, and A for domain2
	err := coredns.ApplyChanges(t.Context(), &plan.Changes{
		Create: []*endpoint.Endpoint{
			endpoint.NewEndpoint("domain1.local", endpoint.RecordTypeA, "5.5.5.5"),
			endpoint.NewEndpoint("domain1.local", endpoint.RecordTypeTXT, "owner-marker"),
			endpoint.NewEndpoint("domain2.local", endpoint.RecordTypeA, "6.6.6.6"),
		},
	})
	require.NoError(t, err)

	// Verify A record exists for domain1 before delete
	foundBefore := false
	for _, svc := range client.services {
		if svc.Host == "5.5.5.5" {
			foundBefore = true
		}
	}
	require.True(t, foundBefore, "A record must exist before TXT delete")

	// Delete ONLY the TXT for domain1 (not the A record)
	err = coredns.ApplyChanges(t.Context(), &plan.Changes{
		Delete: []*endpoint.Endpoint{
			endpoint.NewEndpoint("domain1.local", endpoint.RecordTypeTXT, "owner-marker"),
		},
	})
	require.NoError(t, err)

	// domain1's A record must survive
	foundA := false
	for _, svc := range client.services {
		if svc.Host == "5.5.5.5" {
			foundA = true
		}
	}
	assert.True(t, foundA, "TXT delete must NOT delete sibling A record (WithPrefix over-delete)")

	// domain2's A record must also survive
	foundD2 := false
	for _, svc := range client.services {
		if svc.Host == "6.6.6.6" {
			foundD2 = true
		}
	}
	assert.True(t, foundD2, "domain2 A record must be unaffected")
}

func TestCoreDNSApplyChanges(t *testing.T) {
	client := &fakeETCDClient{services: map[string]Service{}}
	coredns := coreDNSProvider{
		client:        client,
		coreDNSPrefix: defaultCoreDNSPrefix,
	}

	changes1 := &plan.Changes{
		Create: []*endpoint.Endpoint{
			endpoint.NewEndpoint("domain1.local", endpoint.RecordTypeA, "5.5.5.5"),
			endpoint.NewEndpoint("domain1.local", endpoint.RecordTypeTXT, "string1"),
			endpoint.NewEndpoint("domain2.local", endpoint.RecordTypeCNAME, "site.local"),
		},
	}
	err := coredns.ApplyChanges(t.Context(), changes1)
	require.NoError(t, err)

	expectedServices1 := map[string][]*Service{
		"/skydns/local/domain1": {{Host: "5.5.5.5", Text: "string1"}},
		"/skydns/local/domain2": {{Host: "site.local"}},
	}
	validateServices(client.services, expectedServices1, t, 1)

	changes2 := &plan.Changes{
		Create: []*endpoint.Endpoint{
			endpoint.NewEndpoint("domain3.local", endpoint.RecordTypeA, "7.7.7.7"),
		},
		UpdateNew: []*endpoint.Endpoint{
			endpoint.NewEndpoint("domain1.local", "A", "6.6.6.6"),
		},
	}
	records, _ := coredns.Records(t.Context())
	for _, ep := range records {
		if ep.DNSName == "domain1.local" {
			changes2.UpdateOld = append(changes2.UpdateOld, ep)
		}
	}
	err = applyServiceChanges(coredns, changes2)
	require.NoError(t, err)

	expectedServices2 := map[string][]*Service{
		"/skydns/local/domain1": {{Host: "6.6.6.6", Text: "string1"}},
		"/skydns/local/domain2": {{Host: "site.local"}},
		"/skydns/local/domain3": {{Host: "7.7.7.7"}},
	}
	validateServices(client.services, expectedServices2, t, 2)

	changes3 := &plan.Changes{
		Delete: []*endpoint.Endpoint{
			endpoint.NewEndpoint("domain1.local", endpoint.RecordTypeA, "6.6.6.6"),
			endpoint.NewEndpoint("domain1.local", endpoint.RecordTypeTXT, "string"),
			endpoint.NewEndpoint("domain3.local", endpoint.RecordTypeA, "7.7.7.7"),
		},
	}

	err = applyServiceChanges(coredns, changes3)
	require.NoError(t, err)

	expectedServices3 := map[string][]*Service{
		"/skydns/local/domain2": {{Host: "site.local"}},
	}
	validateServices(client.services, expectedServices3, t, 3)

	// Test for multiple A records for the same FQDN
	changes4 := &plan.Changes{
		Create: []*endpoint.Endpoint{
			endpoint.NewEndpoint("domain1.local", endpoint.RecordTypeA, "5.5.5.5"),
			endpoint.NewEndpoint("domain1.local", endpoint.RecordTypeA, "6.6.6.6"),
			endpoint.NewEndpoint("domain1.local", endpoint.RecordTypeA, "7.7.7.7"),
		},
	}
	err = coredns.ApplyChanges(t.Context(), changes4)
	require.NoError(t, err)

	expectedServices4 := map[string][]*Service{
		"/skydns/local/domain2": {{Host: "site.local"}},
		"/skydns/local/domain1": {{Host: "5.5.5.5"}, {Host: "6.6.6.6"}, {Host: "7.7.7.7"}},
	}
	validateServices(client.services, expectedServices4, t, 4)
}

func TestCoreDNSApplyChanges_DomainDoNotMatch(t *testing.T) {
	client := &fakeETCDClient{services: map[string]Service{}}
	coredns := coreDNSProvider{
		client:        client,
		coreDNSPrefix: defaultCoreDNSPrefix,
		domainFilter:  endpoint.NewDomainFilter([]string{"example.local"}),
	}

	changes1 := &plan.Changes{
		Create: []*endpoint.Endpoint{
			endpoint.NewEndpoint("domain1.local", endpoint.RecordTypeA, "5.5.5.5"),
			endpoint.NewEndpoint("example.local", endpoint.RecordTypeTXT, "string1"),
			endpoint.NewEndpoint("domain2.local", endpoint.RecordTypeCNAME, "site.local"),
		},
	}
	hook := logtest.LogsUnderTestWithLogLevel(log.DebugLevel, t)
	err := coredns.ApplyChanges(t.Context(), changes1)
	require.NoError(t, err)

	logtest.TestHelperLogContains("Skipping record \"domain1.local\" due to domain filter", hook, t)
	logtest.TestHelperLogContains("Skipping record \"domain2.local\" due to domain filter", hook, t)
}

func applyServiceChanges(provider coreDNSProvider, changes *plan.Changes) error {
	ctx := context.Background()
	records, _ := provider.Records(ctx)
	for _, col := range [][]*endpoint.Endpoint{changes.Create, changes.UpdateNew, changes.Delete} {
		for _, record := range col {
			for _, existingRecord := range records {
				if existingRecord.DNSName == record.DNSName && existingRecord.RecordType == record.RecordType {
					mergeLabels(record, existingRecord.Labels)
				}
			}
		}
	}
	return provider.ApplyChanges(ctx, changes)
}

func validateServices(services map[string]Service, expectedServices map[string][]*Service, t *testing.T, step int) {
	t.Helper()
	for key, value := range services {
		keyParts := strings.Split(key, "/")
		expectedKey := strings.Join(keyParts[:len(keyParts)-value.TargetStrip], "/")
		expectedServiceEntries := expectedServices[expectedKey]
		if expectedServiceEntries == nil {
			t.Errorf("unexpected service %s", key)
			continue
		}
		found := false
		for i, expectedServiceEntry := range expectedServiceEntries {
			if value.Host == expectedServiceEntry.Host && value.Text == expectedServiceEntry.Text && value.Group == expectedServiceEntry.Group {
				expectedServiceEntries = append(expectedServiceEntries[:i], expectedServiceEntries[i+1:]...)
				found = true
				break
			}
		}
		if !found {
			t.Errorf("unexpected service %s: %s on step %d", key, value.Host, step)
		}
		if len(expectedServiceEntries) == 0 {
			delete(expectedServices, expectedKey)
		} else {
			expectedServices[expectedKey] = expectedServiceEntries
		}
	}
	if len(expectedServices) != 0 {
		t.Errorf("unmatched expected services: %+v on step %d", expectedServices, step)
	}
}

// mergeLabels adds keys to labels if not defined for the endpoint
func mergeLabels(e *endpoint.Endpoint, labels map[string]string) {
	for k, v := range labels {
		if e.Labels[k] == "" {
			e.Labels[k] = v
		}
	}
}

func TestGetServices_Success(t *testing.T) {
	svc := Service{Host: "example.com", Port: 80, Priority: 1, Weight: 10, Text: "hello"}
	value, err := json.Marshal(svc)
	require.NoError(t, err)
	mockKV := new(MockEtcdKV)
	mockKV.On("Get", mock.Anything, "/prefix", mock.AnythingOfType("clientv3.OpOption")).
		Return(&etcdcv3.GetResponse{
			Kvs: []*mvccpb.KeyValue{
				{
					Key:   []byte("/prefix/1"),
					Value: value,
				},
			},
		}, nil)

	c := etcdClient{
		client: &etcdcv3.Client{
			KV: mockKV,
		},
	}

	result, err := c.GetServices(t.Context(), "/prefix")
	require.NoError(t, err)
	assert.Len(t, result, 1)
	assert.Equal(t, "example.com", result[0].Host)
}

func TestGetServices_Duplicate(t *testing.T) {
	mockKV := new(MockEtcdKV)
	c := etcdClient{
		client: &etcdcv3.Client{
			KV: mockKV,
		},
	}

	svc := Service{Host: "example.com", Port: 80, Priority: 1, Weight: 10, Text: "hello"}
	value, err := json.Marshal(svc)
	require.NoError(t, err)

	mockKV.On("Get", mock.Anything, "/prefix", mock.AnythingOfType("clientv3.OpOption")).
		Return(&etcdcv3.GetResponse{
			Kvs: []*mvccpb.KeyValue{
				{
					Key:   []byte("/prefix/1"),
					Value: value,
				},
				{
					Key:   []byte("/prefix/1"),
					Value: value,
				},
			},
		}, nil)

	result, err := c.GetServices(t.Context(), "/prefix")
	require.NoError(t, err)
	assert.Len(t, result, 1)
}

func TestGetServices_Multiple(t *testing.T) {
	mockKV := new(MockEtcdKV)
	c := etcdClient{
		client: &etcdcv3.Client{
			KV: mockKV,
		},
	}

	svc := Service{Host: "example.com", Port: 80, Priority: 1, Weight: 10, Text: "hello"}
	value, err := json.Marshal(svc)
	require.NoError(t, err)
	svc2 := Service{Host: "example.com", Port: 80, Priority: 0, Weight: 10, Text: "hello"}
	value2, err := json.Marshal(svc2)
	require.NoError(t, err)

	mockKV.On("Get", mock.Anything, "/prefix", mock.AnythingOfType("clientv3.OpOption")).
		Return(&etcdcv3.GetResponse{
			Kvs: []*mvccpb.KeyValue{
				{
					Key:   []byte("/prefix/1"),
					Value: value,
				},
				{
					Key:   []byte("/prefix/2"),
					Value: value2,
				},
			},
		}, nil)

	result, err := c.GetServices(t.Context(), "/prefix")
	require.NoError(t, err)
	assert.Len(t, result, 2)
	assert.Equal(t, priority, result[1].Priority)
}

func TestGetServices_FilterOutOtherServicesOwnerSetButNothingChanged(t *testing.T) {
	mockKV := new(MockEtcdKV)
	c := etcdClient{
		client: &etcdcv3.Client{
			KV: mockKV,
		},
		owner:         "owner",
		strictlyOwned: false,
	}

	svc := Service{Host: "example.com", Port: 80, Priority: 1, Weight: 10, Text: "hello", Owner: "owner"}
	value, err := json.Marshal(svc)
	require.NoError(t, err)
	svc2 := Service{Host: "example.com", Port: 80, Priority: 0, Weight: 10, Text: "hello", Owner: ""}
	value2, err := json.Marshal(svc2)
	require.NoError(t, err)
	svc3 := Service{Host: "example.com", Port: 80, Priority: 0, Weight: 10, Text: "hello", Owner: "different-owner"}
	value3, err := json.Marshal(svc3)
	require.NoError(t, err)

	mockKV.On("Get", mock.Anything, "/prefix", mock.AnythingOfType("clientv3.OpOption")).
		Return(&etcdcv3.GetResponse{
			Kvs: []*mvccpb.KeyValue{
				{
					Key:   []byte("/prefix/1"),
					Value: value,
				},
				{
					Key:   []byte("/prefix/2"),
					Value: value2,
				},
				{
					Key:   []byte("/prefix/3"),
					Value: value3,
				},
			},
		}, nil)

	result, err := c.GetServices(t.Context(), "/prefix")
	require.NoError(t, err)
	assert.Len(t, result, 3)
}

func TestGetServices_FilterOutOtherServicesWithStrictlyOwned(t *testing.T) {
	mockKV := new(MockEtcdKV)
	c := etcdClient{
		client: &etcdcv3.Client{
			KV: mockKV,
		},
		owner:         "owner",
		strictlyOwned: true,
	}

	svc := Service{Host: "example.com", Port: 80, Priority: 1, Weight: 10, Text: "hello", Owner: "owner"}
	value, err := json.Marshal(svc)
	require.NoError(t, err)
	svc2 := Service{Host: "example.com", Port: 80, Priority: 0, Weight: 10, Text: "hello", Owner: ""}
	value2, err := json.Marshal(svc2)
	require.NoError(t, err)
	svc3 := Service{Host: "example.com", Port: 80, Priority: 0, Weight: 10, Text: "hello", Owner: "different-owner"}
	value3, err := json.Marshal(svc3)
	require.NoError(t, err)

	mockKV.On("Get", mock.Anything, "/prefix", mock.AnythingOfType("clientv3.OpOption")).
		Return(&etcdcv3.GetResponse{
			Kvs: []*mvccpb.KeyValue{
				{
					Key:   []byte("/prefix/1"),
					Value: value,
				},
				{
					Key:   []byte("/prefix/2"),
					Value: value2,
				},
				{
					Key:   []byte("/prefix/3"),
					Value: value3,
				},
			},
		}, nil)

	result, err := c.GetServices(t.Context(), "/prefix")
	require.NoError(t, err)
	assert.Len(t, result, 1)
	assert.Equal(t, "owner", result[0].Owner)
}

func TestGetServices_UnmarshalError(t *testing.T) {
	mockKV := new(MockEtcdKV)
	c := etcdClient{
		client: &etcdcv3.Client{
			KV: mockKV,
		},
	}

	mockKV.On("Get", mock.Anything, "/prefix", mock.AnythingOfType("clientv3.OpOption")).
		Return(&etcdcv3.GetResponse{
			Kvs: []*mvccpb.KeyValue{
				{
					Key:   []byte("/prefix/1"),
					Value: []byte("invalid-json"),
				},
				{
					Key:   []byte("/prefix/1"),
					Value: []byte("invalid-json"),
				},
			},
		}, nil)

	_, err := c.GetServices(t.Context(), "/prefix")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "/prefix/1")
}

func TestGetServices_GetError(t *testing.T) {
	mockKV := new(MockEtcdKV)
	c := etcdClient{
		client: &etcdcv3.Client{
			KV: mockKV,
		},
	}

	mockKV.On("Get", mock.Anything, "/prefix", mock.AnythingOfType("clientv3.OpOption")).
		Return(&etcdcv3.GetResponse{}, errors.New("etcd failure"))

	_, err := c.GetServices(t.Context(), "/prefix")
	require.Error(t, err)
	require.EqualError(t, err, "etcd failure")
}

func TestDeleteService(t *testing.T) {
	tests := []struct {
		name    string
		key     string
		mockErr error
		wantErr bool
	}{
		{
			name: "successful deletion",
			key:  "/skydns/local/test",
		},
		{
			name:    "etcd error",
			key:     "/skydns/local/test",
			mockErr: errors.New("etcd failure"),
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mockKV := new(MockEtcdKV)
			mockKV.On("Delete", mock.Anything, mock.Anything, mock.AnythingOfType("clientv3.OpOption")).
				Return(&etcdcv3.DeleteResponse{}, tt.mockErr)

			c := etcdClient{
				client: &etcdcv3.Client{
					KV: mockKV,
				},
			}

			err := c.DeleteService(t.Context(), tt.key, false)

			if tt.wantErr {
				require.Error(t, err)
				assert.Equal(t, tt.mockErr, err)
			} else {
				require.NoError(t, err)
			}
			mockKV.AssertExpectations(t)
		})
	}
}

func TestDeleteServiceWithStrictlyOwned(t *testing.T) {
	tests := []struct {
		name             string
		owner            string
		key              string
		existingServices []Service
		deletedKeys      []string
	}{
		{
			name:  "successful deletion with the same owner with strictly owned",
			key:   "/skydns/local/test",
			owner: "owner",
			existingServices: []Service{{
				Host:     "example.com",
				Port:     80,
				Priority: 1,
				Weight:   10,
				Text:     "hello",
				Key:      "/skydns/local/test",
				Owner:    "owner",
			}},
			deletedKeys: []string{"/skydns/local/test"},
		},
		{
			name:  "prevent deletion of a service without an owner with strictly owned",
			key:   "/skydns/local/test",
			owner: "owner",
			existingServices: []Service{{
				Host:     "example.com",
				Port:     80,
				Priority: 1,
				Weight:   10,
				Text:     "hello",
				Key:      "/skydns/local/test",
			}},
			deletedKeys: []string{},
		},
		{
			name:  "prevent deletion with different owner with strictly owned",
			key:   "/skydns/local/test",
			owner: "owner",
			existingServices: []Service{{
				Host:     "example.com",
				Port:     80,
				Priority: 1,
				Weight:   10,
				Text:     "hello",
				Key:      "/skydns/local/test",
				Owner:    "other-owner",
			}},
			deletedKeys: []string{},
		},
		{
			name:  "successful partial deletion for same owners with strictly owned",
			key:   "/skydns/local/test",
			owner: "owner",
			existingServices: []Service{
				{
					Host:     "example.com",
					Port:     80,
					Priority: 1,
					Weight:   10,
					Text:     "hello",
					Key:      "/skydns/local/test/1",
					Owner:    "owner",
				},
				{
					Host:     "example.com",
					Port:     80,
					Priority: 1,
					Weight:   10,
					Text:     "hello",
					Key:      "/skydns/local/test/2",
				},
				{
					Host:     "example.com",
					Port:     80,
					Priority: 1,
					Weight:   10,
					Text:     "hello",
					Key:      "/skydns/local/test/3",
					Owner:    "different-owner",
				},
				{
					Host:     "example.com",
					Port:     80,
					Priority: 1,
					Weight:   10,
					Text:     "hello",
					Key:      "/skydns/local/test/4",
					Owner:    "owner",
				},
			},
			deletedKeys: []string{"/skydns/local/test/1", "/skydns/local/test/4"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mockKV := new(MockEtcdKV)
			for _, key := range tt.deletedKeys {
				mockKV.On("Delete", mock.Anything, key).
					Return(&etcdcv3.DeleteResponse{}, nil)
			}
			kvs := []*mvccpb.KeyValue{}
			for _, service := range tt.existingServices {
				actualValue, err := json.Marshal(&service)
				require.NoError(t, err)
				kvs = append(kvs, &mvccpb.KeyValue{
					Key:   []byte(service.Key),
					Value: actualValue,
				})
			}

			mockKV.On("Get", mock.Anything, tt.key, mock.AnythingOfType("clientv3.OpOption")).Return(&etcdcv3.GetResponse{
				Kvs: kvs,
			}, nil)

			c := etcdClient{
				client: &etcdcv3.Client{
					KV: mockKV,
				},
				owner:         tt.owner,
				strictlyOwned: true,
			}

			err := c.DeleteService(t.Context(), tt.key, false)

			require.NoError(t, err)
			mockKV.AssertExpectations(t)
		})
	}
}

func TestSaveService(t *testing.T) {
	type testCase struct {
		name            string
		owner           string
		strictlyOwned   bool
		service         *Service
		expectedService *Service
		exists          bool
		ignoreGetCall   bool
		mockPutErr      error
		wantErr         bool
	}
	tests := []testCase{
		{
			name: "success",
			service: &Service{
				Host:     "example.com",
				Port:     80,
				Priority: 1,
				Weight:   10,
				Text:     "hello",
				Key:      "/prefix/1",
			},
			expectedService: &Service{
				Host:     "example.com",
				Port:     80,
				Priority: 1,
				Weight:   10,
				Text:     "hello",
				Key:      "/prefix/1",
			},
		},
		{
			name:   "success with 'owner' without strictly owned",
			owner:  "owner",
			exists: true,
			service: &Service{
				Host:     "example.com",
				Port:     80,
				Priority: 1,
				Weight:   10,
				Text:     "hello",
				Key:      "/prefix/1",
			},
			expectedService: &Service{
				Host:     "example.com",
				Port:     80,
				Priority: 1,
				Weight:   10,
				Text:     "hello",
				Key:      "/prefix/1",
			},
		},
		{
			name:   "success with 'owner' (creation) without strictly owned",
			owner:  "owner",
			exists: false,
			service: &Service{
				Host:     "example.com",
				Port:     80,
				Priority: 1,
				Weight:   10,
				Text:     "hello",
				Key:      "/prefix/1",
			},
			expectedService: &Service{
				Host:     "example.com",
				Port:     80,
				Priority: 1,
				Weight:   10,
				Text:     "hello",
				Key:      "/prefix/1",
			},
		},
		{
			name:   "success with 'owner' (update) without strictly owned (owner not changed)",
			owner:  "owner",
			exists: true,
			service: &Service{
				Host:     "example.com",
				Port:     80,
				Priority: 1,
				Weight:   10,
				Text:     "hello",
				Key:      "/prefix/1",
				Owner:    "owner",
			},
			expectedService: &Service{
				Host:     "example.com",
				Port:     80,
				Priority: 1,
				Weight:   10,
				Text:     "hello",
				Key:      "/prefix/1",
				Owner:    "owner",
			},
		},
		{
			name:   "success with different 'owner' without strictly owned",
			owner:  "owner",
			exists: true,
			service: &Service{
				Host:     "example.com",
				Port:     80,
				Priority: 1,
				Weight:   10,
				Text:     "hello",
				Key:      "/prefix/1",
				Owner:    "other-owner",
			},
			expectedService: &Service{
				Host:     "example.com",
				Port:     80,
				Priority: 1,
				Weight:   10,
				Text:     "hello",
				Key:      "/prefix/1",
				Owner:    "other-owner",
			},
		},
		{
			name:          "failed with 'owner' is empty with strictly owned",
			owner:         "owner",
			strictlyOwned: true,
			exists:        true,
			service: &Service{
				Host:     "example.com",
				Port:     80,
				Priority: 1,
				Weight:   10,
				Text:     "hello",
				Key:      "/prefix/1",
			},
			wantErr: true,
		},
		{
			name:          "success with 'owner' (creation) with strictly owned",
			owner:         "owner",
			strictlyOwned: true,
			exists:        false,
			service: &Service{
				Host:     "example.com",
				Port:     80,
				Priority: 1,
				Weight:   10,
				Text:     "hello",
				Key:      "/prefix/1",
			},
			expectedService: &Service{
				Host:     "example.com",
				Port:     80,
				Priority: 1,
				Weight:   10,
				Text:     "hello",
				Key:      "/prefix/1",
				Owner:    "owner",
			},
		},
		{
			name:          "success with 'owner' (update) with strictly owned (owner not changed)",
			owner:         "owner",
			strictlyOwned: true,
			exists:        true,
			ignoreGetCall: true,
			service: &Service{
				Host:     "example.com",
				Port:     80,
				Priority: 1,
				Weight:   10,
				Text:     "hello",
				Key:      "/prefix/1",
				Owner:    "owner",
			},
			expectedService: &Service{
				Host:     "example.com",
				Port:     80,
				Priority: 1,
				Weight:   10,
				Text:     "hello",
				Key:      "/prefix/1",
				Owner:    "owner",
			},
		},
		{
			name:          "failed with different 'owner' with strictly owned",
			owner:         "owner",
			strictlyOwned: true,
			exists:        true,
			service: &Service{
				Host:     "example.com",
				Port:     80,
				Priority: 1,
				Weight:   10,
				Text:     "hello",
				Key:      "/prefix/1",
				Owner:    "other-owner",
			},
			wantErr: true,
		},
		{
			name: "etcd put error",
			service: &Service{
				Host: "example.com",
				Key:  "/prefix/2",
			},
			expectedService: &Service{
				Host: "example.com",
				Key:  "/prefix/2",
			},
			mockPutErr: errors.New("etcd failure"),
			wantErr:    true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mockKV := new(MockEtcdKV)
			value, err := json.Marshal(&tt.expectedService)
			require.NoError(t, err)
			if tt.expectedService != nil {
				mockKV.On("Put", mock.Anything, tt.service.Key, string(value)).
					Return(&etcdcv3.PutResponse{}, tt.mockPutErr)
			}
			actualValue, err := json.Marshal(&tt.service)
			require.NoError(t, err)
			if tt.strictlyOwned && !tt.ignoreGetCall {
				if tt.exists {
					mockKV.On("Get", mock.Anything, tt.service.Key).Return(&etcdcv3.GetResponse{
						Kvs: []*mvccpb.KeyValue{
							{
								Key:   []byte(tt.service.Key),
								Value: actualValue,
							},
						},
					}, nil)
				} else {
					mockKV.On("Get", mock.Anything, tt.service.Key).Return(&etcdcv3.GetResponse{
						Kvs: []*mvccpb.KeyValue{},
					}, nil)
				}
			}

			c := etcdClient{
				client: &etcdcv3.Client{
					KV: mockKV,
				},
				owner:         tt.owner,
				strictlyOwned: tt.strictlyOwned,
			}

			err = c.SaveService(t.Context(), tt.service)
			if tt.wantErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
			mockKV.AssertExpectations(t)
		})
	}
}

func TestNewProvider(t *testing.T) {
	tests := []struct {
		name    string
		envs    map[string]string
		wantErr bool
		errMsg  string
	}{
		{
			name: "default config",
			envs: map[string]string{},
		},
		{
			name: "config with ETCD_URLS",
			envs: map[string]string{"ETCD_URLS": "http://example.com:2379"},
		},
		{
			name:    "config with unsupported protocol",
			envs:    map[string]string{"ETCD_URLS": "ftp://example.com:20"},
			wantErr: true,
			errMsg:  "etcd URLs must start with either http:// or https://",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			testutils.TestHelperEnvSetter(t, tt.envs)

			provider, err := newProvider(&endpoint.DomainFilter{}, "/prefix/", "", false, false)
			if tt.wantErr {
				require.Error(t, err)
				require.EqualError(t, err, tt.errMsg)
			} else {
				require.NoError(t, err)
				require.NotNil(t, provider)
			}
		})
	}
}

func TestFindEp(t *testing.T) {
	tests := []struct {
		name     string
		slice    []*endpoint.Endpoint
		dnsName  string
		want     *endpoint.Endpoint
		wantBool bool
	}{
		{
			name: "found",
			slice: []*endpoint.Endpoint{
				{DNSName: "foo.example.com"},
				{DNSName: "bar.example.com"},
			},
			dnsName:  "bar.example.com",
			want:     &endpoint.Endpoint{DNSName: "bar.example.com"},
			wantBool: true,
		},
		{
			name: "not found",
			slice: []*endpoint.Endpoint{
				{DNSName: "foo.example.com"},
			},
			dnsName:  "baz.example.com",
			want:     nil,
			wantBool: false,
		},
		{
			name:     "empty slice",
			slice:    []*endpoint.Endpoint{},
			dnsName:  "foo.example.com",
			want:     nil,
			wantBool: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := findEp(tt.slice, tt.dnsName)
			assert.Equal(t, tt.wantBool, ok)
			if ok {
				assert.Equal(t, tt.dnsName, got.DNSName)
			} else {
				require.Nil(t, got)
			}
		})
	}
}

func TestCoreDNSProvider_updateTXTRecords_WithEdpoints(t *testing.T) {
	provider := coreDNSProvider{coreDNSPrefix: "/prefix/"}
	dnsName := "foo.example.com"

	group := []*endpoint.Endpoint{
		{
			RecordType: endpoint.RecordTypeTXT,
			Targets:    endpoint.Targets{"txt-value"},
			Labels:     map[string]string{randomPrefixLabel: "pfx"},
			RecordTTL:  60,
		},
		{
			RecordType: endpoint.RecordTypeTXT,
			Targets:    endpoint.Targets{"txt-value-2"},
			Labels:     map[string]string{randomPrefixLabel: ""},
			RecordTTL:  60,
		},
	}

	services := provider.updateTXTRecords(dnsName, group, []*Service{})
	assert.Len(t, services, 2)
	assert.Equal(t, "txt-value", services[0].Text)
	assert.Equal(t, "txt-value-2", services[1].Text)
}

func TestCoreDNSProvider_updateTXTRecords_ClearsExtraText(t *testing.T) {
	provider := coreDNSProvider{coreDNSPrefix: "/prefix/"}
	dnsName := "foo.example.com"

	group := []*endpoint.Endpoint{
		{
			RecordType: endpoint.RecordTypeTXT,
			Targets:    endpoint.Targets{"txt-value"},
			Labels:     map[string]string{randomPrefixLabel: "pfx"},
			RecordTTL:  60,
		},
	}

	var services []*Service
	services = append(services, &Service{Key: "/prefix/1", Text: "should-be-txt-value"})
	services = append(services, &Service{Key: "/prefix/2", Text: "should-be-empty"})
	services = append(services, &Service{Key: "/prefix/3", Text: "should-be-empty"})

	services = provider.updateTXTRecords(dnsName, group, services)
	assert.Len(t, services, 3)

	assert.Equal(t, "txt-value", services[0].Text)
	assert.Empty(t, services[1].Text)
}

func TestApplyChangesAWithGroupServiceTranslation(t *testing.T) {
	client := &fakeETCDClient{services: map[string]Service{}}
	coredns := coreDNSProvider{
		client:        client,
		coreDNSPrefix: defaultCoreDNSPrefix,
	}

	changes1 := &plan.Changes{
		Create: []*endpoint.Endpoint{
			endpoint.NewEndpoint("domain1.local", endpoint.RecordTypeA, "5.5.5.5").WithProviderSpecific(providerSpecificGroup, "test1"),
			endpoint.NewEndpoint("domain2.local", endpoint.RecordTypeA, "5.5.5.6").WithProviderSpecific(providerSpecificGroup, "test1"),
			endpoint.NewEndpoint("domain3.local", endpoint.RecordTypeA, "5.5.5.7").WithProviderSpecific(providerSpecificGroup, "test2"),
		},
	}
	coredns.ApplyChanges(t.Context(), changes1)

	expectedServices1 := map[string][]*Service{
		"/skydns/local/domain1": {{Host: "5.5.5.5", Group: "test1"}},
		"/skydns/local/domain2": {{Host: "5.5.5.6", Group: "test1"}},
		"/skydns/local/domain3": {{Host: "5.5.5.7", Group: "test2"}},
	}
	validateServices(client.services, expectedServices1, t, 1)
}

// Prevents unwanted deletion of etcd keys https://github.com/kubernetes-sigs/external-dns/commit/83ea480c57fcc6beeaf8a6a3e8446cb87e07415d
func TestApplyChangesPreventCleanupForKnownLabels(t *testing.T) {
	client := &fakeETCDClient{services: map[string]Service{
		"/skydns/local/domain1/test":         {Host: "10.0.0.0"},
		"/skydns/local/domain1/originalText": {Host: "10.0.0.0"},
		"/skydns/local/domain1/prefix":       {Host: "10.0.0.0"},
		"/skydns/local/domain1/resource":     {Host: "10.0.0.0"},
		"/skydns/local/domain1/owner":        {Host: "10.0.0.0"},
	},
	}
	coredns := coreDNSProvider{
		client:        client,
		coreDNSPrefix: defaultCoreDNSPrefix,
	}

	changes1 := &plan.Changes{
		UpdateOld: []*endpoint.Endpoint{
			{
				DNSName:    "domain1.local",
				RecordType: endpoint.RecordTypeA,
				Targets:    endpoint.Targets{"5.5.5.5"},
				Labels: map[string]string{
					"5.5.5.5":              "random",
					"10.0.0.0":             "test",
					"originalText":         "originalText",
					"prefix":               "prefix",
					"resource":             "resource",
					endpoint.OwnerLabelKey: endpoint.OwnerLabelKey,
				},
			},
		},
		UpdateNew: []*endpoint.Endpoint{
			{
				DNSName:    "domain1.local",
				RecordType: endpoint.RecordTypeA,
				Targets:    endpoint.Targets{"5.5.5.5"},
				Labels: map[string]string{
					"5.5.5.5":              "random",
					"10.0.0.0":             "test",
					"originalText":         "originalText",
					"prefix":               "prefix",
					"resource":             "resource",
					endpoint.OwnerLabelKey: endpoint.OwnerLabelKey,
				},
			},
		},
	}
	coredns.ApplyChanges(t.Context(), changes1)

	expectedServices1 := map[string][]*Service{
		"/skydns/local/domain1":              {{Host: "5.5.5.5", Key: "/skydns/local/domain1/random", Text: "originalText", TargetStrip: 1}},
		"/skydns/local/domain1/originalText": {{Host: "10.0.0.0"}},
		"/skydns/local/domain1/prefix":       {{Host: "10.0.0.0"}},
		"/skydns/local/domain1/resource":     {{Host: "10.0.0.0"}},
		"/skydns/local/domain1/owner":        {{Host: "10.0.0.0"}},
	}
	validateServices(client.services, expectedServices1, t, 1)
}

func TestRecordsAWithGroupServiceTranslation(t *testing.T) {
	client := &fakeETCDClient{services: map[string]Service{
		"/skydns/local/domain1": {Host: "5.5.5.5", Group: "test1"},
	},
	}
	coredns := coreDNSProvider{
		client:        client,
		coreDNSPrefix: defaultCoreDNSPrefix,
	}
	endpoints, err := coredns.Records(t.Context())
	require.NoError(t, err)
	if prop, ok := endpoints[0].GetProviderSpecificProperty(providerSpecificGroup); !ok {
		t.Error("go no Group name")
	} else if prop != "test1" {
		t.Errorf("got unexpected Group name: %s != %s", prop, "test1")
	}
}

func TestRecordsIncludeLabelOwnerWithStrictlyOwned(t *testing.T) {
	client := &fakeETCDClient{services: map[string]Service{
		"/skydns/local/domain1": {Host: "5.5.5.5", Group: "test1", Owner: "owner"},
		"/skydns/com/example":   {Text: "bla", Owner: "owner"},
	},
	}
	coredns := coreDNSProvider{
		client:        client,
		coreDNSPrefix: defaultCoreDNSPrefix,
		strictlyOwned: true,
	}
	endpoints, err := coredns.Records(t.Context())
	require.NoError(t, err)
	for _, ep := range endpoints {
		assert.Equal(t, "owner", ep.Labels[endpoint.OwnerLabelKey])
	}
}

func TestRecordsIncludeOwnerASLabelWithoutStrictlyOwned(t *testing.T) {
	client := &fakeETCDClient{services: map[string]Service{
		"/skydns/local/domain1": {Host: "5.5.5.5", Group: "test1", Owner: "owner"},
		"/skydns/com/example":   {Text: "bla", Owner: "owner"},
	},
	}
	coredns := coreDNSProvider{
		client:        client,
		coreDNSPrefix: defaultCoreDNSPrefix,
		strictlyOwned: false,
	}
	endpoints, err := coredns.Records(t.Context())
	require.NoError(t, err)
	for _, ep := range endpoints {
		assert.Empty(t, ep.Labels[endpoint.OwnerLabelKey])
	}
}

func TestPTRRecords(t *testing.T) {
	t.Run("ReadIPv4PTR", func(t *testing.T) {
		expectedTarget := "coredns-etcd-worker"
		expectedDNSName := "2.0.26.172.in-addr.arpa"

		client := &fakeETCDClient{services: map[string]Service{
			"/skydns/arpa/in-addr/172/26/0/2": {Host: expectedTarget},
		},
		}
		provider := coreDNSProvider{
			client:        client,
			coreDNSPrefix: defaultCoreDNSPrefix,
		}
		endpoints, err := provider.Records(t.Context())
		require.NoError(t, err)
		require.Len(t, endpoints, 1)
		assert.Equal(t, expectedDNSName, endpoints[0].DNSName)
		assert.Equal(t, expectedTarget, endpoints[0].Targets[0])
		assert.Equal(t, endpoint.RecordTypePTR, endpoints[0].RecordType)
	})

	t.Run("ReadIPv6PTR", func(t *testing.T) {
		expectedTarget := "coredns-etcd-worker"
		// IPv6 2001:db8::1 → 32 nibbles reversed
		expectedDNSName := "1.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.8.b.d.0.1.0.0.2.ip6.arpa"

		client := &fakeETCDClient{services: map[string]Service{
			"/skydns/arpa/ip6/2/0/0/1/0/d/b/8/0/0/0/0/0/0/0/0/0/0/0/0/0/0/0/0/0/0/0/0/0/0/0/1": {Host: expectedTarget},
		},
		}
		provider := coreDNSProvider{
			client:        client,
			coreDNSPrefix: defaultCoreDNSPrefix,
		}
		endpoints, err := provider.Records(t.Context())
		require.NoError(t, err)
		require.Len(t, endpoints, 1)
		assert.Equal(t, expectedDNSName, endpoints[0].DNSName)
		assert.Equal(t, expectedTarget, endpoints[0].Targets[0])
		assert.Equal(t, endpoint.RecordTypePTR, endpoints[0].RecordType)
	})

	t.Run("CreateAndDeletePTR", func(t *testing.T) {
		client := &fakeETCDClient{services: map[string]Service{}}
		coredns := coreDNSProvider{
			client:        client,
			coreDNSPrefix: defaultCoreDNSPrefix,
		}

		// Create PTR records
		changes := &plan.Changes{
			Create: []*endpoint.Endpoint{
				endpoint.NewEndpoint("2.0.26.172.in-addr.arpa", endpoint.RecordTypePTR, "coredns-etcd-worker"),
				endpoint.NewEndpoint("3.0.26.172.in-addr.arpa", endpoint.RecordTypePTR, "coredns-etcd-control-plane"),
			},
		}
		err := coredns.ApplyChanges(t.Context(), changes)
		require.NoError(t, err)

		// Verify keys are created WITHOUT random prefix
		expectedServices := map[string][]*Service{
			"/skydns/arpa/in-addr/172/26/0/2": {{Host: "coredns-etcd-worker", TargetStrip: 0}},
			"/skydns/arpa/in-addr/172/26/0/3": {{Host: "coredns-etcd-control-plane", TargetStrip: 0}},
		}
		validateServices(client.services, expectedServices, t, 1)

		// Delete PTR records
		deleteChanges := &plan.Changes{
			Delete: []*endpoint.Endpoint{
				endpoint.NewEndpoint("2.0.26.172.in-addr.arpa", endpoint.RecordTypePTR, "coredns-etcd-worker"),
			},
		}
		err = applyServiceChanges(coredns, deleteChanges)
		require.NoError(t, err)

		// Only the second record should remain
		expectedAfterDelete := map[string][]*Service{
			"/skydns/arpa/in-addr/172/26/0/3": {{Host: "coredns-etcd-control-plane", TargetStrip: 0}},
		}
		validateServices(client.services, expectedAfterDelete, t, 2)
	})

	t.Run("UpdatePTRTargetOverwritesInPlace", func(t *testing.T) {
		// Verifies that updating a PTR target overwrites the same key (no
		// separate delete needed — PTR records share a single etcd key, so
		// stale-label cleanup is skipped).
		client := &fakeETCDClient{services: map[string]Service{}}
		coredns := coreDNSProvider{
			client:        client,
			coreDNSPrefix: defaultCoreDNSPrefix,
		}

		// Step 1: Create a PTR record pointing to "old-host"
		createChanges := &plan.Changes{
			Create: []*endpoint.Endpoint{
				endpoint.NewEndpoint("2.0.26.172.in-addr.arpa", endpoint.RecordTypePTR, "old-host"),
			},
		}
		require.NoError(t, coredns.ApplyChanges(t.Context(), createChanges))

		key := "/skydns/arpa/in-addr/172/26/0/2"
		require.Equal(t, "old-host", client.services[key].Host)

		// Step 2: Update target to "new-host"
		records, err := coredns.Records(t.Context())
		require.NoError(t, err)
		oldEP := records[0]

		newEP := endpoint.NewEndpoint("2.0.26.172.in-addr.arpa", endpoint.RecordTypePTR, "new-host")
		require.NoError(t, coredns.ApplyChanges(t.Context(), &plan.Changes{
			UpdateNew: []*endpoint.Endpoint{newEP},
			UpdateOld: []*endpoint.Endpoint{oldEP},
		}))

		// The key still exists with the new target (overwrite, not delete+create)
		require.Contains(t, client.services, key)
		assert.Equal(t, "new-host", client.services[key].Host)
	})

	t.Run("DeletePTRDoesNotOverDeleteNeighbors", func(t *testing.T) {
		client := &fakeETCDClient{services: map[string]Service{}}
		coredns := coreDNSProvider{client: client, coreDNSPrefix: defaultCoreDNSPrefix}

		// Create PTR records for .0.2 and .0.20 (bare octet keys where .2 is
		// a byte-prefix of .20)
		require.NoError(t, coredns.ApplyChanges(t.Context(), &plan.Changes{
			Create: []*endpoint.Endpoint{
				endpoint.NewEndpoint("2.0.26.172.in-addr.arpa", endpoint.RecordTypePTR, "host-2"),
				endpoint.NewEndpoint("20.0.26.172.in-addr.arpa", endpoint.RecordTypePTR, "host-20"),
			},
		}))

		key2 := "/skydns/arpa/in-addr/172/26/0/2"
		key20 := "/skydns/arpa/in-addr/172/26/0/20"
		require.Contains(t, client.services, key2)
		require.Contains(t, client.services, key20)

		// Delete ONLY .2
		require.NoError(t, coredns.ApplyChanges(t.Context(), &plan.Changes{
			Delete: []*endpoint.Endpoint{
				endpoint.NewEndpoint("2.0.26.172.in-addr.arpa", endpoint.RecordTypePTR, "host-2"),
			},
		}))

		assert.NotContains(t, client.services, key2, "intended target must be deleted")
		assert.Contains(t, client.services, key20,
			"deleting .2 must NOT delete neighbour .20 — etcd WithPrefix over-delete")
	})

	t.Run("MultiTargetPTRUpdateDoesNotDeleteSurvivor", func(t *testing.T) {
		// Scenario: PTR has targets [host-1, host-2], updated to [host-2].
		// The stale-label cleanup must NOT delete the key that host-2 lives on.
		client := &fakeETCDClient{services: map[string]Service{}}
		coredns := coreDNSProvider{client: client, coreDNSPrefix: defaultCoreDNSPrefix}

		// Simulate the "before" state: a PTR record at the key with host-1
		key := "/skydns/arpa/in-addr/172/26/0/2"
		client.services[key] = Service{
			Host:        "host-1",
			TargetStrip: 0,
		}

		// Read records to populate labels (simulates what the controller does)
		records, err := coredns.Records(t.Context())
		require.NoError(t, err)
		require.Len(t, records, 1)
		oldEP := records[0]
		require.Equal(t, "host-1", oldEP.Targets[0])

		// Update: change target from host-1 to host-2
		newEP := endpoint.NewEndpoint("2.0.26.172.in-addr.arpa", endpoint.RecordTypePTR, "host-2")
		updateChanges := &plan.Changes{
			UpdateNew: []*endpoint.Endpoint{newEP},
			UpdateOld: []*endpoint.Endpoint{oldEP},
		}
		require.NoError(t, coredns.ApplyChanges(t.Context(), updateChanges))

		// host-2 should be at the key (the update should have taken effect)
		require.Contains(t, client.services, key,
			"PTR key must survive after updating target from host-1 to host-2")
		assert.Equal(t, "host-2", client.services[key].Host)
	})

	t.Run("PTRStaleLabelCleanupSkippedWhenOtherTargetsRemain", func(t *testing.T) {
		// Verifies that stale-label cleanup for PTR records does NOT delete the
		// shared key when other targets still exist. Uses a delete-recording
		// client to assert that deleteByDnsName is never called for PTR stale
		// labels (PTR records are overwritten in-place, not deleted+recreated).
		rec := &fakeETCDClient{services: map[string]Service{
			"/skydns/arpa/in-addr/172/26/0/2": {Host: "host-1", TargetStrip: 0},
		}}
		coredns := coreDNSProvider{client: rec, coreDNSPrefix: defaultCoreDNSPrefix}

		// Read records to get labels, then update target from host-1 → host-2
		records, err := coredns.Records(t.Context())
		require.NoError(t, err)
		oldEP := records[0]

		newEP := endpoint.NewEndpoint("2.0.26.172.in-addr.arpa", endpoint.RecordTypePTR, "host-2")
		updateChanges := &plan.Changes{
			UpdateNew: []*endpoint.Endpoint{newEP},
			UpdateOld: []*endpoint.Endpoint{oldEP},
		}
		require.NoError(t, coredns.ApplyChanges(t.Context(), updateChanges))

		// The delete should NOT have been called for the PTR dnsName
		// (stale host-1 label should be cleaned up by overwrite, not by delete)
		ptrKey := "/skydns/arpa/in-addr/172/26/0/2"
		assert.NotContains(t, rec.deletedKeys, ptrKey,
			"stale-label cleanup for PTR must not issue delete when new target will overwrite the same key")
	})

	t.Run("UpdateTXTRecordsForPTRDomain", func(t *testing.T) {
		provider := coreDNSProvider{coreDNSPrefix: "/skydns/"}
		dnsName := "3.0.18.172.in-addr.arpa"
		group := []*endpoint.Endpoint{
			{
				RecordType: endpoint.RecordTypeTXT,
				Targets:    endpoint.Targets{"txt-value"},
				Labels:     map[string]string{randomPrefixLabel: ""},
				RecordTTL:  60,
			},
		}
		services := provider.updateTXTRecords(dnsName, group, []*Service{})
		require.Len(t, services, 1)
		assert.Equal(t, "/skydns/arpa/in-addr/172/18/0/3", services[0].Key)
		assert.Equal(t, 0, services[0].TargetStrip)
		assert.Equal(t, "txt-value", services[0].Text)
	})
}

// The registry rebuilds ownership endpoints without the "prefix" label, so a key
// derived from the bare name never existed and left the entry in etcd.
func TestDeleteRegistryTXTRecord(t *testing.T) {
	const ownership = `"heritage=external-dns,external-dns/owner=cluster-a"`

	client := &fakeETCDClient{services: map[string]Service{}}
	coredns := coreDNSProvider{
		client:        client,
		coreDNSPrefix: defaultCoreDNSPrefix,
	}

	err := coredns.ApplyChanges(t.Context(), &plan.Changes{
		Create: []*endpoint.Endpoint{
			endpoint.NewEndpoint("app.example.com", endpoint.RecordTypeA, "198.51.100.10"),
			endpoint.NewEndpoint("a-app.example.com", endpoint.RecordTypeTXT, ownership),
		},
	})
	require.NoError(t, err)
	require.Len(t, client.services, 2)

	// The A record keeps its labels; the registry regenerates the TXT without any.
	records, err := coredns.Records(t.Context())
	require.NoError(t, err)

	var aRecord *endpoint.Endpoint
	for _, ep := range records {
		if ep.RecordType == endpoint.RecordTypeA {
			aRecord = ep
		}
	}
	require.NotNil(t, aRecord)

	err = coredns.ApplyChanges(t.Context(), &plan.Changes{
		Delete: []*endpoint.Endpoint{
			aRecord,
			endpoint.NewEndpoint("a-app.example.com", endpoint.RecordTypeTXT, ownership),
		},
	})
	require.NoError(t, err)

	assert.Empty(t, client.services, "ownership TXT must not be left behind in etcd")
}

// Looking the key up must not widen the delete to other entries or subdomains.
func TestUpdateAndDeleteRegistryTXTRecordKeepsOtherEntries(t *testing.T) {
	const ownerA = `"heritage=external-dns,external-dns/owner=cluster-a"`
	const ownerB = `"heritage=external-dns,external-dns/owner=cluster-b"`

	client := &fakeETCDClient{services: map[string]Service{
		"/skydns/com/example/a-app/aaaaaaaa":     {Text: ownerA, TargetStrip: 1},
		"/skydns/com/example/a-app/bbbbbbbb":     {Text: ownerB, TargetStrip: 1},
		"/skydns/com/example/a-app/cccccccc":     {Host: "198.51.100.10", Text: ownerA, TargetStrip: 1},
		"/skydns/com/example/a-app/a-x/dddddddd": {Text: ownerA, TargetStrip: 1},
	}}
	coredns := coreDNSProvider{
		client:        client,
		coreDNSPrefix: defaultCoreDNSPrefix,
	}

	const key = "/skydns/com/example/a-app/aaaaaaaa"
	protected := maps.Clone(client.services)
	delete(protected, key)
	old := endpoint.NewEndpoint("a-app.example.com", endpoint.RecordTypeTXT, ownerA)
	updated := endpoint.NewEndpointWithTTL(old.DNSName, endpoint.RecordTypeTXT, 60, ownerA)
	err := coredns.ApplyChanges(t.Context(), &plan.Changes{
		UpdateOld: []*endpoint.Endpoint{old},
		UpdateNew: []*endpoint.Endpoint{updated},
	})
	require.NoError(t, err)
	require.Len(t, client.services, len(protected)+1)
	assert.Equal(t, ownerA, client.services[key].Text)
	assert.Equal(t, uint32(60), client.services[key].TTL)
	for k, want := range protected {
		assert.Equal(t, want, client.services[k], "unexpected change to %s", k)
	}

	err = coredns.ApplyChanges(t.Context(), &plan.Changes{Delete: []*endpoint.Endpoint{old}})
	require.NoError(t, err)
	assert.Equal(t, protected, client.services)
}

func TestCoreDNSRetargetPreservesOneOwnershipKey(t *testing.T) {
	const name = "app.example.com"
	client := &fakeETCDClient{services: map[string]Service{}}
	p := coreDNSProvider{
		client:        client,
		coreDNSPrefix: defaultCoreDNSPrefix,
		domainFilter:  endpoint.NewDomainFilter([]string{"example.com"}),
	}
	types := []string{endpoint.RecordTypeA}
	reg, err := txt.New(&externaldns.Config{TXTOwnerID: "cluster-a", ManagedDNSRecordTypes: types}, p)
	if err != nil {
		t.Fatal(err)
	}

	// The registry reconstructs the TXT endpoint on update. Preserve its single stored copy when only the A target changes.
	for _, ip := range []string{"192.0.2.17", "192.0.2.73"} {
		current, err := reg.Records(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		desired := endpoint.NewEndpoint(name, endpoint.RecordTypeA, ip)
		changes := (&plan.Plan{
			Current:        current,
			Desired:        []*endpoint.Endpoint{desired},
			OwnerID:        reg.OwnerID(),
			Policies:       []plan.Policy{&plan.SyncPolicy{}},
			ManagedRecords: types,
		}).Calculate().Changes
		if err := reg.ApplyChanges(t.Context(), changes); err != nil {
			t.Fatal(err)
		}
		a, txtKeys := 0, 0
		for key, s := range client.services {
			switch {
			case strings.HasPrefix(key, "/skydns/com/example/app/") && s.Host == ip:
				a++
			case strings.HasPrefix(key, "/skydns/com/example/a-app/") && s.Text == `"heritage=external-dns,external-dns/owner=cluster-a"`:
				txtKeys++
			default:
				t.Fatalf("unexpected key %s with value %+v", key, s)
			}
		}
		if a != 1 || txtKeys != 1 {
			t.Fatalf("target %s: got %d A and %d ownership TXT keys, want one each", ip, a, txtKeys)
		}
	}
}

func TestCoreDNSRetargetLookupError(t *testing.T) {
	const name = "a-app.example.com"
	// A failed preflight lookup prevents writes for unrelated names too.
	const keep = "/skydns/com/example/remove/aaaaaaaa"
	client := &fakeETCDClient{
		services:    map[string]Service{keep: {Host: "192.0.2.1", TargetStrip: 1}},
		getServices: func(string) ([]*Service, error) { return nil, context.DeadlineExceeded },
	}
	p := coreDNSProvider{client: client, coreDNSPrefix: defaultCoreDNSPrefix}
	changes := &plan.Changes{
		Create:    []*endpoint.Endpoint{endpoint.NewEndpoint("create.example.com", endpoint.RecordTypeA, "192.0.2.2")},
		Delete:    []*endpoint.Endpoint{endpoint.NewEndpoint("remove.example.com", endpoint.RecordTypeA, "192.0.2.1")},
		UpdateOld: []*endpoint.Endpoint{endpoint.NewEndpoint(name, endpoint.RecordTypeTXT, "old")},
		UpdateNew: []*endpoint.Endpoint{endpoint.NewEndpoint(name, endpoint.RecordTypeTXT, "new")},
	}
	err := p.ApplyChanges(t.Context(), changes)
	if !errors.Is(err, context.DeadlineExceeded) || !errors.Is(err, provider.SoftError) {
		t.Fatalf("want retryable deadline error, got %v", err)
	}
	if len(client.services) != 1 || client.services[keep].Host != "192.0.2.1" || len(client.deletedKeys) != 0 {
		t.Fatalf("read error = %v, stored keys = %d", err, len(client.services))
	}
}

func TestCoreDNSRetarget(t *testing.T) {
	const name = "a-app.example.com"
	const base = "/skydns/com/example/a-app/"
	tests := []struct {
		name         string
		old, updated *endpoint.Endpoint
		services     map[string]Service
		getServices  func(string) ([]*Service, error)
		wantKey      string
	}{
		{
			name:        "known key skips lookup",
			old:         endpoint.NewEndpoint(name, endpoint.RecordTypeTXT, "old").WithLabel(randomPrefixLabel, "aaaaaaaa"),
			updated:     endpoint.NewEndpoint(name, endpoint.RecordTypeTXT, "new"),
			getServices: func(string) ([]*Service, error) { return nil, context.DeadlineExceeded },
			wantKey:     base + "aaaaaaaa",
		},
		{
			name:    "missing key creates one TXT entry",
			old:     endpoint.NewEndpoint(name, endpoint.RecordTypeTXT, "old"),
			updated: endpoint.NewEndpoint(name, endpoint.RecordTypeTXT, "new"),
		},
		{
			name:    "duplicate keys reuse the smallest without cleanup",
			old:     endpoint.NewEndpoint(name, endpoint.RecordTypeTXT, "owner"),
			updated: endpoint.NewEndpointWithTTL(name, endpoint.RecordTypeTXT, 60, "owner"),
			services: map[string]Service{
				base + "aaaaaaaa": {Text: "owner", TargetStrip: 1},
				base + "bbbbbbbb": {Text: "owner", TargetStrip: 1},
			},
			getServices: func(prefix string) ([]*Service, error) {
				// Return the larger key first to catch dependence on storage order.
				return []*Service{
					{Key: prefix + "bbbbbbbb", TargetStrip: 1, Text: "owner"},
					{Key: prefix + "aaaaaaaa", TargetStrip: 1, Text: "owner"},
				}, nil
			},
			wantKey: base + "aaaaaaaa",
		},
		{
			name:    "A record preserves the old labels",
			old:     endpoint.NewEndpoint("app.example.com", endpoint.RecordTypeA, "192.0.2.1").WithLabel("192.0.2.1", "aaaaaaaa"),
			updated: endpoint.NewEndpoint("app.example.com", endpoint.RecordTypeA, "192.0.2.2"),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := &fakeETCDClient{services: map[string]Service{}, getServices: tt.getServices}
			maps.Copy(client.services, tt.services)
			p := coreDNSProvider{client: client, coreDNSPrefix: defaultCoreDNSPrefix}
			labels := maps.Clone(tt.old.Labels)
			err := p.ApplyChanges(t.Context(), &plan.Changes{
				UpdateOld: []*endpoint.Endpoint{tt.old},
				UpdateNew: []*endpoint.Endpoint{tt.updated},
			})
			require.NoError(t, err)
			assert.Equal(t, labels, tt.old.Labels)
			if tt.old.RecordType == endpoint.RecordTypeA {
				require.Len(t, client.services, 1)
				for _, svc := range client.services {
					assert.Equal(t, tt.updated.Targets[0], svc.Host)
				}
				return
			}
			require.Len(t, client.services, max(1, len(tt.services)))
			assert.Empty(t, client.deletedKeys)
			for k, svc := range client.services {
				if tt.wantKey != "" && k != tt.wantKey {
					require.Contains(t, tt.services, k)
					assert.Equal(t, tt.services[k], svc)
					continue
				}
				assert.Equal(t, tt.updated.Targets[0], svc.Text)
				if tt.updated.RecordTTL.IsConfigured() {
					assert.Equal(t, tt.updated.RecordTTL, endpoint.TTL(svc.TTL))
				}
			}
		})
	}
}
