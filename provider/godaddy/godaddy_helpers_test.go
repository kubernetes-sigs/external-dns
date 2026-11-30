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

package godaddy

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"sigs.k8s.io/external-dns/endpoint"
	"sigs.k8s.io/external-dns/plan"
)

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

func TestCountTargets(t *testing.T) {
	changes := &plan.Changes{
		Create:    []*endpoint.Endpoint{endpoint.NewEndpoint("a.example.org", endpoint.RecordTypeA, "1.1.1.1", "2.2.2.2")},
		UpdateOld: []*endpoint.Endpoint{endpoint.NewEndpoint("b.example.org", endpoint.RecordTypeA, "3.3.3.3")},
		UpdateNew: []*endpoint.Endpoint{endpoint.NewEndpoint("b.example.org", endpoint.RecordTypeA, "4.4.4.4")},
		Delete:    []*endpoint.Endpoint{endpoint.NewEndpoint("c.example.org", endpoint.RecordTypeA, "5.5.5.5")},
	}

	assert.Equal(t, 5, countTargets(changes))
	assert.Equal(t, 0, countTargets(&plan.Changes{}))
}

func TestMaxOf(t *testing.T) {
	assert.Equal(t, int64(defaultTTL), maxOf(defaultTTL, 300))
	assert.Equal(t, int64(3600), maxOf(defaultTTL, 3600))
}

func TestRecordFieldString(t *testing.T) {
	record := gdRecordField{Name: "www", TTL: defaultTTL, Type: endpoint.RecordTypeA, Data: "203.0.113.1"}

	assert.Equal(t, "www 600 IN A 203.0.113.1", record.String())
}

func TestToString(t *testing.T) {
	out := toString(gdRecordField{Name: "www", Type: endpoint.RecordTypeA, Data: "203.0.113.1"})
	assert.Contains(t, out, `"name": "www"`)
	assert.Contains(t, out, `"data": "203.0.113.1"`)

	// Values that cannot be marshalled are reported instead of panicking.
	assert.True(t, strings.HasPrefix(toString(make(chan int)), "<json: unsupported type"))
}

func TestGroupByNameAndType(t *testing.T) {
	p := &GDProvider{}
	zoneRecords := []gdRecords{
		{
			zone: "example.org",
			records: []gdRecordField{
				{Name: "@", Type: endpoint.RecordTypeA, TTL: 600, Data: "203.0.113.1"},
				{Name: "@", Type: endpoint.RecordTypeA, TTL: 600, Data: "203.0.113.2"},
				{Name: "www", Type: endpoint.RecordTypeCNAME, TTL: 3600, Data: "example.org"},
			},
		},
		{
			zone: "example.net",
			records: []gdRecordField{
				{Name: "api", Type: endpoint.RecordTypeTXT, TTL: 600, Data: "hello"},
			},
		},
	}

	got := summarize(p.groupByNameAndType(zoneRecords))

	assert.ElementsMatch(t, []string{
		"example.org A 600 [203.0.113.1 203.0.113.2]",
		"www.example.org CNAME 3600 [example.org]",
		"api.example.net TXT 600 [hello]",
	}, got)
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

	assert.ElementsMatch(t, []string{
		"www.example.org A 600 [203.0.113.1]",
		"api.example.net A 600 [203.0.113.2]",
	}, summarize(endpoints))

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

// summarize renders endpoints as "name type ttl [targets]" for order-independent comparison.
func summarize(endpoints []*endpoint.Endpoint) []string {
	out := make([]string, 0, len(endpoints))
	for _, ep := range endpoints {
		targets := slices.Clone([]string(ep.Targets))
		slices.Sort(targets)
		out = append(out, fmt.Sprintf("%s %s %d %v", ep.DNSName, ep.RecordType, ep.RecordTTL, targets))
	}
	return out
}
