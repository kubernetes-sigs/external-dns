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

package oci

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/goccy/go-yaml"
	"github.com/oracle/oci-go-sdk/v65/common"
	"github.com/oracle/oci-go-sdk/v65/common/auth"
	"github.com/oracle/oci-go-sdk/v65/dns"
	log "github.com/sirupsen/logrus"

	"sigs.k8s.io/external-dns/pkg/apis/externaldns"
	"sigs.k8s.io/external-dns/pkg/version"

	"sigs.k8s.io/external-dns/endpoint"
	"sigs.k8s.io/external-dns/plan"
	"sigs.k8s.io/external-dns/provider"
)

// OCIAuthConfig holds connection parameters for the OCI API.
type OCIAuthConfig struct {
	Region               string `yaml:"region"`
	TenancyID            string `yaml:"tenancy"`
	UserID               string `yaml:"user"`
	PrivateKey           string `yaml:"key"`
	Fingerprint          string `yaml:"fingerprint"`
	Passphrase           string `yaml:"passphrase"`
	UseInstancePrincipal bool   `yaml:"useInstancePrincipal"`
	UseWorkloadIdentity  bool   `yaml:"useWorkloadIdentity"`
}

// OCIConfig holds the configuration for the OCI Provider.
type OCIConfig struct {
	Auth              OCIAuthConfig `yaml:"auth"`
	CompartmentID     string        `yaml:"compartment"`
	ZoneCacheDuration time.Duration
}

// OCIProvider is an implementation of Provider for Oracle Cloud Infrastructure
// (OCI) DNS.
type OCIProvider struct {
	provider.BaseProvider
	client ociDNSClient
	cfg    OCIConfig

	domainFilter *endpoint.DomainFilter
	zoneIDFilter provider.ZoneIDFilter
	zoneScope    string
	zoneCache    *zoneCache
	dryRun       bool
}

// ociDNSClient is the subset of the OCI DNS API required by the OCI Provider.
type ociDNSClient interface {
	ListZones(ctx context.Context, request dns.ListZonesRequest) (response dns.ListZonesResponse, err error)
	GetZone(ctx context.Context, request dns.GetZoneRequest) (response dns.GetZoneResponse, err error)
	GetZoneRecords(ctx context.Context, request dns.GetZoneRecordsRequest) (response dns.GetZoneRecordsResponse, err error)
	PatchZoneRecords(ctx context.Context, request dns.PatchZoneRecordsRequest) (response dns.PatchZoneRecordsResponse, err error)
}

const (
	defaultTTL        = 300
	ociZoneOCIDPrefix = "ocid1.dns-zone."
)

// New creates an OCI provider from the given configuration.
func New(_ context.Context, cfg *externaldns.Config, domainFilter *endpoint.DomainFilter) (provider.Provider, error) {
	var config *OCIConfig
	if cfg.OCIAuthInstancePrincipal {
		if len(cfg.OCICompartmentOCID) == 0 {
			return nil, fmt.Errorf("instance principal authentication requested, but no compartment OCID provided")
		}
		authConfig := OCIAuthConfig{UseInstancePrincipal: true}
		config = &OCIConfig{Auth: authConfig, CompartmentID: cfg.OCICompartmentOCID}
	} else {
		var err error
		if config, err = loadOCIConfig(cfg.OCIConfigFile); err != nil {
			return nil, err
		}
	}
	config.ZoneCacheDuration = cfg.OCIZoneCacheDuration
	return newProvider(*config, domainFilter, provider.NewZoneIDFilter(cfg.ZoneIDFilter), cfg.OCIZoneScope, cfg.DryRun)
}

// loadOCIConfig reads and parses the OCI ExternalDNS config file at the given path.
func loadOCIConfig(path string) (*OCIConfig, error) {
	contents, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading OCI config file %q: %w", path, err)
	}

	cfg := OCIConfig{}
	if err := yaml.Unmarshal(contents, &cfg); err != nil {
		return nil, fmt.Errorf("parsing OCI config file %q: %w", path, err)
	}
	return &cfg, nil
}

// newProvider initializes a new OCI DNS based Provider.
func newProvider(cfg OCIConfig, domainFilter *endpoint.DomainFilter, zoneIDFilter provider.ZoneIDFilter, zoneScope string, dryRun bool) (*OCIProvider, error) {
	var err error
	var configProvider common.ConfigurationProvider
	if cfg.Auth.UseInstancePrincipal && cfg.Auth.UseWorkloadIdentity {
		return nil, errors.New("only one of 'useInstancePrincipal' and 'useWorkloadIdentity' may be enabled for Oracle authentication")
	}
	switch {
	case cfg.Auth.UseWorkloadIdentity:
		// OCI SDK requires specific, dynamic environment variables for workload identity.
		if err := os.Setenv(auth.ResourcePrincipalVersionEnvVar, auth.ResourcePrincipalVersion2_2); err != nil {
			return nil, fmt.Errorf("unable to set OCI SDK environment variable: %s: %w", auth.ResourcePrincipalVersionEnvVar, err)
		}
		if err := os.Setenv(auth.ResourcePrincipalRegionEnvVar, cfg.Auth.Region); err != nil {
			return nil, fmt.Errorf("unable to set OCI SDK environment variable: %s: %w", auth.ResourcePrincipalRegionEnvVar, err)
		}
		configProvider, err = auth.OkeWorkloadIdentityConfigurationProvider()
		if err != nil {
			return nil, fmt.Errorf("error creating OCI workload identity config provider: %w", err)
		}
	case cfg.Auth.UseInstancePrincipal:
		configProvider, err = auth.InstancePrincipalConfigurationProvider()
		if err != nil {
			return nil, fmt.Errorf("error creating OCI instance principal config provider: %w", err)
		}
	default:
		configProvider = common.NewRawConfigurationProvider(
			cfg.Auth.TenancyID,
			cfg.Auth.UserID,
			cfg.Auth.Region,
			cfg.Auth.Fingerprint,
			cfg.Auth.PrivateKey,
			&cfg.Auth.Passphrase,
		)
	}

	client, err := dns.NewDnsClientWithConfigurationProvider(configProvider)
	if err != nil {
		return nil, fmt.Errorf("initializing OCI DNS API client: %w", err)
	}
	client.UserAgent = fmt.Sprintf("%s %s", client.UserAgent, version.UserAgent())

	return &OCIProvider{
		client:       client,
		cfg:          cfg,
		domainFilter: domainFilter,
		zoneIDFilter: zoneIDFilter,
		zoneScope:    zoneScope,
		zoneCache: &zoneCache{
			duration: cfg.ZoneCacheDuration,
		},
		dryRun: dryRun,
	}, nil
}

// Records returns the list of records in a given hosted zone.
func (p *OCIProvider) Records(ctx context.Context) ([]*endpoint.Endpoint, error) {
	zones, err := p.zones(ctx)
	if err != nil {
		return nil, provider.NewSoftErrorf("getting zones: %w", err)
	}

	var endpoints []*endpoint.Endpoint
	for _, zone := range zones {
		var page *string
		for {
			resp, err := p.client.GetZoneRecords(ctx, dns.GetZoneRecordsRequest{
				ZoneNameOrId: zone.Id,
				Page:         page,
				Limit:        common.Int64(100),
			})
			if err != nil {
				return nil, provider.NewSoftErrorf("getting records for zone %q: %w", *zone.Id, err)
			}

			for _, record := range resp.Items {
				if !provider.SupportedRecordType(*record.Rtype) {
					continue
				}
				endpoints = append(endpoints,
					endpoint.NewEndpointWithTTL(
						*record.Domain,
						*record.Rtype,
						endpoint.TTL(*record.Ttl),
						*record.Rdata,
					),
				)
			}

			if page = resp.OpcNextPage; resp.OpcNextPage == nil {
				break
			}
		}
	}

	endpoints = mergeEndpointsMultiTargets(endpoints)

	return endpoints, nil
}

// ApplyChanges applies a given set of changes to a given zone.
func (p *OCIProvider) ApplyChanges(ctx context.Context, changes *plan.Changes) error {
	log.Debugf("Processing changes: %+v", changes)

	var ops []dns.RecordOperation
	ops = append(ops, p.newFilteredRecordOperations(changes.Create, dns.RecordOperationOperationAdd)...)

	ops = append(ops, p.newFilteredRecordOperations(changes.UpdateNew, dns.RecordOperationOperationAdd)...)
	ops = append(ops, p.newFilteredRecordOperations(changes.UpdateOld, dns.RecordOperationOperationRemove)...)

	ops = append(ops, p.newFilteredRecordOperations(changes.Delete, dns.RecordOperationOperationRemove)...)

	if len(ops) == 0 {
		log.Info("All records are already up to date")
		return nil
	}

	zones, err := p.zones(ctx)
	if err != nil {
		return provider.NewSoftErrorf("fetching zones: %w", err)
	}

	// Separate into per-zone change sets to be passed to OCI API.
	opsByZone := operationsByZone(zones, ops)
	for zoneID, ops := range opsByZone {
		log.Infof("Change zone: %q", zoneID)
		for _, op := range ops {
			log.Info(op)
		}
	}

	if p.dryRun {
		return nil
	}

	for zoneID, ops := range opsByZone {
		if _, err := p.client.PatchZoneRecords(ctx, dns.PatchZoneRecordsRequest{
			ZoneNameOrId: &zoneID,
			Items:        ops,
		}); err != nil {
			return provider.NewSoftError(err)
		}
	}

	return nil
}

// Merge Endpoints with the same Name and Type into a single endpoint with multiple Targets.
func mergeEndpointsMultiTargets(endpoints []*endpoint.Endpoint) []*endpoint.Endpoint {
	endpointsByNameType := map[string][]*endpoint.Endpoint{}

	for _, ep := range endpoints {
		key := fmt.Sprintf("%s-%s", ep.DNSName, ep.RecordType)
		endpointsByNameType[key] = append(endpointsByNameType[key], ep)
	}

	// If there were no merges, return endpoints.
	if len(endpointsByNameType) == len(endpoints) {
		return endpoints
	}

	// Otherwise, create a new list of endpoints with the consolidated targets.
	var mergedEndpoints []*endpoint.Endpoint
	for _, ep := range endpointsByNameType {
		dnsName := ep[0].DNSName
		recordType := ep[0].RecordType
		recordTTL := ep[0].RecordTTL

		targets := make([]string, len(ep))
		for i, e := range ep {
			targets[i] = e.Targets[0]
		}

		e := endpoint.NewEndpointWithTTL(dnsName, recordType, recordTTL, targets...)
		mergedEndpoints = append(mergedEndpoints, e)
	}

	return mergedEndpoints
}

// AdjustEndpoints modifies the endpoints as needed by the specific provider
func (p *OCIProvider) AdjustEndpoints(endpoints []*endpoint.Endpoint) ([]*endpoint.Endpoint, error) {
	var adjustedEndpoints []*endpoint.Endpoint
	for _, e := range endpoints {
		// OCI DNS does not support the set-identifier attribute, so we remove it to avoid plan failure
		if e.SetIdentifier != "" {
			log.Warnf("Adjusting endpoint: %v. Ignoring unsupported annotation 'set-identifier': %s", *e, e.SetIdentifier)
			e.SetIdentifier = ""
		}
		adjustedEndpoints = append(adjustedEndpoints, e)
	}
	return adjustedEndpoints, nil
}

func (p *OCIProvider) zones(ctx context.Context) (map[string]dns.ZoneSummary, error) {
	if !p.zoneCache.Expired() {
		log.Debug("Using cached zones list")
		return p.zoneCache.zones, nil
	}
	zones := make(map[string]dns.ZoneSummary)
	log.Debugf("Matching zones against domain filters: %v", p.domainFilter.Filters)
	if p.hasFullZoneIDFilter() {
		if err := p.addZonesByID(ctx, zones); err != nil {
			return nil, err
		}
	} else {
		scopes := []dns.GetZoneScopeEnum{dns.GetZoneScopeEnum(p.zoneScope)}
		// If the zone scope is empty, list all zone types.
		if p.zoneScope == "" {
			scopes = dns.GetGetZoneScopeEnumValues()
		}
		for _, scope := range scopes {
			if err := p.addPaginatedZones(ctx, zones, scope); err != nil {
				return nil, err
			}
		}
	}
	if len(zones) == 0 {
		log.Warnf("No zones in compartment %q match domain filters %v", p.cfg.CompartmentID, p.domainFilter)
	}
	p.zoneCache.Reset(zones)
	return zones, nil
}

// hasFullZoneIDFilter reports whether all configured zone filters are OCI zone OCIDs
func (p *OCIProvider) hasFullZoneIDFilter() bool {
	if !p.zoneIDFilter.IsConfigured() {
		return false
	}

	for _, zoneID := range p.zoneIDFilter.ZoneIDs {
		if !strings.HasPrefix(zoneID, ociZoneOCIDPrefix) {
			return false
		}
	}
	return true
}

func (p *OCIProvider) addPaginatedZones(ctx context.Context, zones map[string]dns.ZoneSummary, scope dns.GetZoneScopeEnum) error {
	var page *string
	// Loop until we have listed all zones.
	for {
		resp, err := p.client.ListZones(ctx, dns.ListZonesRequest{
			CompartmentId: &p.cfg.CompartmentID,
			ZoneType:      dns.ListZonesZoneTypePrimary,
			Scope:         dns.ListZonesScopeEnum(scope),
			Limit:         common.Int64(100),
			Page:          page,
		})
		if err != nil {
			return provider.NewSoftErrorf("listing zones in %s: %w", p.cfg.CompartmentID, err)
		}
		for _, zone := range resp.Items {
			if zone.IsProtected != nil && *zone.IsProtected {
				log.Debugf("Skipping protected zone %q (%q)", *zone.Name, *zone.Id)
				continue
			}
			if p.domainFilter.Match(*zone.Name) && p.zoneIDFilter.Match(*zone.Id) {
				zones[*zone.Id] = zone
				log.Debugf("Matched %q (%q)", *zone.Name, *zone.Id)
			} else {
				log.Debugf("Filtered %q (%q)", *zone.Name, *zone.Id)
			}
		}
		if page = resp.OpcNextPage; resp.OpcNextPage == nil {
			break
		}
	}
	return nil
}

func (p *OCIProvider) addZonesByID(ctx context.Context, zones map[string]dns.ZoneSummary) error {
	seen := make(map[string]struct{}, len(p.zoneIDFilter.ZoneIDs))
	for _, zoneID := range p.zoneIDFilter.ZoneIDs {
		if _, ok := seen[zoneID]; ok {
			continue
		}
		seen[zoneID] = struct{}{}

		// A zone OCID is unique; verify the returned scope rather than relying on
		// the scope query parameter to filter an OCID lookup.
		resp, err := p.client.GetZone(ctx, dns.GetZoneRequest{ZoneNameOrId: &zoneID})
		if err != nil {
			return provider.NewSoftErrorf("getting zone %q: %w", zoneID, err)
		}

		if resp.IsProtected != nil && *resp.IsProtected {
			log.Warnf("Skipping configured zone %q: zone is protected", zoneID)
			continue
		}
		if p.zoneScope != "" && resp.Scope != dns.ScopeEnum(p.zoneScope) {
			log.Warnf("Skipping configured zone %q: scope %q does not match configured scope %q", zoneID, resp.Scope, p.zoneScope)
			continue
		}
		if resp.ZoneType != dns.ZoneZoneTypePrimary {
			log.Warnf("Skipping configured zone %q: zone type %q is not PRIMARY", zoneID, resp.ZoneType)
			continue
		}
		if *resp.CompartmentId != p.cfg.CompartmentID {
			log.Warnf("Skipping configured zone %q: compartment %q does not match configured compartment %q", zoneID, *resp.CompartmentId, p.cfg.CompartmentID)
			continue
		}
		if resp.LifecycleState != dns.ZoneLifecycleStateActive && resp.LifecycleState != dns.ZoneLifecycleStateUpdating {
			log.Warnf("Skipping configured zone %q: lifecycle state %q is neither ACTIVE nor UPDATING", zoneID, resp.LifecycleState)
			continue
		}
		if !p.domainFilter.Match(*resp.Name) {
			log.Warnf("Skipping configured zone %q (%q): name does not match domain filters %v", zoneID, *resp.Name, p.domainFilter.Filters)
			continue
		}

		zones[*resp.Id] = dns.ZoneSummary{Id: resp.Id, Name: resp.Name}
		log.Debugf("Matched %q (%q)", *resp.Name, *resp.Id)
	}
	return nil
}

func (p *OCIProvider) newFilteredRecordOperations(endpoints []*endpoint.Endpoint, opType dns.RecordOperationOperationEnum) []dns.RecordOperation {
	var ops []dns.RecordOperation
	for _, ep := range endpoints {
		if ep == nil {
			continue
		}
		if p.domainFilter.Match(ep.DNSName) {
			for _, t := range ep.Targets {
				singleTargetEp := &endpoint.Endpoint{
					DNSName:          ep.DNSName,
					Targets:          []string{t},
					RecordType:       ep.RecordType,
					RecordTTL:        ep.RecordTTL,
					Labels:           ep.Labels,
					ProviderSpecific: ep.ProviderSpecific,
				}
				ops = append(ops, newRecordOperation(singleTargetEp, opType))
			}
		}
	}
	return ops
}

// newRecordOperation returns a RecordOperation based on a given endpoint.
func newRecordOperation(ep *endpoint.Endpoint, opType dns.RecordOperationOperationEnum) dns.RecordOperation {
	targets := make([]string, len(ep.Targets))
	copy(targets, ep.Targets)
	if endpoint.RequiresTrailingDot(ep.RecordType) {
		targets[0] = provider.EnsureTrailingDot(targets[0])
	}
	rdata := strings.Join(targets, " ")

	ttl := defaultTTL
	if ep.RecordTTL.IsConfigured() {
		ttl = int(ep.RecordTTL)
	}

	return dns.RecordOperation{
		Domain:    &ep.DNSName,
		Rdata:     &rdata,
		Ttl:       &ttl,
		Rtype:     &ep.RecordType,
		Operation: opType,
	}
}

// operationsByZone segments a slice of RecordOperations by their zone.
func operationsByZone(zones map[string]dns.ZoneSummary, ops []dns.RecordOperation) map[string][]dns.RecordOperation {
	changes := make(map[string][]dns.RecordOperation)

	zoneNameIDMapper := provider.ZoneIDName{}
	for _, z := range zones {
		zoneNameIDMapper.Add(*z.Id, *z.Name)
		changes[*z.Id] = []dns.RecordOperation{}
	}

	for _, op := range ops {
		if zoneID, _ := zoneNameIDMapper.FindZone(*op.Domain); zoneID != "" {
			changes[zoneID] = append(changes[zoneID], op)
		} else {
			log.Warnf("No matching zone for record operation %s", op)
		}
	}

	// Remove zones that don't have any changes.
	for zone, ops := range changes {
		if len(ops) == 0 {
			delete(changes, zone)
		}
	}

	return changes
}
