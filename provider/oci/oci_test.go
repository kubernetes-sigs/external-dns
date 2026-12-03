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
	"net/http"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/oracle/oci-go-sdk/v65/common"
	"github.com/oracle/oci-go-sdk/v65/dns"
	"github.com/stretchr/testify/require"

	"sigs.k8s.io/external-dns/endpoint"
	"sigs.k8s.io/external-dns/pkg/version"
	"sigs.k8s.io/external-dns/plan"
	"sigs.k8s.io/external-dns/provider"
)

type mockOCIDNSClient struct {
	listZonesCalls           int
	listZonesRequests        []dns.ListZonesRequest
	getZoneCalls             int
	getZoneRequests          []dns.GetZoneRequest
	getZoneErrors            map[string]error
	getZoneResponses         map[string]dns.GetZoneResponse
	patchZoneRecordsRequests []dns.PatchZoneRecordsRequest
}

type mockOCIServiceError struct {
	statusCode int
	code       string
}

type mutableMockOCIDNSClient struct {
	zones   map[string]dns.ZoneSummary
	records map[string]map[string]dns.Record
}

var (
	compartmentID             = "ocid1.compartment.oc1..aaaaaaaaujjg4lf3v6uaqeml7xfk7stzvrxeweaeyolhh75exuoqxpqjb4qq"
	zoneIdQux                 = "ocid1.dns-zone.oc1..123456ef0bfbb5c251b9713fd7bf8959"
	zoneNameQux               = "qux.com"
	testPrivateZoneSummaryQux = dns.ZoneSummary{
		Id:   &zoneIdQux,
		Name: &zoneNameQux,
	}
	zoneIdBaz                 = "ocid1.dns-zone.oc1..789012ef0bfbb5c251b9713fd7bf8959"
	zoneNameBaz               = "baz.com"
	testPrivateZoneSummaryBaz = dns.ZoneSummary{
		Id:   &zoneIdBaz,
		Name: &zoneNameBaz,
	}
	testGlobalZoneSummaryFoo = dns.ZoneSummary{
		Id:   new("ocid1.dns-zone.oc1..e1e042ef0bfbb5c251b9713fd7bf8959"),
		Name: new("foo.com"),
	}
	testGlobalZoneSummaryBar = dns.ZoneSummary{
		Id:   new("ocid1.dns-zone.oc1..502aeddba262b92fd13ed7874f6f1404"),
		Name: new("bar.com"),
	}
)

func (e mockOCIServiceError) Error() string {
	return e.code
}

func (e mockOCIServiceError) GetHTTPStatusCode() int {
	return e.statusCode
}

func (e mockOCIServiceError) GetMessage() string {
	return e.code
}

func (e mockOCIServiceError) GetCode() string {
	return e.code
}

func (e mockOCIServiceError) GetOpcRequestID() string {
	return ""
}

func buildZoneResponseItems(scope dns.ListZonesScopeEnum, privateZones, globalZones []dns.ZoneSummary) []dns.ZoneSummary {
	switch string(scope) {
	case "PRIVATE":
		return privateZones
	case "GLOBAL":
		return globalZones
	default:
		return append(privateZones, globalZones...)
	}
}

func (c *mockOCIDNSClient) ListZones(_ context.Context, request dns.ListZonesRequest) (dns.ListZonesResponse, error) {
	c.listZonesCalls++
	c.listZonesRequests = append(c.listZonesRequests, request)
	if request.Page == nil || *request.Page == "0" {
		return dns.ListZonesResponse{
			Items:       buildZoneResponseItems(request.Scope, []dns.ZoneSummary{testPrivateZoneSummaryBaz}, []dns.ZoneSummary{testGlobalZoneSummaryFoo}),
			OpcNextPage: new("1"),
		}, nil
	}
	return dns.ListZonesResponse{
		Items: buildZoneResponseItems(request.Scope, []dns.ZoneSummary{testPrivateZoneSummaryQux}, []dns.ZoneSummary{testGlobalZoneSummaryBar}),
	}, nil
}

func (c *mockOCIDNSClient) GetZoneRecords(_ context.Context, request dns.GetZoneRecordsRequest) (dns.GetZoneRecordsResponse, error) {
	var response dns.GetZoneRecordsResponse
	var err error
	if request.ZoneNameOrId == nil {
		return response, err
	}

	switch *request.ZoneNameOrId {
	case "ocid1.dns-zone.oc1..e1e042ef0bfbb5c251b9713fd7bf8959":
		if request.Page == nil || *request.Page == "0" {
			response.Items = []dns.Record{{
				Domain: new("foo.foo.com"),
				Rdata:  new("127.0.0.1"),
				Rtype:  common.String(endpoint.RecordTypeA),
				Ttl:    new(defaultTTL),
			}, {
				Domain: new("foo.foo.com"),
				Rdata:  new("heritage=external-dns,external-dns/owner=default,external-dns/resource=service/default/my-svc"),
				Rtype:  common.String(endpoint.RecordTypeTXT),
				Ttl:    new(defaultTTL),
			}}
			response.OpcNextPage = new("1")
		} else {
			response.Items = []dns.Record{{
				Domain: new("bar.foo.com"),
				Rdata:  new("bar.com."),
				Rtype:  common.String(endpoint.RecordTypeCNAME),
				Ttl:    new(defaultTTL),
			}}
		}
	case "ocid1.dns-zone.oc1..502aeddba262b92fd13ed7874f6f1404":
		if request.Page == nil || *request.Page == "0" {
			response.Items = []dns.Record{{
				Domain: new("foo.bar.com"),
				Rdata:  new("127.0.0.1"),
				Rtype:  common.String(endpoint.RecordTypeA),
				Ttl:    new(defaultTTL),
			}}
		}
	}
	return response, err
}

func (c *mockOCIDNSClient) PatchZoneRecords(_ context.Context, request dns.PatchZoneRecordsRequest) (dns.PatchZoneRecordsResponse, error) {
	c.patchZoneRecordsRequests = append(c.patchZoneRecordsRequests, request)
	return dns.PatchZoneRecordsResponse{}, nil
}

// newOCIProvider creates an OCI provider with API calls mocked out.
func newOCIProvider(client ociDNSClient, domainFilter *endpoint.DomainFilter, zoneIDFilter provider.ZoneIDFilter, zoneScope string, dryRun bool) *OCIProvider {
	return &OCIProvider{
		client: client,
		cfg: OCIConfig{
			CompartmentID: compartmentID,
		},
		domainFilter: domainFilter,
		zoneIDFilter: zoneIDFilter,
		zoneScope:    zoneScope,
		zoneCache: &zoneCache{
			duration: 0 * time.Second,
		},
		dryRun: dryRun,
	}
}

func (c *mockOCIDNSClient) GetZone(_ context.Context, request dns.GetZoneRequest) (dns.GetZoneResponse, error) {
	c.getZoneCalls++
	c.getZoneRequests = append(c.getZoneRequests, request)
	if request.ZoneNameOrId == nil {
		return dns.GetZoneResponse{}, errors.New("no name or id")
	}
	if err := c.getZoneErrors[*request.ZoneNameOrId]; err != nil {
		return dns.GetZoneResponse{}, err
	}
	if response, ok := c.getZoneResponses[*request.ZoneNameOrId]; ok {
		return response, nil
	}

	var summary dns.ZoneSummary
	var scope dns.ScopeEnum
	switch *request.ZoneNameOrId {
	case zoneIdBaz:
		summary = testPrivateZoneSummaryBaz
		scope = dns.ScopePrivate
	case zoneIdQux:
		summary = testPrivateZoneSummaryQux
		scope = dns.ScopePrivate
	case *testGlobalZoneSummaryFoo.Id:
		summary = testGlobalZoneSummaryFoo
		scope = dns.ScopeGlobal
	case *testGlobalZoneSummaryBar.Id:
		summary = testGlobalZoneSummaryBar
		scope = dns.ScopeGlobal
	default:
		return dns.GetZoneResponse{}, fmt.Errorf("zone %q not found", *request.ZoneNameOrId)
	}

	var response dns.GetZoneResponse
	response.Zone = dns.Zone{
		Id:             summary.Id,
		Name:           summary.Name,
		Scope:          scope,
		ZoneType:       dns.ZoneZoneTypePrimary,
		CompartmentId:  new(compartmentID),
		LifecycleState: dns.ZoneLifecycleStateActive,
	}
	return response, nil
}

func validateOCIZones(t *testing.T, actual, expected map[string]dns.ZoneSummary) {
	require.Len(t, actual, len(expected))

	for k, a := range actual {
		e, ok := expected[k]
		require.True(t, ok, "unexpected zone %q (%q)", *a.Name, *a.Id)
		require.Equal(t, e, a)
	}
}

func TestNewOCIProvider(t *testing.T) {
	testCases := map[string]struct {
		config OCIConfig
		err    error
	}{
		"valid": {
			config: OCIConfig{
				Auth: OCIAuthConfig{
					TenancyID:   "ocid1.tenancy.oc1..aaaaaaaaxf3fuazosc6xng7l75rj6uist5jb6ken64t3qltimxnkymddqbma",
					UserID:      "ocid1.user.oc1..aaaaaaaahx2vpvm4of5nqq3t274ike7ygyk2aexvokk3gyv4eyumzqajcrvq",
					Region:      "us-ashburn-1",
					Fingerprint: "48:ba:d4:21:63:53:db:10:65:20:d4:09:ce:01:f5:97",
					PrivateKey: `-----BEGIN RSA PRIVATE KEY-----
MIIEowIBAAKCAQEAv2JspZyO14kqcO/X4iz3ZdcyAf1GQJqYsBb6wyrlU0PB9Fee
H23/HLtMSqeqo+2KQHmdV1OHFQ/S6tx7zcBaby/+2b+z3/gJO4PGxohe2812AJ/J
W8Fp/4EnwbaRqDhoLN7ms0/e566zE3z40kCSW0NAIzv/F+0nNaka1xrypBqzvaNm
N49dAGvqWRpzFFUb8CbvKmgE6c/H4a2zVNW3G7/K6Og4HQGeEP3NKSVvi0BiQlvd
tVJTg7084kKcrngsS2N3qI3pzsr5wgpzPPefuPHWRKokZ20kpu8tXdFt+mAC2NHh
eWbtY3jsR6JFaXCyZLMXInwDvRgdP0T5+uh8WwIDAQABAoIBAG0rr94omDLKw7L4
naUfEWC+iIAqAdEIXuDTuudpqLb+h7zh3gj/re6tyK8tRWGNNrfgp6gQtZWGGUJv
0w9jEjMqpa2AdRLlYh7Y5KKLV9D6Or3QaAQ3KEffXNZbVmsnAgXWgLL4dKakOPJ8
71LAEryMeCGhL7puRVeOxwi9Dnwc4pcloimdggw/uwVHMK9eY5ylyt5ziiiWfhAo
cnNJNPHRSTqSiCoEhk/8BLZT5gxf1YX0hVSEdQh2WNyxmPmVSC9uuzKOqcEBfHf5
hmLnsUET1REM9IxCLqC9ebW263lIO/KdGiCu+YgIdwIi3wrLhaKXAZQmp4oMvWlE
n5eYlcECgYEA5AhctPWCQBCJhcD39pSWgnSq1O9bt8yQi2P2stqlxKV9ZBepCK49
OT42OYPUgWn7/y//6/LLzsPY58VTDHF3xZN1qu+fU0IM22D3Jqc19pnfVEb6TXSc
0jJIiaYCWTdqRQ4p2DuDcI+EzRB+V1Z7tFWxshZWXwNvtMXNoYPOYaUCgYEA1ttn
R3pCuGYJ5XbBwPzD5J+hvdZ6TQf8oTDraUBPxjtFOr7ea42T6KeYRFvnK2AQDnKL
Mw3I55lNO4I2W9gahUFG28dhxEuxeyvXGqXEJvPCUYePstab/BkUrm7/jkS3CLcJ
dlRXjqOfGwi5+NPUZMoOkZ54ZR4ZpdhIAeEpBf8CgYEAyMyMRlVCowNs9jkcoSfq
+Wme3O8BhvI9/mDCZnCfNHC94Bvtn1U/WF7uBOuPf35Ch05PQAiHa8WOBVn/bZ+l
ZngZT7K+S+SHyc6zFHh9zm9k96Og2f/r8DSTJ5Ll0oY3sCNuuZh+f+oBeUoi1umy
+PPVDAsbd4NhJIBiOO4GGHkCgYA1p4i9Es0Cm4ixItzzwqtwtmR/scXM4se1wS+o
kwTY7gg1yWBl328mVGPz/jdWX6Di2rvkPfcDzwa4a6YDfY3x5QE69Sl3CagCqEoJ
P4giahEGpyG9eVZuuBywCswKzSIgLQVR5XIQDtA2whEfEFcj7EmDF93c8o1ZGw+w
WHgUJQKBgEXr0HgxGG+v8bsXdrJ87Avx/nuA2rrFfECDPa4zuPkEK+cSFibdAq/H
u6OIV+z59AD2s84gxR+KLzEDfQAqBt7cVA5ZH6hrO+bkCtK9ycLL+koOuB+1EV+Y
hKRtDhmSdWBo3tJK12RrAe4t7CUe8gMgTvU7ExlcA3xQkseFPx9K
-----END RSA PRIVATE KEY-----
`,
				},
			},
		},
		"invalid": {
			config: OCIConfig{
				Auth: OCIAuthConfig{
					TenancyID:   "ocid1.tenancy.oc1..aaaaaaaaxf3fuazosc6xng7l75rj6uist5jb6ken64t3qltimxnkymddqbma",
					UserID:      "ocid1.user.oc1..aaaaaaaahx2vpvm4of5nqq3t274ike7ygyk2aexvokk3gyv4eyumzqajcrvq",
					Region:      "us-ashburn-1",
					Fingerprint: "48:ba:d4:21:63:53:db:10:65:20:d4:09:ce:01:f5:97",
					PrivateKey: `-----BEGIN RSA PRIVATE KEY-----
`,
				},
			},
			err: errors.New("initializing OCI DNS API client: can not create client, bad configuration: PEM data was not found in buffer"),
		},
		"invalid-auth-methods": {
			config: OCIConfig{
				Auth: OCIAuthConfig{
					Region:               "us-ashburn-1",
					UseInstancePrincipal: true,
					UseWorkloadIdentity:  true,
				},
			},
			err: errors.New("only one of 'useInstancePrincipal' and 'useWorkloadIdentity' may be enabled for Oracle authentication"),
		},
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			provider, err := newProvider(
				tc.config,
				endpoint.NewDomainFilter([]string{"com"}),
				provider.NewZoneIDFilter([]string{""}),
				string(dns.GetZoneScopeGlobal),
				false,
			)
			if err == nil {
				require.NoError(t, err)
				client, ok := provider.client.(dns.DnsClient)
				require.True(t, ok)
				require.Contains(t, client.UserAgent, "Oracle-GoSDK/")
				require.True(t, strings.HasSuffix(client.UserAgent, version.UserAgent()))
			} else {
				// have to use prefix testing because the expected instance-principal error strings vary after a known prefix
				require.Truef(t, strings.HasPrefix(err.Error(), tc.err.Error()), "observed: %s", err.Error())
			}
		})
	}
}

func TestOCIZones(t *testing.T) {
	fooZoneId := "ocid1.dns-zone.oc1..e1e042ef0bfbb5c251b9713fd7bf8959"
	barZoneId := "ocid1.dns-zone.oc1..502aeddba262b92fd13ed7874f6f1404"
	testCases := []struct {
		name         string
		domainFilter *endpoint.DomainFilter
		zoneIDFilter provider.ZoneIDFilter
		zoneScope    string
		expected     map[string]dns.ZoneSummary
	}{
		{
			name:         "AllZones",
			domainFilter: endpoint.NewDomainFilter([]string{"com"}),
			zoneIDFilter: provider.NewZoneIDFilter([]string{""}),
			zoneScope:    "",
			expected: map[string]dns.ZoneSummary{
				fooZoneId: testGlobalZoneSummaryFoo,
				barZoneId: testGlobalZoneSummaryBar,
				zoneIdBaz: testPrivateZoneSummaryBaz,
				zoneIdQux: testPrivateZoneSummaryQux,
			},
		},
		{
			name:         "Privatezones",
			domainFilter: endpoint.NewDomainFilter([]string{"com"}),
			zoneIDFilter: provider.NewZoneIDFilter([]string{""}),
			zoneScope:    "PRIVATE",
			expected: map[string]dns.ZoneSummary{
				zoneIdBaz: testPrivateZoneSummaryBaz,
				zoneIdQux: testPrivateZoneSummaryQux,
			},
		},
		{
			name:         "DomainFilter_com",
			domainFilter: endpoint.NewDomainFilter([]string{"com"}),
			zoneIDFilter: provider.NewZoneIDFilter([]string{""}),
			zoneScope:    "GLOBAL",
			expected: map[string]dns.ZoneSummary{
				fooZoneId: testGlobalZoneSummaryFoo,
				barZoneId: testGlobalZoneSummaryBar,
			},
		},
		{
			name:         "DomainFilter_foo.com",
			domainFilter: endpoint.NewDomainFilter([]string{"foo.com"}),
			zoneIDFilter: provider.NewZoneIDFilter([]string{""}),
			zoneScope:    "GLOBAL",
			expected: map[string]dns.ZoneSummary{
				fooZoneId: {
					Id:   new(fooZoneId),
					Name: new("foo.com"),
				},
			},
		},
		{
			name:         "ZoneIDFilter_ocid1.dns-zone.oc1..e1e042ef0bfbb5c251b9713fd7bf8959",
			domainFilter: endpoint.NewDomainFilter([]string{""}),
			zoneIDFilter: provider.NewZoneIDFilter([]string{"ocid1.dns-zone.oc1..e1e042ef0bfbb5c251b9713fd7bf8959"}),
			zoneScope:    "GLOBAL",
			expected: map[string]dns.ZoneSummary{
				fooZoneId: {
					Id:   new(fooZoneId),
					Name: new("foo.com"),
				},
			},
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			provider := newOCIProvider(&mockOCIDNSClient{}, tc.domainFilter, tc.zoneIDFilter, tc.zoneScope, false)
			zones, err := provider.zones(t.Context())
			require.NoError(t, err)
			validateOCIZones(t, zones, tc.expected)
		})
	}
}

func TestOCIZonesProtection(t *testing.T) {
	for _, lookup := range []string{"list", "by ID"} {
		t.Run(lookup, func(t *testing.T) {
			for _, tc := range []struct {
				name        string
				isProtected *bool
				wantZone    bool
			}{
				{name: "protected", isProtected: new(true)},
				{name: "unprotected", isProtected: new(false), wantZone: true},
				{name: "unspecified", wantZone: true},
			} {
				t.Run(tc.name, func(t *testing.T) {
					zone := testGlobalZoneSummaryFoo
					zone.IsProtected = tc.isProtected
					client := newMutableMockOCIDNSClient([]dns.ZoneSummary{zone, testGlobalZoneSummaryBar}, nil)
					var zoneIDs []string
					if lookup == "by ID" {
						zoneIDs = []string{*zone.Id, *testGlobalZoneSummaryBar.Id}
					}
					ociProvider := newOCIProvider(client, endpoint.NewDomainFilter(nil), provider.NewZoneIDFilter(zoneIDs), "GLOBAL", false)

					zones, err := ociProvider.zones(t.Context())

					require.NoError(t, err)
					require.Contains(t, zones, *testGlobalZoneSummaryBar.Id)
					if tc.wantZone {
						require.Contains(t, zones, *zone.Id)
						require.Len(t, zones, 2)
					} else {
						require.NotContains(t, zones, *zone.Id)
						require.Len(t, zones, 1)
					}
				})
			}
		})
	}
}

func TestOCIZonesWithFullZoneIDFiltersUsesGetZone(t *testing.T) {
	client := &mockOCIDNSClient{}
	ociProvider := newOCIProvider(
		client,
		endpoint.NewDomainFilter([]string{"baz.com"}),
		provider.NewZoneIDFilter([]string{zoneIdBaz, zoneIdQux}),
		"PRIVATE",
		false,
	)

	zones, err := ociProvider.zones(t.Context())

	require.NoError(t, err)
	validateOCIZones(t, zones, map[string]dns.ZoneSummary{zoneIdBaz: testPrivateZoneSummaryBaz})
	require.Zero(t, client.listZonesCalls)
	require.Equal(t, 2, client.getZoneCalls)
	for _, request := range client.getZoneRequests {
		require.Empty(t, request.Scope)
	}
}

func TestOCIZonesWithFullZoneIDFiltersReturnsSoftErrorOnNotFoundZone(t *testing.T) {
	client := &mockOCIDNSClient{
		getZoneErrors: map[string]error{
			zoneIdQux: mockOCIServiceError{
				statusCode: http.StatusNotFound,
				code:       "NotAuthorizedOrNotFound",
			},
		},
	}
	ociProvider := newOCIProvider(
		client,
		endpoint.NewDomainFilter([]string{"com"}),
		provider.NewZoneIDFilter([]string{zoneIdBaz, zoneIdQux}),
		"PRIVATE",
		false,
	)

	zones, err := ociProvider.zones(t.Context())

	require.Nil(t, zones)
	require.ErrorIs(t, err, provider.SoftError)
	require.ErrorContains(t, err, zoneIdQux)
	require.Zero(t, client.listZonesCalls)
	require.Equal(t, 2, client.getZoneCalls)
}

func TestOCIZonesWithFullZoneIDFiltersDeduplicatesZoneIDs(t *testing.T) {
	client := &mockOCIDNSClient{}
	ociProvider := newOCIProvider(
		client,
		endpoint.NewDomainFilter([]string{"com"}),
		provider.NewZoneIDFilter([]string{zoneIdBaz, zoneIdBaz, zoneIdQux, zoneIdBaz}),
		"PRIVATE",
		false,
	)

	zones, err := ociProvider.zones(t.Context())

	require.NoError(t, err)
	validateOCIZones(t, zones, map[string]dns.ZoneSummary{
		zoneIdBaz: testPrivateZoneSummaryBaz,
		zoneIdQux: testPrivateZoneSummaryQux,
	})
	require.Zero(t, client.listZonesCalls)
	require.Equal(t, 2, client.getZoneCalls)
	require.Equal(t, zoneIdBaz, *client.getZoneRequests[0].ZoneNameOrId)
	require.Equal(t, zoneIdQux, *client.getZoneRequests[1].ZoneNameOrId)
}

func TestOCIZonesWithFullZoneIDFiltersRejectsUnexpectedZones(t *testing.T) {
	testCases := []struct {
		name         string
		zoneScope    string
		domainFilter []string
		modifyZone   func(*dns.GetZoneResponse)
	}{
		{
			name:         "wrong scope",
			zoneScope:    "PRIVATE",
			domainFilter: []string{"com"},
			modifyZone:   func(zone *dns.GetZoneResponse) { zone.Scope = dns.ScopeGlobal },
		},
		{
			name:         "secondary zone",
			zoneScope:    "PRIVATE",
			domainFilter: []string{"com"},
			modifyZone:   func(zone *dns.GetZoneResponse) { zone.ZoneType = dns.ZoneZoneTypeSecondary },
		},
		{
			name:         "wrong compartment",
			zoneScope:    "PRIVATE",
			domainFilter: []string{"com"},
			modifyZone:   func(zone *dns.GetZoneResponse) { zone.CompartmentId = new("another-compartment") },
		},
		{
			name:         "deleted zone",
			zoneScope:    "PRIVATE",
			domainFilter: []string{"com"},
			modifyZone:   func(zone *dns.GetZoneResponse) { zone.LifecycleState = dns.ZoneLifecycleStateDeleted },
		},
		{
			name:         "domain filter mismatch",
			zoneScope:    "PRIVATE",
			domainFilter: []string{"foo.com"},
			modifyZone:   func(_ *dns.GetZoneResponse) {},
		},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			var zone dns.GetZoneResponse
			zone.Zone = dns.Zone{
				Id:             &zoneIdBaz,
				Name:           &zoneNameBaz,
				Scope:          dns.ScopePrivate,
				ZoneType:       dns.ZoneZoneTypePrimary,
				CompartmentId:  &compartmentID,
				LifecycleState: dns.ZoneLifecycleStateActive,
			}
			testCase.modifyZone(&zone)
			client := &mockOCIDNSClient{
				getZoneResponses: map[string]dns.GetZoneResponse{zoneIdBaz: zone},
			}
			ociProvider := newOCIProvider(
				client,
				endpoint.NewDomainFilter(testCase.domainFilter),
				provider.NewZoneIDFilter([]string{zoneIdBaz}),
				testCase.zoneScope,
				false,
			)

			zones, err := ociProvider.zones(t.Context())

			require.NoError(t, err)
			require.Empty(t, zones)
			require.Zero(t, client.listZonesCalls)
			require.Equal(t, 1, client.getZoneCalls)
		})
	}
}

func TestOCIZonesWithFullZoneIDFiltersReturnsSoftError(t *testing.T) {
	client := &mockOCIDNSClient{
		getZoneErrors: map[string]error{
			zoneIdQux: errors.New("request timed out"),
		},
	}
	ociProvider := newOCIProvider(
		client,
		endpoint.NewDomainFilter([]string{"com"}),
		provider.NewZoneIDFilter([]string{zoneIdBaz, zoneIdQux}),
		"PRIVATE",
		false,
	)

	zones, err := ociProvider.zones(t.Context())

	require.Nil(t, zones)
	require.ErrorIs(t, err, provider.SoftError)
	require.ErrorContains(t, err, zoneIdQux)
	require.Zero(t, client.listZonesCalls)
	require.Equal(t, 2, client.getZoneCalls)
}

func TestOCIZonesWithSuffixZoneIDFilterUsesListZones(t *testing.T) {
	client := &mockOCIDNSClient{}
	ociProvider := newOCIProvider(
		client,
		endpoint.NewDomainFilter([]string{""}),
		provider.NewZoneIDFilter([]string{"e1e042ef0bfbb5c251b9713fd7bf8959"}),
		"GLOBAL",
		false,
	)

	zones, err := ociProvider.zones(t.Context())

	require.NoError(t, err)
	validateOCIZones(t, zones, map[string]dns.ZoneSummary{*testGlobalZoneSummaryFoo.Id: testGlobalZoneSummaryFoo})
	require.Equal(t, 2, client.listZonesCalls)
	require.Len(t, client.listZonesRequests, 2)
	firstRequest := client.listZonesRequests[0]
	require.Nil(t, firstRequest.Page)
	require.NotNil(t, firstRequest.Limit)
	require.Equal(t, int64(100), *firstRequest.Limit)
	require.Zero(t, client.getZoneCalls)
}

func TestOCIRecords(t *testing.T) {
	testCases := []struct {
		name         string
		domainFilter *endpoint.DomainFilter
		zoneIDFilter provider.ZoneIDFilter
		expected     []*endpoint.Endpoint
	}{
		{
			name:         "unfiltered",
			domainFilter: endpoint.NewDomainFilter([]string{""}),
			zoneIDFilter: provider.NewZoneIDFilter([]string{""}),
			expected: []*endpoint.Endpoint{
				endpoint.NewEndpointWithTTL("foo.foo.com", endpoint.RecordTypeA, endpoint.TTL(defaultTTL), "127.0.0.1"),
				endpoint.NewEndpointWithTTL("foo.foo.com", endpoint.RecordTypeTXT, endpoint.TTL(defaultTTL), "heritage=external-dns,external-dns/owner=default,external-dns/resource=service/default/my-svc"),
				endpoint.NewEndpointWithTTL("bar.foo.com", endpoint.RecordTypeCNAME, endpoint.TTL(defaultTTL), "bar.com."),
				endpoint.NewEndpointWithTTL("foo.bar.com", endpoint.RecordTypeA, endpoint.TTL(defaultTTL), "127.0.0.1"),
			},
		}, {
			name:         "DomainFilter_foo.com",
			domainFilter: endpoint.NewDomainFilter([]string{"foo.com"}),
			zoneIDFilter: provider.NewZoneIDFilter([]string{""}),
			expected: []*endpoint.Endpoint{
				endpoint.NewEndpointWithTTL("foo.foo.com", endpoint.RecordTypeA, endpoint.TTL(defaultTTL), "127.0.0.1"),
				endpoint.NewEndpointWithTTL("foo.foo.com", endpoint.RecordTypeTXT, endpoint.TTL(defaultTTL), "heritage=external-dns,external-dns/owner=default,external-dns/resource=service/default/my-svc"),
				endpoint.NewEndpointWithTTL("bar.foo.com", endpoint.RecordTypeCNAME, endpoint.TTL(defaultTTL), "bar.com."),
			},
		}, {
			name:         "ZoneIDFilter_ocid1.dns-zone.oc1..502aeddba262b92fd13ed7874f6f1404",
			domainFilter: endpoint.NewDomainFilter([]string{""}),
			zoneIDFilter: provider.NewZoneIDFilter([]string{"ocid1.dns-zone.oc1..502aeddba262b92fd13ed7874f6f1404"}),
			expected: []*endpoint.Endpoint{
				endpoint.NewEndpointWithTTL("foo.bar.com", endpoint.RecordTypeA, endpoint.TTL(defaultTTL), "127.0.0.1"),
			},
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			provider := newOCIProvider(&mockOCIDNSClient{}, tc.domainFilter, tc.zoneIDFilter, "", false)
			endpoints, err := provider.Records(t.Context())
			require.NoError(t, err)
			require.ElementsMatch(t, tc.expected, endpoints)
		})
	}
}

func TestNewRecordOperation(t *testing.T) {
	testCases := []struct {
		name     string
		ep       *endpoint.Endpoint
		opType   dns.RecordOperationOperationEnum
		expected dns.RecordOperation
	}{
		{
			name:   "A_record",
			opType: dns.RecordOperationOperationAdd,
			ep: endpoint.NewEndpointWithTTL(
				"foo.foo.com",
				endpoint.RecordTypeA,
				endpoint.TTL(defaultTTL),
				"127.0.0.1"),
			expected: dns.RecordOperation{
				Domain:    new("foo.foo.com"),
				Rdata:     new("127.0.0.1"),
				Rtype:     new("A"),
				Ttl:       new(300),
				Operation: dns.RecordOperationOperationAdd,
			},
		}, {
			name:   "TXT_record",
			opType: dns.RecordOperationOperationAdd,
			ep: endpoint.NewEndpointWithTTL(
				"foo.foo.com",
				endpoint.RecordTypeTXT,
				endpoint.TTL(defaultTTL),
				"heritage=external-dns,external-dns/owner=default,external-dns/resource=service/default/my-svc"),
			expected: dns.RecordOperation{
				Domain:    new("foo.foo.com"),
				Rdata:     new("heritage=external-dns,external-dns/owner=default,external-dns/resource=service/default/my-svc"),
				Rtype:     new("TXT"),
				Ttl:       new(300),
				Operation: dns.RecordOperationOperationAdd,
			},
		}, {
			name:   "CNAME_record",
			opType: dns.RecordOperationOperationAdd,
			ep: endpoint.NewEndpointWithTTL(
				"foo.foo.com",
				endpoint.RecordTypeCNAME,
				endpoint.TTL(defaultTTL),
				"bar.com."),
			expected: dns.RecordOperation{
				Domain:    new("foo.foo.com"),
				Rdata:     new("bar.com."),
				Rtype:     new("CNAME"),
				Ttl:       new(300),
				Operation: dns.RecordOperationOperationAdd,
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			op := newRecordOperation(tc.ep, tc.opType)
			require.Equal(t, tc.expected, op)
		})
	}
}

func TestOperationsByZone(t *testing.T) {
	testCases := []struct {
		name     string
		zones    map[string]dns.ZoneSummary
		ops      []dns.RecordOperation
		expected map[string][]dns.RecordOperation
	}{
		{
			name: "basic",
			zones: map[string]dns.ZoneSummary{
				"foo": {
					Id:   new("foo"),
					Name: new("foo.com"),
				},
				"bar": {
					Id:   new("bar"),
					Name: new("bar.com"),
				},
			},
			ops: []dns.RecordOperation{
				{
					Domain:    new("foo.foo.com"),
					Rdata:     new("127.0.0.1"),
					Rtype:     new("A"),
					Ttl:       new(300),
					Operation: dns.RecordOperationOperationAdd,
				},
				{
					Domain:    new("foo.bar.com"),
					Rdata:     new("127.0.0.1"),
					Rtype:     new("A"),
					Ttl:       new(300),
					Operation: dns.RecordOperationOperationAdd,
				},
			},
			expected: map[string][]dns.RecordOperation{
				"foo": {
					{
						Domain:    new("foo.foo.com"),
						Rdata:     new("127.0.0.1"),
						Rtype:     new("A"),
						Ttl:       new(300),
						Operation: dns.RecordOperationOperationAdd,
					},
				},
				"bar": {
					{
						Domain:    new("foo.bar.com"),
						Rdata:     new("127.0.0.1"),
						Rtype:     new("A"),
						Ttl:       new(300),
						Operation: dns.RecordOperationOperationAdd,
					},
				},
			},
		}, {
			name: "does_not_include_zones_with_no_changes",
			zones: map[string]dns.ZoneSummary{
				"foo": {
					Id:   new("foo"),
					Name: new("foo.com"),
				},
				"bar": {
					Id:   new("bar"),
					Name: new("bar.com"),
				},
			},
			ops: []dns.RecordOperation{
				{
					Domain:    new("foo.foo.com"),
					Rdata:     new("127.0.0.1"),
					Rtype:     new("A"),
					Ttl:       new(300),
					Operation: dns.RecordOperationOperationAdd,
				},
			},
			expected: map[string][]dns.RecordOperation{
				"foo": {
					{
						Domain:    new("foo.foo.com"),
						Rdata:     new("127.0.0.1"),
						Rtype:     new("A"),
						Ttl:       new(300),
						Operation: dns.RecordOperationOperationAdd,
					},
				},
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			result := operationsByZone(tc.zones, tc.ops)
			require.Equal(t, tc.expected, result)
		})
	}
}

func newMutableMockOCIDNSClient(zones []dns.ZoneSummary, recordsByZone map[string][]dns.Record) *mutableMockOCIDNSClient {
	c := &mutableMockOCIDNSClient{
		zones:   make(map[string]dns.ZoneSummary),
		records: make(map[string]map[string]dns.Record),
	}

	for _, zone := range zones {
		c.zones[*zone.Id] = zone
		c.records[*zone.Id] = make(map[string]dns.Record)
	}

	for zoneID, records := range recordsByZone {
		for _, record := range records {
			c.records[zoneID][ociRecordKey(*record.Rtype, *record.Domain, *record.Rdata)] = record
		}
	}

	return c
}

func (c *mutableMockOCIDNSClient) ListZones(_ context.Context, _ dns.ListZonesRequest) (dns.ListZonesResponse, error) {
	var zones []dns.ZoneSummary
	for _, v := range c.zones {
		zones = append(zones, v)
	}
	return dns.ListZonesResponse{Items: zones}, nil
}

func (c *mutableMockOCIDNSClient) GetZone(_ context.Context, request dns.GetZoneRequest) (dns.GetZoneResponse, error) {
	if request.ZoneNameOrId == nil {
		return dns.GetZoneResponse{}, errors.New("no name or id")
	}

	zone, ok := c.zones[*request.ZoneNameOrId]
	if !ok {
		return dns.GetZoneResponse{}, errors.New("zone not found")
	}

	var response dns.GetZoneResponse
	response.Zone = dns.Zone{
		Id:             zone.Id,
		Name:           zone.Name,
		IsProtected:    zone.IsProtected,
		Scope:          dns.ScopeGlobal,
		ZoneType:       dns.ZoneZoneTypePrimary,
		CompartmentId:  new(compartmentID),
		LifecycleState: dns.ZoneLifecycleStateActive,
	}
	return response, nil
}

func (c *mutableMockOCIDNSClient) GetZoneRecords(_ context.Context, request dns.GetZoneRecordsRequest) (dns.GetZoneRecordsResponse, error) {
	var response dns.GetZoneRecordsResponse
	if request.ZoneNameOrId == nil {
		return response, errors.New("no name or id")
	}

	records, ok := c.records[*request.ZoneNameOrId]
	if !ok {
		return response, errors.New("zone not found")
	}

	var items []dns.Record
	for _, v := range records {
		items = append(items, v)
	}

	response.Items = items
	return response, nil
}

func ociRecordKey(rType, domain string, ip string) string {
	rdata := ""
	if rType == "A" { // adds support for multi-targets with same rtype and domain
		rdata = "_" + ip
	}
	return rType + "_" + domain + rdata
}

func sortEndpointTargets(endpoints []*endpoint.Endpoint) {
	for _, ep := range endpoints {
		sort.Strings([]string(ep.Targets))
	}
}

func (c *mutableMockOCIDNSClient) PatchZoneRecords(_ context.Context, request dns.PatchZoneRecordsRequest) (dns.PatchZoneRecordsResponse, error) {
	var response dns.PatchZoneRecordsResponse
	if request.ZoneNameOrId == nil {
		return response, errors.New("no name or id")
	}

	records, ok := c.records[*request.ZoneNameOrId]
	if !ok {
		return response, errors.New("zone not found")
	}

	// Ensure that ADD operations occur after REMOVE.
	sort.Slice(request.Items, func(i, j int) bool {
		return request.Items[i].Operation > request.Items[j].Operation
	})

	for _, op := range request.Items {
		k := ociRecordKey(*op.Rtype, *op.Domain, *op.Rdata)
		switch op.Operation {
		case dns.RecordOperationOperationAdd:
			records[k] = dns.Record{
				Domain: op.Domain,
				Rtype:  op.Rtype,
				Rdata:  op.Rdata,
				Ttl:    op.Ttl,
			}
		case dns.RecordOperationOperationRemove:
			delete(records, k)
		default:
			return response, fmt.Errorf("unsupported operation %q", op.Operation)
		}
	}
	return response, nil
}

// TestMutableMockOCIDNSClient exists because one must always test one's tests
// right...?
func TestMutableMockOCIDNSClient(t *testing.T) {
	zones := []dns.ZoneSummary{{
		Id:   new("ocid1.dns-zone.oc1..e1e042ef0bfbb5c251b9713fd7bf8959"),
		Name: new("foo.com"),
	}}
	records := map[string][]dns.Record{
		"ocid1.dns-zone.oc1..e1e042ef0bfbb5c251b9713fd7bf8959": {{
			Domain: new("foo.foo.com"),
			Rdata:  new("127.0.0.1"),
			Rtype:  common.String(endpoint.RecordTypeA),
			Ttl:    new(defaultTTL),
		}, {
			Domain: new("foo.foo.com"),
			Rdata:  new("heritage=external-dns,external-dns/owner=default,external-dns/resource=service/default/my-svc"),
			Rtype:  common.String(endpoint.RecordTypeTXT),
			Ttl:    new(defaultTTL),
		}},
	}
	client := newMutableMockOCIDNSClient(zones, records)

	// First ListZones.
	zonesResponse, err := client.ListZones(t.Context(), dns.ListZonesRequest{})
	require.NoError(t, err)
	require.Len(t, zonesResponse.Items, 1)
	require.Equal(t, zonesResponse.Items, zones)

	// GetZoneRecords for that zone.
	recordsResponse, err := client.GetZoneRecords(t.Context(), dns.GetZoneRecordsRequest{
		ZoneNameOrId: zones[0].Id,
	})
	require.NoError(t, err)
	require.Len(t, recordsResponse.Items, 2)
	require.ElementsMatch(t, recordsResponse.Items, records["ocid1.dns-zone.oc1..e1e042ef0bfbb5c251b9713fd7bf8959"])

	// Remove the A record.
	_, err = client.PatchZoneRecords(t.Context(), dns.PatchZoneRecordsRequest{
		ZoneNameOrId: new("ocid1.dns-zone.oc1..e1e042ef0bfbb5c251b9713fd7bf8959"),
		Items: []dns.RecordOperation{{
			Domain:    new("foo.foo.com"),
			Rdata:     new("127.0.0.1"),
			Rtype:     new("A"),
			Ttl:       new(300),
			Operation: dns.RecordOperationOperationRemove,
		}},
	})
	require.NoError(t, err)

	// GetZoneRecords again and check the A record was removed.
	recordsResponse, err = client.GetZoneRecords(t.Context(), dns.GetZoneRecordsRequest{
		ZoneNameOrId: zones[0].Id,
	})
	require.NoError(t, err)
	require.Len(t, recordsResponse.Items, 1)
	require.Equal(t, recordsResponse.Items[0], records["ocid1.dns-zone.oc1..e1e042ef0bfbb5c251b9713fd7bf8959"][1])

	// Add the A record back.
	_, err = client.PatchZoneRecords(t.Context(), dns.PatchZoneRecordsRequest{
		ZoneNameOrId: new("ocid1.dns-zone.oc1..e1e042ef0bfbb5c251b9713fd7bf8959"),
		Items: []dns.RecordOperation{{
			Domain:    new("foo.foo.com"),
			Rdata:     new("127.0.0.1"),
			Rtype:     new("A"),
			Ttl:       new(300),
			Operation: dns.RecordOperationOperationAdd,
		}},
	})
	require.NoError(t, err)

	// GetZoneRecords and check we're back in the original state
	recordsResponse, err = client.GetZoneRecords(t.Context(), dns.GetZoneRecordsRequest{
		ZoneNameOrId: zones[0].Id,
	})
	require.NoError(t, err)
	require.Len(t, recordsResponse.Items, 2)
	require.ElementsMatch(t, recordsResponse.Items, records["ocid1.dns-zone.oc1..e1e042ef0bfbb5c251b9713fd7bf8959"])
}

func TestOCIApplyChangesWithNestedZones(t *testing.T) {
	for _, state := range []dns.ZoneLifecycleStateEnum{dns.ZoneLifecycleStateActive, dns.ZoneLifecycleStateUpdating} {
		t.Run(string(state), func(t *testing.T) {
			parentID := "ocid1.dns-zone.oc1..parent"
			childID := "ocid1.dns-zone.oc1..child"
			client := &mockOCIDNSClient{
				getZoneResponses: map[string]dns.GetZoneResponse{
					parentID: {Zone: dns.Zone{
						Id:             &parentID,
						Name:           new("example.com"),
						CompartmentId:  &compartmentID,
						Scope:          dns.ScopeGlobal,
						ZoneType:       dns.ZoneZoneTypePrimary,
						LifecycleState: dns.ZoneLifecycleStateActive,
					}},
					childID: {Zone: dns.Zone{
						Id:             &childID,
						Name:           new("sub.example.com"),
						CompartmentId:  &compartmentID,
						Scope:          dns.ScopeGlobal,
						ZoneType:       dns.ZoneZoneTypePrimary,
						LifecycleState: state,
					}},
				},
			}
			ociProvider := newOCIProvider(
				client,
				endpoint.NewDomainFilter([]string{"example.com"}),
				provider.NewZoneIDFilter([]string{parentID, childID}),
				"GLOBAL",
				false,
			)
			ociProvider.zoneCache.duration = time.Hour

			_, err := ociProvider.Records(t.Context())
			require.NoError(t, err)

			err = ociProvider.ApplyChanges(t.Context(), &plan.Changes{
				Create: []*endpoint.Endpoint{
					endpoint.NewEndpoint("host.sub.example.com", endpoint.RecordTypeA, "192.0.2.1"),
				},
			})
			require.NoError(t, err)
			require.Len(t, client.patchZoneRecordsRequests, 1)
			request := client.patchZoneRecordsRequests[0]
			require.Equal(t, childID, *request.ZoneNameOrId)
			require.Len(t, request.Items, 1)
			require.Equal(t, "host.sub.example.com", *request.Items[0].Domain)
			require.Equal(t, 2, client.getZoneCalls)
		})
	}
}

func TestOCIApplyChanges(t *testing.T) {

	testCases := []struct {
		name              string
		zones             []dns.ZoneSummary
		records           map[string][]dns.Record
		changes           *plan.Changes
		dryRun            bool
		err               error
		expectedEndpoints []*endpoint.Endpoint
	}{
		{
			name: "add",
			zones: []dns.ZoneSummary{{
				Id:   new("ocid1.dns-zone.oc1..e1e042ef0bfbb5c251b9713fd7bf8959"),
				Name: new("foo.com"),
			}},
			changes: &plan.Changes{
				Create: []*endpoint.Endpoint{endpoint.NewEndpointWithTTL(
					"foo.foo.com",
					endpoint.RecordTypeA,
					endpoint.TTL(defaultTTL),
					"127.0.0.1",
				)},
			},
			expectedEndpoints: []*endpoint.Endpoint{endpoint.NewEndpointWithTTL(
				"foo.foo.com",
				endpoint.RecordTypeA,
				endpoint.TTL(defaultTTL),
				"127.0.0.1",
			)},
		}, {
			name: "remove",
			zones: []dns.ZoneSummary{{
				Id:   new("ocid1.dns-zone.oc1..e1e042ef0bfbb5c251b9713fd7bf8959"),
				Name: new("foo.com"),
			}},
			records: map[string][]dns.Record{
				"ocid1.dns-zone.oc1..e1e042ef0bfbb5c251b9713fd7bf8959": {{
					Domain: new("foo.foo.com"),
					Rdata:  new("127.0.0.1"),
					Rtype:  common.String(endpoint.RecordTypeA),
					Ttl:    new(defaultTTL),
				}, {
					Domain: new("foo.foo.com"),
					Rdata:  new("heritage=external-dns,external-dns/owner=default,external-dns/resource=service/default/my-svc"),
					Rtype:  common.String(endpoint.RecordTypeTXT),
					Ttl:    new(defaultTTL),
				}},
			},
			changes: &plan.Changes{
				Delete: []*endpoint.Endpoint{endpoint.NewEndpointWithTTL(
					"foo.foo.com",
					endpoint.RecordTypeTXT,
					endpoint.TTL(defaultTTL),
					"127.0.0.1",
				)},
			},
			expectedEndpoints: []*endpoint.Endpoint{endpoint.NewEndpointWithTTL(
				"foo.foo.com",
				endpoint.RecordTypeA,
				endpoint.TTL(defaultTTL),
				"127.0.0.1",
			)},
		}, {
			name: "update",
			zones: []dns.ZoneSummary{{
				Id:   new("ocid1.dns-zone.oc1..e1e042ef0bfbb5c251b9713fd7bf8959"),
				Name: new("foo.com"),
			}},
			records: map[string][]dns.Record{
				"ocid1.dns-zone.oc1..e1e042ef0bfbb5c251b9713fd7bf8959": {{
					Domain: new("foo.foo.com"),
					Rdata:  new("127.0.0.1"),
					Rtype:  common.String(endpoint.RecordTypeA),
					Ttl:    new(defaultTTL),
				}},
			},
			changes: &plan.Changes{
				UpdateOld: []*endpoint.Endpoint{endpoint.NewEndpointWithTTL(
					"foo.foo.com",
					endpoint.RecordTypeA,
					endpoint.TTL(defaultTTL),
					"127.0.0.1",
				)},
				UpdateNew: []*endpoint.Endpoint{endpoint.NewEndpointWithTTL(
					"foo.foo.com",
					endpoint.RecordTypeA,
					endpoint.TTL(defaultTTL),
					"10.0.0.1",
				)},
			},
			expectedEndpoints: []*endpoint.Endpoint{endpoint.NewEndpointWithTTL(
				"foo.foo.com",
				endpoint.RecordTypeA,
				endpoint.TTL(defaultTTL),
				"10.0.0.1",
			)},
		}, {
			name: "dry_run_no_changes",
			zones: []dns.ZoneSummary{{
				Id:   new("ocid1.dns-zone.oc1..e1e042ef0bfbb5c251b9713fd7bf8959"),
				Name: new("foo.com"),
			}},
			records: map[string][]dns.Record{
				"ocid1.dns-zone.oc1..e1e042ef0bfbb5c251b9713fd7bf8959": {{
					Domain: new("foo.foo.com"),
					Rdata:  new("127.0.0.1"),
					Rtype:  common.String(endpoint.RecordTypeA),
					Ttl:    new(defaultTTL),
				}},
			},
			changes: &plan.Changes{
				Delete: []*endpoint.Endpoint{endpoint.NewEndpointWithTTL(
					"foo.foo.com",
					endpoint.RecordTypeA,
					endpoint.TTL(defaultTTL),
					"127.0.0.1",
				)},
			},
			dryRun: true,
			expectedEndpoints: []*endpoint.Endpoint{endpoint.NewEndpointWithTTL(
				"foo.foo.com",
				endpoint.RecordTypeA,
				endpoint.TTL(defaultTTL),
				"127.0.0.1",
			)},
		}, {
			name: "add_remove_update",
			zones: []dns.ZoneSummary{{
				Id:   new("ocid1.dns-zone.oc1..e1e042ef0bfbb5c251b9713fd7bf8959"),
				Name: new("foo.com"),
			}},
			records: map[string][]dns.Record{
				"ocid1.dns-zone.oc1..e1e042ef0bfbb5c251b9713fd7bf8959": {{
					Domain: new("foo.foo.com"),
					Rdata:  new("127.0.0.1"),
					Rtype:  common.String(endpoint.RecordTypeA),
					Ttl:    new(defaultTTL),
				}, {
					Domain: new("car.foo.com"),
					Rdata:  new("bar.com."),
					Rtype:  common.String(endpoint.RecordTypeCNAME),
					Ttl:    new(defaultTTL),
				}, {
					Domain: new("bar.foo.com"),
					Rdata:  new("baz.com."),
					Rtype:  common.String(endpoint.RecordTypeCNAME),
					Ttl:    new(defaultTTL),
				}},
			},
			changes: &plan.Changes{
				Delete: []*endpoint.Endpoint{endpoint.NewEndpointWithTTL(
					"foo.foo.com",
					endpoint.RecordTypeA,
					endpoint.TTL(defaultTTL),
					"127.0.0.1",
				)},
				UpdateOld: []*endpoint.Endpoint{endpoint.NewEndpointWithTTL(
					"car.foo.com",
					endpoint.RecordTypeCNAME,
					endpoint.TTL(defaultTTL),
					"baz.com.",
				)},
				UpdateNew: []*endpoint.Endpoint{endpoint.NewEndpointWithTTL(
					"bar.foo.com",
					endpoint.RecordTypeCNAME,
					endpoint.TTL(defaultTTL),
					"foo.bar.com.",
				)},
				Create: []*endpoint.Endpoint{endpoint.NewEndpointWithTTL(
					"baz.foo.com",
					endpoint.RecordTypeA,
					endpoint.TTL(defaultTTL),
					"127.0.0.1",
				)},
			},
			expectedEndpoints: []*endpoint.Endpoint{
				endpoint.NewEndpointWithTTL(
					"bar.foo.com",
					endpoint.RecordTypeCNAME,
					endpoint.TTL(defaultTTL),
					"foo.bar.com.",
				),
				endpoint.NewEndpointWithTTL(
					"baz.foo.com",
					endpoint.RecordTypeA,
					endpoint.TTL(defaultTTL),
					"127.0.0.1"),
			},
		},
		{
			name: "combine_multi_target",
			zones: []dns.ZoneSummary{{
				Id:   new("ocid1.dns-zone.oc1..e1e042ef0bfbb5c251b9713fd7bf8959"),
				Name: new("foo.com"),
			}},

			changes: &plan.Changes{
				Create: []*endpoint.Endpoint{endpoint.NewEndpointWithTTL(
					"foo.foo.com",
					endpoint.RecordTypeA,
					endpoint.TTL(defaultTTL),
					"192.168.1.2",
				), endpoint.NewEndpointWithTTL(
					"foo.foo.com",
					endpoint.RecordTypeA,
					endpoint.TTL(defaultTTL),
					"192.168.2.5",
				)},
			},
			expectedEndpoints: []*endpoint.Endpoint{endpoint.NewEndpointWithTTL(
				"foo.foo.com",
				endpoint.RecordTypeA,
				endpoint.TTL(defaultTTL), "192.168.1.2", "192.168.2.5",
			)},
		},
		{
			name: "remove_from_multi_target",
			zones: []dns.ZoneSummary{{
				Id:   new("ocid1.dns-zone.oc1..e1e042ef0bfbb5c251b9713fd7bf8959"),
				Name: new("foo.com"),
			}},
			records: map[string][]dns.Record{
				"ocid1.dns-zone.oc1..e1e042ef0bfbb5c251b9713fd7bf8959": {{
					Domain: new("foo.foo.com"),
					Rdata:  new("192.168.1.2"),
					Rtype:  common.String(endpoint.RecordTypeA),
					Ttl:    new(defaultTTL),
				}, {
					Domain: new("foo.foo.com"),
					Rdata:  new("192.168.2.5"),
					Rtype:  common.String(endpoint.RecordTypeA),
					Ttl:    new(defaultTTL),
				}},
			},
			changes: &plan.Changes{
				Delete: []*endpoint.Endpoint{endpoint.NewEndpointWithTTL(
					"foo.foo.com",
					endpoint.RecordTypeA,
					endpoint.TTL(defaultTTL),
					"192.168.1.2",
				)},
			},
			expectedEndpoints: []*endpoint.Endpoint{endpoint.NewEndpointWithTTL(
				"foo.foo.com",
				endpoint.RecordTypeA,
				endpoint.TTL(defaultTTL), "192.168.2.5",
			)},
		},
		{
			name: "update_multi_target",
			zones: []dns.ZoneSummary{{
				Id:   new("ocid1.dns-zone.oc1..e1e042ef0bfbb5c251b9713fd7bf8959"),
				Name: new("foo.com"),
			}},
			records: map[string][]dns.Record{
				"ocid1.dns-zone.oc1..e1e042ef0bfbb5c251b9713fd7bf8959": {{
					Domain: new("first.foo.com"),
					Rdata:  new("10.77.4.5"),
					Rtype:  common.String(endpoint.RecordTypeA),
					Ttl:    new(defaultTTL),
				}},
			},
			changes: &plan.Changes{
				UpdateOld: []*endpoint.Endpoint{endpoint.NewEndpointWithTTL(
					"first.foo.com",
					endpoint.RecordTypeA,
					endpoint.TTL(defaultTTL),
					"10.77.4.5",
				)},
				UpdateNew: []*endpoint.Endpoint{endpoint.NewEndpointWithTTL(
					"first.foo.com",
					endpoint.RecordTypeA,
					endpoint.TTL(defaultTTL),
					"10.77.6.10",
				)},
			},
			expectedEndpoints: []*endpoint.Endpoint{endpoint.NewEndpointWithTTL(
				"first.foo.com",
				endpoint.RecordTypeA,
				endpoint.TTL(defaultTTL),
				"10.77.6.10",
			)},
		},
		{
			name: "increase_multi_target",
			zones: []dns.ZoneSummary{{
				Id:   new("ocid1.dns-zone.oc1..e1e042ef0bfbb5c251b9713fd7bf8959"),
				Name: new("foo.com"),
			}},
			records: map[string][]dns.Record{
				"ocid1.dns-zone.oc1..e1e042ef0bfbb5c251b9713fd7bf8959": {{
					Domain: new("first.foo.com"),
					Rdata:  new("10.77.4.5"),
					Rtype:  common.String(endpoint.RecordTypeA),
					Ttl:    new(defaultTTL),
				}},
			},
			changes: &plan.Changes{
				Create: []*endpoint.Endpoint{endpoint.NewEndpointWithTTL(
					"first.foo.com",
					endpoint.RecordTypeA,
					endpoint.TTL(defaultTTL),
					"10.77.6.10",
				)},
			},
			expectedEndpoints: []*endpoint.Endpoint{endpoint.NewEndpointWithTTL(
				"first.foo.com",
				endpoint.RecordTypeA,
				endpoint.TTL(defaultTTL),
				"10.77.4.5", "10.77.6.10",
			)},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			client := newMutableMockOCIDNSClient(tc.zones, tc.records)
			provider := newOCIProvider(
				client,
				endpoint.NewDomainFilter([]string{""}),
				provider.NewZoneIDFilter([]string{""}),
				"",
				tc.dryRun,
			)

			ctx := t.Context()
			err := provider.ApplyChanges(ctx, tc.changes)
			require.Equal(t, tc.err, err)
			endpoints, err := provider.Records(ctx)
			require.NoError(t, err)
			sortEndpointTargets(endpoints)
			sortEndpointTargets(tc.expectedEndpoints)
			require.ElementsMatch(t, tc.expectedEndpoints, endpoints)
		})
	}
}
