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

package txt

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	log "github.com/sirupsen/logrus"
	loghook "github.com/sirupsen/logrus/hooks/test"
	"github.com/stretchr/testify/require"

	"sigs.k8s.io/external-dns/endpoint"
	"sigs.k8s.io/external-dns/plan"
	"sigs.k8s.io/external-dns/provider"
)

// apexZoneProvider models providers that only return and apply records within a hosted zone.
type apexZoneProvider struct {
	provider.BaseProvider
	zones           provider.ZoneIDName
	records         map[string]*endpoint.Endpoint
	recordsCalls    int
	applyCalls      int
	firstApplyError error
}

const migrationOwnershipTXT = `"heritage=external-dns,external-dns/owner=owner,external-dns/resource=ingress/default/web"`

func (p *apexZoneProvider) Records(context.Context) ([]*endpoint.Endpoint, error) {
	p.recordsCalls++
	var records []*endpoint.Endpoint
	for _, ep := range p.records {
		if !p.inZone(ep) {
			continue
		}
		record := ep.DeepCopy()
		record.Labels = nil
		record.DeleteProviderSpecificProperty(providerSpecificForceUpdate)
		records = append(records, record)
	}
	return records, nil
}

func (p *apexZoneProvider) ApplyChanges(_ context.Context, changes *plan.Changes) error {
	p.applyCalls++
	if p.applyCalls == 1 && p.firstApplyError != nil {
		return p.firstApplyError
	}
	for _, ep := range append(changes.Delete, changes.UpdateOld...) {
		if p.inZone(ep) {
			delete(p.records, apexZoneEndpointKey(ep))
		}
	}
	for _, ep := range append(changes.Create, changes.UpdateNew...) {
		if p.inZone(ep) {
			p.records[apexZoneEndpointKey(ep)] = ep.DeepCopy()
		}
	}
	return nil
}

func (p *apexZoneProvider) inZone(ep *endpoint.Endpoint) bool {
	zoneID, _ := p.zones.FindZone(ep.DNSName)
	return zoneID != ""
}

func apexZoneEndpointKey(ep *endpoint.Endpoint) string {
	return ep.DNSName + "/" + ep.RecordType + "/" + ep.SetIdentifier
}

func TestTXTRegistryDoesNotManageApexWithOnlyUntypedTXT(t *testing.T) {
	const dnsName = "example.org"
	record := endpoint.NewEndpointWithTTL(dnsName, endpoint.RecordTypeA, 300, "1.2.3.4")
	untypedTXT := endpoint.NewEndpointWithTTL(dnsName, endpoint.RecordTypeTXT, 300, migrationOwnershipTXT)
	p := &apexZoneProvider{
		zones: provider.ZoneIDName{"zone": dnsName},
		records: map[string]*endpoint.Endpoint{
			apexZoneEndpointKey(record):     record,
			apexZoneEndpointKey(untypedTXT): untypedTXT,
		},
	}
	managedRecords := []string{endpoint.RecordTypeA}
	registry, err := newRegistry(p, "", "", "owner", 0, "", managedRecords, nil, false, nil, "")
	require.NoError(t, err)

	for _, target := range []string{"1.2.3.4", "1.2.3.4", "1.2.3.4", "2.2.2.2"} {
		current, err := registry.Records(t.Context())
		require.NoError(t, err)
		require.Len(t, current, 1)
		require.Empty(t, current[0].Labels[endpoint.OwnerLabelKey])
		changes := (&plan.Plan{
			Current:        current,
			Desired:        []*endpoint.Endpoint{endpoint.NewEndpointWithTTL(dnsName, endpoint.RecordTypeA, 300, target)},
			Policies:       []plan.Policy{&plan.SyncPolicy{}},
			ManagedRecords: managedRecords,
			OwnerID:        "owner",
		}).Calculate().Changes
		require.False(t, changes.HasChanges())
	}
	require.Zero(t, p.applyCalls)
	require.Equal(t, record, p.records[apexZoneEndpointKey(record)])
}

func TestTXTRegistrySuppressesRepeatedAliasMigration(t *testing.T) {
	logger := log.StandardLogger()
	previousHooks := logger.ReplaceHooks(make(log.LevelHooks))
	previousLevel := logger.GetLevel()
	t.Cleanup(func() {
		logger.ReplaceHooks(previousHooks)
		logger.SetLevel(previousLevel)
	})
	logger.SetLevel(log.WarnLevel)
	hook := loghook.NewGlobal()

	alias := endpoint.NewEndpointWithTTL("example.org", endpoint.RecordTypeA, 300, "lb.example.net").WithAliasProperty(endpoint.AliasTrue)
	legacy := endpoint.NewEndpointWithTTL("cname-example.org", endpoint.RecordTypeTXT, 300, migrationOwnershipTXT)
	p := &apexZoneProvider{
		// The provider returns the existing cname- TXT but discards the a- TXT.
		zones: provider.ZoneIDName{"zone": "example.org", "legacy-zone": "cname-example.org"},
		records: map[string]*endpoint.Endpoint{
			apexZoneEndpointKey(alias):  alias,
			apexZoneEndpointKey(legacy): legacy,
		},
	}

	managedRecords := []string{endpoint.RecordTypeA}
	registry, err := newRegistry(p, "", "", "owner", 0, "", managedRecords, nil, false, nil, "")
	require.NoError(t, err)

	for i := range 3 {
		current, err := registry.Records(t.Context())
		require.NoError(t, err)
		changes := (&plan.Plan{
			Current:        current,
			Desired:        []*endpoint.Endpoint{alias.DeepCopy()},
			Policies:       []plan.Policy{&plan.SyncPolicy{}},
			ManagedRecords: managedRecords,
			OwnerID:        "owner",
		}).Calculate().Changes
		if i == 0 {
			require.Len(t, changes.UpdateNew, 1)
			require.NoError(t, registry.ApplyChanges(t.Context(), changes))
		} else {
			require.False(t, changes.HasChanges())
		}
	}
	require.Equal(t, 1, p.applyCalls)

	var migrationWarnings []string
	for _, entry := range hook.AllEntries() {
		if entry.Level == log.WarnLevel && strings.Contains(entry.Message, "Suppressing retry of legacy TXT migration") {
			migrationWarnings = append(migrationWarnings, entry.Message)
		}
	}
	require.Len(t, migrationWarnings, 1)
	require.Contains(t, migrationWarnings[0], `"a-example.org" (set identifier "")`)
}

func TestTXTRegistryRetriesAliasMigrationAfterProviderError(t *testing.T) {
	alias := endpoint.NewEndpointWithTTL("www.example.org", endpoint.RecordTypeA, 300, "lb.example.net").WithAliasProperty(endpoint.AliasTrue)
	legacy := endpoint.NewEndpointWithTTL("cname-www.example.org", endpoint.RecordTypeTXT, 300, migrationOwnershipTXT)
	applyErr := errors.New("provider rejected the first migration attempt")
	p := &apexZoneProvider{
		zones: provider.ZoneIDName{"zone": "example.org"},
		records: map[string]*endpoint.Endpoint{
			apexZoneEndpointKey(alias):  alias,
			apexZoneEndpointKey(legacy): legacy,
		},
		firstApplyError: applyErr,
	}
	managedRecords := []string{endpoint.RecordTypeA}
	registry, err := newRegistry(p, "", "", "owner", time.Hour, "", managedRecords, nil, false, nil, "")
	require.NoError(t, err)

	planMigration := func() *plan.Changes {
		t.Helper()
		current, err := registry.Records(t.Context())
		require.NoError(t, err)
		changes := (&plan.Plan{
			Current:        current,
			Desired:        []*endpoint.Endpoint{alias.DeepCopy()},
			Policies:       []plan.Policy{&plan.SyncPolicy{}},
			ManagedRecords: managedRecords,
			OwnerID:        "owner",
		}).Calculate().Changes
		require.Len(t, changes.UpdateOld, 1)
		require.Len(t, changes.UpdateNew, 1)
		return changes
	}

	changes := planMigration()
	require.Equal(t, 1, p.recordsCalls)
	require.NotEmpty(t, registry.recordsCache)
	require.ErrorIs(t, registry.ApplyChanges(t.Context(), changes), applyErr)
	require.Equal(t, 1, p.applyCalls)
	require.Empty(t, registry.migrationTXTUpdates)
	require.Nil(t, registry.recordsCache)

	changes = planMigration()
	require.Equal(t, 2, p.recordsCalls, "retry must read from the provider before the cache expires")
	require.NoError(t, registry.ApplyChanges(t.Context(), changes))
	require.Equal(t, 2, p.applyCalls)
	txtName, ok := registry.txtRecordName(alias)
	require.True(t, ok)
	require.True(t, registry.migrationTXTUpdates.Has(recordKey{dnsName: txtName, setIdentifier: alias.SetIdentifier}))
}

func TestTXTRegistryCompletesNonApexMigration(t *testing.T) {
	record := endpoint.NewEndpointWithTTL("www.example.org", endpoint.RecordTypeA, 300, "lb.example.net").WithSetIdentifier("blue").WithAliasProperty(endpoint.AliasTrue)
	legacy := endpoint.NewEndpointWithTTL("cname-www.example.org", endpoint.RecordTypeTXT, 300, migrationOwnershipTXT).WithSetIdentifier(record.SetIdentifier)
	p := &apexZoneProvider{
		zones: provider.ZoneIDName{"zone": "example.org"},
		records: map[string]*endpoint.Endpoint{
			apexZoneEndpointKey(record): record,
			apexZoneEndpointKey(legacy): legacy,
		},
	}
	managedRecords := []string{endpoint.RecordTypeA}
	registry, err := newRegistry(p, "", "", "owner", 0, "", managedRecords, nil, false, nil, "")
	require.NoError(t, err)

	planSync := func() *plan.Changes {
		t.Helper()
		current, err := registry.Records(t.Context())
		require.NoError(t, err)
		return (&plan.Plan{
			Current:        current,
			Desired:        []*endpoint.Endpoint{record.DeepCopy()},
			Policies:       []plan.Policy{&plan.SyncPolicy{}},
			ManagedRecords: managedRecords,
			OwnerID:        "owner",
		}).Calculate().Changes
	}

	changes := planSync()
	require.Len(t, changes.UpdateNew, 1)
	require.NoError(t, registry.ApplyChanges(t.Context(), changes))
	require.Equal(t, 1, p.applyCalls)
	migrationKey := recordKey{dnsName: "a-www.example.org", setIdentifier: record.SetIdentifier}
	txt := endpoint.NewEndpoint(migrationKey.dnsName, endpoint.RecordTypeTXT).WithSetIdentifier(migrationKey.setIdentifier)
	require.Contains(t, p.records, apexZoneEndpointKey(txt), "the first apply must create the in-zone TXT")
	require.True(t, registry.migrationTXTUpdates.Has(migrationKey))

	for range 2 {
		require.False(t, planSync().HasChanges(), "a completed migration must not force another update")
		require.True(t, registry.existingTXTs.has(migrationKey.dnsName, migrationKey.setIdentifier))
		require.False(t, registry.migrationTXTUpdates.Has(migrationKey), "the provider read must prune a completed migration")
	}
}
