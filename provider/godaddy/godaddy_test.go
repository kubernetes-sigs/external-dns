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
	"encoding/json"
	"errors"
	"sort"
	"testing"

	log "github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"sigs.k8s.io/external-dns/endpoint"
	"sigs.k8s.io/external-dns/plan"
)

type mockGoDaddyClient struct {
	mock.Mock
	currentTest *testing.T
}

const (
	operationFailedTestErrCode = "GD500"
	operationFailedTestReason  = "Could not apply request"
	recordNotFoundErrCode      = "GD404"
	recordNotFoundReason       = "The requested record is not found in DNS zone"
)

var (
	zoneNameExampleOrg string = "example.org"
	zoneNameExampleNet string = "example.net"
)

func newMockGoDaddyClient(t *testing.T) *mockGoDaddyClient {
	return &mockGoDaddyClient{
		currentTest: t,
	}
}

func (c *mockGoDaddyClient) Post(endpoint string, input any, output any) error {
	log.Infof("POST: %s - %v", endpoint, input)
	stub := c.Called(endpoint, input)
	data, err := json.Marshal(stub.Get(0))
	require.NoError(c.currentTest, err)
	err = json.Unmarshal(data, output)
	require.NoError(c.currentTest, err)
	return stub.Error(1)
}

func (c *mockGoDaddyClient) Patch(endpoint string, input any, output any) error {
	log.Infof("PATCH: %s - %v", endpoint, input)
	stub := c.Called(endpoint, input)
	data, err := json.Marshal(stub.Get(0))
	require.NoError(c.currentTest, err)
	err = json.Unmarshal(data, output)
	require.NoError(c.currentTest, err)
	return stub.Error(1)
}

func (c *mockGoDaddyClient) Put(endpoint string, input any, output any) error {
	log.Infof("PUT: %s - %v", endpoint, input)
	stub := c.Called(endpoint, input)
	data, err := json.Marshal(stub.Get(0))
	require.NoError(c.currentTest, err)
	err = json.Unmarshal(data, output)
	require.NoError(c.currentTest, err)
	return stub.Error(1)
}

func (c *mockGoDaddyClient) Get(endpoint string, output any) error {
	log.Infof("GET: %s", endpoint)
	stub := c.Called(endpoint)
	data, err := json.Marshal(stub.Get(0))
	require.NoError(c.currentTest, err)
	err = json.Unmarshal(data, output)
	require.NoError(c.currentTest, err)
	return stub.Error(1)
}

func (c *mockGoDaddyClient) Delete(endpoint string, output any) error {
	log.Infof("DELETE: %s", endpoint)
	stub := c.Called(endpoint)
	data, err := json.Marshal(stub.Get(0))
	require.NoError(c.currentTest, err)
	err = json.Unmarshal(data, output)
	require.NoError(c.currentTest, err)
	return stub.Error(1)
}

func TestGoDaddyZones(t *testing.T) {
	assert := assert.New(t)
	client := newMockGoDaddyClient(t)
	provider := &GDProvider{
		client:       client,
		domainFilter: endpoint.NewDomainFilter([]string{"com"}),
	}

	// Basic zones
	client.On("Get", domainsURI).Return([]gdZone{
		{
			Domain: "example.com",
		},
		{
			Domain: "example.net",
		},
	}, nil).Once()

	domains, err := provider.zones()

	require.NoError(t, err)
	assert.Contains(domains, "example.com")
	assert.NotContains(domains, "example.net")

	client.AssertExpectations(t)

	// Error on getting zones
	client.On("Get", domainsURI).Return(nil, ErrAPIDown).Once()
	domains, err = provider.zones()
	require.Error(t, err)
	require.Nil(t, domains)
	client.AssertExpectations(t)
}

func TestGoDaddyZoneRecords(t *testing.T) {
	assert := assert.New(t)
	client := newMockGoDaddyClient(t)
	provider := &GDProvider{
		client: client,
	}

	// Basic zones records
	client.On("Get", domainsURI).Return([]gdZone{
		{
			Domain: zoneNameExampleNet,
		},
	}, nil).Once()

	client.On("Get", "/v1/domains/example.net/records").Return([]gdRecordField{
		{
			Name: "godaddy",
			Type: "NS",
			TTL:  defaultTTL,
			Data: "203.0.113.42",
		},
		{
			Name: "godaddy",
			Type: "A",
			TTL:  defaultTTL,
			Data: "203.0.113.42",
		},
	}, nil).Once()

	zones, records, err := provider.zonesRecords(t.Context(), true)

	require.NoError(t, err)

	assert.ElementsMatch(zones, []string{
		zoneNameExampleNet,
	})

	assert.ElementsMatch(records, []gdRecords{
		{
			zone: zoneNameExampleNet,
			records: []gdRecordField{
				{
					Name: "godaddy",
					Type: "NS",
					TTL:  defaultTTL,
					Data: "203.0.113.42",
				},
				{
					Name: "godaddy",
					Type: "A",
					TTL:  defaultTTL,
					Data: "203.0.113.42",
				},
			},
		},
	})

	client.AssertExpectations(t)

	// Error on getting zones list
	client.On("Get", domainsURI).Return(nil, ErrAPIDown).Once()
	zones, records, err = provider.zonesRecords(t.Context(), false)
	require.Error(t, err)
	require.Nil(t, zones)
	require.Nil(t, records)
	client.AssertExpectations(t)

	// Error on getting zone records
	client.On("Get", domainsURI).Return([]gdZone{
		{
			Domain: zoneNameExampleNet,
		},
	}, nil).Once()

	client.On("Get", "/v1/domains/example.net/records").Return(nil, ErrAPIDown).Once()

	zones, records, err = provider.zonesRecords(t.Context(), false)

	require.Error(t, err)
	require.Nil(t, zones)
	require.Nil(t, records)
	client.AssertExpectations(t)

	// Error on getting zone record detail
	client.On("Get", domainsURI).Return([]gdZone{
		{
			Domain: zoneNameExampleNet,
		},
	}, nil).Once()

	client.On("Get", "/v1/domains/example.net/records").Return(nil, ErrAPIDown).Once()

	zones, records, err = provider.zonesRecords(t.Context(), false)
	require.Error(t, err)
	require.Nil(t, zones)
	require.Nil(t, records)
	client.AssertExpectations(t)
}

func TestGoDaddyRecords(t *testing.T) {
	assert := assert.New(t)
	client := newMockGoDaddyClient(t)
	provider := &GDProvider{
		client: client,
	}

	// Basic zones records
	client.On("Get", domainsURI).Return([]gdZone{
		{
			Domain: zoneNameExampleOrg,
		},
		{
			Domain: zoneNameExampleNet,
		},
	}, nil).Once()

	client.On("Get", "/v1/domains/example.org/records").Return([]gdRecordField{
		{
			Name: "@",
			Type: "A",
			TTL:  defaultTTL,
			Data: "203.0.113.42",
		},
		{
			Name: "www",
			Type: "CNAME",
			TTL:  defaultTTL,
			Data: "example.org",
		},
	}, nil).Once()

	client.On("Get", "/v1/domains/example.net/records").Return([]gdRecordField{
		{
			Name: "godaddy",
			Type: "A",
			TTL:  defaultTTL,
			Data: "203.0.113.42",
		},
		{
			Name: "godaddy",
			Type: "A",
			TTL:  defaultTTL,
			Data: "203.0.113.43",
		},
	}, nil).Once()

	endpoints, err := provider.Records(t.Context())
	require.NoError(t, err)

	// Little fix for multi targets endpoint
	for _, endpoint := range endpoints {
		sort.Strings(endpoint.Targets)
	}

	assert.ElementsMatch(endpoints, []*endpoint.Endpoint{
		{
			DNSName:    "godaddy.example.net",
			RecordType: "A",
			RecordTTL:  defaultTTL,
			Labels:     endpoint.NewLabels(),
			Targets: []string{
				"203.0.113.42",
				"203.0.113.43",
			},
		},
		{
			DNSName:    "example.org",
			RecordType: "A",
			RecordTTL:  defaultTTL,
			Labels:     endpoint.NewLabels(),
			Targets: []string{
				"203.0.113.42",
			},
		},
		{
			DNSName:    "www.example.org",
			RecordType: "CNAME",
			RecordTTL:  defaultTTL,
			Labels:     endpoint.NewLabels(),
			Targets: []string{
				"example.org",
			},
		},
	})

	client.AssertExpectations(t)

	// Error getting zone
	client.On("Get", domainsURI).Return(nil, ErrAPIDown).Once()
	endpoints, err = provider.Records(t.Context())
	require.Error(t, err)
	require.Nil(t, endpoints)
	client.AssertExpectations(t)
}

func TestGoDaddyChange(t *testing.T) {
	client := newMockGoDaddyClient(t)
	provider := &GDProvider{
		client: client,
	}

	changes := plan.Changes{
		Create: []*endpoint.Endpoint{
			{
				DNSName:    ".example.net",
				RecordType: "A",
				RecordTTL:  defaultTTL,
				Targets: []string{
					"203.0.113.42",
				},
			},
		},
		Delete: []*endpoint.Endpoint{
			{
				DNSName:    "godaddy.example.net",
				RecordType: "A",
				Targets: []string{
					"203.0.113.43",
				},
			},
		},
	}

	// Fetch domains
	client.On("Get", domainsURI).Return([]gdZone{
		{
			Domain: zoneNameExampleNet,
		},
	}, nil).Once()

	// Fetch record
	client.On("Get", "/v1/domains/example.net/records").Return([]gdRecordField{
		{
			Name: "godaddy",
			Type: "A",
			TTL:  defaultTTL,
			Data: "203.0.113.43",
		},
	}, nil).Once()

	// Add entry
	client.On("Patch", "/v1/domains/example.net/records", []gdRecordField{
		{
			Name: "@",
			Type: "A",
			TTL:  defaultTTL,
			Data: "203.0.113.42",
		},
	}).Return(nil, nil).Once()

	// Delete entry
	client.On("Delete", "/v1/domains/example.net/records/A/godaddy").Return(nil, nil).Once()

	require.NoError(t, provider.ApplyChanges(t.Context(), &changes))

	client.AssertExpectations(t)
}

func TestGoDaddyErrorResponse(t *testing.T) {
	client := newMockGoDaddyClient(t)
	provider := &GDProvider{
		client: client,
	}

	changes := plan.Changes{
		Create: []*endpoint.Endpoint{
			{
				DNSName:    ".example.net",
				RecordType: "A",
				RecordTTL:  defaultTTL,
				Targets: []string{
					"203.0.113.42",
				},
			},
		},
		Delete: []*endpoint.Endpoint{
			{
				DNSName:    "godaddy.example.net",
				RecordType: "A",
				Targets: []string{
					"203.0.113.43",
				},
			},
		},
	}

	// Fetch domains
	client.On("Get", domainsURI).Return([]gdZone{
		{
			Domain: zoneNameExampleNet,
		},
	}, nil).Once()

	// Fetch record
	client.On("Get", "/v1/domains/example.net/records").Return([]gdRecordField{
		{
			Name: "godaddy",
			Type: "A",
			TTL:  defaultTTL,
			Data: "203.0.113.43",
		},
	}, nil).Once()

	// Delete entry
	client.On("Delete", "/v1/domains/example.net/records/A/godaddy").Return(GDErrorResponse{
		Code:    operationFailedTestErrCode,
		Message: operationFailedTestReason,
		Fields: []GDErrorField{{
			Code:    recordNotFoundErrCode,
			Message: recordNotFoundReason,
		}},
	}, errors.New(operationFailedTestReason)).Once()

	require.Error(t, provider.ApplyChanges(t.Context(), &changes))

	client.AssertExpectations(t)
}

func TestGoDaddyApexRecords(t *testing.T) {
	const recordsURI = "/v1/domains/example.net/records"
	apex := func(recordType, target string) []*endpoint.Endpoint {
		return []*endpoint.Endpoint{endpoint.NewEndpoint(zoneNameExampleNet, recordType, target)}
	}

	tests := []struct {
		name     string
		existing []gdRecordField
		changes  plan.Changes
		method   string
		args     []any
	}{
		{
			name:    "create A",
			changes: plan.Changes{Create: apex("A", "203.0.113.1")},
			method:  "Patch",
			args:    []any{recordsURI, []gdRecordField{{Name: "@", Type: "A", TTL: defaultTTL, Data: "203.0.113.1"}}},
		},
		{
			name:    "create AAAA",
			changes: plan.Changes{Create: apex("AAAA", "2001:db8::1")},
			method:  "Patch",
			args:    []any{recordsURI, []gdRecordField{{Name: "@", Type: "AAAA", TTL: defaultTTL, Data: "2001:db8::1"}}},
		},
		{
			name:    "create TXT",
			changes: plan.Changes{Create: apex("TXT", "v=spf1 -all")},
			method:  "Patch",
			args:    []any{recordsURI, []gdRecordField{{Name: "@", Type: "TXT", TTL: defaultTTL, Data: "v=spf1 -all"}}},
		},
		{
			name:     "replace AAAA",
			existing: []gdRecordField{{Name: "@", Type: "AAAA", TTL: defaultTTL, Data: "2001:db8::1"}},
			changes:  plan.Changes{UpdateOld: apex("AAAA", "2001:db8::1"), UpdateNew: apex("AAAA", "2001:db8::2")},
			method:   "Put",
			args:     []any{recordsURI + "/AAAA/@", []gdReplaceRecordField{{Data: "2001:db8::2", TTL: defaultTTL}}},
		},
		{
			name:     "delete AAAA",
			existing: []gdRecordField{{Name: "@", Type: "AAAA", TTL: defaultTTL, Data: "2001:db8::1"}},
			changes:  plan.Changes{Delete: apex("AAAA", "2001:db8::1")},
			method:   "Delete",
			args:     []any{recordsURI + "/AAAA/@"},
		},
		{
			name:     "delete TXT",
			existing: []gdRecordField{{Name: "@", Type: "TXT", TTL: defaultTTL, Data: "v=spf1 -all"}},
			changes:  plan.Changes{Delete: apex("TXT", "v=spf1 -all")},
			method:   "Delete",
			args:     []any{recordsURI + "/TXT/@"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := newMockGoDaddyClient(t)
			p := &GDProvider{client: client}

			client.On("Get", domainsURI).Return([]gdZone{{Domain: zoneNameExampleNet}}, nil).Once()
			client.On("Get", recordsURI).Return(tt.existing, nil).Once()
			client.On(tt.method, tt.args...).Return(nil, nil).Once()

			require.NoError(t, p.ApplyChanges(t.Context(), &tt.changes))
			client.AssertExpectations(t)
		})
	}
}

func TestFindZoneRecord(t *testing.T) {
	org := &gdRecords{zone: "example.org"}
	sub := &gdRecords{zone: "sub.example.org"}
	zones := gdZoneIDName{}
	zones.add("example.org", org)
	zones.add("sub.example.org", sub)

	tests := []struct {
		name       string
		hostname   string
		wantZone   string
		wantRecord *gdRecords
	}{
		{name: "apex of zone", hostname: "example.org", wantZone: "example.org", wantRecord: org},
		{name: "record in zone", hostname: "www.example.org", wantZone: "example.org", wantRecord: org},
		{name: "longest matching zone wins", hostname: "www.sub.example.org", wantZone: "sub.example.org", wantRecord: sub},
		{name: "suffix without dot boundary does not match", hostname: "notexample.org", wantZone: "", wantRecord: nil},
		{name: "unrelated domain", hostname: "example.com", wantZone: "", wantRecord: nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			zone, record := zones.findZoneRecord(tt.hostname)
			assert.Equal(t, tt.wantZone, zone)
			assert.Same(t, tt.wantRecord, record)
		})
	}
}

func TestGroupByNameAndType(t *testing.T) {
	tests := []struct {
		name        string
		zoneRecords []gdRecords
		want        []*endpoint.Endpoint
	}{
		{
			name: "record in zone",
			zoneRecords: []gdRecords{
				{zone: "example.org", records: []gdRecordField{
					{Name: "www", Type: endpoint.RecordTypeA, TTL: 600, Data: "203.0.113.1"},
				}},
			},
			want: []*endpoint.Endpoint{
				endpoint.NewEndpointWithTTL("www.example.org", endpoint.RecordTypeA, 600, "203.0.113.1"),
			},
		},
		{
			name: "apex record uses the zone name",
			zoneRecords: []gdRecords{
				{zone: "example.org", records: []gdRecordField{
					{Name: "@", Type: endpoint.RecordTypeA, TTL: 600, Data: "203.0.113.1"},
				}},
			},
			want: []*endpoint.Endpoint{
				endpoint.NewEndpointWithTTL("example.org", endpoint.RecordTypeA, 600, "203.0.113.1"),
			},
		},
		{
			name: "same name and type are merged into one endpoint",
			zoneRecords: []gdRecords{
				{zone: "example.org", records: []gdRecordField{
					{Name: "@", Type: endpoint.RecordTypeA, TTL: 600, Data: "203.0.113.1"},
					{Name: "@", Type: endpoint.RecordTypeA, TTL: 600, Data: "203.0.113.2"},
				}},
			},
			want: []*endpoint.Endpoint{
				endpoint.NewEndpointWithTTL("example.org", endpoint.RecordTypeA, 600, "203.0.113.1", "203.0.113.2"),
			},
		},
		{
			name: "same name with different types stays separate",
			zoneRecords: []gdRecords{
				{zone: "example.org", records: []gdRecordField{
					{Name: "www", Type: endpoint.RecordTypeA, TTL: 600, Data: "203.0.113.1"},
					{Name: "www", Type: endpoint.RecordTypeTXT, TTL: 3600, Data: "hello"},
				}},
			},
			want: []*endpoint.Endpoint{
				endpoint.NewEndpointWithTTL("www.example.org", endpoint.RecordTypeA, 600, "203.0.113.1"),
				endpoint.NewEndpointWithTTL("www.example.org", endpoint.RecordTypeTXT, 3600, "hello"),
			},
		},
		{
			name: "records from several zones",
			zoneRecords: []gdRecords{
				{zone: "example.org", records: []gdRecordField{
					{Name: "www", Type: endpoint.RecordTypeCNAME, TTL: 3600, Data: "example.org"},
				}},
				{zone: "example.net", records: []gdRecordField{
					{Name: "api", Type: endpoint.RecordTypeTXT, TTL: 600, Data: "hello"},
				}},
			},
			want: []*endpoint.Endpoint{
				endpoint.NewEndpointWithTTL("www.example.org", endpoint.RecordTypeCNAME, 3600, "example.org"),
				endpoint.NewEndpointWithTTL("api.example.net", endpoint.RecordTypeTXT, 600, "hello"),
			},
		},
		{
			name:        "no records",
			zoneRecords: []gdRecords{{zone: "example.org"}},
			want:        []*endpoint.Endpoint{},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := &GDProvider{}
			assert.ElementsMatch(t, tt.want, p.groupByNameAndType(tt.zoneRecords))
		})
	}
}

func TestRecordsFiltersUnsupportedTypes(t *testing.T) {
	client := newMockGoDaddyClient(t)
	p := &GDProvider{client: client}

	client.On("Get", "/v1/domains/example.org/records").Return([]gdRecordField{
		{Name: "www", Type: endpoint.RecordTypeA, TTL: 600, Data: "203.0.113.1"},
		{Name: "@", Type: "MX", TTL: 600, Data: "mail.example.org"},
		{Name: "@", Type: "SOA", TTL: 600, Data: "ns1.example.org"},
	}, nil).Twice()

	filtered, err := p.records(nil, "example.org", false)
	require.NoError(t, err)
	require.Len(t, filtered.records, 1)
	assert.Equal(t, endpoint.RecordTypeA, filtered.records[0].Type)

	all, err := p.records(nil, "example.org", true)
	require.NoError(t, err)
	assert.Len(t, all.records, 3)

	client.AssertExpectations(t)
}

func TestRecordsMultipleZones(t *testing.T) {
	client := newMockGoDaddyClient(t)
	p := &GDProvider{client: client, domainFilter: endpoint.NewDomainFilter([]string{"example.org", "example.net"})}

	client.On("Get", domainsURI).Return([]gdZone{{Domain: zoneNameExampleOrg}, {Domain: zoneNameExampleNet}}, nil).Once()
	client.On("Get", "/v1/domains/example.org/records").Return([]gdRecordField{
		{Name: "www", Type: endpoint.RecordTypeA, TTL: 600, Data: "203.0.113.1"},
	}, nil).Once()
	client.On("Get", "/v1/domains/example.net/records").Return([]gdRecordField{
		{Name: "api", Type: endpoint.RecordTypeA, TTL: 600, Data: "203.0.113.2"},
	}, nil).Once()

	endpoints, err := p.Records(t.Context())
	require.NoError(t, err)

	assert.ElementsMatch(t, []*endpoint.Endpoint{
		endpoint.NewEndpointWithTTL("www.example.org", endpoint.RecordTypeA, 600, "203.0.113.1"),
		endpoint.NewEndpointWithTTL("api.example.net", endpoint.RecordTypeA, 600, "203.0.113.2"),
	}, endpoints)

	client.AssertExpectations(t)
}

func TestRecordsReturnsErrorWhenZonesFail(t *testing.T) {
	client := newMockGoDaddyClient(t)
	p := &GDProvider{client: client}
	apiErr := errors.New("zones unavailable")

	client.On("Get", domainsURI).Return(nil, apiErr).Once()

	endpoints, err := p.Records(t.Context())

	require.ErrorIs(t, err, apiErr)
	assert.Nil(t, endpoints)
	client.AssertExpectations(t)
}

func TestApplyChangesReturnsErrorWhenZonesFail(t *testing.T) {
	client := newMockGoDaddyClient(t)
	p := &GDProvider{client: client}
	apiErr := errors.New("zones unavailable")

	client.On("Get", domainsURI).Return(nil, apiErr).Once()

	err := p.ApplyChanges(t.Context(), &plan.Changes{
		Create: []*endpoint.Endpoint{endpoint.NewEndpoint("www.example.net", endpoint.RecordTypeA, "203.0.113.1")},
	})

	require.ErrorIs(t, err, apiErr)
	client.AssertExpectations(t)
}

func TestApplyChangesWithoutTargetsMakesNoAPICalls(t *testing.T) {
	// The mock has no expectations: any API call would fail the test.
	client := newMockGoDaddyClient(t)
	p := &GDProvider{client: client}

	require.NoError(t, p.ApplyChanges(t.Context(), &plan.Changes{}))
	require.NoError(t, p.ApplyChanges(t.Context(), &plan.Changes{
		Create: []*endpoint.Endpoint{{DNSName: "www.example.net", RecordType: endpoint.RecordTypeA}},
	}))
	client.AssertExpectations(t)
}

func TestApplyChangesReplacesRecordWithSameNameAndType(t *testing.T) {
	client := newMockGoDaddyClient(t)
	p := &GDProvider{client: client}

	expectZoneWithRecord(client, gdRecordField{Name: "www", Type: endpoint.RecordTypeA, TTL: 600, Data: "203.0.113.1"})
	client.On("Put", "/v1/domains/example.net/records/A/www", []gdReplaceRecordField{
		{Data: "203.0.113.2", TTL: defaultTTL},
	}).Return(nil, nil).Once()

	err := p.ApplyChanges(t.Context(), &plan.Changes{
		UpdateOld: []*endpoint.Endpoint{endpoint.NewEndpoint("www.example.net", endpoint.RecordTypeA, "203.0.113.1")},
		UpdateNew: []*endpoint.Endpoint{endpoint.NewEndpoint("www.example.net", endpoint.RecordTypeA, "203.0.113.2")},
	})

	require.NoError(t, err)
	client.AssertExpectations(t)
}

func TestApplyChangesRecreatesRecordWhenTypeChanges(t *testing.T) {
	client := newMockGoDaddyClient(t)
	p := &GDProvider{client: client}

	expectZoneWithRecord(client, gdRecordField{Name: "www", Type: endpoint.RecordTypeA, TTL: 600, Data: "203.0.113.1"})
	client.On("Delete", "/v1/domains/example.net/records/A/www").Return(nil, nil).Once()
	client.On("Patch", "/v1/domains/example.net/records", []gdRecordField{
		{Name: "www", Type: endpoint.RecordTypeCNAME, TTL: defaultTTL, Data: "target.example.org"},
	}).Return(nil, nil).Once()

	err := p.ApplyChanges(t.Context(), &plan.Changes{
		UpdateOld: []*endpoint.Endpoint{endpoint.NewEndpoint("www.example.net", endpoint.RecordTypeA, "203.0.113.1")},
		UpdateNew: []*endpoint.Endpoint{endpoint.NewEndpoint("www.example.net", endpoint.RecordTypeCNAME, "target.example.org")},
	})

	require.NoError(t, err)
	client.AssertExpectations(t)
}

func TestApplyChangesRaisesTTLToMinimum(t *testing.T) {
	client := newMockGoDaddyClient(t)
	p := &GDProvider{client: client}

	expectZoneWithRecord(client)
	client.On("Patch", "/v1/domains/example.net/records", []gdRecordField{
		{Name: "www", Type: endpoint.RecordTypeA, TTL: defaultTTL, Data: "203.0.113.1"},
	}).Return(nil, nil).Once()

	err := p.ApplyChanges(t.Context(), &plan.Changes{
		Create: []*endpoint.Endpoint{endpoint.NewEndpointWithTTL("www.example.net", endpoint.RecordTypeA, 60, "203.0.113.1")},
	})

	require.NoError(t, err)
	client.AssertExpectations(t)
}

func TestApplyChangesSkipsRecordsOutsideManagedZones(t *testing.T) {
	client := newMockGoDaddyClient(t)
	p := &GDProvider{client: client}

	// Only the zone and its records are fetched; no write call is expected.
	expectZoneWithRecord(client)

	err := p.ApplyChanges(t.Context(), &plan.Changes{
		Create: []*endpoint.Endpoint{endpoint.NewEndpoint("www.other.com", endpoint.RecordTypeA, "203.0.113.1")},
	})

	require.NoError(t, err)
	client.AssertExpectations(t)
}

func TestApplyChangesDryRunMakesNoWriteCalls(t *testing.T) {
	client := newMockGoDaddyClient(t)
	p := &GDProvider{client: client, DryRun: true}

	// Only reads are expected; any Patch, Put or Delete call would fail the test.
	expectZoneWithRecord(client,
		gdRecordField{Name: "old", Type: endpoint.RecordTypeA, TTL: 600, Data: "203.0.113.1"},
		gdRecordField{Name: "www", Type: endpoint.RecordTypeA, TTL: 600, Data: "203.0.113.2"},
	)

	err := p.ApplyChanges(t.Context(), &plan.Changes{
		Create:    []*endpoint.Endpoint{endpoint.NewEndpoint("new.example.net", endpoint.RecordTypeA, "203.0.113.3")},
		UpdateOld: []*endpoint.Endpoint{endpoint.NewEndpoint("www.example.net", endpoint.RecordTypeA, "203.0.113.2")},
		UpdateNew: []*endpoint.Endpoint{endpoint.NewEndpoint("www.example.net", endpoint.RecordTypeA, "203.0.113.4")},
		Delete:    []*endpoint.Endpoint{endpoint.NewEndpoint("old.example.net", endpoint.RecordTypeA, "203.0.113.1")},
	})

	require.NoError(t, err)
	client.AssertExpectations(t)
}

func TestApplyChangesReturnsWriteErrors(t *testing.T) {
	apiErr := errors.New("write failed")

	t.Run("create", func(t *testing.T) {
		client := newMockGoDaddyClient(t)
		p := &GDProvider{client: client}

		expectZoneWithRecord(client)
		client.On("Patch", "/v1/domains/example.net/records", []gdRecordField{
			{Name: "www", Type: endpoint.RecordTypeA, TTL: defaultTTL, Data: "203.0.113.1"},
		}).Return(nil, apiErr).Once()

		err := p.ApplyChanges(t.Context(), &plan.Changes{
			Create: []*endpoint.Endpoint{endpoint.NewEndpoint("www.example.net", endpoint.RecordTypeA, "203.0.113.1")},
		})

		require.ErrorIs(t, err, apiErr)
		client.AssertExpectations(t)
	})

	t.Run("replace", func(t *testing.T) {
		client := newMockGoDaddyClient(t)
		p := &GDProvider{client: client}

		expectZoneWithRecord(client, gdRecordField{Name: "www", Type: endpoint.RecordTypeA, TTL: 600, Data: "203.0.113.1"})
		client.On("Put", "/v1/domains/example.net/records/A/www", []gdReplaceRecordField{
			{Data: "203.0.113.2", TTL: defaultTTL},
		}).Return(nil, apiErr).Once()

		err := p.ApplyChanges(t.Context(), &plan.Changes{
			UpdateOld: []*endpoint.Endpoint{endpoint.NewEndpoint("www.example.net", endpoint.RecordTypeA, "203.0.113.1")},
			UpdateNew: []*endpoint.Endpoint{endpoint.NewEndpoint("www.example.net", endpoint.RecordTypeA, "203.0.113.2")},
		})

		require.ErrorIs(t, err, apiErr)
		client.AssertExpectations(t)
	})
}

// expectZoneWithRecord sets up the read calls made by ApplyChanges for a
// single managed zone, example.net, containing the given records.
func expectZoneWithRecord(client *mockGoDaddyClient, records ...gdRecordField) {
	if records == nil {
		records = []gdRecordField{}
	}
	client.On("Get", domainsURI).Return([]gdZone{{Domain: zoneNameExampleNet}}, nil).Once()
	client.On("Get", "/v1/domains/example.net/records").Return(records, nil).Once()
}
