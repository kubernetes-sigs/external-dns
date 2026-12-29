/*
Copyright 2018 The Kubernetes Authors.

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

package awssd

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"sigs.k8s.io/external-dns/endpoint"
	"sigs.k8s.io/external-dns/internal/testutils"
	"sigs.k8s.io/external-dns/pkg/apis/externaldns"
	"sigs.k8s.io/external-dns/plan"
	"sigs.k8s.io/external-dns/provider"
)

type inMemoryProvider struct {
	provider.BaseProvider
	endpoints      []*endpoint.Endpoint
	recordsErr     error
	onApplyChanges func(changes *plan.Changes)
}

func (p *inMemoryProvider) Records(_ context.Context) ([]*endpoint.Endpoint, error) {
	if p.recordsErr != nil {
		return nil, p.recordsErr
	}
	return p.endpoints, nil
}

func (p *inMemoryProvider) ApplyChanges(_ context.Context, changes *plan.Changes) error {
	p.onApplyChanges(changes)
	return nil
}

func newInMemoryProvider(endpoints []*endpoint.Endpoint, onApplyChanges func(changes *plan.Changes)) *inMemoryProvider {
	return &inMemoryProvider{
		endpoints:      endpoints,
		onApplyChanges: onApplyChanges,
	}
}

func TestAWSSDRegistry_New(t *testing.T) {
	p := newInMemoryProvider(nil, nil)
	r, err := New(&externaldns.Config{TXTOwnerID: "owner"}, p)
	require.NoError(t, err)
	require.NotNil(t, r)

	_, err = New(&externaldns.Config{TXTOwnerID: ""}, p)
	require.EqualError(t, err, "owner id cannot be empty")
}

func TestAWSSDRegistry_newRegistry(t *testing.T) {
	p := newInMemoryProvider(nil, nil)
	_, err := newRegistry(p, "")
	require.Error(t, err)

	_, err = newRegistry(p, "owner")
	require.NoError(t, err)
}

func TestAWSSDRegistry_OwnerID(t *testing.T) {
	r, err := newRegistry(newInMemoryProvider(nil, nil), "my-owner")
	require.NoError(t, err)
	assert.Equal(t, "my-owner", r.OwnerID())
}

func TestAWSSDRegistry_GetDomainFilter(t *testing.T) {
	p := newInMemoryProvider(nil, nil)
	r, err := newRegistry(p, "owner")
	require.NoError(t, err)
	assert.Equal(t, p.GetDomainFilter(), r.GetDomainFilter())
}

func TestAWSSDRegistry_AdjustEndpoints(t *testing.T) {
	p := newInMemoryProvider(nil, nil)
	r, err := newRegistry(p, "owner")
	require.NoError(t, err)

	eps := []*endpoint.Endpoint{
		endpoint.NewEndpoint("example.com", endpoint.RecordTypeA, "1.2.3.4"),
	}
	got, err := r.AdjustEndpoints(eps)
	require.NoError(t, err)
	assert.Equal(t, eps, got)
}

func TestAWSSDRegistryTest_Records(t *testing.T) {
	p := newInMemoryProvider([]*endpoint.Endpoint{
		newEndpointWithOwnerAndDescription("foo1.test-zone.example.org", "1.2.3.4", endpoint.RecordTypeA, "", ""),
		newEndpointWithOwnerAndDescription("foo2.test-zone.example.org", "1.2.3.4", endpoint.RecordTypeA, "owner", "\"heritage=external-dns,external-dns/owner=owner\""),
		newEndpointWithOwnerAndDescription("foo3.test-zone.example.org", "my-domain.com", endpoint.RecordTypeCNAME, "", ""),
		newEndpointWithOwnerAndDescription("foo4.test-zone.example.org", "my-domain.com", endpoint.RecordTypeCNAME, "owner", "\"heritage=external-dns,external-dns/owner=owner\""),
	}, nil)
	expectedRecords := []*endpoint.Endpoint{
		{
			DNSName:    "foo1.test-zone.example.org",
			Targets:    endpoint.Targets{"1.2.3.4"},
			RecordType: endpoint.RecordTypeA,
			Labels: map[string]string{
				endpoint.OwnerLabelKey: "",
			},
		},
		{
			DNSName:    "foo2.test-zone.example.org",
			Targets:    endpoint.Targets{"1.2.3.4"},
			RecordType: endpoint.RecordTypeA,
			Labels: map[string]string{
				endpoint.OwnerLabelKey: "owner",
			},
		},
		{
			DNSName:    "foo3.test-zone.example.org",
			Targets:    endpoint.Targets{"my-domain.com"},
			RecordType: endpoint.RecordTypeCNAME,
			Labels: map[string]string{
				endpoint.OwnerLabelKey: "",
			},
		},
		{
			DNSName:    "foo4.test-zone.example.org",
			Targets:    endpoint.Targets{"my-domain.com"},
			RecordType: endpoint.RecordTypeCNAME,
			Labels: map[string]string{
				endpoint.OwnerLabelKey: "owner",
			},
		},
	}

	r, _ := newRegistry(p, "records-owner")
	records, _ := r.Records(t.Context())

	assert.True(t, testutils.SameEndpoints(records, expectedRecords))
}

func TestAWSSDRegistry_Records_ProviderError(t *testing.T) {
	p := newInMemoryProvider(nil, nil)
	p.recordsErr = assert.AnError

	r, err := newRegistry(p, "owner")
	require.NoError(t, err)

	_, err = r.Records(t.Context())
	require.ErrorIs(t, err, assert.AnError)
}

func TestAWSSDRegistry_Records_ApplyChanges(t *testing.T) {
	changes := &plan.Changes{
		Create: []*endpoint.Endpoint{
			endpoint.NewEndpoint("new-record-1.test-zone.example.org", endpoint.RecordTypeCNAME, "new-loadbalancer-1.lb.com"),
		},
		Delete: []*endpoint.Endpoint{
			endpoint.NewEndpoint("foobar.test-zone.example.org", endpoint.RecordTypeA, "1.2.3.4").
				WithLabel(endpoint.OwnerLabelKey, "owner"),
		},
		UpdateNew: []*endpoint.Endpoint{
			endpoint.NewEndpoint("tar.test-zone.example.org", endpoint.RecordTypeCNAME, "new-tar.loadbalancer.com").
				WithLabel(endpoint.OwnerLabelKey, "owner"),
		},
		UpdateOld: []*endpoint.Endpoint{
			endpoint.NewEndpoint("tar.test-zone.example.org", endpoint.RecordTypeCNAME, "tar.loadbalancer.com").
				WithLabel(endpoint.OwnerLabelKey, "owner"),
		},
	}
	expected := &plan.Changes{
		Create: []*endpoint.Endpoint{
			newEndpointWithOwnerAndDescription("new-record-1.test-zone.example.org", "new-loadbalancer-1.lb.com", endpoint.RecordTypeCNAME, "owner", "\"heritage=external-dns,external-dns/owner=owner\""),
		},
		Delete: []*endpoint.Endpoint{
			newEndpointWithOwnerAndDescription("foobar.test-zone.example.org", "1.2.3.4", endpoint.RecordTypeA, "owner", "\"heritage=external-dns,external-dns/owner=owner\""),
		},
		UpdateNew: []*endpoint.Endpoint{
			newEndpointWithOwnerAndDescription("tar.test-zone.example.org", "new-tar.loadbalancer.com", endpoint.RecordTypeCNAME, "owner", "\"heritage=external-dns,external-dns/owner=owner\""),
		},
		UpdateOld: []*endpoint.Endpoint{
			newEndpointWithOwnerAndDescription("tar.test-zone.example.org", "tar.loadbalancer.com", endpoint.RecordTypeCNAME, "owner", "\"heritage=external-dns,external-dns/owner=owner\""),
		},
	}
	p := newInMemoryProvider(nil, func(got *plan.Changes) {
		mExpected := map[string][]*endpoint.Endpoint{
			"Create":    expected.Create,
			"UpdateNew": expected.UpdateNew,
			"UpdateOld": expected.UpdateOld,
			"Delete":    expected.Delete,
		}
		mGot := map[string][]*endpoint.Endpoint{
			"Create":    got.Create,
			"UpdateNew": got.UpdateNew,
			"UpdateOld": got.UpdateOld,
			"Delete":    got.Delete,
		}
		assert.True(t, testutils.SamePlanChanges(mGot, mExpected))
	})
	r, err := newRegistry(p, "owner")
	require.NoError(t, err)

	err = r.ApplyChanges(t.Context(), changes)
	require.NoError(t, err)
}

func TestAWSSDRegistry_ApplyChanges_FiltersForeignOwnerAndNilLabels(t *testing.T) {
	createEp := &endpoint.Endpoint{
		DNSName:    "new-record.test-zone.example.org",
		Targets:    endpoint.Targets{"1.2.3.4"},
		RecordType: endpoint.RecordTypeA,
	}
	changes := &plan.Changes{
		Create: []*endpoint.Endpoint{createEp},
		Delete: []*endpoint.Endpoint{
			endpoint.NewEndpoint("owned.test-zone.example.org", endpoint.RecordTypeA, "1.2.3.4").
				WithLabel(endpoint.OwnerLabelKey, "owner"),
			endpoint.NewEndpoint("foreign.test-zone.example.org", endpoint.RecordTypeA, "1.2.3.4").
				WithLabel(endpoint.OwnerLabelKey, "someone-else"),
		},
		UpdateNew: []*endpoint.Endpoint{
			endpoint.NewEndpoint("foreign-update.test-zone.example.org", endpoint.RecordTypeA, "1.2.3.5").
				WithLabel(endpoint.OwnerLabelKey, "someone-else"),
		},
		UpdateOld: []*endpoint.Endpoint{
			endpoint.NewEndpoint("foreign-update.test-zone.example.org", endpoint.RecordTypeA, "1.2.3.4").
				WithLabel(endpoint.OwnerLabelKey, "someone-else"),
		},
	}

	p := newInMemoryProvider(nil, func(got *plan.Changes) {
		require.Len(t, got.Create, 1)
		require.NotNil(t, got.Create[0].Labels)
		assert.Equal(t, "owner", got.Create[0].Labels[endpoint.OwnerLabelKey])
		assert.Equal(t, "heritage=external-dns,external-dns/owner=owner", got.Create[0].Labels[endpoint.AWSSDDescriptionLabel])

		require.Len(t, got.Delete, 1)
		assert.Equal(t, "owned.test-zone.example.org", got.Delete[0].DNSName)
		assert.Empty(t, got.UpdateNew)
		assert.Empty(t, got.UpdateOld)
	})

	r, err := newRegistry(p, "owner")
	require.NoError(t, err)

	err = r.ApplyChanges(t.Context(), changes)
	require.NoError(t, err)
}

func newEndpointWithOwnerAndDescription(dnsName, target, recordType, ownerID string, description string) *endpoint.Endpoint {
	e := endpoint.NewEndpoint(dnsName, recordType, target)
	e.Labels[endpoint.OwnerLabelKey] = ownerID
	e.Labels[endpoint.AWSSDDescriptionLabel] = description
	return e
}
