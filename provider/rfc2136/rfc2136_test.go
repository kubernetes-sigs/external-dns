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

package rfc2136

import (
	"bytes"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/bodgit/tsig"
	"github.com/miekg/dns"
	log "github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	logtest "sigs.k8s.io/external-dns/internal/testutils/log"

	"sigs.k8s.io/external-dns/endpoint"
	"sigs.k8s.io/external-dns/pkg/apis/externaldns"
	"sigs.k8s.io/external-dns/plan"
	"sigs.k8s.io/external-dns/provider"
)

type rfc2136Stub struct {
	output                []*dns.Envelope
	updateMsgs            []*dns.Msg
	createMsgs            []*dns.Msg
	nameservers           []string
	counter               int
	randGen               *rand.Rand
	lastNameserver        string
	loadBalancingStrategy string
	m                     *dns.Msg
	sendCount             int
}

// Test stub that simulates nameserver connection failures
type failingRfc2136Stub struct {
	rfc2136Stub
}

// axfrEnvelopeErrorStub returns a valid envelope followed by an error envelope.
type axfrEnvelopeErrorStub struct {
	rfc2136Stub
}

// axfrFailoverStub fails the first nameserver with an error envelope, then
// serves a clean transfer from the second.
type axfrFailoverStub struct {
	rfc2136Stub
	calls int
}

// gssTsigSpyStub wraps rfc2136Stub to capture the dns.Msg passed to IncomeTransfer,
// so tests can verify that List() does not pre-set TSIG for the GSS-TSIG case.
type gssTsigSpyStub struct {
	rfc2136Stub
	incomeTransferMsg *dns.Msg
}

// axfrRequest is what the test AXFR server saw of one transfer request.
type axfrRequest struct {
	tsig       *dns.TSIG
	tsigStatus error
}

// fakeGssHandle stands in for a negotiated *gss.Client: it signs with a
// SHA-256 of the message so both ends can verify without Kerberos.
type fakeGssHandle struct {
	generateErr error
	closeErr    error
	closed      bool
}

// axfrConnectFailoverStub fails to open a transfer to the first nameserver,
// then serves a clean transfer from the next one.
type axfrConnectFailoverStub struct {
	rfc2136Stub
	nameserversTried []string
}

const (
	txtDMARC    = "v=DMARC1; p=quarantine; rua=mailto:postmaster@foo.com; sp=none; fo=1; ri=604800"
	txtRegistry = "heritage=external-dns,external-dns/owner=default,external-dns/resource=crd/default/mail.foo.com"
)

func TestFindMsgZone(t *testing.T) {
	tests := []struct {
		name      string
		dnsName   string
		zoneNames []string
		expected  string
	}{
		{
			name:      "exact zone match",
			dnsName:   "example.com",
			zoneNames: []string{"example.com"},
			expected:  "example.com.",
		},
		{
			name:      "exact zone match with trailing dot",
			dnsName:   "example.com",
			zoneNames: []string{"example.com."},
			expected:  "example.com.",
		},
		{
			name:      "exact zone match with different case",
			dnsName:   "eXaMpLe.com",
			zoneNames: []string{"ExAmPlE.com"},
			expected:  "example.com.",
		},
		{
			name:      "subdomain of zone matches",
			dnsName:   "foo.example.com",
			zoneNames: []string{"example.com"},
			expected:  "example.com.",
		},
		{
			name:      "subdomain of zone matches with different case",
			dnsName:   "FOO.example.com",
			zoneNames: []string{"example.COM"},
			expected:  "example.com.",
		},
		{
			name:      "domain sharing a suffix but not a dot boundary does not match",
			dnsName:   "fooexample.com",
			zoneNames: []string{"example.com"},
			expected:  ".",
		},
		{
			name:      "no configured zone matches falls back to root",
			dnsName:   "foo.other.com",
			zoneNames: []string{"example.com"},
			expected:  ".",
		},
		{
			name:      "most specific zone wins when zones are nested",
			dnsName:   "foo.sub.example.com",
			zoneNames: []string{"sub.example.com", "example.com"},
			expected:  "sub.example.com.",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ep := &endpoint.Endpoint{DNSName: tt.dnsName}
			assert.Equal(t, tt.expected, findMsgZone(ep, tt.zoneNames))
		})
	}
}

func newStub() *rfc2136Stub {
	return &rfc2136Stub{
		output:                make([]*dns.Envelope, 0),
		updateMsgs:            make([]*dns.Msg, 0),
		createMsgs:            make([]*dns.Msg, 0),
		nameservers:           []string{""},
		randGen:               rand.New(rand.NewSource(time.Now().UnixNano())),
		loadBalancingStrategy: "round-robin",
	}
}

func newStubLB(strategy string, nameservers []string) *rfc2136Stub {
	return &rfc2136Stub{
		output:                make([]*dns.Envelope, 0),
		updateMsgs:            make([]*dns.Msg, 0),
		createMsgs:            make([]*dns.Msg, 0),
		nameservers:           nameservers,
		randGen:               rand.New(rand.NewSource(time.Now().UnixNano())),
		loadBalancingStrategy: strategy,
	}
}

func (r *rfc2136Stub) SendMessage(msg *dns.Msg) error {
	r.sendCount++
	r.lastNameserver = r.getNextNameserver()
	log.Info("Sending message to nameserver: ", r.lastNameserver)
	zone := extractZoneFromMessage(msg.String())
	// Make sure the zone starts with . to make sure HasSuffix does not match forbar.com for zone bar.com
	if !strings.HasPrefix(zone, ".") {
		zone = "." + zone
	}
	log.Infof("zone=%s", zone)
	lines := extractUpdateSectionFromMessage(msg)
	for _, line := range lines {
		// break at first empty line
		if len(strings.TrimSpace(line)) == 0 {
			break
		}

		line = strings.ReplaceAll(line, "\t", " ")
		log.Info(line)
		record, _, _ := strings.Cut(line, " ")
		if !strings.HasSuffix(record, zone) {
			err := fmt.Errorf("Message contains updates outside of it's zone.  zone=%v record=%v", zone, record)
			log.Error(err)
			return err
		}

		if strings.Contains(line, " NONE ") {
			r.updateMsgs = append(r.updateMsgs, msg)
		} else if strings.Contains(line, " IN ") {
			r.createMsgs = append(r.createMsgs, msg)
		}
	}

	return nil
}

func getSortedChanges(msgs []*dns.Msg) []string {
	r := []string{}
	for _, d := range msgs {
		// only care about section after the ZONE SECTION: as the id: needs stripped out in order to sort and grantee the order when sorting
		r = append(r, strings.Split(d.String(), "ZONE SECTION:")[1])
	}
	sort.Strings(r)
	return r
}

func (r *rfc2136Stub) IncomeTransfer(m *dns.Msg, _ string) (chan *dns.Envelope, error) {
	r.m = m
	outChan := make(chan *dns.Envelope)
	go func() {
		for _, e := range r.output {

			var responseEnvelope *dns.Envelope
			for _, record := range e.RR {
				for _, q := range m.Question {
					if strings.HasSuffix(record.Header().Name, q.Name) {
						if responseEnvelope == nil {
							responseEnvelope = &dns.Envelope{}
						}
						responseEnvelope.RR = append(responseEnvelope.RR, record)
						break
					}
				}
			}

			if responseEnvelope == nil {
				continue
			}
			outChan <- responseEnvelope
		}
		close(outChan)
	}()

	return outChan, nil
}

func (r *rfc2136Stub) getNextNameserver() string {
	if len(r.nameservers) == 1 {
		return r.nameservers[0]
	}

	switch r.loadBalancingStrategy {
	case "random":
		return r.nameservers[r.randGen.Intn(len(r.nameservers))]
	case "round-robin":
		nameserver := r.nameservers[r.counter]
		r.counter = (r.counter + 1) % len(r.nameservers)

		return nameserver
	default:
		return r.nameservers[0]
	}
}

func (r *rfc2136Stub) setOutput(output []string) error {
	r.output = make([]*dns.Envelope, len(output))
	for i, e := range output {
		rr, err := dns.NewRR(e)
		if err != nil {
			return err
		}
		r.output[i] = &dns.Envelope{
			RR: []dns.RR{rr},
		}
	}
	return nil
}

func createRfc2136StubProvider(stub *rfc2136Stub, zoneNames ...string) (provider.Provider, error) {
	tlsConfig := TLSConfig{
		UseTLS:                false,
		SkipTLSVerify:         false,
		CAFilePath:            "",
		ClientCertFilePath:    "",
		ClientCertKeyFilePath: "",
	}
	return newProvider([]string{""}, 0, zoneNames, false, false, "key", "secret", "hmac-sha512", true, &endpoint.DomainFilter{}, false, 300*time.Second, false, "", "", "", 50, tlsConfig, "", stub)
}

func createRfc2136StubProviderWithHosts(stub *rfc2136Stub) (provider.Provider, error) {
	tlsConfig := TLSConfig{
		UseTLS:                false,
		SkipTLSVerify:         false,
		CAFilePath:            "",
		ClientCertFilePath:    "",
		ClientCertKeyFilePath: "",
	}
	return newProvider([]string{"rfc2136-host1", "rfc2136-host2", "rfc2136-host3"}, 0, nil, false, false, "key", "secret", "hmac-sha512", true, &endpoint.DomainFilter{}, false, 300*time.Second, false, "", "", "", 50, tlsConfig, "", stub)
}

func createRfc2136TLSStubProvider(stub *rfc2136Stub, tlsConfig TLSConfig) (provider.Provider, error) {
	return newProvider([]string{"rfc2136-host"}, 0, nil, false, false, "key", "secret", "hmac-sha512", true, &endpoint.DomainFilter{}, false, 300*time.Second, false, "", "", "", 50, tlsConfig, "", stub)
}

func createRfc2136TLSStubProviderWithHosts(stub *rfc2136Stub, tlsConfig TLSConfig) (provider.Provider, error) {
	return newProvider([]string{"rfc2136-host1", "rfc2136-host2"}, 0, nil, false, false, "key", "secret", "hmac-sha512", true, &endpoint.DomainFilter{}, false, 300*time.Second, false, "", "", "", 50, tlsConfig, "", stub)
}

func createRfc2136StubProviderWithReverseZone(stub *rfc2136Stub) (provider.Provider, error) {
	tlsConfig := TLSConfig{
		UseTLS:                false,
		SkipTLSVerify:         false,
		CAFilePath:            "",
		ClientCertFilePath:    "",
		ClientCertKeyFilePath: "",
	}

	zones := []string{"foo.com", "3.2.1.in-addr.arpa"}
	return newProvider([]string{""}, 0, zones, false, false, "key", "secret", "hmac-sha512", true, endpoint.NewDomainFilter(zones), false, 300*time.Second, false, "", "", "", 50, tlsConfig, "", stub)
}

func createRfc2136StubProviderWithZones(stub *rfc2136Stub) (provider.Provider, error) {
	tlsConfig := TLSConfig{
		UseTLS:                false,
		SkipTLSVerify:         false,
		CAFilePath:            "",
		ClientCertFilePath:    "",
		ClientCertKeyFilePath: "",
	}
	zones := []string{"foo.com", "foobar.com"}
	return newProvider([]string{""}, 0, zones, false, false, "key", "secret", "hmac-sha512", true, &endpoint.DomainFilter{}, false, 300*time.Second, false, "", "", "", 50, tlsConfig, "", stub)
}

func createRfc2136StubProviderWithZonesFilters(stub *rfc2136Stub) (provider.Provider, error) {
	tlsConfig := TLSConfig{
		UseTLS:                false,
		SkipTLSVerify:         false,
		CAFilePath:            "",
		ClientCertFilePath:    "",
		ClientCertKeyFilePath: "",
	}
	zones := []string{"foo.com", "foobar.com"}
	return newProvider([]string{""}, 0, zones, false, false, "key", "secret", "hmac-sha512", true, endpoint.NewDomainFilter(zones), false, 300*time.Second, false, "", "", "", 50, tlsConfig, "", stub)
}

func createRfc2136StubProviderWithStrategy(stub *rfc2136Stub, strategy string) (provider.Provider, error) {
	tlsConfig := TLSConfig{
		UseTLS:                false,
		SkipTLSVerify:         false,
		CAFilePath:            "",
		ClientCertFilePath:    "",
		ClientCertKeyFilePath: "",
	}
	return newProvider([]string{"rfc2136-host1", "rfc2136-host2", "rfc2136-host3"}, 0, nil, false, false, "key", "secret", "hmac-sha512", true, &endpoint.DomainFilter{}, false, 300*time.Second, false, "", "", "", 50, tlsConfig, strategy, stub)
}

func createRfc2136StubProviderWithBatchChangeSize(stub *rfc2136Stub, batchChangeSize int) (provider.Provider, error) {
	tlsConfig := TLSConfig{
		UseTLS:                false,
		SkipTLSVerify:         false,
		CAFilePath:            "",
		ClientCertFilePath:    "",
		ClientCertKeyFilePath: "",
	}
	return newProvider([]string{""}, 0, nil, false, false, "key", "secret", "hmac-sha512", true, &endpoint.DomainFilter{}, false, 300*time.Second, false, "", "", "", batchChangeSize, tlsConfig, "", stub)
}

func extractUpdateSectionFromMessage(msg fmt.Stringer) []string {
	const searchPattern = "UPDATE SECTION:"
	updateSectionOffset := strings.Index(msg.String(), searchPattern)
	return strings.Split(strings.TrimSpace(msg.String()[updateSectionOffset+len(searchPattern):]), "\n")
}

func extractZoneFromMessage(msg string) string {
	re := regexp.MustCompile(`ZONE SECTION:\n;(?P<ZONE>[\.,\-,\w,\d]+)\t`)
	matches := re.FindStringSubmatch(msg)
	return matches[re.SubexpIndex("ZONE")]
}

// TestRfc2136GetRecordsMultipleTargets verifies records with the same name and
// type are merged with normalized targets.
func TestRfc2136GetRecordsMultipleTargets(t *testing.T) {
	for _, tc := range []struct {
		recordType  string
		dnsName     string
		axfrValues  []string
		wantTargets []string
	}{
		{"A", "foo.com", []string{"1.1.1.1", "2.2.2.2"}, []string{"1.1.1.1", "2.2.2.2"}},
		{"CNAME", "alias.foo.com", []string{"a.bar.com.", "b.bar.com."}, []string{"a.bar.com", "b.bar.com"}},
		{"DNAME", "sub.foo.com", []string{"a.bar.com.", "b.bar.com."}, []string{"a.bar.com", "b.bar.com"}},
		{"PTR", "4.3.2.1.in-addr.arpa", []string{"host1.foo.com.", "host2.foo.com."}, []string{"host1.foo.com", "host2.foo.com"}},
		{"MX", "mxprobe.foo.com", []string{"10 mail1.foo.com.", "20 mail2.foo.com."}, []string{"10 mail1.foo.com", "20 mail2.foo.com"}},
		{"SRV", "_xmpp-client._tcp.foo.com", []string{"0 5 5222 xmpp1.foo.com.", "10 5 5222 xmpp2.foo.com."}, []string{"0 5 5222 xmpp1.foo.com.", "10 5 5222 xmpp2.foo.com."}},
	} {
		t.Run(tc.recordType, func(t *testing.T) {
			zone := make([]string, 0, len(tc.axfrValues))
			for _, value := range tc.axfrValues {
				zone = append(zone, fmt.Sprintf("%s 3600 IN %s %s", tc.dnsName, tc.recordType, value))
			}

			stub := newStub()
			require.NoError(t, stub.setOutput(zone))

			provider, err := createRfc2136StubProvider(stub)
			require.NoError(t, err)

			recs, err := provider.Records(t.Context())
			require.NoError(t, err)

			require.Len(t, recs, 1, "expected single record")
			assert.Equal(t, tc.dnsName, recs[0].DNSName)
			assert.Equal(t, tc.recordType, recs[0].RecordType)
			assert.Equal(t, endpoint.TTL(3600), recs[0].RecordTTL)
			assert.ElementsMatch(t, tc.wantTargets, []string(recs[0].Targets))
			assert.Empty(t, recs[0].Labels, "expected no labels")
			assert.Empty(t, recs[0].ProviderSpecific, "expected no provider specific config")
		})
	}
}

func TestRfc2136PTRCreation(t *testing.T) {
	stub := newStub()
	p, err := createRfc2136StubProviderWithReverseZone(stub)
	require.NoError(t, err)

	// Simulate what the PTR source wrapper produces: both A and PTR endpoints.
	records := []*endpoint.Endpoint{
		{
			DNSName:    "demo.foo.com",
			RecordType: "A",
			Targets:    []string{"1.2.3.4"},
		},
		{
			DNSName:    "4.3.2.1.in-addr.arpa",
			RecordType: "PTR",
			Targets:    []string{"demo.foo.com."},
		},
	}

	err = p.ApplyChanges(t.Context(), &plan.Changes{
		Create: records,
	})
	require.NoError(t, err)
	assert.Len(t, stub.createMsgs, 2, "expected two records, one A and one PTR")
	createMsgs := getSortedChanges(stub.createMsgs)
	assert.Contains(t, strings.Join(strings.Fields(createMsgs[0]), " "), "4.3.2.1.in-addr.arpa. 300 IN PTR demo.foo.com.", "expected a PTR record")
	assert.Contains(t, strings.Join(strings.Fields(createMsgs[1]), " "), "demo.foo.com. 300 IN A 1.2.3.4", "expected an A record")
}

func TestRfc2136TLSConfig(t *testing.T) {
	stub := newStub()

	caFile, err := os.CreateTemp(t.TempDir(), "rfc2136-test-XXXXXXXX.crt")
	require.NoError(t, err)
	defer os.Remove(caFile.Name())
	_, err = caFile.Write([]byte(
		`-----BEGIN CERTIFICATE-----
MIH+MIGxAhR2n1aQk0ONrQ8QQfa6GCzFWLmTXTAFBgMrZXAwITELMAkGA1UEBhMC
REUxEjAQBgNVBAMMCWxvY2FsaG9zdDAgFw0yMzEwMjQwNzI5NDNaGA8yMTIzMDkz
MDA3Mjk0M1owITELMAkGA1UEBhMCREUxEjAQBgNVBAMMCWxvY2FsaG9zdDAqMAUG
AytlcAMhAA1FzGJXuQdOpKv02SEl7SIA8SP8RVRI0QTi1bUFiFBLMAUGAytlcANB
ADiCKRUGDMyafSSYhl0KXoiXrFOxvhrGM5l15L4q82JM5Qb8wv0gNrnbGTZlInuv
ouB5ZN+05DzKCQhBekMnygQ=
-----END CERTIFICATE-----
`))

	tlsConfig := TLSConfig{
		UseTLS:                true,
		SkipTLSVerify:         false,
		CAFilePath:            caFile.Name(),
		ClientCertFilePath:    "",
		ClientCertKeyFilePath: "",
	}

	provider, err := createRfc2136TLSStubProvider(stub, tlsConfig)
	require.NoError(t, err)

	rawProvider := provider.(*rfc2136Provider)

	client, err := makeClient(rawProvider, rawProvider.nameservers[0])
	require.NoError(t, err)

	assert.Equal(t, "tcp-tls", client.Net)
	assert.False(t, client.TLSConfig.InsecureSkipVerify)
	assert.Equal(t, "rfc2136-host", client.TLSConfig.ServerName)
	assert.Equal(t, uint16(tls.VersionTLS13), client.TLSConfig.MinVersion)
	assert.Equal(t, []string{"dot"}, client.TLSConfig.NextProtos)
}

func TestRfc2136TLSConfigWithMultiHosts(t *testing.T) {
	stub := newStub()

	caFile, err := os.CreateTemp(t.TempDir(), "rfc2136-test-XXXXXXXX.crt")
	require.NoError(t, err)
	defer os.Remove(caFile.Name())
	_, err = caFile.Write([]byte(
		`-----BEGIN CERTIFICATE-----
MIH+MIGxAhR2n1aQk0ONrQ8QQfa6GCzFWLmTXTAFBgMrZXAwITELMAkGA1UEBhMC
REUxEjAQBgNVBAMMCWxvY2FsaG9zdDAgFw0yMzEwMjQwNzI5NDNaGA8yMTIzMDkz
MDA3Mjk0M1owITELMAkGA1UEBhMCREUxEjAQBgNVBAMMCWxvY2FsaG9zdDAqMAUG
AytlcAMhAA1FzGJXuQdOpKv02SEl7SIA8SP8RVRI0QTi1bUFiFBLMAUGAytlcANB
ADiCKRUGDMyafSSYhl0KXoiXrFOxvhrGM5l15L4q82JM5Qb8wv0gNrnbGTZlInuv
ouB5ZN+05DzKCQhBekMnygQ=
-----END CERTIFICATE-----
`))

	tlsConfig := TLSConfig{
		UseTLS:                true,
		SkipTLSVerify:         false,
		CAFilePath:            caFile.Name(),
		ClientCertFilePath:    "",
		ClientCertKeyFilePath: "",
	}

	provider, err := createRfc2136TLSStubProviderWithHosts(stub, tlsConfig)
	require.NoError(t, err)

	rawProvider := provider.(*rfc2136Provider)

	for _, ns := range rawProvider.nameservers {
		client, err := makeClient(rawProvider, ns)
		require.NoError(t, err)

		// strip port from ns
		ns = strings.Split(ns, ":")[0]

		assert.Equal(t, "tcp-tls", client.Net)
		assert.False(t, client.TLSConfig.InsecureSkipVerify)
		assert.Equal(t, ns, client.TLSConfig.ServerName)
		assert.Equal(t, uint16(tls.VersionTLS13), client.TLSConfig.MinVersion)
		assert.Equal(t, []string{"dot"}, client.TLSConfig.NextProtos)
	}
}

func TestRfc2136TLSConfigNoVerify(t *testing.T) {
	stub := newStub()

	caFile, err := os.CreateTemp(t.TempDir(), "rfc2136-test-XXXXXXXX.crt")
	require.NoError(t, err)
	defer os.Remove(caFile.Name())
	_, err = caFile.Write([]byte(
		`-----BEGIN CERTIFICATE-----
MIH+MIGxAhR2n1aQk0ONrQ8QQfa6GCzFWLmTXTAFBgMrZXAwITELMAkGA1UEBhMC
REUxEjAQBgNVBAMMCWxvY2FsaG9zdDAgFw0yMzEwMjQwNzI5NDNaGA8yMTIzMDkz
MDA3Mjk0M1owITELMAkGA1UEBhMCREUxEjAQBgNVBAMMCWxvY2FsaG9zdDAqMAUG
AytlcAMhAA1FzGJXuQdOpKv02SEl7SIA8SP8RVRI0QTi1bUFiFBLMAUGAytlcANB
ADiCKRUGDMyafSSYhl0KXoiXrFOxvhrGM5l15L4q82JM5Qb8wv0gNrnbGTZlInuv
ouB5ZN+05DzKCQhBekMnygQ=
-----END CERTIFICATE-----
`))

	tlsConfig := TLSConfig{
		UseTLS:                true,
		SkipTLSVerify:         true,
		CAFilePath:            caFile.Name(),
		ClientCertFilePath:    "",
		ClientCertKeyFilePath: "",
	}

	provider, err := createRfc2136TLSStubProvider(stub, tlsConfig)
	require.NoError(t, err)

	rawProvider := provider.(*rfc2136Provider)

	client, err := makeClient(rawProvider, rawProvider.nameservers[0])
	require.NoError(t, err)

	assert.Equal(t, "tcp-tls", client.Net)
	assert.True(t, client.TLSConfig.InsecureSkipVerify)
	assert.Equal(t, "rfc2136-host", client.TLSConfig.ServerName)
	assert.Equal(t, uint16(tls.VersionTLS13), client.TLSConfig.MinVersion)
	assert.Equal(t, []string{"dot"}, client.TLSConfig.NextProtos)
}

func TestRfc2136TLSConfigClientAuth(t *testing.T) {
	stub := newStub()

	caFile, err := os.CreateTemp(t.TempDir(), "rfc2136-test-XXXXXXXX.crt")
	require.NoError(t, err)
	defer os.Remove(caFile.Name())
	_, err = caFile.Write([]byte(
		`-----BEGIN CERTIFICATE-----
MIH+MIGxAhR2n1aQk0ONrQ8QQfa6GCzFWLmTXTAFBgMrZXAwITELMAkGA1UEBhMC
REUxEjAQBgNVBAMMCWxvY2FsaG9zdDAgFw0yMzEwMjQwNzI5NDNaGA8yMTIzMDkz
MDA3Mjk0M1owITELMAkGA1UEBhMCREUxEjAQBgNVBAMMCWxvY2FsaG9zdDAqMAUG
AytlcAMhAA1FzGJXuQdOpKv02SEl7SIA8SP8RVRI0QTi1bUFiFBLMAUGAytlcANB
ADiCKRUGDMyafSSYhl0KXoiXrFOxvhrGM5l15L4q82JM5Qb8wv0gNrnbGTZlInuv
ouB5ZN+05DzKCQhBekMnygQ=
-----END CERTIFICATE-----
`))

	certFile, err := os.CreateTemp(t.TempDir(), "rfc2136-test-XXXXXXXX-client.crt")
	require.NoError(t, err)
	defer os.Remove(certFile.Name())
	_, err = certFile.Write([]byte(
		`-----BEGIN CERTIFICATE-----
MIIBfDCCAQICFANNDjPVDMTPm63C0jZ9M3H5I7GJMAoGCCqGSM49BAMCMCExCzAJ
BgNVBAYTAkRFMRIwEAYDVQQDDAlsb2NhbGhvc3QwIBcNMjMxMDI0MDcyMTU1WhgP
MjEyMzA5MzAwNzIxNTVaMCExCzAJBgNVBAYTAkRFMRIwEAYDVQQDDAlsb2NhbGhv
c3QwdjAQBgcqhkjOPQIBBgUrgQQAIgNiAAQj7rjkeUEvjBT++IBMnIWgmI9VIjFx
4VUGFmzPEawOckdnKW4fBdePiItsgePDVK4Oys5bzfSDhl6aAPCe16pwvljB7yIm
xLJ+ytWk7OV/s10cmlaczrEtNeUjV1X9MTMwCgYIKoZIzj0EAwIDaAAwZQIwcZl8
TrwwsyX3A0enXB1ih+nruF8Q9f9Rmm2pNcbEv24QIW/P2HGQm9qfx4lrYa7hAjEA
goRP/fRfTTTLwLg8UBpUAmALX8A8HBSBaUlTTQcaImbcwU4DRSbv5JEA8tM1mWrA
-----END CERTIFICATE-----
`))

	keyFile, err := os.CreateTemp(t.TempDir(), "rfc2136-test-XXXXXXXX-client.key")
	require.NoError(t, err)
	defer os.Remove(keyFile.Name())
	_, err = keyFile.Write([]byte(
		`-----BEGIN PRIVATE KEY-----
MIG2AgEAMBAGByqGSM49AgEGBSuBBAAiBIGeMIGbAgEBBDD5B+aPE+TuHCvW1f7L
U8jEPVXHv1fvCR8uBSsf1qdPo929XGpt5y5QfIGdW3NUeHWhZANiAAQj7rjkeUEv
jBT++IBMnIWgmI9VIjFx4VUGFmzPEawOckdnKW4fBdePiItsgePDVK4Oys5bzfSD
hl6aAPCe16pwvljB7yImxLJ+ytWk7OV/s10cmlaczrEtNeUjV1X9MTM=
-----END PRIVATE KEY-----
`))

	tlsConfig := TLSConfig{
		UseTLS:                true,
		SkipTLSVerify:         false,
		CAFilePath:            caFile.Name(),
		ClientCertFilePath:    certFile.Name(),
		ClientCertKeyFilePath: keyFile.Name(),
	}

	provider, err := createRfc2136TLSStubProvider(stub, tlsConfig)
	log.Infof("provider, err is: %s", err)
	require.NoError(t, err)

	rawProvider := provider.(*rfc2136Provider)

	client, err := makeClient(rawProvider, rawProvider.nameservers[0])
	log.Infof("client, err is: %v", client)
	log.Infof("client, err is: %s", err)
	require.NoError(t, err)

	assert.Equal(t, "tcp-tls", client.Net)
	assert.False(t, client.TLSConfig.InsecureSkipVerify)
	assert.Equal(t, "rfc2136-host", client.TLSConfig.ServerName)
	assert.Equal(t, uint16(tls.VersionTLS13), client.TLSConfig.MinVersion)
	assert.Equal(t, []string{"dot"}, client.TLSConfig.NextProtos)
}

func TestRfc2136GetRecords(t *testing.T) {
	stub := newStub()
	err := stub.setOutput([]string{
		"v4.barfoo.com 3600 TXT test1",
		"v1.foo.com 3600 TXT test2",
		"v2.bar.com 3600 A 8.8.8.8",
		"v3.bar.com 3600 TXT bbbb",
		"v2.foo.com 3600 CNAME cccc",
		"v1.foobar.com 3600 TXT dddd",
		"v5.foo.com 3600 DNAME target.example.com.",
	})
	require.NoError(t, err)

	provider, err := createRfc2136StubProvider(stub, "barfoo.com", "foo.com", "bar.com", "foobar.com")
	require.NoError(t, err)

	recs, err := provider.Records(t.Context())
	require.NoError(t, err)

	assert.Len(t, recs, 7)
	assert.True(t, contains(recs, "v1.foo.com"))
	assert.True(t, contains(recs, "v2.bar.com"))
	assert.True(t, contains(recs, "v2.foo.com"))

	// DNAME records are surfaced with their target as-is.
	var dname *endpoint.Endpoint
	for _, r := range recs {
		if r.RecordType == endpoint.RecordTypeDNAME {
			dname = r
			break
		}
	}
	require.NotNil(t, dname, "expected a DNAME record to be read back")
	assert.Equal(t, "v5.foo.com", dname.DNSName)
	assert.Equal(t, []string{"target.example.com"}, []string(dname.Targets))
}

func (r *gssTsigSpyStub) IncomeTransfer(m *dns.Msg, nameserver string) (chan *dns.Envelope, error) {
	r.incomeTransferMsg = m
	return r.rfc2136Stub.IncomeTransfer(m, nameserver)
}

func TestRfc2136GetRecordsGssTsig(t *testing.T) {
	spy := &gssTsigSpyStub{}
	err := spy.setOutput([]string{
		"v1.foo.com 3600 A 1.2.3.4",
		"v1.foo.com 3600 TXT \"heritage=external-dns,external-dns/owner=owner\"",
	})
	require.NoError(t, err)

	tlsConfig := TLSConfig{}
	p, err := newProvider([]string{""}, 0, []string{"foo.com"}, false, false, "", "", "", true, &endpoint.DomainFilter{}, false, 300*time.Second, true, "user", "pass", "REALM", 50, tlsConfig, "", spy)
	require.NoError(t, err)

	recs, err := p.Records(t.Context())
	require.NoError(t, err)

	assert.Len(t, recs, 2)
	assert.True(t, contains(recs, "v1.foo.com"))

	require.NotNil(t, spy.incomeTransferMsg)
	assert.Nil(t, spy.incomeTransferMsg.IsTsig(), "List() must leave signing to IncomeTransfer")
}

// startAXFRServer serves a transfer of foo.com. over TCP on a random local port
// and reports every request it receives. configure sets the server's TSIG options.
func startAXFRServer(t *testing.T, configure func(*dns.Server)) (string, chan axfrRequest) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	requests := make(chan axfrRequest, 10)
	soa, err := dns.NewRR("foo.com. 3600 IN SOA ns.foo.com. admin.foo.com. 1 3600 600 86400 300")
	require.NoError(t, err)
	a, err := dns.NewRR("v1.foo.com. 3600 IN A 1.2.3.4")
	require.NoError(t, err)

	started := make(chan struct{})
	srv := &dns.Server{
		Listener:          listener,
		NotifyStartedFunc: func() { close(started) },
		Handler: dns.HandlerFunc(func(w dns.ResponseWriter, req *dns.Msg) {
			requests <- axfrRequest{tsig: req.IsTsig(), tsigStatus: w.TsigStatus()}
			ch := make(chan *dns.Envelope, 1)
			ch <- &dns.Envelope{RR: []dns.RR{soa, a, soa}}
			close(ch)
			_ = new(dns.Transfer).Out(w, req, ch)
			_ = w.Close()
		}),
	}
	if configure != nil {
		configure(srv)
	}
	go func() { _ = srv.ActivateAndServe() }()
	<-started
	t.Cleanup(func() { _ = srv.Shutdown() })

	return listener.Addr().String(), requests
}

func newIncomeTransferProvider(t *testing.T, addr string, insecure bool, gssTsig bool, tlsConfig TLSConfig) *rfc2136Provider {
	t.Helper()
	host, port, err := net.SplitHostPort(addr)
	require.NoError(t, err)
	portNum, err := strconv.Atoi(port)
	require.NoError(t, err)

	p, err := newProvider([]string{host}, portNum, []string{"foo.com"}, insecure, false, "key", "c2VjcmV0", "hmac-sha256", true, &endpoint.DomainFilter{}, false, 300*time.Second, gssTsig, "user", "pass", "REALM", 50, tlsConfig, "", nil)
	require.NoError(t, err)
	return p.(*rfc2136Provider)
}

func drainTransfer(t *testing.T, env chan *dns.Envelope) []dns.RR {
	t.Helper()
	var rrs []dns.RR
	for e := range env {
		require.NoError(t, e.Error)
		rrs = append(rrs, e.RR...)
	}
	return rrs
}

func (h *fakeGssHandle) Generate(msg []byte, t *dns.TSIG) ([]byte, error) {
	if h.generateErr != nil {
		return nil, h.generateErr
	}
	if dns.CanonicalName(t.Algorithm) != tsig.GSS {
		return nil, dns.ErrKeyAlg
	}
	sum := sha256.Sum256(msg)
	return sum[:], nil
}

func (h *fakeGssHandle) Verify(msg []byte, t *dns.TSIG) error {
	mac, err := hex.DecodeString(t.MAC)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(msg)
	if !bytes.Equal(mac, sum[:]) {
		return dns.ErrSig
	}
	return nil
}

func (h *fakeGssHandle) Close() error {
	h.closed = true
	return h.closeErr
}

func newAxfrMsg() *dns.Msg {
	m := new(dns.Msg)
	m.SetAxfr(dns.Fqdn("foo.com"))
	return m
}

func TestRfc2136IncomeTransferInsecure(t *testing.T) {
	addr, requests := startAXFRServer(t, nil)
	p := newIncomeTransferProvider(t, addr, true, false, TLSConfig{})

	env, err := p.IncomeTransfer(newAxfrMsg(), addr)
	require.NoError(t, err)

	assert.Len(t, drainTransfer(t, env), 3)
	assert.Nil(t, (<-requests).tsig, "insecure transfer must not be signed")
}

func TestRfc2136IncomeTransferTsig(t *testing.T) {
	addr, requests := startAXFRServer(t, func(srv *dns.Server) {
		srv.TsigSecret = map[string]string{"key.": "c2VjcmV0"}
	})
	p := newIncomeTransferProvider(t, addr, false, false, TLSConfig{})

	env, err := p.IncomeTransfer(newAxfrMsg(), addr)
	require.NoError(t, err)

	assert.Len(t, drainTransfer(t, env), 3)
	req := <-requests
	require.NotNil(t, req.tsig)
	assert.NoError(t, req.tsigStatus)
}

func TestRfc2136IncomeTransferTsigAxfrInsecure(t *testing.T) {
	addr, requests := startAXFRServer(t, nil)
	p := newIncomeTransferProvider(t, addr, false, false, TLSConfig{})
	p.axfrInsecure = true

	env, err := p.IncomeTransfer(newAxfrMsg(), addr)
	require.NoError(t, err)

	assert.Len(t, drainTransfer(t, env), 3)
	assert.Nil(t, (<-requests).tsig, "insecure transfer must not be signed")
}

func TestRfc2136IncomeTransferGssTsig(t *testing.T) {
	handle := &fakeGssHandle{}
	addr, requests := startAXFRServer(t, func(srv *dns.Server) {
		srv.TsigProvider = handle
	})
	p := newIncomeTransferProvider(t, addr, false, true, TLSConfig{})
	p.gssKeyData = func(nameserver string) (string, gssTsigHandle, error) {
		assert.Equal(t, addr, nameserver)
		return "gss-key.foo.com.", handle, nil
	}

	env, err := p.IncomeTransfer(newAxfrMsg(), addr)
	require.NoError(t, err)

	assert.Len(t, drainTransfer(t, env), 3)
	assert.True(t, handle.closed, "GSS context must be released once the transfer is drained")

	req := <-requests
	require.NotNil(t, req.tsig)
	assert.Equal(t, tsig.GSS, req.tsig.Algorithm)
	assert.Equal(t, "gss-key.foo.com.", req.tsig.Hdr.Name)
	assert.NoError(t, req.tsigStatus)
}

func TestRfc2136IncomeTransferGssTsigAxfrInsecure(t *testing.T) {
	addr, requests := startAXFRServer(t, nil)
	p := newIncomeTransferProvider(t, addr, false, true, TLSConfig{})
	p.axfrInsecure = true
	p.gssKeyData = func(string) (string, gssTsigHandle, error) {
		t.Fatal("GSS-TSIG must not be negotiated for an insecure zone transfer")
		return "", nil, nil
	}

	env, err := p.IncomeTransfer(newAxfrMsg(), addr)
	require.NoError(t, err)

	assert.Len(t, drainTransfer(t, env), 3)
	assert.Nil(t, (<-requests).tsig, "insecure transfer must not be signed")
}

func TestRfc2136ListGssTsigNegotiatesOncePerNameserver(t *testing.T) {
	handle := &fakeGssHandle{}
	addr, requests := startAXFRServer(t, func(srv *dns.Server) {
		srv.TsigProvider = handle
	})
	p := newIncomeTransferProvider(t, addr, false, true, TLSConfig{})
	p.zoneNames = []string{"foo.com", "bar.com"}
	negotiations := 0
	p.gssKeyData = func(string) (string, gssTsigHandle, error) {
		negotiations++
		return "gss-key.foo.com.", handle, nil
	}

	_, err := p.List()
	require.NoError(t, err)

	assert.Equal(t, 1, negotiations, "both zones must be transferred with one GSS-TSIG context")
	assert.True(t, handle.closed, "GSS context must be released once List is done")
	assert.Nil(t, p.gssKeys)
	for range p.zoneNames {
		req := <-requests
		require.NotNil(t, req.tsig)
		assert.Equal(t, tsig.GSS, req.tsig.Algorithm)
		assert.NoError(t, req.tsigStatus)
	}
}

func TestRfc2136IncomeTransferGssTsigCloseError(t *testing.T) {
	level := log.GetLevel()
	t.Cleanup(func() { log.SetLevel(level) })
	hook := logtest.LogsUnderTestWithLogLevel(log.WarnLevel, t)

	handle := &fakeGssHandle{closeErr: errors.New("TKEY delete refused")}
	addr, _ := startAXFRServer(t, func(srv *dns.Server) {
		srv.TsigProvider = handle
	})
	p := newIncomeTransferProvider(t, addr, false, true, TLSConfig{})
	p.gssKeyData = func(string) (string, gssTsigHandle, error) {
		return "gss-key.foo.com.", handle, nil
	}

	env, err := p.IncomeTransfer(newAxfrMsg(), addr)
	require.NoError(t, err)
	drainTransfer(t, env)

	logtest.TestHelperLogContains(`failed to delete GSS-TSIG context "gss-key.foo.com.": TKEY delete refused`, hook, t)
}

// closedAddr returns a local address nothing listens on.
func closedAddr(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	addr := listener.Addr().String()
	require.NoError(t, listener.Close())
	return addr
}

// startIdleListener accepts one connection and reports how reading from it
// ended: io.EOF once the client closes it, a timeout if it is left open.
func startIdleListener(t *testing.T) (string, chan error) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })

	readErr := make(chan error, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			readErr <- err
			return
		}
		defer conn.Close()
		_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		_, err = conn.Read(make([]byte, 1))
		readErr <- err
	}()
	return listener.Addr().String(), readErr
}

func TestRfc2136IncomeTransferGssTsigNegotiationError(t *testing.T) {
	for name, handle := range map[string]*fakeGssHandle{"with handle": {}, "without handle": nil} {
		t.Run(name, func(t *testing.T) {
			addr := closedAddr(t)
			p := newIncomeTransferProvider(t, addr, false, true, TLSConfig{})
			p.gssKeyData = func(_ string) (string, gssTsigHandle, error) {
				if handle == nil {
					return "", nil, errors.New("kerberos unavailable")
				}
				return "", handle, errors.New("kerberos unavailable")
			}

			_, err := p.IncomeTransfer(newAxfrMsg(), addr)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "failed to negotiate GSS-TSIG")
			assert.Contains(t, err.Error(), "kerberos unavailable")
			if handle != nil {
				assert.True(t, handle.closed, "GSS context must be released when negotiation fails")
			}
		})
	}
}

func TestRfc2136IncomeTransferGssTsigDialError(t *testing.T) {
	addr := closedAddr(t)
	handle := &fakeGssHandle{}
	p := newIncomeTransferProvider(t, addr, false, true, TLSConfig{})
	p.gssKeyData = func(_ string) (string, gssTsigHandle, error) {
		return "gss-key.foo.com.", handle, nil
	}

	_, err := p.IncomeTransfer(newAxfrMsg(), addr)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to connect for transfer")
	assert.True(t, handle.closed, "GSS context must be released when the server cannot be reached")
}

func TestRfc2136IncomeTransferGssTsigSigningError(t *testing.T) {
	addr, readErr := startIdleListener(t)
	handle := &fakeGssHandle{generateErr: errors.New("context expired")}
	p := newIncomeTransferProvider(t, addr, false, true, TLSConfig{})
	p.gssKeyData = func(_ string) (string, gssTsigHandle, error) {
		return "gss-key.foo.com.", handle, nil
	}

	_, err := p.IncomeTransfer(newAxfrMsg(), addr)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "context expired")
	assert.True(t, handle.closed, "GSS context must be released when the request cannot be sent")
	assert.ErrorIs(t, <-readErr, io.EOF, "transfer connection must be closed when the request cannot be sent")
}

func TestRfc2136IncomeTransferTsigSigningError(t *testing.T) {
	addr, readErr := startIdleListener(t)
	p := newIncomeTransferProvider(t, addr, false, false, TLSConfig{})
	p.tsigHMAC = tsig.HMAC{p.tsigKeyName: "invalid-base64"}

	_, err := p.IncomeTransfer(newAxfrMsg(), addr)
	require.ErrorContains(t, err, "failed to sign AXFR request")
	assert.ErrorIs(t, <-readErr, io.EOF, "transfer connection must be closed when the request cannot be sent")
}

func TestRfc2136IncomeTransferTLSSetupError(t *testing.T) {
	tlsConfig := TLSConfig{
		UseTLS:     true,
		CAFilePath: filepath.Join(t.TempDir(), "missing-ca.crt"),
	}
	p := newIncomeTransferProvider(t, "127.0.0.1:53", false, false, tlsConfig)

	_, err := p.IncomeTransfer(newAxfrMsg(), "127.0.0.1:53")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "error setting up TLS")
}

func TestRfc2136IncomeTransferDialError(t *testing.T) {
	for name, insecure := range map[string]bool{"signed": false, "insecure": true} {
		t.Run(name, func(t *testing.T) {
			addr := closedAddr(t)
			p := newIncomeTransferProvider(t, addr, insecure, false, TLSConfig{})

			_, err := p.IncomeTransfer(newAxfrMsg(), addr)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "failed to connect for transfer")
		})
	}
}

// Make sure the test version of SendMessage raises an error
// if a zone update ever contains records outside of its zone
// as the TestRfc2136ApplyChanges tests all assume this
func TestRfc2136SendMessage(t *testing.T) {
	stub := newStub()

	m := new(dns.Msg)
	m.SetUpdate("foo.com.")
	rr, err := dns.NewRR(fmt.Sprintf("%s %d %s %s", "v1.foo.com.", 0, "A", "1.2.3.4"))
	m.Insert([]dns.RR{rr})

	err = stub.SendMessage(m)
	require.NoError(t, err)

	rr, err = dns.NewRR(fmt.Sprintf("%s %d %s %s", "v1.bar.com.", 0, "A", "1.2.3.4"))
	m.Insert([]dns.RR{rr})

	err = stub.SendMessage(m)
	require.Error(t, err)

	m.SetUpdate(".")
	err = stub.SendMessage(m)
	require.NoError(t, err)
}

// These tests are use the . root zone with no filters
func TestRfc2136ApplyChanges(t *testing.T) {
	stub := newStub()
	provider, err := createRfc2136StubProvider(stub)
	require.NoError(t, err)

	p := &plan.Changes{
		Create: []*endpoint.Endpoint{
			{
				DNSName:    "v1.foo.com",
				RecordType: "A",
				Targets:    []string{"1.2.3.4"},
				RecordTTL:  endpoint.TTL(400),
			},
			{
				DNSName:    "v1.foobar.com",
				RecordType: "TXT",
				Targets:    []string{"boom"},
			},
			{
				DNSName:    "ns.foobar.com",
				RecordType: "NS",
				Targets:    []string{"boom"},
			},
		},
		Delete: []*endpoint.Endpoint{
			{
				DNSName:    "v2.foo.com",
				RecordType: "A",
				Targets:    []string{"1.2.3.4"},
			},
			{
				DNSName:    "v2.foobar.com",
				RecordType: "TXT",
				Targets:    []string{"boom2"},
			},
		},
	}

	err = provider.ApplyChanges(t.Context(), p)
	require.NoError(t, err)

	assert.Len(t, stub.createMsgs, 3)
	assert.Contains(t, stub.createMsgs[0].String(), "v1.foo.com")
	assert.Contains(t, stub.createMsgs[0].String(), "1.2.3.4")

	assert.Contains(t, stub.createMsgs[1].String(), "v1.foobar.com")
	assert.Contains(t, stub.createMsgs[1].String(), "boom")

	assert.Contains(t, stub.createMsgs[2].String(), "ns.foobar.com")
	assert.Contains(t, stub.createMsgs[2].String(), "boom")

	assert.Len(t, stub.updateMsgs, 2)
	assert.Contains(t, stub.updateMsgs[0].String(), "v2.foo.com")
	assert.Contains(t, stub.updateMsgs[1].String(), "v2.foobar.com")
}

// These tests all use the foo.com and foobar.com zones with no filters
// createMsgs and updateMsgs need sorted when are used
func TestRfc2136ApplyChangesWithZones(t *testing.T) {
	stub := newStub()
	provider, err := createRfc2136StubProviderWithZones(stub)
	require.NoError(t, err)

	p := &plan.Changes{
		Create: []*endpoint.Endpoint{
			{
				DNSName:    "v1.foo.com",
				RecordType: "A",
				Targets:    []string{"1.2.3.4"},
				RecordTTL:  endpoint.TTL(400),
			},
			{
				DNSName:    "v1.foobar.com",
				RecordType: "TXT",
				Targets:    []string{"boom"},
			},
			{
				DNSName:    "ns.foobar.com",
				RecordType: "NS",
				Targets:    []string{"boom"},
			},
		},
		Delete: []*endpoint.Endpoint{
			{
				DNSName:    "v2.foo.com",
				RecordType: "A",
				Targets:    []string{"1.2.3.4"},
			},
			{
				DNSName:    "v2.foobar.com",
				RecordType: "TXT",
				Targets:    []string{"boom2"},
			},
		},
	}

	err = provider.ApplyChanges(t.Context(), p)
	require.NoError(t, err)

	assert.Len(t, stub.createMsgs, 3)
	createMsgs := getSortedChanges(stub.createMsgs)
	assert.Len(t, createMsgs, 3)

	assert.Contains(t, createMsgs[0], "v1.foo.com")
	assert.Contains(t, createMsgs[0], "1.2.3.4")

	assert.Contains(t, createMsgs[1], "v1.foobar.com")
	assert.Contains(t, createMsgs[1], "boom")

	assert.Contains(t, createMsgs[2], "ns.foobar.com")
	assert.Contains(t, createMsgs[2], "boom")

	assert.Len(t, stub.updateMsgs, 2)
	updateMsgs := getSortedChanges(stub.updateMsgs)
	assert.Len(t, updateMsgs, 2)

	assert.Contains(t, updateMsgs[0], "v2.foo.com")
	assert.Contains(t, updateMsgs[1], "v2.foobar.com")
}

func TestRfc2136ApplyChangesWithMixedCaseZone(t *testing.T) {
	stub := newStub()
	provider, err := createRfc2136StubProvider(stub, "EXAMPLE.COM")
	require.NoError(t, err)

	err = provider.ApplyChanges(t.Context(), &plan.Changes{
		Create: []*endpoint.Endpoint{{
			DNSName:    "www.example.com",
			RecordType: endpoint.RecordTypeA,
			Targets:    []string{"192.0.2.1"},
		}},
	})
	require.NoError(t, err)
	require.Len(t, stub.createMsgs, 1)
	assert.Equal(t, "example.com.", stub.createMsgs[0].Question[0].Name)
}

// These tests use the foo.com and foobar.com zones and with filters set to both zones
// createMsgs and updateMsgs need sorted when are used
func TestRfc2136ApplyChangesWithZonesFilters(t *testing.T) {
	stub := newStub()
	provider, err := createRfc2136StubProviderWithZonesFilters(stub)
	require.NoError(t, err)

	p := &plan.Changes{
		Create: []*endpoint.Endpoint{
			{
				DNSName:    "v1.foo.com",
				RecordType: "A",
				Targets:    []string{"1.2.3.4"},
				RecordTTL:  endpoint.TTL(400),
			},
			{
				DNSName:    "v1.foobar.com",
				RecordType: "TXT",
				Targets:    []string{"boom"},
			},
			{
				DNSName:    "ns.foobar.com",
				RecordType: "NS",
				Targets:    []string{"boom"},
			},
			{
				DNSName:    "filtered-out.foo.bar",
				RecordType: "A",
				Targets:    []string{"1.2.3.4"},
				RecordTTL:  endpoint.TTL(400),
			},
		},
		Delete: []*endpoint.Endpoint{
			{
				DNSName:    "v2.foo.com",
				RecordType: "A",
				Targets:    []string{"1.2.3.4"},
			},
			{
				DNSName:    "v2.foobar.com",
				RecordType: "TXT",
				Targets:    []string{"boom2"},
			},
		},
	}

	err = provider.ApplyChanges(t.Context(), p)
	require.NoError(t, err)

	assert.Len(t, stub.createMsgs, 3)
	createMsgs := getSortedChanges(stub.createMsgs)
	assert.Len(t, createMsgs, 3)

	assert.Contains(t, createMsgs[0], "v1.foo.com")
	assert.Contains(t, createMsgs[0], "1.2.3.4")

	assert.Contains(t, createMsgs[1], "v1.foobar.com")
	assert.Contains(t, createMsgs[1], "boom")

	assert.Contains(t, createMsgs[2], "ns.foobar.com")
	assert.Contains(t, createMsgs[2], "boom")

	for _, s := range createMsgs {
		assert.NotContains(t, s, "filtered-out.foo.bar")
	}

	assert.Len(t, stub.updateMsgs, 2)
	updateMsgs := getSortedChanges(stub.updateMsgs)
	assert.Len(t, updateMsgs, 2)

	assert.Contains(t, updateMsgs[0], "v2.foo.com")
	assert.Contains(t, updateMsgs[1], "v2.foobar.com")

}

func TestRfc2136ApplyChangesAllFilteredSendsNothing(t *testing.T) {
	stub := newStub()
	provider, err := createRfc2136StubProviderWithZonesFilters(stub)
	require.NoError(t, err)

	p := &plan.Changes{
		Create: []*endpoint.Endpoint{
			{
				DNSName:    "filtered-out.foo.bar",
				RecordType: "A",
				Targets:    []string{"1.2.3.4"},
				RecordTTL:  endpoint.TTL(400),
			},
		},
		UpdateOld: []*endpoint.Endpoint{
			{
				DNSName:    "filtered-out.foo.bar",
				RecordType: "A",
				Targets:    []string{"1.2.3.4"},
				RecordTTL:  endpoint.TTL(400),
			},
		},
		UpdateNew: []*endpoint.Endpoint{
			{
				DNSName:    "filtered-out.foo.bar",
				RecordType: "A",
				Targets:    []string{"5.6.7.8"},
				RecordTTL:  endpoint.TTL(400),
			},
		},
		Delete: []*endpoint.Endpoint{
			{
				DNSName:    "filtered-out.foo.bar",
				RecordType: "A",
				Targets:    []string{"1.2.3.4"},
			},
		},
	}

	err = provider.ApplyChanges(t.Context(), p)
	require.NoError(t, err)

	assert.Zero(t, stub.sendCount)
	assert.Empty(t, stub.createMsgs)
	assert.Empty(t, stub.updateMsgs)
}

func TestRfc2136ApplyChangesInvalidTargetSendsNothing(t *testing.T) {
	stub := newStub()
	providerInstance, err := createRfc2136StubProviderWithZonesFilters(stub)
	require.NoError(t, err)

	p := &plan.Changes{
		UpdateOld: []*endpoint.Endpoint{
			{
				DNSName:    "txt.foo.com",
				RecordType: "A",
				Targets:    []string{"1.2.3.4"},
				RecordTTL:  endpoint.TTL(400),
			},
		},
		UpdateNew: []*endpoint.Endpoint{
			{
				DNSName:    "txt.foo.com",
				RecordType: "TXT",
				Targets:    []string{`"a"b"`},
				RecordTTL:  endpoint.TTL(400),
			},
		},
	}

	err = providerInstance.ApplyChanges(t.Context(), p)
	require.Error(t, err)
	require.ErrorIs(t, err, provider.SoftError)
	assert.Contains(t, err.Error(), "txt.foo.com")
	// A partial update (delete without add) must not reach the nameserver.
	assert.Zero(t, stub.sendCount)
}

func TestRfc2136ApplyChangesWithDifferentTTLs(t *testing.T) {
	stub := newStub()

	provider, err := createRfc2136StubProvider(stub)
	require.NoError(t, err)

	p := &plan.Changes{
		Create: []*endpoint.Endpoint{
			{
				DNSName:    "v1.foo.com",
				RecordType: "A",
				Targets:    []string{"2.1.1.1"},
				RecordTTL:  endpoint.TTL(400),
			},
			{
				DNSName:    "v2.foo.com",
				RecordType: "A",
				Targets:    []string{"3.2.2.2"},
				RecordTTL:  endpoint.TTL(200),
			},
			{
				DNSName:    "v3.foo.com",
				RecordType: "A",
				Targets:    []string{"4.3.3.3"},
			},
		},
	}

	err = provider.ApplyChanges(t.Context(), p)
	require.NoError(t, err)

	createRecords := extractUpdateSectionFromMessage(stub.createMsgs[0])
	assert.Len(t, createRecords, 3)
	assert.Contains(t, createRecords[0], "v1.foo.com")
	assert.Contains(t, createRecords[0], "2.1.1.1")
	assert.Contains(t, createRecords[0], "400")
	assert.Contains(t, createRecords[1], "v2.foo.com")
	assert.Contains(t, createRecords[1], "3.2.2.2")
	assert.Contains(t, createRecords[1], "300")
	assert.Contains(t, createRecords[2], "v3.foo.com")
	assert.Contains(t, createRecords[2], "4.3.3.3")
	assert.Contains(t, createRecords[2], "300")
}

func TestRfc2136AdjustEndpointsAppliesMinTTL(t *testing.T) {
	tlsConfig := TLSConfig{}
	stub := newStub()
	p, err := newProvider([]string{""}, 0, nil, false, false, "key", "secret", "hmac-sha512", true, &endpoint.DomainFilter{}, false, 3600*time.Second, false, "", "", "", 50, tlsConfig, "", stub)
	require.NoError(t, err)

	endpoints := []*endpoint.Endpoint{
		endpoint.NewEndpointWithTTL("below.example.com", endpoint.RecordTypeA, endpoint.TTL(60), "1.2.3.4"),
		endpoint.NewEndpointWithTTL("above.example.com", endpoint.RecordTypeA, endpoint.TTL(7200), "1.2.3.5"),
		endpoint.NewEndpoint("unconfigured.example.com", endpoint.RecordTypeA, "1.2.3.6"),
	}

	adjusted, err := p.AdjustEndpoints(endpoints)
	require.NoError(t, err)
	require.Len(t, adjusted, 3)

	assert.Equal(t, endpoint.TTL(3600), adjusted[0].RecordTTL, "TTL below minTTL should be raised")
	assert.Equal(t, endpoint.TTL(7200), adjusted[1].RecordTTL, "TTL above minTTL should be preserved")
	assert.False(t, adjusted[2].RecordTTL.IsConfigured(), "unconfigured TTL should remain unconfigured")
}

func TestRfc2136MinTTLKeepsReconcileStable(t *testing.T) {
	tlsConfig := TLSConfig{}
	stub := newStub()
	p, err := newProvider([]string{""}, 0, nil, false, false, "key", "secret", "hmac-sha512", true, &endpoint.DomainFilter{}, false, 3600*time.Second, false, "", "", "", 50, tlsConfig, "", stub)
	require.NoError(t, err)

	endpoints := []*endpoint.Endpoint{
		endpoint.NewEndpointWithTTL("below.example.com", endpoint.RecordTypeA, endpoint.TTL(60), "1.2.3.4"),
	}

	adjusted, err := p.AdjustEndpoints(endpoints)
	require.NoError(t, err)
	require.Len(t, adjusted, 1)
	assert.Equal(t, endpoint.TTL(3600), adjusted[0].RecordTTL)

	m := new(dns.Msg)
	m.SetUpdate(".")
	err = p.(*rfc2136Provider).AddRecord(m, adjusted[0])
	require.NoError(t, err)
	require.Len(t, m.Ns, 1)
	assert.Equal(t, uint32(adjusted[0].RecordTTL), m.Ns[0].Header().Ttl)
}

func TestRfc2136ApplyChangesWithUpdate(t *testing.T) {
	stub := newStub()

	provider, err := createRfc2136StubProvider(stub)
	require.NoError(t, err)

	p := &plan.Changes{
		Create: []*endpoint.Endpoint{
			{
				DNSName:    "v1.foo.com",
				RecordType: "A",
				Targets:    []string{"1.2.3.4"},
				RecordTTL:  endpoint.TTL(400),
			},
			{
				DNSName:    "v1.foobar.com",
				RecordType: "TXT",
				Targets:    []string{"boom"},
			},
		},
	}

	err = provider.ApplyChanges(t.Context(), p)
	require.NoError(t, err)

	p = &plan.Changes{
		UpdateOld: []*endpoint.Endpoint{
			{
				DNSName:    "v1.foo.com",
				RecordType: "A",
				Targets:    []string{"1.2.3.4"},
				RecordTTL:  endpoint.TTL(400),
			},
			{
				DNSName:    "v1.foobar.com",
				RecordType: "TXT",
				Targets:    []string{"boom"},
			},
		},
		UpdateNew: []*endpoint.Endpoint{
			{
				DNSName:    "v1.foo.com",
				RecordType: "A",
				Targets:    []string{"1.2.3.5"},
				RecordTTL:  endpoint.TTL(400),
			},
			{
				DNSName:    "v1.foobar.com",
				RecordType: "TXT",
				Targets:    []string{"kablui"},
			},
		},
	}

	err = provider.ApplyChanges(t.Context(), p)
	require.NoError(t, err)

	assert.Len(t, stub.createMsgs, 4)
	assert.Len(t, stub.updateMsgs, 2)

	assert.Contains(t, stub.createMsgs[0].String(), "v1.foo.com")
	assert.Contains(t, stub.createMsgs[0].String(), "1.2.3.4")
	assert.Contains(t, stub.createMsgs[2].String(), "v1.foo.com")
	assert.Contains(t, stub.createMsgs[2].String(), "1.2.3.5")

	assert.Contains(t, stub.updateMsgs[0].String(), "v1.foo.com")
	assert.Contains(t, stub.updateMsgs[0].String(), "1.2.3.4")

	assert.Contains(t, stub.createMsgs[1].String(), "v1.foobar.com")
	assert.Contains(t, stub.createMsgs[1].String(), "boom")
	assert.Contains(t, stub.createMsgs[3].String(), "v1.foobar.com")
	assert.Contains(t, stub.createMsgs[3].String(), "kablui")

	assert.Contains(t, stub.updateMsgs[1].String(), "v1.foobar.com")
	assert.Contains(t, stub.updateMsgs[1].String(), "boom")
}

func TestChunkBy(t *testing.T) {
	var records []*endpoint.Endpoint

	for range 10 {
		records = append(records, &endpoint.Endpoint{
			DNSName:    "v1.foo.com",
			RecordType: "A",
			Targets:    []string{"1.1.2.2"},
			RecordTTL:  endpoint.TTL(400),
		})
	}

	chunks := chunkBy(records, 2)
	if len(chunks) != 5 {
		t.Errorf("incorrect number of chunks returned")
	}
}

func contains(arr []*endpoint.Endpoint, name string) bool {
	for _, a := range arr {
		if a.DNSName == name {
			return true
		}
	}
	return false
}

// TestCreateRfc2136StubProviderWithHosts validates the stub provider initializes with multiple nameservers.
func TestCreateRfc2136StubProviderWithHosts(t *testing.T) {
	stub := newStub()
	provider, err := createRfc2136StubProviderWithHosts(stub)
	require.NoError(t, err)

	rawProvider, ok := provider.(*rfc2136Provider)
	assert.True(t, ok, "expected provider to be of type *rfc2136Provider")

	assert.Len(t, rawProvider.nameservers, 3)
	assert.Equal(t, "rfc2136-host1:0", rawProvider.nameservers[0])
	assert.Equal(t, "rfc2136-host2:0", rawProvider.nameservers[1])
	assert.Equal(t, "rfc2136-host3:0", rawProvider.nameservers[2])
}

// TestRoundRobinLoadBalancing tests the round-robin load balancing strategy.
func TestRoundRobinLoadBalancing(t *testing.T) {
	stub := newStubLB("round-robin", []string{"rfc2136-host1", "rfc2136-host2", "rfc2136-host3"})
	_, err := createRfc2136StubProviderWithStrategy(stub, "round-robin")
	require.NoError(t, err)

	m := new(dns.Msg)
	m.SetUpdate("foo.com.")
	rr, err := dns.NewRR(fmt.Sprintf("%s %d %s %s", "v1.foo.com.", 0, "A", "1.2.3.4"))
	m.Insert([]dns.RR{rr})

	for i := range 10 {
		err := stub.SendMessage(m)
		require.NoError(t, err)
		expectedNameserver := "rfc2136-host" + strconv.Itoa((i%3)+1)
		assert.Equal(t, expectedNameserver, stub.lastNameserver)
	}
}

// TestRandomLoadBalancing tests the random load balancing strategy.
func TestRandomLoadBalancing(t *testing.T) {
	stub := newStubLB("random", []string{"rfc2136-host1", "rfc2136-host2", "rfc2136-host3"})
	_, err := createRfc2136StubProviderWithStrategy(stub, "random")
	require.NoError(t, err)

	m := new(dns.Msg)
	m.SetUpdate("foo.com.")
	rr, err := dns.NewRR(fmt.Sprintf("%s %d %s %s", "v1.foo.com.", 0, "A", "1.2.3.4"))
	m.Insert([]dns.RR{rr})

	nameserverCounts := map[string]int{}

	for range 25 {
		err := stub.SendMessage(m)
		require.NoError(t, err)
		nameserverCounts[stub.lastNameserver]++
	}

	assert.Greater(t, len(nameserverCounts), 1, "Expected multiple nameservers to be used in random strategy")
}

// TestGetNextNameserverRandomUsesEveryHost checks that the random strategy
// can pick any configured host, including the first one, for both rotations.
func TestGetNextNameserverRandomUsesEveryHost(t *testing.T) {
	for _, op := range []nameserverOp{nameserverOpList, nameserverOpSend} {
		r := &rfc2136Provider{
			nameservers:           []string{"ns1:53", "ns2:53", "ns3:53"},
			loadBalancingStrategy: "random",
			randGen:               rand.New(rand.NewSource(1)),
		}

		seen := map[string]int{}
		for range 300 {
			seen[r.getNextNameserverFor(op)]++
		}

		assert.Len(t, seen, 3, "every nameserver should be picked at least once: %v", seen)
		assert.Positive(t, seen["ns1:53"], "the first nameserver was never picked")
	}
}

// TestGetNextNameserverRandomTracksPick checks that the random strategy
// stores the host it picked, so a failure warning names the right host.
func TestGetNextNameserverRandomTracksPick(t *testing.T) {
	r := &rfc2136Provider{
		nameservers:           []string{"ns1:53", "ns2:53", "ns3:53"},
		loadBalancingStrategy: "random",
		randGen:               rand.New(rand.NewSource(2)),
	}

	for range 50 {
		picked := r.getNextNameserverFor(nameserverOpSend)
		counter, _ := r.rotationStateFor(nameserverOpSend)
		require.Equal(t, picked, r.nameservers[*counter])
	}
}

// TestGetNextNameserverRandomTwoHosts checks that with two hosts the random
// strategy uses both of them instead of sticking to the second one.
func TestGetNextNameserverRandomTwoHosts(t *testing.T) {
	r := &rfc2136Provider{
		nameservers:           []string{"ns1:53", "ns2:53"},
		loadBalancingStrategy: "random",
		randGen:               rand.New(rand.NewSource(3)),
	}

	seen := map[string]int{}
	for range 100 {
		seen[r.getNextNameserverFor(nameserverOpSend)]++
	}

	assert.Len(t, seen, 2, "both nameservers should be picked: %v", seen)
}

// TestGetNextNameserverListAndSendCountersAreIndependent guards against the
// regression described in https://github.com/kubernetes-sigs/external-dns/issues/6562:
// AXFR/list and update/send nameserver rotation shared a single counter, so a
// read advancing it would deterministically skew the following write onto a
// different nameserver.
func TestGetNextNameserverListAndSendCountersAreIndependent(t *testing.T) {
	r := &rfc2136Provider{
		nameservers:           []string{"ns1:53", "ns2:53", "ns3:53"},
		loadBalancingStrategy: "round-robin",
	}

	// Advance only the list counter, as repeated AXFR attempts within a
	// single List() call would.
	assert.Equal(t, "ns1:53", r.getNextNameserverFor(nameserverOpList))
	assert.Equal(t, "ns2:53", r.getNextNameserverFor(nameserverOpList))

	// Send rotation must be unaffected by List()'s advancement and still
	// start from the first nameserver.
	assert.Equal(t, "ns1:53", r.getNextNameserverFor(nameserverOpSend))
	assert.Equal(t, "ns2:53", r.getNextNameserverFor(nameserverOpSend))

	// Both counters keep rotating independently from here on.
	assert.Equal(t, "ns3:53", r.getNextNameserverFor(nameserverOpList))
	assert.Equal(t, "ns3:53", r.getNextNameserverFor(nameserverOpSend))
}

// TestGetNextNameserverListAndSendLastErrAreIndependent guards against the
// same class of regression for the failover state: under the default
// (failover) strategy, a List()/AXFR failure must not cause the following
// Send()/update rotation to fail over too, and vice versa.
func TestGetNextNameserverListAndSendLastErrAreIndependent(t *testing.T) {
	r := &rfc2136Provider{
		nameservers: []string{"ns1:53", "ns2:53", "ns3:53"},
	}

	// Simulate a failed AXFR attempt.
	r.listLastErr = errors.New("boom")

	// Send rotation must be unaffected by List()'s failure and must not
	// fail over to the next nameserver.
	assert.Equal(t, "ns1:53", r.getNextNameserverFor(nameserverOpSend))
	assert.Equal(t, "ns1:53", r.getNextNameserverFor(nameserverOpSend))

	// List rotation, however, must fail over since its own last error was set.
	assert.Equal(t, "ns2:53", r.getNextNameserverFor(nameserverOpList))
}

// TestRfc2136ApplyChangesWithMultipleChunks tests Updates with multiple chunks
func TestRfc2136ApplyChangesWithMultipleChunks(t *testing.T) {
	stub := newStub()

	provider, err := createRfc2136StubProviderWithBatchChangeSize(stub, 2)
	require.NoError(t, err)

	var oldRecords []*endpoint.Endpoint
	var newRecords []*endpoint.Endpoint

	for i := 1; i <= 4; i++ {
		oldRecords = append(oldRecords, &endpoint.Endpoint{
			DNSName:    fmt.Sprintf("%s%d%s", "v", i, ".foo.com"),
			RecordType: "A",
			Targets:    []string{fmt.Sprintf("10.0.0.%d", i)},
			RecordTTL:  endpoint.TTL(400),
		})
		newRecords = append(newRecords, &endpoint.Endpoint{
			DNSName:    fmt.Sprintf("%s%d%s", "v", i, ".foo.com"),
			RecordType: "A",
			Targets:    []string{fmt.Sprintf("10.0.1.%d", i)},
			RecordTTL:  endpoint.TTL(400),
		})
	}

	p := &plan.Changes{
		UpdateOld: oldRecords,
		UpdateNew: newRecords,
	}

	err = provider.ApplyChanges(t.Context(), p)
	require.NoError(t, err)

	assert.Len(t, stub.updateMsgs, 4)

	assert.Contains(t, stub.updateMsgs[0].String(), "\nv1.foo.com.\t0\tNONE\tA\t10.0.0.1\nv1.foo.com.\t400\tIN\tA\t10.0.1.1\n")
	assert.Contains(t, stub.updateMsgs[0].String(), "\nv2.foo.com.\t0\tNONE\tA\t10.0.0.2\nv2.foo.com.\t400\tIN\tA\t10.0.1.2\n")
	assert.Contains(t, stub.updateMsgs[2].String(), "\nv3.foo.com.\t0\tNONE\tA\t10.0.0.3\nv3.foo.com.\t400\tIN\tA\t10.0.1.3\n")
	assert.Contains(t, stub.updateMsgs[2].String(), "\nv4.foo.com.\t0\tNONE\tA\t10.0.0.4\nv4.foo.com.\t400\tIN\tA\t10.0.1.4\n")
}

func (r *failingRfc2136Stub) SendMessage(_ *dns.Msg) error {
	return fmt.Errorf("failed to connect: dial tcp: lookup unreachable-nameserver: no such host")
}

func (r *failingRfc2136Stub) IncomeTransfer(_ *dns.Msg, _ string) (chan *dns.Envelope, error) {
	return nil, fmt.Errorf("failed to connect for transfer: dial tcp: lookup unreachable-nameserver: no such host")
}

// Test that nameserver failures return SoftError to prevent crashes
func TestRfc2136NameserverFailureReturnsSoftError(t *testing.T) {
	// Create a stub that will fail all operations
	failingStub := &failingRfc2136Stub{
		output:                make([]*dns.Envelope, 0),
		updateMsgs:            make([]*dns.Msg, 0),
		createMsgs:            make([]*dns.Msg, 0),
		nameservers:           []string{"unreachable-nameserver:53"},
		randGen:               rand.New(rand.NewSource(time.Now().UnixNano())),
		loadBalancingStrategy: "round-robin",
	}

	tlsConfig := TLSConfig{
		UseTLS:                false,
		SkipTLSVerify:         false,
		CAFilePath:            "",
		ClientCertFilePath:    "",
		ClientCertKeyFilePath: "",
	}

	providerInstance, err := newProvider(
		[]string{"unreachable-nameserver"},
		53,
		[]string{"example.com"},
		false,
		false,
		"key",
		"secret",
		"hmac-sha512",
		true,
		&endpoint.DomainFilter{},
		false,
		300*time.Second,
		false,
		"",
		"",
		"",
		50,
		tlsConfig,
		"round-robin",
		failingStub,
	)
	require.NoError(t, err)

	// Test that Records() returns a SoftError when nameserver fails
	_, err = providerInstance.Records(t.Context())
	require.Error(t, err)
	require.ErrorIs(t, err, provider.SoftError, "Expected SoftError when nameserver fails")

	// Test that ApplyChanges() returns a SoftError when nameserver fails
	p := &plan.Changes{
		Create: []*endpoint.Endpoint{
			{
				DNSName:    "test.example.com",
				RecordType: "A",
				Targets:    []string{"1.2.3.4"},
			},
		},
	}
	err = providerInstance.ApplyChanges(t.Context(), p)
	require.Error(t, err)
	assert.ErrorIs(t, err, provider.SoftError, "Expected SoftError when nameserver fails in ApplyChanges")
}

func (r *axfrEnvelopeErrorStub) IncomeTransfer(_ *dns.Msg, _ string) (chan *dns.Envelope, error) {
	outChan := make(chan *dns.Envelope)
	go func() {
		// Partial records must not be returned on a failed transfer.
		outChan <- &dns.Envelope{
			RR: []dns.RR{
				&dns.A{
					Hdr: dns.RR_Header{
						Name:   "test.example.com.",
						Rrtype: dns.TypeA,
						Class:  dns.ClassINET,
						Ttl:    300,
					},
					A: net.ParseIP("1.2.3.4"),
				},
			},
		}
		outChan <- &dns.Envelope{Error: fmt.Errorf("i/o timeout")}
		close(outChan)
	}()
	return outChan, nil
}

// An AXFR error envelope must surface as a SoftError, not a (partial, nil) result.
func TestRfc2136AxfrEnvelopeErrorReturnsSoftError(t *testing.T) {
	stub := &axfrEnvelopeErrorStub{
		output:                make([]*dns.Envelope, 0),
		updateMsgs:            make([]*dns.Msg, 0),
		createMsgs:            make([]*dns.Msg, 0),
		nameservers:           []string{"nameserver:53"},
		randGen:               rand.New(rand.NewSource(time.Now().UnixNano())),
		loadBalancingStrategy: "round-robin",
	}

	tlsConfig := TLSConfig{
		UseTLS:                false,
		SkipTLSVerify:         false,
		CAFilePath:            "",
		ClientCertFilePath:    "",
		ClientCertKeyFilePath: "",
	}

	providerInstance, err := newProvider(
		[]string{"nameserver"},
		53,
		[]string{"example.com"},
		false,
		false,
		"key",
		"secret",
		"hmac-sha512",
		true,
		&endpoint.DomainFilter{},
		false,
		300*time.Second,
		false,
		"",
		"",
		"",
		50,
		tlsConfig,
		"round-robin",
		stub,
	)
	require.NoError(t, err)
	records, err := providerInstance.Records(t.Context())
	require.ErrorIs(t, err, provider.SoftError, "Expected SoftError when AXFR envelope carries an error")
	assert.Empty(t, records, "Expected no records returned when AXFR envelope carries an error")
}

func (r *axfrFailoverStub) IncomeTransfer(_ *dns.Msg, _ string) (chan *dns.Envelope, error) {
	r.calls++
	outChan := make(chan *dns.Envelope)
	if r.calls == 1 {
		go func() {
			outChan <- &dns.Envelope{Error: fmt.Errorf("i/o timeout on ns1")}
			close(outChan)
		}()
		return outChan, nil
	}
	go func() {
		outChan <- &dns.Envelope{
			RR: []dns.RR{
				&dns.A{
					Hdr: dns.RR_Header{
						Name:   "failover.example.com.",
						Rrtype: dns.TypeA,
						Class:  dns.ClassINET,
						Ttl:    300,
					},
					A: net.ParseIP("2.3.4.5"),
				},
			},
		}
		close(outChan)
	}()
	return outChan, nil
}

// Regression: lastErr was not cleared on a successful retry, so the post-loop
// guard fired even after a later nameserver returned a clean transfer.
func TestRfc2136AxfrFailoverSucceedsAfterEnvelopeError(t *testing.T) {
	stub := &axfrFailoverStub{
		output:                make([]*dns.Envelope, 0),
		updateMsgs:            make([]*dns.Msg, 0),
		createMsgs:            make([]*dns.Msg, 0),
		nameservers:           []string{"ns1:53", "ns2:53"},
		randGen:               rand.New(rand.NewSource(time.Now().UnixNano())),
		loadBalancingStrategy: "round-robin",
	}

	tlsConfig := TLSConfig{
		UseTLS:                false,
		SkipTLSVerify:         false,
		CAFilePath:            "",
		ClientCertFilePath:    "",
		ClientCertKeyFilePath: "",
	}

	providerInstance, err := newProvider(
		[]string{"ns1", "ns2"},
		53,
		[]string{"example.com"},
		false,
		false,
		"key",
		"secret",
		"hmac-sha512",
		true,
		&endpoint.DomainFilter{},
		false,
		300*time.Second,
		false,
		"",
		"",
		"",
		50,
		tlsConfig,
		"round-robin",
		stub,
	)
	require.NoError(t, err)

	endpoints, err := providerInstance.Records(t.Context())
	require.NoError(t, err, "Expected nil error when second nameserver succeeds after first fails")
	assert.NotEmpty(t, endpoints, "Expected records from the successful second nameserver")
}

func (r *axfrConnectFailoverStub) IncomeTransfer(m *dns.Msg, nameserver string) (chan *dns.Envelope, error) {
	r.nameserversTried = append(r.nameserversTried, nameserver)
	if len(r.nameserversTried) == 1 {
		return nil, fmt.Errorf("failed to connect for transfer: dial tcp %s: connection refused", nameserver)
	}
	return r.rfc2136Stub.IncomeTransfer(m, nameserver)
}

func TestRfc2136AxfrFailoverSucceedsAfterConnectError(t *testing.T) {
	stub := &axfrConnectFailoverStub{}
	require.NoError(t, stub.setOutput([]string{
		"v1.foo.com 3600 A 1.2.3.4",
	}))

	providerInstance, err := newProvider([]string{"ns1", "ns2"}, 53, []string{"foo.com"}, false, false, "key", "secret", "hmac-sha512", true, &endpoint.DomainFilter{}, false, 300*time.Second, false, "", "", "", 50, TLSConfig{}, "round-robin", stub)
	require.NoError(t, err)

	recs, err := providerInstance.Records(t.Context())
	require.NoError(t, err, "Expected nil error when second nameserver succeeds after first fails to connect")
	assert.Len(t, recs, 1)
	assert.True(t, contains(recs, "v1.foo.com"))
	assert.Equal(t, []string{"ns1:53", "ns2:53"}, stub.nameserversTried)
}

// startHangupServer reads one transfer request, reports its TSIG and hangs up
// without answering.
func startHangupServer(t *testing.T) (string, chan *dns.TSIG) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })

	seen := make(chan *dns.TSIG, 1)
	go func() {
		raw, err := listener.Accept()
		if err != nil {
			return
		}
		defer raw.Close()
		req := new(dns.Msg)
		if wire, err := (&dns.Conn{Conn: raw}).ReadMsgHeader(nil); err == nil && req.Unpack(wire) == nil {
			seen <- req.IsTsig()
			return
		}
		seen <- nil
	}()
	return listener.Addr().String(), seen
}

// Regression: one message shared by all nameservers left every retry unsigned.
func TestRfc2136AxfrSignsEveryNameserverAttempt(t *testing.T) {
	first, firstTsig := startHangupServer(t)
	second, requests := startAXFRServer(t, func(srv *dns.Server) {
		srv.TsigSecret = map[string]string{"key.": "c2VjcmV0"}
	})
	p := newIncomeTransferProvider(t, second, false, false, TLSConfig{})
	p.nameservers = []string{first, second}

	records, err := p.List()
	require.NoError(t, err)
	assert.NotEmpty(t, records, "Expected records from the successful second nameserver")
	assert.NotNil(t, <-firstTsig, "Expected the first nameserver attempt to carry a TSIG record")
	req := <-requests
	require.NotNil(t, req.tsig, "Expected the retry to carry a TSIG record")
	assert.NoError(t, req.tsigStatus)
}

func TestRfc2136MissingAXFRWarns(t *testing.T) {
	const warning = "--rfc2136-axfr is not set"

	tests := []struct {
		name     string
		policy   string
		axfr     bool
		wantWarn bool
	}{
		{
			name:     "sync without axfr warns",
			policy:   "sync",
			axfr:     false,
			wantWarn: true,
		},
		{
			name:     "sync with axfr is silent",
			policy:   "sync",
			axfr:     true,
			wantWarn: false,
		},
		{
			name:     "upsert-only without axfr warns",
			policy:   "upsert-only",
			axfr:     false,
			wantWarn: true,
		},
		{
			name:     "create-only without axfr is silent",
			policy:   "create-only",
			axfr:     false,
			wantWarn: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			hook := logtest.LogsUnderTestWithLogLevel(log.WarnLevel, t)

			cfg := &externaldns.Config{
				Policy:          tt.policy,
				RFC2136Host:     []string{"rfc2136-host"},
				RFC2136Insecure: true,
				RFC2136AXFR:     tt.axfr,
			}
			_, err := New(t.Context(), cfg, &endpoint.DomainFilter{})
			require.NoError(t, err)

			if tt.wantWarn {
				logtest.TestHelperLogContains(warning, hook, t)
			} else {
				logtest.TestHelperLogNotContains(warning, hook, t)
			}
		})
	}
}

func TestRFC2136ShouldSignAXFR(t *testing.T) {
	tests := []struct {
		name         string
		insecure     bool
		gssTsig      bool
		axfrInsecure bool
		want         bool
	}{
		{
			name:         "no flags set signs the transfer",
			insecure:     false,
			gssTsig:      false,
			axfrInsecure: false,
			want:         true,
		},
		{
			name:         "axfrInsecure alone leaves the transfer unsigned",
			insecure:     false,
			gssTsig:      false,
			axfrInsecure: true,
			want:         false,
		},
		{
			name:         "gssTsig alone signs the transfer",
			insecure:     false,
			gssTsig:      true,
			axfrInsecure: false,
			want:         true,
		},
		{
			name:         "gssTsig with axfrInsecure leaves the transfer unsigned",
			insecure:     false,
			gssTsig:      true,
			axfrInsecure: true,
			want:         false,
		},
		{
			name:         "insecure alone leaves the transfer unsigned",
			insecure:     true,
			gssTsig:      false,
			axfrInsecure: false,
			want:         false,
		},
		{
			name:         "insecure with axfrInsecure leaves the transfer unsigned",
			insecure:     true,
			gssTsig:      false,
			axfrInsecure: true,
			want:         false,
		},
		{
			name:         "insecure with gssTsig leaves the transfer unsigned",
			insecure:     true,
			gssTsig:      true,
			axfrInsecure: false,
			want:         false,
		},
		{
			name:         "all three set leaves the transfer unsigned",
			insecure:     true,
			gssTsig:      true,
			axfrInsecure: true,
			want:         false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := &rfc2136Provider{
				insecure:     tt.insecure,
				gssTsig:      tt.gssTsig,
				axfrInsecure: tt.axfrInsecure,
			}
			assert.Equal(t, tt.want, r.shouldSignAXFR())
		})
	}
}

func TestRrTargetForTXT(t *testing.T) {
	// holds the character-strings in miekg/dns presentation form.
	tests := []struct {
		name     string
		target   string
		expected []string
	}{
		{name: "plain value", target: "test", expected: []string{"test"}},
		{name: "semicolons are not comments", target: txtDMARC, expected: []string{txtDMARC}},
		{name: "spaces stay in one string", target: "v=spf1 mx -all", expected: []string{"v=spf1 mx -all"}},
		{name: "quotes are literal", target: `say "hi"`, expected: []string{`say \"hi\"`}},
		{name: "backslashes are literal", target: `v=DKIM1\; k=rsa`, expected: []string{`v=DKIM1\\; k=rsa`}},
		{name: "registry label passes through", target: `"` + txtRegistry + `"`, expected: []string{txtRegistry}},
		{name: "long value is split at 255 bytes", target: strings.Repeat("A", 300), expected: []string{strings.Repeat("A", 255), strings.Repeat("A", 45)}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rrTarget, err := rrTargetFor(endpoint.RecordTypeTXT, tt.target)
			require.NoError(t, err)

			rr, err := dns.NewRR("txt.foo.com. 300 IN TXT " + rrTarget)
			require.NoError(t, err)
			require.IsType(t, &dns.TXT{}, rr)
			assert.Equal(t, tt.expected, rr.(*dns.TXT).Txt)
		})
	}
}

func TestRfc2136GetRecordsTXTJoinsAndUnescapes(t *testing.T) {
	stub := newStub()
	err := stub.setOutput([]string{
		`multi.foo.com 300 TXT "part1" "part2"`,
		`quote.foo.com 300 TXT "say \"hi\""`,
		`utf8.foo.com 300 TXT "gr\195\188\195\159e"`,
		`tab.foo.com 300 TXT "tab\009here"`,
		`two.foo.com 300 TXT "a"`,
		`two.foo.com 300 TXT "b"`,
	})
	require.NoError(t, err)

	p, err := createRfc2136StubProvider(stub)
	require.NoError(t, err)

	recs, err := p.Records(t.Context())
	require.NoError(t, err)

	targets := map[string][]string{}
	for _, r := range recs {
		targets[r.DNSName] = r.Targets
	}
	assert.Equal(t, map[string][]string{
		"multi.foo.com": {"part1part2"},
		"quote.foo.com": {`say "hi"`},
		"utf8.foo.com":  {"grüße"},
		"tab.foo.com":   {"tab\there"},
		"two.foo.com":   {"a", "b"},
	}, targets)
}

func TestTxtTarget(t *testing.T) {
	tests := []struct {
		name     string
		txt      []string
		expected string
	}{
		{"single", []string{"v=spf1 -all"}, "v=spf1 -all"},
		{"two parts", []string{"part1", "part2"}, "part1part2"},
		{"three parts", []string{"a", "b", "c"}, "abc"},
		{"empty slice", []string{}, ""},
		{"raw quote byte", []string{`say "hi"`}, `say "hi"`},
		{"raw high byte", []string{"gr\xc3\xbc\xc3\x9fe"}, "grüße"},
		{"escaped quote", []string{`say \"hi\"`}, `say "hi"`},
		{"escaped backslash", []string{`a\\b`}, `a\b`},
		{"decimal escapes", []string{`gr\195\188\195\159e`}, "grüße"},
		{"control byte", []string{`tab\009here`}, "tab\there"},
		{"escapes in several parts", []string{`\"a`, `b\"`}, `"ab"`},
		{"not a decimal escape", []string{`\256`}, "256"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rr := &dns.TXT{Txt: tt.txt}
			assert.Equal(t, tt.expected, txtTarget(rr))
		})
	}
}

func TestRfc2136AdjustEndpointsUnwrapsQuotedTXT(t *testing.T) {
	stub := newStub()
	p, err := createRfc2136StubProvider(stub)
	require.NoError(t, err)

	eps, err := p.AdjustEndpoints([]*endpoint.Endpoint{
		endpoint.NewEndpoint("txt.foo.com", endpoint.RecordTypeTXT, `"v=spf1 -all"`, `"say \"hi\""`, txtDMARC, `a "b"`),
		endpoint.NewEndpoint("a.foo.com", endpoint.RecordTypeA, "1.2.3.4"),
	})
	require.NoError(t, err)

	require.Len(t, eps, 2)
	assert.Equal(t, []string{"v=spf1 -all", `say "hi"`, txtDMARC, `a "b"`}, []string(eps[0].Targets))
	assert.Equal(t, []string{"1.2.3.4"}, []string(eps[1].Targets), "non-TXT targets are left alone")
}

// The TXT registry creates its records from the quoted serialized label but
// deletes them using the value Records() returned
func TestRfc2136TXTRegistryCreateAndDeleteMatch(t *testing.T) {
	stub := newStub()
	p, err := createRfc2136StubProvider(stub)
	require.NoError(t, err)

	err = p.ApplyChanges(t.Context(), &plan.Changes{
		Create: []*endpoint.Endpoint{endpoint.NewEndpoint("txt-a.foo.com", endpoint.RecordTypeTXT, `"`+txtRegistry+`"`)},
		Delete: []*endpoint.Endpoint{endpoint.NewEndpoint("txt-a.foo.com", endpoint.RecordTypeTXT, txtRegistry)},
	})
	require.NoError(t, err)

	require.Len(t, stub.createMsgs, 1)
	require.Len(t, stub.updateMsgs, 1)
	require.Len(t, stub.createMsgs[0].Ns, 1)
	require.Len(t, stub.updateMsgs[0].Ns, 1)
	require.IsType(t, &dns.TXT{}, stub.createMsgs[0].Ns[0])
	require.IsType(t, &dns.TXT{}, stub.updateMsgs[0].Ns[0])
	assert.Equal(t, []string{txtRegistry}, stub.createMsgs[0].Ns[0].(*dns.TXT).Txt)
	assert.Equal(t, []string{txtRegistry}, stub.updateMsgs[0].Ns[0].(*dns.TXT).Txt)
}

// Values that are written correctly but read back in a different form would
// otherwise be updated on every sync.
func TestRfc2136TXTRoundTripHasNoChanges(t *testing.T) {
	stub := newStub()
	p, err := createRfc2136StubProvider(stub)
	require.NoError(t, err)

	desired, err := p.AdjustEndpoints([]*endpoint.Endpoint{
		endpoint.NewEndpointWithTTL("_dmarc.foo.com", endpoint.RecordTypeTXT, 3600, txtDMARC),
		endpoint.NewEndpointWithTTL("quote.foo.com", endpoint.RecordTypeTXT, 3600, `say "hi"; bye`),
		endpoint.NewEndpointWithTTL("backslash.foo.com", endpoint.RecordTypeTXT, 3600, `v=DKIM1\; k=rsa\; p=abc`),
		endpoint.NewEndpointWithTTL("long.foo.com", endpoint.RecordTypeTXT, 3600, "v=DKIM1; k=rsa; p="+strings.Repeat("A", 400)),
		endpoint.NewEndpointWithTTL("utf8.foo.com", endpoint.RecordTypeTXT, 3600, "grüße"),
		endpoint.NewEndpointWithTTL("tab.foo.com", endpoint.RecordTypeTXT, 3600, "tab\there"),
		endpoint.NewEndpointWithTTL("spf.foo.com", endpoint.RecordTypeTXT, 3600, `"v=spf1 -all"`),
		endpoint.NewEndpointWithTTL("two.foo.com", endpoint.RecordTypeTXT, 3600, "a b", "c;d"),
	})
	require.NoError(t, err)

	require.NoError(t, p.ApplyChanges(t.Context(), &plan.Changes{Create: desired}))

	require.NotEmpty(t, stub.createMsgs)
	packed, err := stub.createMsgs[0].Pack()
	require.NoError(t, err)
	received := new(dns.Msg)
	require.NoError(t, received.Unpack(packed))
	stub.output = []*dns.Envelope{{RR: received.Ns}}

	current, err := p.Records(t.Context())
	require.NoError(t, err)
	require.Len(t, current, len(desired))

	changes := (&plan.Plan{
		Policies:       []plan.Policy{&plan.SyncPolicy{}},
		Current:        current,
		Desired:        desired,
		ManagedRecords: []string{endpoint.RecordTypeTXT},
	}).Calculate().Changes

	assert.Empty(t, changes.Create)
	assert.Empty(t, changes.UpdateOld)
	assert.Empty(t, changes.UpdateNew)
	assert.Empty(t, changes.Delete)
}

// Earlier releases stored "v=spf1 mx -all" as three strings. A delete must remove
// exactly that RR, not the TXT RRset, which may hold a same-name ownership TXT.
func TestRfc2136DeletesTXTSplitByEarlierReleases(t *testing.T) {
	t.Skip("known limitation: a per-target delete cannot match rdata split by earlier releases; to be fixed separately")

	stub := newStub()
	require.NoError(t, stub.setOutput([]string{"spf.foo.com 300 TXT v=spf1 mx -all"}))
	stored := stub.output[0].RR[0]
	require.IsType(t, &dns.TXT{}, stored)
	require.Equal(t, []string{"v=spf1", "mx", "-all"}, stored.(*dns.TXT).Txt)

	p, err := createRfc2136StubProvider(stub)
	require.NoError(t, err)

	current, err := p.Records(t.Context())
	require.NoError(t, err)
	require.Len(t, current, 1)

	require.NoError(t, p.ApplyChanges(t.Context(), &plan.Changes{Delete: current}))

	require.NotEmpty(t, stub.updateMsgs)
	assert.True(t, removesExactRR(stub.updateMsgs[0], stored), "update does not remove the stored record")
	assert.False(t, removesRRset(stub.updateMsgs[0], stored), "update deletes the whole TXT RRset")
}

// removesExactRR reports whether msg deletes exactly rr.
func removesExactRR(msg *dns.Msg, rr dns.RR) bool {
	for _, u := range msg.Ns {
		if u.Header().Class != dns.ClassNONE {
			continue
		}
		c := dns.Copy(u)
		c.Header().Class = rr.Header().Class
		if dns.IsDuplicate(c, rr) {
			return true
		}
	}
	return false
}

// removesRRset reports whether msg deletes every RR of rr's name and type, or of its name
func removesRRset(msg *dns.Msg, rr dns.RR) bool {
	for _, u := range msg.Ns {
		h := u.Header()
		if h.Class == dns.ClassANY && strings.EqualFold(h.Name, rr.Header().Name) &&
			(h.Rrtype == dns.TypeANY || h.Rrtype == rr.Header().Rrtype) {
			return true
		}
	}
	return false
}
