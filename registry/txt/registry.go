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

package txt

import (
	"context"
	b64 "encoding/base64"
	"errors"
	"fmt"
	"maps"
	"strings"
	"time"

	log "github.com/sirupsen/logrus"

	"sigs.k8s.io/external-dns/endpoint"
	"sigs.k8s.io/external-dns/internal/sets"
	"sigs.k8s.io/external-dns/pkg/apis/externaldns"
	"sigs.k8s.io/external-dns/plan"
	"sigs.k8s.io/external-dns/provider"
	"sigs.k8s.io/external-dns/registry"
	"sigs.k8s.io/external-dns/registry/mapper"
)

// TXTRegistry implements registry interface with ownership implemented via associated TXT records
type TXTRegistry struct {
	provider provider.Provider
	ownerID  string // refers to the owner id of the current instance
	mapper   mapper.NameMapper

	// cache the records in memory and update on an interval instead.
	recordsCache            []*endpoint.Endpoint
	recordsCacheRefreshTime time.Time
	cacheInterval           time.Duration

	// optional string to use to replace the asterisk in wildcard entries - without using this,
	// registry TXT records corresponding to wildcard records will be invalid (and rejected by most providers), due to
	// having a '*' appear (not as the first character) - see https://tools.ietf.org/html/rfc1034#section-4.3.3
	wildcardReplacement string

	managedRecordTypes []string
	excludeRecordTypes []string

	// encrypt text records
	txtEncryptEnabled bool
	txtEncryptAESKey  []byte

	// Handle Owner ID migration
	oldOwnerID string

	// existingTXTs is the TXT records that already exist in the zone so that
	// ApplyChanges() can skip re-creating them. See the struct below for details.
	existingTXTs *existingTXTs

	// A provider can accept an update but discard a TXT its domain filter did
	// not rule out. Track accepted attempts until a provider read confirms
	// the TXT exists or the record is gone.
	migrationTXTUpdates sets.Set[recordKey]
	migrationTXTWarned  sets.Set[recordKey]

	// domainFilter is read once per sync in Records(): AWS lists its hosted zones on each GetDomainFilter() call.
	domainFilter endpoint.DomainFilterInterface

	warned onceWarner
}

// onceWarner logs each distinct message once, for warnings that would repeat on every sync.
type onceWarner struct {
	seen sets.Set[string]
}

// existingTXTs maps pre‑existing TXT records to the value they hold at the provider.
// It relies on the fact that Records() is always called **before** ApplyChanges()
// within a single reconciliation cycle.
type existingTXTs struct {
	entries map[recordKey]string
}

type recordKey struct {
	dnsName       string
	setIdentifier string
}

const (
	providerSpecificForceUpdate = "txt/force-update"
)

func newExistingTXTs() *existingTXTs {
	return &existingTXTs{
		entries: map[recordKey]string{},
	}
}

func (im *existingTXTs) add(r *endpoint.Endpoint) {
	var value string
	if len(r.Targets) > 0 {
		value = r.Targets[0]
	}
	im.entries[keyFor(r)] = value
}

// isAbsent returns true when there is no entry for the given name in the store.
// This is intended for the "if absent -> create" pattern.
func (im *existingTXTs) isAbsent(ep *endpoint.Endpoint) bool {
	_, ok := im.entries[keyFor(ep)]
	return !ok
}

func (im *existingTXTs) has(dnsName, setIdentifier string) bool {
	_, ok := im.entries[recordKey{dnsName: dnsName, setIdentifier: setIdentifier}]
	return ok
}

func (im *existingTXTs) storedValue(ep *endpoint.Endpoint) (string, bool) {
	value, ok := im.entries[keyFor(ep)]
	return value, ok && value != ""
}

func (im *existingTXTs) reset() {
	// Reset the existing TXT records for the next reconciliation loop.
	// This is necessary because the existing TXT records are only relevant for the current reconciliation cycle.
	im.entries = map[recordKey]string{}
}

func keyFor(ep *endpoint.Endpoint) recordKey {
	return recordKey{
		dnsName:       ep.DNSName,
		setIdentifier: ep.SetIdentifier,
	}
}

// New creates a TXTRegistry from the given configuration.
func New(cfg *externaldns.Config, p provider.Provider) (registry.Registry, error) {
	return newRegistry(p, cfg.TXTPrefix, cfg.TXTSuffix, cfg.TXTOwnerID,
		cfg.TXTCacheInterval, cfg.TXTWildcardReplacement,
		cfg.ManagedDNSRecordTypes, cfg.ExcludeDNSRecordTypes,
		cfg.TXTEncryptEnabled, []byte(cfg.TXTEncryptAESKey), cfg.TXTOwnerOld)
}

// newRegistry returns a new TXTRegistry object.
func newRegistry(provider provider.Provider, txtPrefix, txtSuffix, ownerID string,
	cacheInterval time.Duration, txtWildcardReplacement string,
	managedRecordTypes, excludeRecordTypes []string,
	txtEncryptEnabled bool, txtEncryptAESKey []byte,
	oldOwnerID string) (*TXTRegistry, error) {
	if ownerID == "" {
		return nil, errors.New("owner id cannot be empty")
	}

	// TODO: encryption logic duplicated in DynamoDB registry; refactor into common utility function.
	if len(txtEncryptAESKey) == 0 {
		txtEncryptAESKey = nil
	} else if len(txtEncryptAESKey) != 32 {
		var err error
		if txtEncryptAESKey, err = b64.StdEncoding.DecodeString(string(txtEncryptAESKey)); err != nil || len(txtEncryptAESKey) != 32 {
			return nil, errors.New("the AES Encryption key must be 32 bytes long, in either plain text or base64-encoded format")
		}
	}

	if txtEncryptEnabled && txtEncryptAESKey == nil {
		return nil, errors.New("the AES Encryption key must be set when TXT record encryption is enabled")
	}

	if len(txtPrefix) > 0 && len(txtSuffix) > 0 {
		return nil, errors.New("txt-prefix and txt-suffix are mutual exclusive")
	}

	return &TXTRegistry{
		provider:            provider,
		ownerID:             ownerID,
		mapper:              mapper.NewAffixNameMapper(txtPrefix, txtSuffix, txtWildcardReplacement),
		cacheInterval:       cacheInterval,
		wildcardReplacement: txtWildcardReplacement,
		managedRecordTypes:  managedRecordTypes,
		excludeRecordTypes:  excludeRecordTypes,
		txtEncryptEnabled:   txtEncryptEnabled,
		txtEncryptAESKey:    txtEncryptAESKey,
		oldOwnerID:          oldOwnerID,
		existingTXTs:        newExistingTXTs(),
		migrationTXTUpdates: sets.New[recordKey](),
		migrationTXTWarned:  sets.New[recordKey](),
		warned:              onceWarner{seen: sets.New[string]()},
	}, nil
}

// GetDomainFilter returns the domain filter of the underlying provider, as read by the last Records() call.
func (im *TXTRegistry) GetDomainFilter() endpoint.DomainFilterInterface {
	if im.domainFilter == nil {
		im.domainFilter = im.provider.GetDomainFilter()
	}
	return im.domainFilter
}

// OwnerID returns the owner identifier used to label records managed by this registry.
func (im *TXTRegistry) OwnerID() string {
	return im.ownerID
}

// Records returns the current records from the registry excluding TXT Records
// If TXT records was created previously to indicate ownership its corresponding value
// will be added to the endpoints Labels map
func (im *TXTRegistry) Records(ctx context.Context) ([]*endpoint.Endpoint, error) {
	im.domainFilter = im.provider.GetDomainFilter()

	// If we have the zones cached AND we have refreshed the cache since the
	// last given interval, then just use the cached results. existingTXTs is left
	// untouched so that it keeps describing the records behind that cache.
	if im.recordsCache != nil && time.Since(im.recordsCacheRefreshTime) < im.cacheInterval {
		log.Debug("Using cached records.")
		return im.recordsCache, nil
	}

	// existingTXTs is only ever added to, so it has to be dropped before the read below repopulates it.
	// A key surviving from an earlier cycle would claim its TXT still
	// exists, and isAbsent would then skip re-creating it.
	im.existingTXTs.reset()

	records, err := im.provider.Records(ctx)
	if err != nil {
		return nil, err
	}

	endpoints := []*endpoint.Endpoint{}

	labelMap := map[endpoint.EndpointKey]endpoint.Labels{}

	for _, record := range records {
		if record.RecordType != endpoint.RecordTypeTXT {
			endpoints = append(endpoints, record)
			continue
		}
		// We simply assume that TXT records for the registry will always have only one target.
		// If there are no targets (e.g for routing policy based records in google), direct targets will be empty
		if len(record.Targets) == 0 {
			log.Errorf("TXT record has no targets %s", record.DNSName)
			continue
		}
		labels, err := endpoint.NewLabelsFromString(record.Targets[0], im.txtEncryptAESKey)
		if errors.Is(err, endpoint.ErrInvalidHeritage) {
			// if no heritage is found or it is invalid
			// case when value of txt record cannot be identified
			// record will not be removed as it will have empty owner
			endpoints = append(endpoints, record)
			continue
		}

		endpointName, recordType := im.mapper.ToEndpointName(record.DNSName)
		key := endpoint.EndpointKey{
			DNSName:       endpointName,
			RecordType:    recordType,
			SetIdentifier: record.SetIdentifier,
		}
		labelMap[key] = labels
		im.existingTXTs.add(record)
	}

	activeMigrations := sets.New[recordKey]()
	for _, ep := range endpoints {
		if ep.Labels == nil {
			ep.Labels = endpoint.NewLabels()
		}
		dnsNameSplit := strings.Split(ep.DNSName, ".")
		// If specified, replace a leading asterisk in the generated txt record name with some other string
		if im.wildcardReplacement != "" && dnsNameSplit[0] == "*" {
			dnsNameSplit[0] = im.wildcardReplacement
		}
		dnsName := strings.Join(dnsNameSplit, ".")
		key := endpoint.EndpointKey{
			DNSName:       dnsName,
			RecordType:    ep.RecordType,
			SetIdentifier: ep.SetIdentifier,
		}

		labels, labelsExist := labelMap[key]

		// A ALIAS records used the legacy "cname-" prefix. Fall back to it so ownership
		// survives migration to "a-", and report the stale record once. See issue #2903.
		if isAliasARecord(ep) {
			legacyKey := key
			legacyKey.RecordType = endpoint.RecordTypeCNAME
			if legacyLabels, ok := labelMap[legacyKey]; ok {
				if !labelsExist {
					labels, labelsExist = legacyLabels, true
				}
				im.warnObsoleteAliasTXT(dnsName)
			}
		}

		// Handle both new and old registry format with the preference for the new one
		if !labelsExist && ep.RecordType != endpoint.RecordTypeAAAA {
			key.RecordType = ""
			labels, labelsExist = labelMap[key]
		}
		if labelsExist {
			maps.Copy(ep.Labels, labels)
		}

		if im.oldOwnerID != "" && im.oldOwnerID != im.ownerID && ep.Labels[endpoint.OwnerLabelKey] == im.oldOwnerID {
			ep.Labels[endpoint.OwnerLabelKey] = im.ownerID
			// The rewrite makes UpdateOld equal UpdateNew; force the update so the TXT gets the new owner.
			ep.WithProviderSpecific(providerSpecificForceUpdate, "true")
		}

		// TODO: remove this migration logic in some future release
		// Handle the migration of TXT records created before the new format (introduced in v0.12.0).
		// The migration is done for the TXT records owned by this instance only.
		if len(im.existingTXTs.entries) > 0 && ep.Labels[endpoint.OwnerLabelKey] == im.ownerID {
			if plan.IsManagedRecord(ep.RecordType, im.managedRecordTypes, im.excludeRecordTypes) {
				// Name only: rendering the value would encrypt every owned record's labels on each call.
				if txtName, ok := im.txtRecordName(ep); ok && !im.existingTXTs.has(txtName, ep.SetIdentifier) {
					migrationKey := recordKey{dnsName: txtName, setIdentifier: ep.SetIdentifier}
					if im.migrationTXTUpdates.Has(migrationKey) {
						activeMigrations.Insert(migrationKey)
						if !im.migrationTXTWarned.Has(migrationKey) {
							log.Warnf("Suppressing retry of legacy TXT migration for %q (set identifier %q): TXT record still missing after provider accepted the update",
								txtName, ep.SetIdentifier)
							im.migrationTXTWarned.Insert(migrationKey)
						}
					} else if !im.txtOutsideZones(ep.DNSName, txtName) {
						ep.WithProviderSpecific(providerSpecificForceUpdate, "true")
					}
				}
			}
		}
	}

	// Only a fresh provider read can confirm migration completion or deletion.
	for key := range im.migrationTXTUpdates {
		if !activeMigrations.Has(key) {
			im.migrationTXTUpdates.Delete(key)
			im.migrationTXTWarned.Delete(key)
		}
	}

	// Update the cache.
	if im.cacheInterval > 0 {
		im.recordsCache = endpoints
		im.recordsCacheRefreshTime = time.Now()
	}

	return endpoints, nil
}

// isAliasARecord reports whether the endpoint is an A ALIAS record (used to recognize the legacy
// "cname-" ownership TXT during migration to the "a-" prefix).
func isAliasARecord(ep *endpoint.Endpoint) bool {
	aliasType := ep.GetAliasProperty()
	return (aliasType == endpoint.AliasTrue || aliasType == endpoint.AliasA) && ep.RecordType == endpoint.RecordTypeA
}

// ApplyChanges updates dns provider with the changes, and updates ownership TXT records accordingly
func (im *TXTRegistry) ApplyChanges(ctx context.Context, changes *plan.Changes) error {
	filteredChanges := &plan.Changes{
		Create:    changes.Create,
		UpdateNew: endpoint.FilterEndpointsByOwnerID(im.ownerID, changes.UpdateNew),
		UpdateOld: endpoint.FilterEndpointsByOwnerID(im.ownerID, changes.UpdateOld),
		Delete:    endpoint.FilterEndpointsByOwnerID(im.ownerID, changes.Delete),
	}

	// Track legacy TXT migrations only after the provider accepts the update.
	// Some providers silently discard a generated TXT outside their hosted zone,
	// while still applying the associated record update.
	// Records marks the old endpoint. Copying ProviderSpecific from the new
	// endpoint when generating its TXT does not carry that marker forward.
	pendingMigrationTXTUpdates := sets.New[recordKey]()
	for _, r := range filteredChanges.UpdateOld {
		forceUpdate, ok := r.GetProviderSpecificProperty(providerSpecificForceUpdate)
		if !ok || forceUpdate != "true" {
			continue
		}
		txtName, ok := im.txtRecordName(r)
		if !ok || im.existingTXTs.has(txtName, r.SetIdentifier) {
			continue
		}
		migrationKey := recordKey{dnsName: txtName, setIdentifier: r.SetIdentifier}
		pendingMigrationTXTUpdates.Insert(migrationKey)
	}

	for _, r := range filteredChanges.Create {
		if r.Labels == nil {
			r.Labels = make(map[string]string)
		}
		r.Labels[endpoint.OwnerLabelKey] = im.ownerID

		txts := im.generateTXTRecordWithFilter(r, im.existingTXTs.isAbsent)
		for _, txt := range txts {
			im.txtOutsideZones(r.DNSName, txt.DNSName)
		}
		filteredChanges.Create = append(filteredChanges.Create, txts...)

		if im.cacheInterval > 0 {
			im.addToCache(r)
		}
	}

	for _, r := range filteredChanges.Delete {
		// !!! After migration to the new TXT registry format we can drop records in old format here!!!
		filteredChanges.Delete = append(filteredChanges.Delete, im.generateTXTRecordForRemoval(r)...)

		if im.cacheInterval > 0 {
			im.removeFromCache(r)
		}
	}

	// make sure TXT records are consistently updated as well
	for _, r := range filteredChanges.UpdateOld {
		filteredChanges.UpdateOld = append(filteredChanges.UpdateOld, im.generateTXTRecordForRemoval(r)...)
		// remove old version of record from cache
		if im.cacheInterval > 0 {
			im.removeFromCache(r)
		}
	}

	// make sure TXT records are consistently updated as well
	for _, r := range filteredChanges.UpdateNew {
		filteredChanges.UpdateNew = append(filteredChanges.UpdateNew, im.generateTXTRecord(r)...)
		// add new version of record to cache
		if im.cacheInterval > 0 {
			im.addToCache(r)
		}
	}

	if err := im.provider.ApplyChanges(ctx, filteredChanges); err != nil {
		if len(pendingMigrationTXTUpdates) > 0 {
			// The cache was updated optimistically above. Force a provider read on
			// retry so a failed migration is not mistaken for a completed one.
			im.recordsCache = nil
		}
		return err
	}
	if im.migrationTXTUpdates == nil && len(pendingMigrationTXTUpdates) > 0 {
		im.migrationTXTUpdates = sets.New[recordKey]()
	}
	for migrationKey := range pendingMigrationTXTUpdates {
		im.migrationTXTUpdates.Insert(migrationKey)
	}
	return nil
}

// AdjustEndpoints modifies the endpoints as needed by the specific provider
func (im *TXTRegistry) AdjustEndpoints(endpoints []*endpoint.Endpoint) ([]*endpoint.Endpoint, error) {
	return im.provider.AdjustEndpoints(endpoints)
}

func (w onceWarner) warnf(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	if w.seen.Has(msg) {
		return
	}
	w.seen.Insert(msg)
	log.Warn(msg)
}

// txtOutsideZones reports, and warns once, when the provider keeps dnsName but drops its ownership TXT txtName.
// Typical case: a zone apex with the default TXT prefix.
func (im *TXTRegistry) txtOutsideZones(dnsName, txtName string) bool {
	zones := im.GetDomainFilter()
	if !zones.Match(dnsName) || zones.Match(txtName) {
		return false
	}
	im.warned.warnf("Ownership TXT record %q for %q is outside the provider zones, so the provider cannot create it. "+
		"For a zone apex, use a --txt-prefix with %%{record_type} that ends with a dot.", txtName, dnsName)
	return true
}

// warnObsoleteAliasTXT logs, once per record, that a legacy "cname-" alias TXT can be removed.
func (im *TXTRegistry) warnObsoleteAliasTXT(dnsName string) {
	legacyName := im.mapper.ToTXTName(dnsName, endpoint.RecordTypeCNAME)
	im.warned.warnf("Obsolete legacy TXT record %q for A ALIAS %q can be removed; now using %q (see scripts/aws-cleanup-legacy-txt-records.py).",
		legacyName, dnsName, im.mapper.ToTXTName(dnsName, endpoint.RecordTypeA))
}

// generateTXTRecord generates the ownership TXT record of r.
func (im *TXTRegistry) generateTXTRecord(r *endpoint.Endpoint) []*endpoint.Endpoint {
	return im.generateTXTRecordWithFilter(r, func(_ *endpoint.Endpoint) bool { return true })
}

// txtRecordName returns the name of r's ownership TXT record without rendering its value.
// ok is false if a label of the name is longer than 63 characters.
func (im *TXTRegistry) txtRecordName(r *endpoint.Endpoint) (string, bool) {
	// Key the TXT record on the endpoint's actual record type (e.g. "a-" for A ALIAS records).
	name := strings.TrimSuffix(im.mapper.ToTXTName(r.DNSName, r.RecordType), ".")
	return name, endpoint.OverlongDNSLabel(name) == ""
}

func (im *TXTRegistry) generateTXTRecordWithFilter(r *endpoint.Endpoint, filter func(*endpoint.Endpoint) bool) []*endpoint.Endpoint {
	endpoints := make([]*endpoint.Endpoint, 0)

	name, ok := im.txtRecordName(r)
	if !ok {
		log.Errorf("Cannot create ownership TXT record for %s: a label of %q is longer than 63 characters", r.DNSName, name)
		return endpoints
	}

	txtNew := endpoint.NewEndpoint(name, endpoint.RecordTypeTXT, r.Labels.Serialize(true, im.txtEncryptEnabled, im.txtEncryptAESKey))
	txtNew.WithSetIdentifier(r.SetIdentifier)
	txtNew.Labels[endpoint.OwnedRecordLabelKey] = r.DNSName
	txtNew.ProviderSpecific = r.ProviderSpecific
	if filter(txtNew) {
		endpoints = append(endpoints, txtNew)
	}
	return endpoints
}

// generateTXTRecordForRemoval builds the TXT records to delete alongside an endpoint, preferring
// the value read from the provider over a regenerated one, as deletes match by value.
// With gzip output, a regenerated one can differ between two Go standard library implementations.
func (im *TXTRegistry) generateTXTRecordForRemoval(r *endpoint.Endpoint) []*endpoint.Endpoint {
	txts := im.generateTXTRecord(r)
	for _, txt := range txts {
		stored, ok := im.existingTXTs.storedValue(txt)
		if !ok {
			// Records() saw no TXT under this name; keep the generated value.
			continue
		}
		txt.Targets = endpoint.Targets{stored}
	}
	return txts
}

func (im *TXTRegistry) addToCache(ep *endpoint.Endpoint) {
	if im.recordsCache != nil {
		im.recordsCache = append(im.recordsCache, ep)
	}
}

func (im *TXTRegistry) removeFromCache(ep *endpoint.Endpoint) {
	if im.recordsCache == nil || ep == nil {
		return
	}

	for i, e := range im.recordsCache {
		if e.DNSName == ep.DNSName && e.RecordType == ep.RecordType && e.SetIdentifier == ep.SetIdentifier && e.Targets.Same(ep.Targets) {
			// We found a match delete the endpoint from the cache.
			im.recordsCache = append(im.recordsCache[:i], im.recordsCache[i+1:]...)
			return
		}
	}
}
