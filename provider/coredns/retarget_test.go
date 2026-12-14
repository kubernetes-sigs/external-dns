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

package coredns

import (
	"context"
	"errors"
	"maps"
	"strings"
	"testing"

	"sigs.k8s.io/external-dns/endpoint"
	"sigs.k8s.io/external-dns/pkg/apis/externaldns"
	"sigs.k8s.io/external-dns/plan"
	"sigs.k8s.io/external-dns/registry/txt"
)

// An etcd read error must not allow a second key to be created.
type unavailableTXTClient struct {
	*fakeETCDClient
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

func TestCoreDNSRetargetScopedToExactTXT(t *testing.T) {
	const (
		key   = "/skydns/com/example/a-app/"
		name  = "a-app.example.com"
		value = `"heritage=external-dns,external-dns/owner=cluster-a"`
	)
	protected := map[string]Service{
		key + "bbbbbbbb":       {Text: `"heritage=external-dns,external-dns/owner=cluster-b"`, TargetStrip: 1},
		key + "cccccccc":       {Text: value, Host: "192.0.2.99", TargetStrip: 1},
		key + "child/dddddddd": {Text: value, TargetStrip: 1},
	}
	client := &fakeETCDClient{services: maps.Clone(protected)}
	client.services[key+"aaaaaaaa"] = Service{Text: value, TargetStrip: 1}
	p := coreDNSProvider{client: client, coreDNSPrefix: defaultCoreDNSPrefix}
	old := endpoint.NewEndpoint(name, endpoint.RecordTypeTXT, value)
	updated := endpoint.NewEndpointWithTTL(name, endpoint.RecordTypeTXT, 60, value)
	err := p.ApplyChanges(t.Context(), &plan.Changes{UpdateOld: []*endpoint.Endpoint{old}, UpdateNew: []*endpoint.Endpoint{updated}})
	if err != nil {
		t.Fatal(err)
	}
	if len(client.services) != len(protected)+1 || client.services[key+"aaaaaaaa"].TTL != 60 || client.services[key+"aaaaaaaa"].Text != value {
		t.Fatalf("unexpected update: %+v", client.services)
	}
	if err := p.ApplyChanges(t.Context(), &plan.Changes{Delete: []*endpoint.Endpoint{old}}); err != nil {
		t.Fatal(err)
	}
	if !maps.Equal(client.services, protected) {
		t.Fatalf("unrelated entry changed: %+v", client.services)
	}
}

func (c unavailableTXTClient) GetServices(context.Context, string) ([]*Service, error) {
	return nil, context.DeadlineExceeded
}

func TestCoreDNSRetargetLookupError(t *testing.T) {
	const name = "a-app.example.com"
	client := unavailableTXTClient{&fakeETCDClient{services: map[string]Service{}}}
	p := coreDNSProvider{client: client, coreDNSPrefix: defaultCoreDNSPrefix}
	changes := &plan.Changes{
		UpdateOld: []*endpoint.Endpoint{endpoint.NewEndpoint(name, endpoint.RecordTypeTXT, "old")},
		UpdateNew: []*endpoint.Endpoint{endpoint.NewEndpoint(name, endpoint.RecordTypeTXT, "new")},
	}
	err := p.ApplyChanges(t.Context(), changes)
	if !errors.Is(err, context.DeadlineExceeded) || len(client.services) != 0 {
		t.Fatalf("read error = %v, stored keys = %d", err, len(client.services))
	}
}

func TestCoreDNSRetargetKnownOrMissingKey(t *testing.T) {
	const name = "a-app.example.com"
	for _, known := range []bool{true, false} {
		client := &fakeETCDClient{services: map[string]Service{}}
		p := coreDNSProvider{client: client, coreDNSPrefix: defaultCoreDNSPrefix}
		old := endpoint.NewEndpoint(name, endpoint.RecordTypeTXT, "old")
		if known {
			p.client = unavailableTXTClient{client}
			old.WithLabel(randomPrefixLabel, "aaaaaaaa")
		}
		err := p.ApplyChanges(t.Context(), &plan.Changes{
			UpdateOld: []*endpoint.Endpoint{old},
			UpdateNew: []*endpoint.Endpoint{endpoint.NewEndpoint(name, endpoint.RecordTypeTXT, "new")},
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(client.services) != 1 {
			t.Fatalf("want one TXT key, got %d", len(client.services))
		}
		for k, svc := range client.services {
			if svc.Text != "new" || (known && k != "/skydns/com/example/a-app/aaaaaaaa") {
				t.Fatalf("unexpected update: %s %q", k, svc.Text)
			}
		}
	}
}
