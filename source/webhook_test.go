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

package source

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/util/wait"

	"sigs.k8s.io/external-dns/endpoint"
	extdnshttp "sigs.k8s.io/external-dns/pkg/http"
	"sigs.k8s.io/external-dns/provider"
)

const testWebhookMaxBodySize = 32 << 20

// fastWebhookBackoff keeps negotiation failures from taking seconds per test.
func fastWebhookBackoff(t *testing.T) {
	t.Helper()
	orig, origFetch := webhookSourceNegotiateBackoff, webhookSourceFetchBackoff
	webhookSourceNegotiateBackoff = wait.Backoff{Duration: time.Millisecond, Factor: 1.5, Steps: 3}
	webhookSourceFetchBackoff = wait.Backoff{Duration: time.Millisecond, Factor: 1.5, Steps: 3}
	t.Cleanup(func() { webhookSourceNegotiateBackoff, webhookSourceFetchBackoff = orig, origFetch })
}

// newWebhookServer answers negotiation on "/" and delegates "/endpoints" to handler.
func newWebhookServer(t *testing.T, handler http.HandlerFunc) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			w.Header().Set("Content-Type", webhookSourceAccept)
			_, _ = w.Write([]byte(`{}`))
			return
		}
		handler(w, r)
	}))
}

func serveEndpoints(body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", webhookSourceAccept)
		_, _ = w.Write([]byte(body))
	}
}

func newTestWebhookSource(t *testing.T, srv *httptest.Server) Source {
	t.Helper()
	fastWebhookBackoff(t)
	src, err := NewWebhookSource(t.Context(), []string{srv.URL}, 5*time.Second, testWebhookMaxBodySize)
	require.NoError(t, err)
	return src
}

func TestNewWebhookSource_Unreachable(t *testing.T) {
	fastWebhookBackoff(t)
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close()

	_, err := NewWebhookSource(t.Context(), []string{srv.URL}, time.Second, testWebhookMaxBodySize)
	require.ErrorContains(t, err, "negotiation failed")
}

func TestNewWebhookSource_WrongMediaType(t *testing.T) {
	fastWebhookBackoff(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		// A provider webhook answers with its own media type.
		w.Header().Set("Content-Type", "application/external.dns.webhook+json;version=1")
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	_, err := NewWebhookSource(t.Context(), []string{srv.URL}, time.Second, testWebhookMaxBodySize)
	require.ErrorContains(t, err, "wrong content type")
}

func TestNewWebhookSource_RetriesNegotiation(t *testing.T) {
	fastWebhookBackoff(t)
	attempts := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts++
		assert.Equal(t, webhookSourceAccept, r.Header.Get("Accept"))
		if attempts < 2 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", webhookSourceAccept+"; charset=utf-8")
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	_, err := NewWebhookSource(t.Context(), []string{srv.URL}, time.Second, testWebhookMaxBodySize)
	require.NoError(t, err)
	assert.Equal(t, 2, attempts)
}

func TestWebhookSource_Endpoints(t *testing.T) {
	srv := newWebhookServer(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/endpoints", r.URL.Path)
		assert.Equal(t, webhookSourceAccept, r.Header.Get("Accept"))
		w.Header().Set("Content-Type", webhookSourceAccept+"; charset=utf-8")
		_, _ = w.Write([]byte(`[
			{"dnsName": "app.example.com", "recordType": "A", "targets": ["192.0.2.10"], "recordTTL": 300,
			 "labels": {"resource": "ingress/default/forged", "owner": "someone-else"}},
			{"dnsName": "_acme-challenge.app.example.com", "recordType": "CNAME", "targets": ["app.example.com.acme.example.net"],
			 "setIdentifier": "id-1", "providerSpecific": [{"name": "alias", "value": "false"}]},
			{"dnsName": "example.com", "recordType": "MX", "targets": ["10 mail.example.com."]}
		]`))
	})
	defer srv.Close()
	src := newTestWebhookSource(t, srv)

	eps, err := src.Endpoints(t.Context())
	require.NoError(t, err)
	host := srv.Listener.Addr().String()
	require.Equal(t, []*endpoint.Endpoint{
		{
			DNSName:    "app.example.com",
			RecordType: endpoint.RecordTypeA,
			Targets:    endpoint.Targets{"192.0.2.10"},
			RecordTTL:  300,
			Labels:     endpoint.Labels{endpoint.ResourceLabelKey: "webhook/" + host},
		},
		{
			DNSName:          "_acme-challenge.app.example.com",
			RecordType:       endpoint.RecordTypeCNAME,
			Targets:          endpoint.Targets{"app.example.com.acme.example.net"},
			SetIdentifier:    "id-1",
			ProviderSpecific: endpoint.ProviderSpecific{{Name: "alias", Value: "false"}},
			Labels:           endpoint.Labels{endpoint.ResourceLabelKey: "webhook/" + host},
		},
		{
			DNSName:    "example.com",
			RecordType: endpoint.RecordTypeMX,
			Targets:    endpoint.Targets{"10 mail.example.com"},
			Labels:     endpoint.Labels{endpoint.ResourceLabelKey: "webhook/" + host},
		},
	}, eps)
}

// Every record type ExternalDNS knows is accepted, not only the provider-side
// zone-listing subset; MX, PTR, NAPTR and TLSA come from webhooks too.
func TestWebhookSource_AllKnownRecordTypes(t *testing.T) {
	srv := newWebhookServer(t, serveEndpoints(`[
		{"dnsName": "example.com", "recordType": "MX", "targets": ["10 mail.example.com"]},
		{"dnsName": "1.2.0.192.in-addr.arpa", "recordType": "PTR", "targets": ["host.example.com"]},
		{"dnsName": "_sip._udp.example.com", "recordType": "NAPTR", "targets": ["100 10 \"u\" \"E2U+sip\" \"!^.*$!sip:info@example.com!\" ."]},
		{"dnsName": "_443._tcp.example.com", "recordType": "TLSA", "targets": ["3 1 1 0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"]},
		{"dnsName": "example.com", "recordType": "NS", "targets": ["ns1.example.com"]},
		{"dnsName": "alias.example.com", "recordType": "DNAME", "targets": ["example.net"]}
	]`))
	defer srv.Close()
	src := newTestWebhookSource(t, srv)

	eps, err := src.Endpoints(t.Context())
	require.NoError(t, err)
	assert.Len(t, eps, 6)
}

func TestWebhookSource_EmptyListIsValid(t *testing.T) {
	srv := newWebhookServer(t, serveEndpoints(`[]`))
	defer srv.Close()
	src := newTestWebhookSource(t, srv)

	eps, err := src.Endpoints(t.Context())
	require.NoError(t, err)
	assert.Empty(t, eps)
}

func TestWebhookSource_SoftErrors(t *testing.T) {
	tests := map[string]struct {
		handler http.HandlerFunc
		want    string
	}{
		"not ready after retries": {
			handler: func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusServiceUnavailable) },
			want:    "server error: status code 503",
		},
		"server error after retries": {
			handler: func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusInternalServerError) },
			want:    "server error: status code 500",
		},
		"not found": {
			handler: func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNotFound) },
			want:    "unexpected status code 404",
		},
		"redirect is not followed": {
			handler: func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, "http://10.0.0.1/endpoints", http.StatusFound)
			},
			want: "unexpected status code 302",
		},
		"wrong media type": {
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`[]`))
			},
			want: "wrong content type",
		},
		"wrong version": {
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", webhookSourceMediaType+";version=2")
				_, _ = w.Write([]byte(`[]`))
			},
			want: "wrong content type",
		},
		"invalid json": {
			handler: serveEndpoints(`not json`),
			want:    "decoding response",
		},
		"null body": {
			handler: serveEndpoints(`null`),
			want:    "response body is null",
		},
		"null element": {
			handler: serveEndpoints(`[null]`),
			want:    "null endpoint",
		},
		"unknown record type": {
			handler: serveEndpoints(`[{"dnsName": "a.example.com", "recordType": "SPF", "targets": ["v=spf1"]}]`),
			want:    `unknown record type "SPF"`,
		},
		"missing dnsName": {
			handler: serveEndpoints(`[{"recordType": "A", "targets": ["192.0.2.1"]}]`),
			want:    "without a dnsName",
		},
		"overlong label": {
			handler: serveEndpoints(`[{"dnsName": "` + strings.Repeat("a", 64) + `.example.com", "recordType": "A", "targets": ["192.0.2.1"]}]`),
			want:    "longer than 63 characters",
		},
		"negative ttl": {
			handler: serveEndpoints(`[{"dnsName": "a.example.com", "recordType": "A", "targets": ["192.0.2.1"], "recordTTL": -1}]`),
			want:    "negative TTL",
		},
		"invalid endpoint rejects the whole response": {
			handler: serveEndpoints(`[
				{"dnsName": "ok.example.com", "recordType": "A", "targets": ["192.0.2.1"]},
				{"dnsName": "bad.example.com", "recordType": "A", "targets": ["not-an-ip"]}
			]`),
			want: `endpoint "bad.example.com"`,
		},
		"missing targets": {
			handler: serveEndpoints(`[{"dnsName": "a.example.com", "recordType": "TXT"}]`),
			want:    "needs at least one target",
		},
		"trailing dot on an NS target": {
			handler: serveEndpoints(`[{"dnsName": "example.com", "recordType": "NS", "targets": ["ns1.example.com."]}]`),
			want:    `target "ns1.example.com." must not end with a dot for a NS record`,
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			srv := newWebhookServer(t, tc.handler)
			defer srv.Close()
			src := newTestWebhookSource(t, srv)

			eps, err := src.Endpoints(t.Context())
			require.ErrorIs(t, err, provider.SoftError)
			require.ErrorContains(t, err, tc.want)
			assert.Nil(t, eps)
		})
	}
}

func TestWebhookSource_ConnectionErrorIsSoft(t *testing.T) {
	srv := newWebhookServer(t, serveEndpoints(`[]`))
	src := newTestWebhookSource(t, srv)
	srv.Close()

	_, err := src.Endpoints(t.Context())
	require.ErrorIs(t, err, provider.SoftError)
}

func TestWebhookSource_BodyOverLimit(t *testing.T) {
	const limit = 1 << 20
	srv := newWebhookServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", webhookSourceAccept)
		_, _ = w.Write([]byte(`[{"dnsName":"`))
		_, _ = w.Write(bytes.Repeat([]byte("a"), 2*limit))
		_, _ = w.Write([]byte(`","recordType":"A","targets":["192.0.2.1"]}]`))
	})
	defer srv.Close()
	fastWebhookBackoff(t)
	src, err := NewWebhookSource(t.Context(), []string{srv.URL}, 5*time.Second, limit)
	require.NoError(t, err)

	_, err = src.Endpoints(t.Context())
	require.ErrorIs(t, err, provider.SoftError)
	require.ErrorIs(t, err, extdnshttp.ErrResponseTooLarge)
	require.ErrorContains(t, err, "--webhook-source-max-body-size")
}

func TestWebhookSource_MultipleWebhooks(t *testing.T) {
	first := newWebhookServer(t, serveEndpoints(`[{"dnsName": "one.example.com", "recordType": "A", "targets": ["192.0.2.1"]}]`))
	defer first.Close()
	second := newWebhookServer(t, serveEndpoints(`[{"dnsName": "two.example.com", "recordType": "A", "targets": ["192.0.2.2"]}]`))
	defer second.Close()
	fastWebhookBackoff(t)
	src, err := NewWebhookSource(t.Context(), []string{first.URL, second.URL}, 5*time.Second, testWebhookMaxBodySize)
	require.NoError(t, err)

	eps, err := src.Endpoints(t.Context())
	require.NoError(t, err)
	require.Len(t, eps, 2)
	assert.Equal(t, "webhook/"+first.Listener.Addr().String(), eps[0].Labels[endpoint.ResourceLabelKey])
	assert.Equal(t, "webhook/"+second.Listener.Addr().String(), eps[1].Labels[endpoint.ResourceLabelKey])

	// One failing webhook fails the whole iteration; a partial result would
	// delete the records of the webhook that is down.
	second.Close()
	eps, err = src.Endpoints(t.Context())
	require.ErrorIs(t, err, provider.SoftError)
	assert.Nil(t, eps)
}

// A failing webhook does not keep the others from being queried, so their
// request counters keep moving, and every failure is reported.
func TestWebhookSource_QueriesEveryWebhookWhenOneFails(t *testing.T) {
	var healthyCalls atomic.Int32
	failing := newWebhookServer(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNotFound) })
	defer failing.Close()
	healthy := newWebhookServer(t, func(w http.ResponseWriter, r *http.Request) {
		healthyCalls.Add(1)
		serveEndpoints(`[]`)(w, r)
	})
	defer healthy.Close()
	alsoFailing := newWebhookServer(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusForbidden) })
	defer alsoFailing.Close()
	fastWebhookBackoff(t)
	src, err := NewWebhookSource(t.Context(), []string{failing.URL, healthy.URL, alsoFailing.URL}, 5*time.Second, testWebhookMaxBodySize)
	require.NoError(t, err)

	eps, err := src.Endpoints(t.Context())
	require.ErrorIs(t, err, provider.SoftError)
	require.ErrorContains(t, err, "unexpected status code 404")
	require.ErrorContains(t, err, "unexpected status code 403")
	assert.Nil(t, eps)
	assert.Equal(t, int32(1), healthyCalls.Load())
}

func TestWebhookSource_RetriesTransientFailure(t *testing.T) {
	var calls atomic.Int32
	srv := newWebhookServer(t, func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		serveEndpoints(`[{"dnsName": "a.example.com", "recordType": "A", "targets": ["192.0.2.1"]}]`)(w, r)
	})
	defer srv.Close()
	src := newTestWebhookSource(t, srv)

	eps, err := src.Endpoints(t.Context())
	require.NoError(t, err)
	require.Len(t, eps, 1)
	assert.Equal(t, int32(2), calls.Load())
}

func TestWebhookSource_RecordTypeIsCaseInsensitive(t *testing.T) {
	srv := newWebhookServer(t, serveEndpoints(`[{"dnsName": "a.example.com", "recordType": "aaaa", "targets": ["2001:db8::1"]}]`))
	defer srv.Close()
	src := newTestWebhookSource(t, srv)

	eps, err := src.Endpoints(t.Context())
	require.NoError(t, err)
	require.Len(t, eps, 1)
	assert.Equal(t, endpoint.RecordTypeAAAA, eps[0].RecordType)
}

func TestIsWebhookSourceMediaType(t *testing.T) {
	assert.True(t, isWebhookSourceMediaType(webhookSourceAccept))
	assert.True(t, isWebhookSourceMediaType(webhookSourceMediaType+"; version=1; charset=utf-8"))
	assert.True(t, isWebhookSourceMediaType("Application/External.DNS.Webhook.Source+JSON;version=1"))
	assert.False(t, isWebhookSourceMediaType(webhookSourceMediaType))
	assert.False(t, isWebhookSourceMediaType(webhookSourceMediaType+";version=2"))
	assert.False(t, isWebhookSourceMediaType("application/external.dns.webhook+json;version=1"))
	assert.False(t, isWebhookSourceMediaType(""))
}
