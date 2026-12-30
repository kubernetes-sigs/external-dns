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

func TestGoDaddyAdjustEndpoints(t *testing.T) {
	tests := []struct {
		name     string
		input    []*endpoint.Endpoint
		expected []*endpoint.Endpoint
	}{
		{
			name: "TTLs below the minimum are raised for every record type",
			input: []*endpoint.Endpoint{
				endpoint.NewEndpointWithTTL("a.example.net", endpoint.RecordTypeA, 120, "203.0.113.42", "203.0.113.43"),
				endpoint.NewEndpointWithTTL("aaaa.example.net", endpoint.RecordTypeAAAA, 1, "2001:db8::1"),
				endpoint.NewEndpointWithTTL("cname.example.net", endpoint.RecordTypeCNAME, defaultTTL-1, "example.org"),
				endpoint.NewEndpointWithTTL("txt.example.net", endpoint.RecordTypeTXT, 300, "text"),
			},
			expected: []*endpoint.Endpoint{
				endpoint.NewEndpointWithTTL("a.example.net", endpoint.RecordTypeA, defaultTTL, "203.0.113.42", "203.0.113.43"),
				endpoint.NewEndpointWithTTL("aaaa.example.net", endpoint.RecordTypeAAAA, defaultTTL, "2001:db8::1"),
				endpoint.NewEndpointWithTTL("cname.example.net", endpoint.RecordTypeCNAME, defaultTTL, "example.org"),
				endpoint.NewEndpointWithTTL("txt.example.net", endpoint.RecordTypeTXT, defaultTTL, "text"),
			},
		},
		{
			name: "TTLs at or above the minimum are kept",
			input: []*endpoint.Endpoint{
				endpoint.NewEndpointWithTTL("min.example.net", endpoint.RecordTypeA, defaultTTL, "203.0.113.42"),
				endpoint.NewEndpointWithTTL("above.example.net", endpoint.RecordTypeA, defaultTTL+1, "203.0.113.43"),
			},
			expected: []*endpoint.Endpoint{
				endpoint.NewEndpointWithTTL("min.example.net", endpoint.RecordTypeA, defaultTTL, "203.0.113.42"),
				endpoint.NewEndpointWithTTL("above.example.net", endpoint.RecordTypeA, defaultTTL+1, "203.0.113.43"),
			},
		},
		{
			name: "unset TTL stays unset",
			input: []*endpoint.Endpoint{
				endpoint.NewEndpoint("unset.example.net", endpoint.RecordTypeA, "203.0.113.42"),
			},
			expected: []*endpoint.Endpoint{
				endpoint.NewEndpoint("unset.example.net", endpoint.RecordTypeA, "203.0.113.42"),
			},
		},
		{
			name: "only the TTL below the minimum changes in a mixed list",
			input: []*endpoint.Endpoint{
				endpoint.NewEndpointWithTTL("low.example.net", endpoint.RecordTypeA, 120, "203.0.113.42"),
				endpoint.NewEndpointWithTTL("high.example.net", endpoint.RecordTypeA, 3600, "203.0.113.43"),
				endpoint.NewEndpoint("unset.example.net", endpoint.RecordTypeA, "203.0.113.44"),
			},
			expected: []*endpoint.Endpoint{
				endpoint.NewEndpointWithTTL("low.example.net", endpoint.RecordTypeA, defaultTTL, "203.0.113.42"),
				endpoint.NewEndpointWithTTL("high.example.net", endpoint.RecordTypeA, 3600, "203.0.113.43"),
				endpoint.NewEndpoint("unset.example.net", endpoint.RecordTypeA, "203.0.113.44"),
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			adjusted, err := (&GDProvider{}).AdjustEndpoints(tt.input)
			require.NoError(t, err)
			assert.Equal(t, tt.expected, adjusted)
		})
	}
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
			{
				DNSName:    "short-ttl.example.net",
				RecordType: "A",
				RecordTTL:  120,
				Targets: []string{
					"203.0.113.44",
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

	// Add entry with its TTL raised to the minimum
	client.On("Patch", "/v1/domains/example.net/records", []gdRecordField{
		{
			Name: "short-ttl",
			Type: "A",
			TTL:  defaultTTL,
			Data: "203.0.113.44",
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
