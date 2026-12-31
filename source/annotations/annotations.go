/*
Copyright 2025 The Kubernetes Authors.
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

package annotations

import (
	"math"
	"strings"

	log "github.com/sirupsen/logrus"
	"k8s.io/utils/lru"
)

const (
	// DefaultAnnotationPrefix is the default annotation prefix used by external-dns
	DefaultAnnotationPrefix = "external-dns.kubernetes.io/"

	// TTLMinimum and TTLMaximum bound the value accepted by the ttl annotation.
	TTLMinimum = 1
	TTLMaximum = math.MaxInt32

	// LegacyAnnotationPrefix is the annotation prefix used by releases before v0.22.0.
	LegacyAnnotationPrefix = "external-dns.alpha.kubernetes.io/"

	AccessSuffix                = "access"
	AliasSuffix                 = "alias"
	AzureTagsSuffix             = "azure-tags"
	ControllerSuffix            = "controller"
	EndpointsTypeSuffix         = "endpoints-type"
	GatewayHostnameSourceSuffix = "gateway-hostname-source"
	HostnameSuffix              = "hostname"
	IngressSuffix               = "ingress"
	IngressHostnameSourceSuffix = "ingress-hostname-source"
	InternalHostnameSuffix      = "internal-hostname"
	RecordTypeSuffix            = "record-type"
	SetIdentifierSuffix         = "set-identifier"
	TargetSuffix                = "target"
	TargetFromSuffix            = "target-from"
	TtlSuffix                   = "ttl"
)

// warnedIgnoredLegacySize bounds the objects remembered by WarnIgnoredLegacyAnnotations.
const warnedIgnoredLegacySize = 4096

var (
	// AnnotationKeyPrefix is set on all annotations consumed by external-dns (outside of user templates)
	// to provide easy filtering. Can be customized via SetAnnotationPrefix.
	AnnotationKeyPrefix = DefaultAnnotationPrefix

	// legacyAnnotationPrefix is an additional prefix accepted by ResolveLegacyAnnotations. Empty means disabled.
	legacyAnnotationPrefix string

	// warnedIgnoredLegacy keeps WarnIgnoredLegacyAnnotations to one line per object, as informers
	// run their transform on every update and resync. It is keyed by UID, so a recreated object warns
	// again, and is bounded so object churn cannot grow it.
	warnedIgnoredLegacy = lru.New(warnedIgnoredLegacySize)

	// AzureTagsKey The annotation used for Azure DNS record tags
	AzureTagsKey = AnnotationKeyPrefix + AzureTagsSuffix

	AWSPrefix        = AnnotationKeyPrefix + "aws-"
	CoreDNSPrefix    = AnnotationKeyPrefix + "coredns-"
	SCWPrefix        = AnnotationKeyPrefix + "scw-"
	WebhookPrefix    = AnnotationKeyPrefix + "webhook-"
	CloudflarePrefix = AnnotationKeyPrefix + "cloudflare-"

	TtlKey           = AnnotationKeyPrefix + TtlSuffix
	SetIdentifierKey = AnnotationKeyPrefix + SetIdentifierSuffix
	AliasKey         = AnnotationKeyPrefix + AliasSuffix
	RecordTypeKey    = AnnotationKeyPrefix + RecordTypeSuffix
	TargetKey        = AnnotationKeyPrefix + TargetSuffix
	// TargetFromKey references a field on another resource to use as the record's targets
	TargetFromKey = AnnotationKeyPrefix + TargetFromSuffix
	// ControllerKey The annotation used for figuring out which controller is responsible
	ControllerKey = AnnotationKeyPrefix + ControllerSuffix
	// HostnameKey The annotation used for defining the desired hostname
	HostnameKey = AnnotationKeyPrefix + HostnameSuffix
	// AccessKey The annotation used for specifying whether the public or private interface address is used
	AccessKey = AnnotationKeyPrefix + AccessSuffix
	// EndpointsTypeKey The annotation used for specifying the type of endpoints to use for headless services
	EndpointsTypeKey = AnnotationKeyPrefix + EndpointsTypeSuffix
	// Ingress the annotation used to determine if the gateway is implemented by an Ingress object
	Ingress = AnnotationKeyPrefix + IngressSuffix
	// IngressHostnameSourceKey The annotation used to determine the source of hostnames for ingresses.  This is an optional field - all
	// available hostname sources are used if not specified.
	IngressHostnameSourceKey = AnnotationKeyPrefix + IngressHostnameSourceSuffix
	// ControllerValue The value of the controller annotation so that we feel responsible
	ControllerValue = "dns-controller"
	// InternalHostnameKey The annotation used for defining the desired hostname
	InternalHostnameKey = AnnotationKeyPrefix + InternalHostnameSuffix
	// The annotation used for defining the desired hostname source for gateways
	GatewayHostnameSourceKey = AnnotationKeyPrefix + GatewayHostnameSourceSuffix
)

// SetAnnotationPrefix sets a custom annotation prefix and rebuilds all annotation keys.
// This must be called before any sources are initialized.
// The prefix must end with '/'.
func SetAnnotationPrefix(prefix string) {
	AnnotationKeyPrefix = prefix

	// Azure annotations
	AzureTagsKey = AnnotationKeyPrefix + AzureTagsSuffix

	// Provider prefixes
	AWSPrefix = AnnotationKeyPrefix + "aws-"
	CoreDNSPrefix = AnnotationKeyPrefix + "coredns-"
	SCWPrefix = AnnotationKeyPrefix + "scw-"
	WebhookPrefix = AnnotationKeyPrefix + "webhook-"
	CloudflarePrefix = AnnotationKeyPrefix + "cloudflare-"

	// Core annotations
	TtlKey = AnnotationKeyPrefix + TtlSuffix
	SetIdentifierKey = AnnotationKeyPrefix + SetIdentifierSuffix
	AliasKey = AnnotationKeyPrefix + AliasSuffix
	RecordTypeKey = AnnotationKeyPrefix + RecordTypeSuffix
	TargetKey = AnnotationKeyPrefix + TargetSuffix
	TargetFromKey = AnnotationKeyPrefix + TargetFromSuffix
	ControllerKey = AnnotationKeyPrefix + ControllerSuffix
	HostnameKey = AnnotationKeyPrefix + HostnameSuffix
	AccessKey = AnnotationKeyPrefix + AccessSuffix
	EndpointsTypeKey = AnnotationKeyPrefix + EndpointsTypeSuffix
	Ingress = AnnotationKeyPrefix + IngressSuffix
	IngressHostnameSourceKey = AnnotationKeyPrefix + IngressHostnameSourceSuffix
	InternalHostnameKey = AnnotationKeyPrefix + InternalHostnameSuffix
	GatewayHostnameSourceKey = AnnotationKeyPrefix + GatewayHostnameSourceSuffix
}

// SetLegacyAnnotationPrefix makes ResolveLegacyAnnotations accept annotations carrying prefix in addition
// to AnnotationKeyPrefix. An empty prefix disables the resolution, as does one that AnnotationKeyPrefix
// itself starts with: rewriting would then be a no-op or would rewrite its own output.
func SetLegacyAnnotationPrefix(prefix string) {
	if strings.HasPrefix(AnnotationKeyPrefix, prefix) {
		prefix = ""
	}
	legacyAnnotationPrefix = prefix
}

// LegacyAnnotationPrefixEnabled reports whether ResolveLegacyAnnotations has anything to do, so callers
// on hot paths can skip fetching annotations when the migration aid is off (the default).
func LegacyAnnotationPrefixEnabled() bool {
	return legacyAnnotationPrefix != ""
}

// ResolveLegacyAnnotations adds, in place, an AnnotationKeyPrefix equivalent for every annotation carrying
// the legacy prefix so that sources read the configured prefix, while the legacy key stays in the map so
// that --annotation-filter and templates written against it keep matching. When both forms of a key are
// present the value under AnnotationKeyPrefix wins and the conflict is logged.
// It returns true when anns was modified and is a no-op unless a legacy prefix was enabled
// with SetLegacyAnnotationPrefix.
func ResolveLegacyAnnotations(kind, namespace, name string, anns map[string]string) bool {
	if legacyAnnotationPrefix == "" {
		return false
	}
	var legacyKeys []string
	for key := range anns {
		if strings.HasPrefix(key, legacyAnnotationPrefix) {
			legacyKeys = append(legacyKeys, key)
		}
	}
	modified := false
	for _, key := range legacyKeys {
		value := anns[key]
		resolved := AnnotationKeyPrefix + strings.TrimPrefix(key, legacyAnnotationPrefix)
		if existing, ok := anns[resolved]; !ok {
			anns[resolved] = value
			modified = true
		} else if existing != value {
			log.Warnf("%s %s/%s: ignoring annotation %s=%q because %s=%q is set", kind, namespace, name, key, value, resolved, existing)
		}
	}
	return modified
}

// WarnIgnoredLegacyAnnotations logs once per object that its legacy-prefixed annotations are not read.
// Without it, an upgrade past v0.22.0 only shows as "All records are already up to date".
func WarnIgnoredLegacyAnnotations(kind, namespace, name, uid string, anns map[string]string) {
	if legacyAnnotationPrefix != "" {
		return
	}
	for key := range anns {
		if strings.HasPrefix(key, LegacyAnnotationPrefix) && !strings.HasPrefix(key, AnnotationKeyPrefix) {
			// UIDs are unique across kinds and change when an object is recreated, so they make the
			// key; kinds outside the client-go scheme can share a Kind name (Gateway API and Istio).
			ref := name
			if namespace != "" {
				ref = namespace + "/" + name
			}
			seenKey := uid
			if seenKey == "" {
				seenKey = kind + "/" + ref
			}
			if _, ok := warnedIgnoredLegacy.Get(seenKey); !ok {
				warnedIgnoredLegacy.Add(seenKey, struct{}{})
				log.Warnf("%s %s: ignoring annotations with the legacy prefix %s; use %s or set --enable-legacy-annotation-prefix", kind, ref, LegacyAnnotationPrefix, AnnotationKeyPrefix)
			}
			return
		}
	}
}
