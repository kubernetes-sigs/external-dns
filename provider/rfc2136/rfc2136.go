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
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"math/rand"
	"net"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/bodgit/tsig"
	"github.com/bodgit/tsig/gss"
	"github.com/miekg/dns"

	"sigs.k8s.io/external-dns/pkg/apis/externaldns"

	log "github.com/sirupsen/logrus"

	"sigs.k8s.io/external-dns/endpoint"
	"sigs.k8s.io/external-dns/internal/sets"
	"sigs.k8s.io/external-dns/pkg/tlsutils"
	"sigs.k8s.io/external-dns/plan"
	"sigs.k8s.io/external-dns/provider"
)

// rfc2136 provider type
type rfc2136Provider struct {
	provider.BaseProvider
	nameservers     []string
	zoneNames       []string
	tsigKeyName     string
	tsigHMAC        tsig.HMAC
	tsigSecretAlg   string
	insecure        bool
	axfrInsecure    bool
	axfr            bool
	minTTL          time.Duration
	batchChangeSize int
	tlsConfig       TLSConfig

	// options specific to rfc3645 gss-tsig support
	gssTsig      bool
	krb5Username string
	krb5Password string
	krb5Realm    string
	// gssKeyData negotiates a GSS-TSIG context; it defaults to KeyData.
	gssKeyData func(nameserver string) (string, gssTsigHandle, error)
	// gssKeys holds the GSS-TSIG keys negotiated during one List, by nameserver.
	gssKeys map[string]*axfrKey

	// only consider hosted zones managing domains ending in this suffix
	domainFilter *endpoint.DomainFilter
	dryRun       bool
	actions      rfc2136Actions

	// Counters and last-seen errors for load balancing. List (AXFR) and
	// Send (update) paths rotate and fail over independently, so each
	// tracks its own counter and last error instead of sharing state that
	// would let one operation skew or mask failover for the other.
	listCounter int
	sendCounter int
	listLastErr error
	sendLastErr error
	mu          sync.Mutex // Mutex for thread-safe counters and last errors

	// Load balancing strategy "round-robin", "random", or "disabled"
	loadBalancingStrategy string

	// Random number generator for random load balancing
	randGen *rand.Rand
}

// nameserverOp identifies which rotation - list (AXFR) or send (update) -
// is requesting the next nameserver, so getNextNameserverFor can resolve
// the right counter and last-error state internally instead of the caller
// having to know which field to pass in.
type nameserverOp int

// TLSConfig is comprised of the TLS-related fields necessary if we are using DNS over TLS
type TLSConfig struct {
	UseTLS                bool
	SkipTLSVerify         bool
	CAFilePath            string
	ClientCertFilePath    string
	ClientCertKeyFilePath string
}

type rfc2136Actions interface {
	SendMessage(msg *dns.Msg) error
	IncomeTransfer(m *dns.Msg, nameserver string) (env chan *dns.Envelope, err error)
}

// gssTsigHandle is the part of *gss.Client that IncomeTransfer uses.
type gssTsigHandle interface {
	dns.TsigProvider
	Close() error
}

// axfrKey is the TSIG key zone transfers from one nameserver are signed with.
type axfrKey struct {
	name     string
	alg      string
	provider dns.TsigProvider
	// handle is the GSS-TSIG context the key was negotiated in; nil for a static key.
	handle gssTsigHandle
}

const (
	// maximum time DNS client can be off from server for an update to succeed
	clockSkew = 300
)

const (
	nameserverOpList nameserverOp = iota
	nameserverOpSend
)

// Map of supported TSIG algorithms
var tsigAlgs = map[string]string{
	"hmac-sha1":   dns.HmacSHA1,
	"hmac-sha224": dns.HmacSHA224,
	"hmac-sha256": dns.HmacSHA256,
	"hmac-sha384": dns.HmacSHA384,
	"hmac-sha512": dns.HmacSHA512,
}

// txtEscaper escapes a TXT value for use inside a quoted character-string.
var txtEscaper = strings.NewReplacer(`\`, `\\`, `"`, `\"`)

// New creates an RFC2136 provider from the given configuration.
func New(_ context.Context, cfg *externaldns.Config, domainFilter *endpoint.DomainFilter) (provider.Provider, error) {
	tlsConfig := TLSConfig{
		UseTLS:                cfg.RFC2136UseTLS,
		SkipTLSVerify:         cfg.RFC2136SkipTLSVerify,
		CAFilePath:            cfg.TLSCA,
		ClientCertFilePath:    cfg.TLSClientCert,
		ClientCertKeyFilePath: cfg.TLSClientCertKey,
	}

	// Without AXFR records cannot be listed, so the plan never updates or deletes.
	if !cfg.RFC2136AXFR && cfg.Policy != "create-only" {
		log.Warnf("--rfc2136-axfr is not set: ExternalDNS cannot list existing records, so --policy=%s will never update or delete them", cfg.Policy)
	}

	return newProvider(cfg.RFC2136Host, cfg.RFC2136Port, cfg.RFC2136Zone, cfg.RFC2136Insecure, cfg.RFC2136AXFRInsecure, cfg.RFC2136TSIGKeyName, cfg.RFC2136TSIGSecret, cfg.RFC2136TSIGSecretAlg, cfg.RFC2136AXFR, domainFilter, cfg.DryRun, cfg.RFC2136MinTTL, cfg.RFC2136GSSTSIG, cfg.RFC2136KerberosUsername, cfg.RFC2136KerberosPassword, cfg.RFC2136KerberosRealm, cfg.RFC2136BatchChangeSize, tlsConfig, cfg.RFC2136LoadBalancingStrategy, nil)
}

// newProvider is a factory function for OpenStack rfc2136 providers
func newProvider(hosts []string, port int, zoneNames []string, insecure bool, axfrInsecure bool, keyName string, secret string, secretAlg string, axfr bool, domainFilter *endpoint.DomainFilter, dryRun bool, minTTL time.Duration, gssTsig bool, krb5Username string, krb5Password string, krb5Realm string, batchChangeSize int, tlsConfig TLSConfig, loadBalancingStrategy string, actions rfc2136Actions) (provider.Provider, error) {
	secretAlgChecked, ok := tsigAlgs[secretAlg]
	if !ok && !insecure && !gssTsig {
		return nil, fmt.Errorf("%s is not supported TSIG algorithm", secretAlg)
	}

	// Set zone to root if no set
	if len(zoneNames) == 0 {
		zoneNames = append(zoneNames, ".")
	}

	// Sort zones
	sort.Slice(zoneNames, func(i, j int) bool {
		return len(strings.Split(zoneNames[i], ".")) > len(strings.Split(zoneNames[j], "."))
	})

	var nameservers []string
	for _, host := range hosts {
		host = net.JoinHostPort(host, strconv.Itoa(port))
		nameservers = append(nameservers, host)
	}

	r := &rfc2136Provider{
		nameservers:           nameservers,
		zoneNames:             zoneNames,
		insecure:              insecure,
		axfrInsecure:          axfrInsecure,
		gssTsig:               gssTsig,
		krb5Username:          krb5Username,
		krb5Password:          krb5Password,
		krb5Realm:             strings.ToUpper(krb5Realm),
		domainFilter:          domainFilter,
		dryRun:                dryRun,
		axfr:                  axfr,
		minTTL:                minTTL,
		batchChangeSize:       batchChangeSize,
		tlsConfig:             tlsConfig,
		loadBalancingStrategy: loadBalancingStrategy,
		randGen:               rand.New(rand.NewSource(time.Now().UnixNano())),
		listCounter:           0,
		sendCounter:           0,
		listLastErr:           nil,
		sendLastErr:           nil,
	}
	r.gssKeyData = func(nameserver string) (string, gssTsigHandle, error) {
		keyName, handle, err := r.KeyData(nameserver)
		// A nil *gss.Client would become a non-nil interface whose Close panics.
		if handle == nil {
			return keyName, nil, err
		}
		return keyName, handle, err
	}
	if actions != nil {
		r.actions = actions
	} else {
		r.actions = r
	}

	if !insecure {
		r.tsigKeyName = dns.Fqdn(keyName)
		r.tsigHMAC = tsig.HMAC{r.tsigKeyName: secret}
		r.tsigSecretAlg = secretAlgChecked
	}

	if axfrInsecure && axfr {
		log.Warn("--rfc2136-axfr-insecure is set: zone transfers are unauthenticated")
	}

	log.Infof("Configured RFC2136 with zones '%v' and nameservers '%v'", r.zoneNames, hosts)
	return r, nil
}

// KeyData will return TKEY name and TSIG handle to use for followon actions with a secure connection
func (r *rfc2136Provider) KeyData(nameserver string) (string, *gss.Client, error) {
	handle, err := gss.NewClient(new(dns.Client))
	if err != nil {
		return "", handle, err
	}

	keyName, _, err := handle.NegotiateContextWithCredentials(nameserver, r.krb5Realm, r.krb5Username, r.krb5Password)
	if err != nil {
		return keyName, handle, err
	}

	return keyName, handle, nil
}

// Records returns the list of records.
func (r *rfc2136Provider) Records(_ context.Context) ([]*endpoint.Endpoint, error) {
	rrs, err := r.List()
	if err != nil {
		return nil, err
	}

	var eps []*endpoint.Endpoint

OuterLoop:
	for _, rr := range rrs {
		log.Debugf("Record=%s", rr)

		if rr.Header().Class != dns.ClassINET {
			continue
		}

		rrFqdn := rr.Header().Name
		rrTTL := endpoint.TTL(rr.Header().Ttl)
		var rrType string
		var rrValues []string
		switch rr.Header().Rrtype {
		case dns.TypeCNAME:
			rrValues = []string{rr.(*dns.CNAME).Target}
			rrType = "CNAME"
		case dns.TypeDNAME:
			rrValues = []string{rr.(*dns.DNAME).Target}
			rrType = "DNAME"
		case dns.TypeA:
			rrValues = []string{rr.(*dns.A).A.String()}
			rrType = "A"
		case dns.TypeAAAA:
			rrValues = []string{rr.(*dns.AAAA).AAAA.String()}
			rrType = "AAAA"
		case dns.TypeTXT:
			rrValues = []string{txtTarget(rr.(*dns.TXT))}
			rrType = "TXT"
		case dns.TypeMX:
			mx := rr.(*dns.MX)
			rrValues = []string{fmt.Sprintf("%d %s", mx.Preference, mx.Mx)}
			rrType = endpoint.RecordTypeMX
		case dns.TypeSRV:
			srv := rr.(*dns.SRV)
			rrValues = []string{fmt.Sprintf("%d %d %d %s", srv.Priority, srv.Weight, srv.Port, srv.Target)}
			rrType = endpoint.RecordTypeSRV
		case dns.TypeNS:
			rrValues = []string{rr.(*dns.NS).Ns}
			rrType = "NS"
		case dns.TypePTR:
			rrValues = []string{rr.(*dns.PTR).Ptr}
			rrType = "PTR"
		case dns.TypeTLSA:
			rrValues = []string{tlsaTarget(rr.(*dns.TLSA))}
			rrType = "TLSA"
		default:
			continue // Unhandled record type
		}

		ep := endpoint.NewEndpointWithTTL(
			rrFqdn,
			rrType,
			rrTTL,
			rrValues...,
		)
		if ep == nil {
			continue
		}

		for idx, existingEndpoint := range eps {
			if existingEndpoint.DNSName == ep.DNSName && existingEndpoint.RecordType == ep.RecordType {
				eps[idx].Targets = append(eps[idx].Targets, ep.Targets...)
				continue OuterLoop
			}
		}

		eps = append(eps, ep)
	}

	return eps, nil
}

// AdjustEndpoints raises the TTL of each desired endpoint to the configured minimum,
// unwraps quoted TXT targets and canonicalizes TLSA targets. This is required to avoid
// diff on reconciliation loop.
func (r *rfc2136Provider) AdjustEndpoints(eps []*endpoint.Endpoint) ([]*endpoint.Endpoint, error) {
	for _, ep := range eps {
		ep.RecordTTL = r.floorTTL(ep.RecordTTL)
		if ep.RecordType == endpoint.RecordTypeTXT {
			// Records() returns TXT values unquoted, so a quoted target would never match it.
			for i, target := range ep.Targets {
				if isQuotedTXT(target) {
					ep.Targets[i] = unescapeTXT(target[1 : len(target)-1])
				}
			}
			continue
		}
		if ep.RecordType != endpoint.RecordTypeTLSA {
			continue
		}
		for i, target := range ep.Targets {
			tlsa, err := endpoint.NewTLSARecord(target)
			if err != nil {
				// AddRecord reports this as an error when the change is applied.
				log.Warnf("could not parse TLSA target %q for %s, leaving it unchanged: %v", target, ep.DNSName, err)
				continue
			}
			ep.Targets[i] = tlsa.String()
		}
	}

	return eps, nil
}

// Canonicalize a TLSA RR. Per RFC 6698, those are case-insensitive, which can
// cause re-synchronizing for records even if not needed.
func tlsaTarget(rr *dns.TLSA) string {
	target := fmt.Sprintf("%d %d %d %s", rr.Usage, rr.Selector, rr.MatchingType, rr.Certificate)
	tlsa, err := endpoint.NewTLSARecord(target)
	if err != nil {
		log.Warnf("could not parse TLSA record %q for %s, using it verbatim: %v", target, rr.Header().Name, err)
		return target
	}
	return tlsa.String()
}

// txtTarget returns the text a TXT RR contains. AXFR hands Txt back escaped and
// split into 255-byte strings. Keeping them would make desired and current targets never compare equal.
func txtTarget(rr *dns.TXT) string {
	var b strings.Builder
	for _, s := range rr.Txt {
		b.WriteString(unescapeTXT(s))
	}
	return b.String()
}

// unescapeTXT decodes the \X and \DDD escapes of TXT presentation.
func unescapeTXT(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	b := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' || i+1 == len(s) {
			b = append(b, s[i])
			continue
		}
		if i+3 < len(s) {
			if n, err := strconv.ParseUint(s[i+1:i+4], 10, 8); err == nil {
				b = append(b, byte(n))
				i += 3
				continue
			}
		}
		b = append(b, s[i+1])
		i++
	}
	return string(b)
}

func (r *rfc2136Provider) IncomeTransfer(m *dns.Msg, nameserver string) (chan *dns.Envelope, error) {
	client, err := makeClient(r, nameserver)
	if err != nil {
		return nil, fmt.Errorf("error setting up TLS: %w", err)
	}

	if !r.shouldSignAXFR() {
		conn, err := client.Dial(nameserver)
		if err != nil {
			return nil, fmt.Errorf("failed to connect for transfer: %w", err)
		}
		t := new(dns.Transfer)
		t.Conn = conn
		return t.In(m, nameserver)
	}

	key, err := r.axfrKeyFor(nameserver)
	if err != nil {
		return nil, err
	}
	release := key.release
	if r.gssKeys != nil {
		// List releases the keys it negotiated once every zone is listed.
		release = func() {}
	}
	conn, err := client.Dial(nameserver)
	if err != nil {
		release()
		return nil, fmt.Errorf("failed to connect for transfer: %w", err)
	}
	m.SetTsig(key.name, key.alg, clockSkew, time.Now().Unix())
	requestMAC, err := signAndSendAXFRRequest(conn, m, key.provider)
	if err != nil {
		release()
		return nil, err
	}
	env := readSignedAXFR(conn, m.Id, requestMAC, key.provider)
	// Responses are verified against the key, so release it only once the transfer is drained.
	wrapped := make(chan *dns.Envelope)
	go func() {
		defer close(wrapped)
		defer release()
		for e := range env {
			wrapped <- e
		}
	}()
	return wrapped, nil
}

func (r *rfc2136Provider) List() ([]dns.RR, error) {
	if !r.axfr {
		log.Debug("axfr is disabled")
		return make([]dns.RR, 0), nil
	}

	if r.gssTsig && r.shouldSignAXFR() {
		r.gssKeys = make(map[string]*axfrKey)
		defer func() {
			for _, key := range r.gssKeys {
				key.release()
			}
			r.gssKeys = nil
		}()
	}

	records := make([]dns.RR, 0)
	for _, zone := range r.zoneNames {
		log.Debugf("Fetching records for '%q'", zone)

		var lastErr error
		for i := 0; i < len(r.nameservers); i++ {
			nameserver := r.getNextNameserverFor(nameserverOpList)
			log.Debugf("Fetching records from nameserver: %s", nameserver)

			m := new(dns.Msg)
			m.SetAxfr(dns.Fqdn(zone))

			env, err := r.actions.IncomeTransfer(m, nameserver)
			if err != nil {
				lastErr = fmt.Errorf("failed to fetch records via AXFR for zone %q from %s: %w", zone, nameserver, err)
				r.listLastErr = lastErr
				continue
			}

			var attempt []dns.RR
			var attemptErr error
			for e := range env {
				if e.Error != nil {
					if errors.Is(e.Error, dns.ErrSoa) {
						log.Error("AXFR error: unexpected response received from the server")
					} else {
						log.Errorf("AXFR error: %v", e.Error)
					}
					attemptErr = e.Error
					// Producer closes the channel after a single error envelope.
					break
				}
				// Error envelopes can carry RRs; those must not be accumulated.
				attempt = append(attempt, e.RR...)
			}
			if attemptErr != nil {
				lastErr = fmt.Errorf("failed to read AXFR response for zone %q from %s: %w", zone, nameserver, attemptErr)
				r.listLastErr = lastErr
				continue
			}
			// Clear an earlier attempt's error so the post-loop guard does not report
			// a failure that was already retried away. r.listLastErr is left alone:
			// getNextNameserverFor reads and resets it to drive the "disabled" strategy.
			lastErr = nil
			records = append(records, attempt...)
			// If records were fetched successfully, break out of the loop
			if len(records) > 0 {
				break
			}
		}

		if lastErr != nil {
			r.listLastErr = lastErr
			return nil, provider.NewSoftError(lastErr)
		}
	}

	return records, nil
}

// ApplyChanges applies a given set of changes in a given zone.
func (r *rfc2136Provider) ApplyChanges(_ context.Context, changes *plan.Changes) error {
	log.Debugf("ApplyChanges (Create: %d, UpdateOld: %d, UpdateNew: %d, Delete: %d)", len(changes.Create), len(changes.UpdateOld), len(changes.UpdateNew), len(changes.Delete))

	var errs []error
	errs = append(errs, r.applyBatches("create", changes.Create, func(m *dns.Msg, _ int, ep *endpoint.Endpoint) error {
		return r.AddRecord(m, ep)
	})...)
	errs = append(errs, r.applyBatches("update", changes.UpdateNew, func(m *dns.Msg, idx int, ep *endpoint.Endpoint) error {
		return r.UpdateRecord(m, changes.UpdateOld[idx], ep)
	})...)
	errs = append(errs, r.applyBatches("delete", changes.Delete, func(m *dns.Msg, _ int, ep *endpoint.Endpoint) error {
		return r.RemoveRecord(m, ep)
	})...)

	if len(errs) > 0 {
		return provider.NewSoftErrorf("RFC2136 had errors in one or more of its batches: %w", errors.Join(errs...))
	}

	return nil
}

func (r *rfc2136Provider) UpdateRecord(m *dns.Msg, oldEp *endpoint.Endpoint, newEp *endpoint.Endpoint) error {
	err := r.RemoveRecord(m, oldEp)
	if err != nil {
		return err
	}

	return r.AddRecord(m, newEp)
}

func (r *rfc2136Provider) AddRecord(m *dns.Msg, ep *endpoint.Endpoint) error {
	log.Debugf("AddRecord.ep=%s", ep)

	ttl := r.floorTTL(ep.RecordTTL)
	if !ttl.IsConfigured() {
		ttl = endpoint.TTL(int64(r.minTTL.Seconds()))
	}

	for _, target := range ep.Targets {
		rrTarget, err := rrTargetFor(ep.RecordType, target)
		if err != nil {
			return fmt.Errorf("failed to build RR: %w", err)
		}

		newRR := fmt.Sprintf("%s %d %s %s", ep.DNSName, int64(ttl), ep.RecordType, rrTarget)
		log.Infof("Adding RR: %s", newRR)

		rr, err := dns.NewRR(newRR)
		if err != nil {
			return fmt.Errorf("failed to build RR: %w", err)
		}

		m.Insert([]dns.RR{rr})
	}

	return nil
}

func (r *rfc2136Provider) RemoveRecord(m *dns.Msg, ep *endpoint.Endpoint) error {
	log.Debugf("RemoveRecord.ep=%s", ep)
	for _, target := range ep.Targets {
		rrTarget, err := rrTargetFor(ep.RecordType, target)
		if err != nil {
			return fmt.Errorf("failed to build RR: %w", err)
		}

		newRR := fmt.Sprintf("%s %d %s %s", ep.DNSName, ep.RecordTTL, ep.RecordType, rrTarget)
		log.Infof("Removing RR: %s", newRR)

		rr, err := dns.NewRR(newRR)
		if err != nil {
			return fmt.Errorf("failed to build RR: %w", err)
		}

		m.Remove([]dns.RR{rr})
	}

	return nil
}

func (r *rfc2136Provider) SendMessage(msg *dns.Msg) error {
	if r.dryRun {
		log.Debugf("SendMessage.skipped")
		return nil
	}
	log.Debugf("SendMessage")

	var lastErr error
	for i := 0; i < len(r.nameservers); i++ {
		nameserver := r.getNextNameserverFor(nameserverOpSend)
		log.Debugf("Sending message to nameserver: %s", nameserver)

		c, err := makeClient(r, nameserver)
		if err != nil {
			lastErr = fmt.Errorf("error setting up TLS: %w", err)
			r.sendLastErr = lastErr
			continue
		}

		if !r.insecure {
			if r.gssTsig {
				keyName, handle, err := r.KeyData(nameserver)
				if err != nil {
					if handle != nil {
						closeGSSContext(keyName, handle)
					}
					lastErr = err
					r.sendLastErr = lastErr
					continue
				}
				defer handle.Close()
				defer handle.DeleteContext(keyName)

				c.TsigProvider = handle

				msg.SetTsig(keyName, tsig.GSS, clockSkew, time.Now().Unix())
			} else {
				c.TsigProvider = r.tsigHMAC
				msg.SetTsig(r.tsigKeyName, r.tsigSecretAlg, clockSkew, time.Now().Unix())
			}
		}

		resp, _, err := c.Exchange(msg, nameserver)
		if err != nil {
			if resp != nil && resp.Rcode != dns.RcodeSuccess {
				log.Infof("error in dns.Client.Exchange: %s", err)
				lastErr = err
				r.sendLastErr = lastErr
				continue
			}
			log.Warnf("warn in dns.Client.Exchange: %s", err)
			lastErr = err
			r.sendLastErr = lastErr
			continue
		}
		if resp != nil && resp.Rcode != dns.RcodeSuccess {
			log.Infof("Bad dns.Client.Exchange response: %s", resp)
			lastErr = fmt.Errorf("bad return code: %s", dns.RcodeToString[resp.Rcode])
			r.sendLastErr = lastErr
			continue
		}

		log.Debugf("SendMessage.success")
		return nil
	}

	r.sendLastErr = lastErr
	return provider.NewSoftError(lastErr)
}

// axfrKeyFor returns the key zone transfers from nameserver are signed with,
// negotiating a GSS-TSIG context when gssTsig is set. During List the context
// is kept for its other zones, so each nameserver is negotiated with once per sync.
func (r *rfc2136Provider) axfrKeyFor(nameserver string) (*axfrKey, error) {
	if !r.gssTsig {
		return &axfrKey{name: r.tsigKeyName, alg: r.tsigSecretAlg, provider: r.tsigHMAC}, nil
	}
	if key, ok := r.gssKeys[nameserver]; ok {
		return key, nil
	}
	keyName, handle, err := r.gssKeyData(nameserver)
	if err != nil {
		if handle != nil {
			closeGSSContext(keyName, handle)
		}
		return nil, fmt.Errorf("failed to negotiate GSS-TSIG: %w", err)
	}
	key := &axfrKey{name: keyName, alg: tsig.GSS, provider: handle, handle: handle}
	if r.gssKeys != nil {
		r.gssKeys[nameserver] = key
	}
	return key, nil
}

// shouldSignAXFR reports whether TSIG should be attached to zone transfers.
func (r *rfc2136Provider) shouldSignAXFR() bool {
	return !r.insecure && !r.axfrInsecure
}

func (r *rfc2136Provider) newBatchMsgs() map[string]*dns.Msg {
	m := make(map[string]*dns.Msg)
	m["."] = new(dns.Msg)
	for _, z := range r.zoneNames {
		z = strings.ToLower(dns.Fqdn(z))
		m[z] = new(dns.Msg)
	}
	return m
}

func (r *rfc2136Provider) sendBatchMsgs(action string, m map[string]*dns.Msg) []error {
	var errs []error
	for _, z := range m {
		if len(z.Ns) > 0 {
			if err := r.actions.SendMessage(z); err != nil {
				log.Errorf("RFC2136 %s record failed: %v", action, err)
				errs = append(errs, err)
			}
		}
	}
	return errs
}

func (r *rfc2136Provider) applyBatches(action string, eps []*endpoint.Endpoint, apply func(m *dns.Msg, idx int, ep *endpoint.Endpoint) error) []error {
	var errs []error
	for c, chunk := range chunkBy(eps, r.batchChangeSize) {
		log.Debugf("Processing batch %d of %s changes", c, action)

		m := r.newBatchMsgs()
		prepared := sets.New[string]()
		for i, ep := range chunk {
			if !r.domainFilter.Match(ep.DNSName) {
				log.Debugf("Skipping record %s because it was filtered out by the specified --domain-filter", ep.DNSName)
				continue
			}

			zone := findMsgZone(ep, r.zoneNames)

			// Build into a scratch message and merge only on success, so a
			// failed endpoint does not leave a partial update in the batch.
			scratch := new(dns.Msg)
			scratch.SetUpdate(zone)

			// idx is ep's index in the unsplitted list, so the closure can index a parallel slice.
			if err := apply(scratch, c*r.batchChangeSize+i, ep); err != nil {
				errs = append(errs, fmt.Errorf("RFC2136 %s %s: %w", action, ep.DNSName, err))
				continue
			}

			if !prepared.Has(zone) {
				m[zone].SetUpdate(zone)
				prepared.Insert(zone)
			}
			m[zone].Ns = append(m[zone].Ns, scratch.Ns...)
		}

		errs = append(errs, r.sendBatchMsgs(action, m)...)
	}
	return errs
}

// rrTargetFor renders an endpoint target for the RR text that is handed to
// dns.NewRR. Handles validation, canonicalisation and quoting.
func rrTargetFor(recordType, target string) (string, error) {
	if recordType == endpoint.RecordTypeTXT {
		// TXT registry labels arrive pre-quoted.
		if isQuotedTXT(target) {
			return target, nil
		}
		// Unquoted, the zone-file parser treats ';' as a comment and splits on whitespace.
		return `"` + txtEscaper.Replace(target) + `"`, nil
	}

	if recordType != endpoint.RecordTypeTLSA {
		return target, nil
	}

	tlsa, err := endpoint.NewTLSARecord(target)
	if err != nil {
		return "", err
	}

	return tlsa.String(), nil
}

func isQuotedTXT(target string) bool {
	return len(target) >= 2 && strings.HasPrefix(target, `"`) && strings.HasSuffix(target, `"`)
}

// floorTTL raises a TTL provided by a source up to the configured minimum.
// A TTL that no source provided is returned unchanged.
func (r *rfc2136Provider) floorTTL(ttl endpoint.TTL) endpoint.TTL {
	minTTL := int64(r.minTTL.Seconds())
	if ttl.IsConfigured() && int64(ttl) < minTTL {
		return endpoint.TTL(minTTL)
	}
	return ttl
}

// getNextNameserverFor picks the next nameserver to use for the given
// operation according to the configured load balancing strategy. List
// (AXFR) and Send (update) operations rotate and fail over independently,
// so the caller states its intent via op rather than reaching into the
// provider's internal counter/error fields itself.
func (r *rfc2136Provider) getNextNameserverFor(op nameserverOp) string {
	if len(r.nameservers) == 1 {
		return r.nameservers[0]
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	counter, lastErr := r.rotationStateFor(op)

	if *lastErr != nil {
		log.Warnf("Last operation failed for nameserver %s", r.nameservers[*counter])
		log.Warnf("Last operation error message: %v", *lastErr)
	}

	var nameserver string
	switch r.loadBalancingStrategy {
	case "random":
		for {
			nameserver = r.nameservers[r.randGen.Intn(len(r.nameservers))]
			// Ensure that we don't get the same nameserver as the last one
			if nameserver != r.nameservers[*counter] {
				break
			}
		}
	case "round-robin":
		nameserver = r.nameservers[*counter]
		*counter = (*counter + 1) % len(r.nameservers)
	default:
		if *lastErr != nil {
			*counter = (*counter + 1) % len(r.nameservers)
			nameserver = r.nameservers[*counter]
		} else {
			nameserver = r.nameservers[*counter]
		}
	}

	// Last error has been logged, reset it for the next operation
	*lastErr = nil
	return nameserver
}

// rotationStateFor returns the counter and last-error slots that belong to
// the given operation, keeping the per-operation field bookkeeping in one
// place instead of spread across List() and SendMessage().
func (r *rfc2136Provider) rotationStateFor(op nameserverOp) (*int, *error) {
	if op == nameserverOpList {
		return &r.listCounter, &r.listLastErr
	}
	return &r.sendCounter, &r.sendLastErr
}

func chunkBy(slice []*endpoint.Endpoint, chunkSize int) [][]*endpoint.Endpoint {
	var chunks [][]*endpoint.Endpoint

	for i := 0; i < len(slice); i += chunkSize {
		end := min(i+chunkSize, len(slice))

		chunks = append(chunks, slice[i:end])
	}

	return chunks
}

func findMsgZone(ep *endpoint.Endpoint, zoneNames []string) string {
	for _, zone := range zoneNames {
		if dns.IsSubDomain(dns.Fqdn(zone), dns.Fqdn(ep.DNSName)) {
			return strings.ToLower(dns.Fqdn(zone))
		}
	}

	log.Warnf("No available zone found for %s, set it to 'root'", ep.DNSName)
	return "."
}

func makeClient(r *rfc2136Provider, nameserver string) (*dns.Client, error) {
	c := new(dns.Client)

	// Remove port from nameserver
	nameserver = strings.Split(nameserver, ":")[0]

	if r.tlsConfig.UseTLS {
		log.Debug("RFC2136 Connecting via TLS")
		c.Net = "tcp-tls"
		tlsConfig, err := tlsutils.NewTLSConfig(
			r.tlsConfig.ClientCertFilePath,
			r.tlsConfig.ClientCertKeyFilePath,
			r.tlsConfig.CAFilePath,
			nameserver, // Use the current nameserver
			r.tlsConfig.SkipTLSVerify,
			// Per RFC9103
			tls.VersionTLS13,
		)
		if err != nil {
			return nil, err
		}
		if tlsConfig.NextProtos == nil {
			// Per RFC9103
			tlsConfig.NextProtos = []string{"dot"}
		}
		c.TLSConfig = tlsConfig
	} else {
		c.Net = "tcp"
	}

	return c, nil
}

// release deletes the key's GSS-TSIG context; a static key has nothing to release.
func (k *axfrKey) release() {
	if k.handle != nil {
		closeGSSContext(k.name, k.handle)
	}
}

// closeGSSContext deletes a GSS-TSIG context, logging when the server may still hold it.
func closeGSSContext(keyName string, handle gssTsigHandle) {
	if err := handle.Close(); err != nil {
		log.Warnf("failed to delete GSS-TSIG context %q: %v", keyName, err)
	}
}
