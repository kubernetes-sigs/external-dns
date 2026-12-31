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

package validation

import (
	"fmt"
	"net/netip"
	"net/url"
	"slices"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/util/validation/field"

	"sigs.k8s.io/external-dns/apis/v1alpha1"
	"sigs.k8s.io/external-dns/endpoint"
	"sigs.k8s.io/external-dns/internal/sets"
	"sigs.k8s.io/external-dns/pkg/apis/externaldns"
	extdnshttp "sigs.k8s.io/external-dns/pkg/http"
	"sigs.k8s.io/external-dns/source/annotations"
	"sigs.k8s.io/external-dns/source/types"
)

// Validator validates a Config, returning any problems as a field.ErrorList.
type Validator interface {
	Validate(cfg *externaldns.Config) field.ErrorList
}

// validatorFunc adapts a plain function to the Validator interface.
type validatorFunc func(cfg *externaldns.Config) field.ErrorList

func (f validatorFunc) Validate(cfg *externaldns.Config) field.ErrorList {
	return f(cfg)
}

// ValidateConfig performs validation on the Config object
func ValidateConfig(cfg *externaldns.Config) error {
	validators := []Validator{
		validatorFunc(preValidateConfig),
		validatorFunc(validateConfigForProvider),
		validatorFunc(validateHostnameConfig),
		validatorFunc(validateTXTRegistryConfig),
		validatorFunc(validateLabelSelectors),
		validatorFunc(validateAnnotationPrefix),
		validatorFunc(validateKubeAPILimits),
		validatorFunc(validatePTRConfig),
		validatorFunc(validateNamespaces),
		validatorFunc(validateRecordTypes),
		validatorFunc(validateCRDSourceGVK),
		validatorFunc(validateWebhookSource),
	}

	var errs field.ErrorList
	for _, v := range validators {
		errs = append(errs, v.Validate(cfg)...)
	}
	return errs.ToAggregate()
}

// validateHostnameConfig ensures an FQDN template is set when hostname annotations are ignored.
func validateHostnameConfig(cfg *externaldns.Config) field.ErrorList {
	if cfg.IgnoreHostnameAnnotation && len(cfg.FQDNTemplate) == 0 {
		return field.ErrorList{field.Required(field.NewPath("fqdn-template"), "FQDN Template must be set if ignoring annotations")}
	}
	return nil
}

// validateTXTRegistryConfig ensures the TXT registry prefix and suffix are not set together,
// and that the owner to migrate from differs from the current owner.
func validateTXTRegistryConfig(cfg *externaldns.Config) field.ErrorList {
	var errs field.ErrorList
	if len(cfg.TXTPrefix) > 0 && len(cfg.TXTSuffix) > 0 {
		errs = append(errs, field.Invalid(field.NewPath("txt-prefix"), cfg.TXTPrefix, "txt-prefix and txt-suffix are mutual exclusive"))
	}
	if len(cfg.TXTOwnerOld) > 0 && cfg.TXTOwnerOld == cfg.TXTOwnerID {
		errs = append(errs, field.Invalid(field.NewPath("migrate-from-txt-owner"), cfg.TXTOwnerOld, "migrate-from-txt-owner must differ from txt-owner-id"))
	}
	return errs
}

// validateLabelSelectors ensures the label and annotation filters are valid selectors.
func validateLabelSelectors(cfg *externaldns.Config) field.ErrorList {
	var errs field.ErrorList
	if _, err := labels.Parse(cfg.LabelFilter); err != nil {
		errs = append(errs, field.Invalid(field.NewPath("label-filter"), cfg.LabelFilter, "does not specify a valid label selector"))
	}
	if _, err := metav1.ParseToLabelSelector(cfg.AnnotationFilter); err != nil {
		errs = append(errs, field.Invalid(field.NewPath("annotation-filter"), cfg.AnnotationFilter, "does not specify a valid label selector"))
	}
	return errs
}

// validateAnnotationPrefix ensures the annotation prefix is set and ends with a slash.
func validateAnnotationPrefix(cfg *externaldns.Config) field.ErrorList {
	path := field.NewPath("annotation-prefix")
	if cfg.AnnotationPrefix == "" {
		return field.ErrorList{field.Required(path, "--annotation-prefix cannot be empty")}
	}
	if !strings.HasSuffix(cfg.AnnotationPrefix, "/") {
		return field.ErrorList{field.Invalid(path, cfg.AnnotationPrefix, "--annotation-prefix must end with '/'")}
	}
	// Rewriting the legacy prefix into a prefix that itself starts with it does not make sense
	if cfg.EnableLegacyAnnotationPrefix && strings.HasPrefix(cfg.AnnotationPrefix, annotations.LegacyAnnotationPrefix) {
		return field.ErrorList{field.Invalid(path, cfg.AnnotationPrefix, "--enable-legacy-annotation-prefix cannot be used with --annotation-prefix "+cfg.AnnotationPrefix+", which starts with the legacy prefix")}
	}
	return nil
}

// validateKubeAPILimits ensures the Kubernetes API QPS, burst, and cache sync timeout are positive.
func validateKubeAPILimits(cfg *externaldns.Config) field.ErrorList {
	var errs field.ErrorList
	if cfg.KubeAPIQPS <= 0 {
		errs = append(errs, field.Invalid(field.NewPath("kube-api-qps"), cfg.KubeAPIQPS, "must be greater than 0"))
	}
	if cfg.KubeAPIBurst <= 0 {
		errs = append(errs, field.Invalid(field.NewPath("kube-api-burst"), cfg.KubeAPIBurst, "must be greater than 0"))
	}
	if cfg.KubeAPICacheSyncTimeout <= 0 {
		errs = append(errs, field.Invalid(field.NewPath("kube-api-cache-sync-timeout"), cfg.KubeAPICacheSyncTimeout, "must be greater than 0"))
	}
	return errs
}

// validatePTRConfig ensures PTR is a managed record type when PTR creation is enabled.
func validatePTRConfig(cfg *externaldns.Config) field.ErrorList {
	if cfg.CreatePTR && !cfg.IsPTRSupported() {
		return field.ErrorList{field.Invalid(field.NewPath("create-ptr"), cfg.CreatePTR, "--create-ptr requires PTR in --managed-record-types")}
	}
	return nil
}

// validateNamespaces rejects several --namespace values for sources watching a single one,
// which would otherwise silently watch only the first.
func validateNamespaces(cfg *externaldns.Config) field.ErrorList {
	if len(externaldns.NormalizeNamespaces(cfg.Namespaces)) < 2 {
		return nil
	}
	var unsupported []string
	for _, source := range cfg.Sources {
		if !externaldns.SourceSupportsMultipleNamespaces(source) && !slices.Contains(unsupported, source) {
			unsupported = append(unsupported, source)
		}
	}
	if len(unsupported) > 0 {
		return field.ErrorList{field.Invalid(field.NewPath("namespace"), cfg.Namespaces, "--namespace accepts a single value with the following sources: "+strings.Join(unsupported, ", "))}
	}
	return nil
}

// validateRecordTypes rejects unknown record types, which would otherwise never match
// and silently leave the intended records unmanaged.
func validateRecordTypes(cfg *externaldns.Config) field.ErrorList {
	var errs field.ErrorList
	for _, flag := range []struct {
		name  string
		types []string
	}{
		{"managed-record-types", cfg.ManagedDNSRecordTypes},
		{"exclude-record-types", cfg.ExcludeDNSRecordTypes},
	} {
		for _, recordType := range flag.types {
			if !slices.Contains(endpoint.KnownRecordTypes, recordType) {
				errs = append(errs, field.NotSupported(field.NewPath(flag.name), recordType, endpoint.KnownRecordTypes))
			}
		}
	}
	return errs
}

// The CRD source ignores these flags, so fail fast.
func validateCRDSourceGVK(cfg *externaldns.Config) field.ErrorList {
	const msg = "custom CRDs are no longer supported, the CRD source reads only " +
		v1alpha1.DNSEndpointKind + " objects; remove the flag or use the unstructured source"
	var errs field.ErrorList
	if cfg.CRDSourceAPIVersion != "" && cfg.CRDSourceAPIVersion != v1alpha1.GroupVersion.String() {
		errs = append(errs, field.Invalid(field.NewPath("crd-source-apiversion"), cfg.CRDSourceAPIVersion, msg))
	}
	if cfg.CRDSourceKind != "" && cfg.CRDSourceKind != v1alpha1.DNSEndpointKind {
		errs = append(errs, field.Invalid(field.NewPath("crd-source-kind"), cfg.CRDSourceKind, msg))
	}
	return errs
}

// validateWebhookSource enforces the v1 contract of the webhook source: plain
// HTTP on a loopback host, one URL per webhook. Nothing authenticates the
// caller, so a webhook reachable from the network would let any client decide
// which records ExternalDNS manages.
func validateWebhookSource(cfg *externaldns.Config) field.ErrorList {
	if !slices.Contains(cfg.Sources, types.Webhook) {
		return nil
	}
	var errs field.ErrorList
	// Zero disables the client timeout, so one hung webhook would stall every reconcile.
	if cfg.WebhookSourceTimeout <= 0 {
		errs = append(errs, field.Invalid(field.NewPath("webhook-source-timeout"), cfg.WebhookSourceTimeout.String(), "must be greater than zero"))
	}
	path := field.NewPath("webhook-source-url")
	if len(cfg.WebhookSourceURLs) == 0 {
		return append(errs, field.Required(path, "the webhook source needs at least one URL"))
	}
	seen := sets.New[string]()
	for i, raw := range cfg.WebhookSourceURLs {
		u, err := url.Parse(raw)
		switch {
		case err != nil:
			errs = append(errs, field.Invalid(path.Index(i), raw, err.Error()))
			continue
		case u.Scheme != "http":
			errs = append(errs, field.Invalid(path.Index(i), raw, "must use the http scheme"))
			continue
		case !isLoopbackHost(u.Hostname()):
			errs = append(errs, field.Invalid(path.Index(i), raw, "must point at a loopback host (localhost, 127.0.0.0/8 or ::1)"))
			continue
		}
		// host:port is the webhook's identity: it labels the metrics and the
		// resource label, so two URLs on one host would poll one webhook twice.
		host := extdnshttp.NormalizedHost(u)
		if seen.Has(host) {
			errs = append(errs, field.Invalid(path.Index(i), raw, fmt.Sprintf("names the same webhook as an earlier URL (%s)", host)))
			continue
		}
		seen.Insert(host)
	}
	return errs
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(strings.TrimSuffix(host, "."), "localhost") {
		return true
	}
	addr, err := netip.ParseAddr(host)
	return err == nil && addr.IsLoopback()
}

func preValidateConfig(cfg *externaldns.Config) field.ErrorList {
	var errs field.ErrorList
	if cfg.LogFormat != externaldns.LogFormatText && cfg.LogFormat != externaldns.LogFormatJSON {
		errs = append(errs, field.Invalid(field.NewPath("log-format"), cfg.LogFormat, "unsupported log format"))
	}
	if len(cfg.Sources) == 0 {
		errs = append(errs, field.Required(field.NewPath("source"), "no sources specified"))
	}
	if cfg.Provider == "" {
		errs = append(errs, field.Required(field.NewPath("provider"), "no provider specified"))
	}
	if cfg.Policy == "" {
		errs = append(errs, field.Required(field.NewPath("policy"), "--policy must be set explicitly (one of: sync, upsert-only, create-only)"))
	}
	return errs
}

func validateConfigForProvider(cfg *externaldns.Config) field.ErrorList {
	switch cfg.Provider {
	case externaldns.ProviderAzure:
		return validateConfigForAzure(cfg)
	case externaldns.ProviderGoogle:
		return validateConfigForGoogle(cfg)
	case externaldns.ProviderRFC2136:
		return validateConfigForRfc2136(cfg)
	default:
		return nil
	}
}

func validateConfigForGoogle(cfg *externaldns.Config) field.ErrorList {
	var errs field.ErrorList
	if cfg.GoogleBatchChangeSize < 0 {
		errs = append(errs, field.Invalid(field.NewPath("google-batch-change-size"), cfg.GoogleBatchChangeSize, "--google-batch-change-size cannot be negative"))
	}
	if cfg.GoogleBatchChangeInterval < 0 {
		errs = append(errs, field.Invalid(field.NewPath("google-batch-change-interval"), cfg.GoogleBatchChangeInterval, "--google-batch-change-interval cannot be negative"))
	}
	if cfg.GoogleRequestTimeout < 0 {
		errs = append(errs, field.Invalid(field.NewPath("google-request-timeout"), cfg.GoogleRequestTimeout, "--google-request-timeout cannot be negative"))
	}
	return errs
}

func validateConfigForAzure(cfg *externaldns.Config) field.ErrorList {
	if cfg.AzureConfigFile == "" {
		return field.ErrorList{field.Required(field.NewPath("azure-config-file"), "no Azure config file specified")}
	}
	return nil
}

func validateConfigForRfc2136(cfg *externaldns.Config) field.ErrorList {
	var errs field.ErrorList
	if cfg.RFC2136MinTTL < 0 {
		errs = append(errs, field.Invalid(field.NewPath("rfc2136-min-ttl"), cfg.RFC2136MinTTL, "TTL specified for rfc2136 is negative"))
	}
	if cfg.RFC2136Insecure && cfg.RFC2136GSSTSIG {
		errs = append(errs, field.Invalid(field.NewPath("rfc2136-insecure"), cfg.RFC2136Insecure, "--rfc2136-insecure and --rfc2136-gss-tsig are mutually exclusive arguments"))
	}
	if cfg.RFC2136AXFRInsecure && !cfg.RFC2136AXFR {
		errs = append(errs, field.Invalid(field.NewPath("rfc2136-axfr-insecure"), cfg.RFC2136AXFRInsecure, "--rfc2136-axfr-insecure requires --rfc2136-axfr"))
	}
	if cfg.RFC2136GSSTSIG {
		if cfg.RFC2136KerberosPassword == "" || cfg.RFC2136KerberosUsername == "" || cfg.RFC2136KerberosRealm == "" {
			errs = append(errs, field.Required(field.NewPath("rfc2136-kerberos-realm"), "--rfc2136-kerberos-realm, --rfc2136-kerberos-username, and --rfc2136-kerberos-password are required when specifying --rfc2136-gss-tsig option"))
		}
		// bodgit/tsig only negotiates the TKEY over plain TCP; it rejects the tcp-tls transport.
		if cfg.RFC2136UseTLS {
			errs = append(errs, field.Invalid(field.NewPath("rfc2136-use-tls"), cfg.RFC2136UseTLS, "--rfc2136-gss-tsig does not support --rfc2136-use-tls: the GSS-TSIG key exchange runs over plain TCP"))
		}
	}
	if cfg.RFC2136BatchChangeSize < 1 {
		errs = append(errs, field.Invalid(field.NewPath("rfc2136-batch-change-size"), cfg.RFC2136BatchChangeSize, "batch size specified for rfc2136 cannot be less than 1"))
	}
	return errs
}
