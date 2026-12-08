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
	"testing"

	"github.com/stretchr/testify/require"

	"sigs.k8s.io/external-dns/endpoint"
	"sigs.k8s.io/external-dns/plan"
)

func TestApplyChangesApexRecordsUseAtName(t *testing.T) {
	tests := []struct {
		name       string
		recordType string
		target     string
	}{
		{name: "A", recordType: endpoint.RecordTypeA, target: "203.0.113.1"},
		{name: "AAAA", recordType: endpoint.RecordTypeAAAA, target: "2001:db8::1"},
		{name: "TXT", recordType: endpoint.RecordTypeTXT, target: "\"heritage=external-dns\""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := newMockGoDaddyClient(t)
			p := &GDProvider{client: client}

			client.On("Get", domainsURI).Return([]gdZone{{Domain: zoneNameExampleNet}}, nil).Once()
			client.On("Get", "/v1/domains/example.net/records").Return([]gdRecordField{}, nil).Once()
			client.On("Patch", "/v1/domains/example.net/records", []gdRecordField{
				{Name: "@", Type: tt.recordType, TTL: defaultTTL, Data: tt.target},
			}).Return(nil, nil).Once()

			err := p.ApplyChanges(t.Context(), &plan.Changes{
				Create: []*endpoint.Endpoint{endpoint.NewEndpoint(zoneNameExampleNet, tt.recordType, tt.target)},
			})

			require.NoError(t, err)
			client.AssertExpectations(t)
		})
	}
}

func TestApplyChangesApexRecordReplaceUsesAtPath(t *testing.T) {
	client := newMockGoDaddyClient(t)
	p := &GDProvider{client: client}

	client.On("Get", domainsURI).Return([]gdZone{{Domain: zoneNameExampleNet}}, nil).Once()
	client.On("Get", "/v1/domains/example.net/records").Return([]gdRecordField{
		{Name: "@", Type: endpoint.RecordTypeAAAA, TTL: defaultTTL, Data: "2001:db8::1"},
	}, nil).Once()
	client.On("Put", "/v1/domains/example.net/records/AAAA/@", []gdReplaceRecordField{
		{Data: "2001:db8::2", TTL: defaultTTL},
	}).Return(nil, nil).Once()

	err := p.ApplyChanges(t.Context(), &plan.Changes{
		UpdateOld: []*endpoint.Endpoint{endpoint.NewEndpoint(zoneNameExampleNet, endpoint.RecordTypeAAAA, "2001:db8::1")},
		UpdateNew: []*endpoint.Endpoint{endpoint.NewEndpoint(zoneNameExampleNet, endpoint.RecordTypeAAAA, "2001:db8::2")},
	})

	require.NoError(t, err)
	client.AssertExpectations(t)
}

func TestApplyChangesApexRecordDeleteUsesAtPath(t *testing.T) {
	tests := []struct {
		name       string
		recordType string
		target     string
	}{
		{name: "AAAA", recordType: endpoint.RecordTypeAAAA, target: "2001:db8::1"},
		{name: "TXT", recordType: endpoint.RecordTypeTXT, target: "\"heritage=external-dns\""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := newMockGoDaddyClient(t)
			p := &GDProvider{client: client}

			client.On("Get", domainsURI).Return([]gdZone{{Domain: zoneNameExampleNet}}, nil).Once()
			client.On("Get", "/v1/domains/example.net/records").Return([]gdRecordField{
				{Name: "@", Type: tt.recordType, TTL: defaultTTL, Data: tt.target},
			}, nil).Once()
			client.On("Delete", "/v1/domains/example.net/records/"+tt.recordType+"/@").Return(nil, nil).Once()

			err := p.ApplyChanges(t.Context(), &plan.Changes{
				Delete: []*endpoint.Endpoint{endpoint.NewEndpoint(zoneNameExampleNet, tt.recordType, tt.target)},
			})

			require.NoError(t, err)
			client.AssertExpectations(t)
		})
	}
}
