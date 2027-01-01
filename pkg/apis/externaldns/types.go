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

package externaldns

import (
	"cmp"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/client-go/rest"

	"sigs.k8s.io/external-dns/internal/flags"
	"sigs.k8s.io/external-dns/internal/sets"

	"sigs.k8s.io/external-dns/endpoint"
	"sigs.k8s.io/external-dns/pkg/version"
	"sigs.k8s.io/external-dns/source/annotations"
	"sigs.k8s.io/external-dns/source/types"

	"github.com/alecthomas/kingpin/v2"
	"github.com/sirupsen/logrus"
)

// Config is a project-wide configuration
type Config struct {
	APIServerURL                                  string
	KubeConfig                                    string
	RequestTimeout                                time.Duration
	KubeAPIRequestTimeout                         time.Duration
	KubeAPIQPS                                    int
	KubeAPIBurst                                  int
	DefaultTargets                                []string
	GlooNamespaces                                []string
	Sources                                       []string
	Namespaces                                    []string
	AnnotationFilter                              string
	AnnotationPrefix                              string
	AnnotationValidationMode                      string
	EnableLegacyAnnotationPrefix                  bool
	LabelFilter                                   string
	IngressClassNames                             []string
	FQDNTemplate                                  []string
	TargetTemplate                                []string
	FQDNTargetTemplate                            []string
	CombineFQDNAndAnnotation                      bool
	IgnoreHostnameAnnotation                      bool
	IgnoreNonHostNetworkPods                      bool
	IgnoreIngressTLSSpec                          bool
	IgnoreIngressRulesSpec                        bool
	ListenEndpointEvents                          bool
	ExposeInternalIPV6                            bool
	GatewayName                                   string
	GatewayNamespace                              string
	GatewayLabelFilter                            string
	GatewayListenerSets                           bool
	Compatibility                                 string
	PodSourceDomain                               string
	PublishInternal                               bool
	PublishHostIP                                 bool
	AlwaysPublishNotReadyAddresses                bool
	ConnectorSourceServer                         string
	WebhookSourceURLs                             []string
	WebhookSourceTimeout                          time.Duration
	WebhookSourceMaxBodySize                      int64
	Provider                                      string
	ProviderCacheTime                             time.Duration
	CreatePTR                                     bool
	GoogleProject                                 string
	GoogleBatchChangeSize                         int
	GoogleBatchChangeInterval                     time.Duration
	GoogleRequestTimeout                          time.Duration
	GoogleZoneVisibility                          string
	DomainFilter                                  []string
	DomainExclude                                 []string
	RegexDomainFilter                             *regexp.Regexp
	RegexDomainExclude                            *regexp.Regexp
	ZoneNameFilter                                []string
	ZoneIDFilter                                  []string
	TargetNetFilter                               []string
	ExcludeTargetNets                             []string
	AlibabaCloudConfigFile                        string
	AlibabaCloudZoneType                          string
	AWSZoneType                                   string
	AWSZoneTagFilter                              []string
	AWSAssumeRole                                 string
	AWSProfiles                                   []string
	AWSAssumeRoleExternalID                       string `secure:"yes"`
	AWSBatchChangeSize                            int
	AWSBatchChangeSizeBytes                       int
	AWSBatchChangeSizeValues                      int
	AWSBatchChangeInterval                        time.Duration
	AWSEvaluateTargetHealth                       bool
	AWSAPIRetries                                 int
	AWSPreferCNAME                                bool
	AWSZoneCacheDuration                          time.Duration
	AWSSDServiceCleanup                           bool
	AWSSDCreateTag                                map[string]string
	AWSZoneMatchParent                            bool
	AWSDynamoDBRegion                             string
	AWSDynamoDBTable                              string
	AzureConfigFile                               string
	AzureResourceGroup                            string
	AzureSubscriptionID                           string
	AzureUserAssignedIdentityClientID             string
	AzureActiveDirectoryAuthorityHost             string
	AzureZonesCacheDuration                       time.Duration
	AzureMaxRetriesCount                          int
	BatchChangeSize                               int
	BatchChangeInterval                           time.Duration
	CloudflareProxied                             bool
	CloudflareCustomHostnames                     bool
	CloudflareDNSRecordsPerPage                   int
	CloudflareDNSRecordsComment                   string
	CloudflareCustomHostnamesMinTLSVersion        string
	CloudflareCustomHostnamesCertificateAuthority string
	CloudflareRegionalServices                    bool
	CloudflareRegionKey                           string
	CoreDNSPrefix                                 string
	CoreDNSStrictlyOwned                          bool
	OCIConfigFile                                 string
	OCICompartmentOCID                            string
	OCIAuthInstancePrincipal                      bool
	OCIZoneScope                                  string
	OCIZoneCacheDuration                          time.Duration
	InMemoryZones                                 []string
	OVHEndpoint                                   string
	OVHApiRateLimit                               int
	OVHEnableCNAMERelative                        bool
	PDNSServer                                    string
	PDNSServerID                                  string
	PDNSAPIKey                                    string `secure:"yes"`
	PDNSSkipTLSVerify                             bool
	TLSCA                                         string
	TLSClientCert                                 string
	TLSClientCertKey                              string
	Policy                                        string
	Registry                                      string
	CRDRegistryNamespace                          string
	TXTOwnerID                                    string
	TXTOwnerOld                                   string
	TXTPrefix                                     string
	TXTSuffix                                     string
	TXTEncryptEnabled                             bool
	TXTEncryptAESKey                              string `secure:"yes"`
	Interval                                      time.Duration
	MinEventSyncInterval                          time.Duration
	MinTTL                                        time.Duration
	Once                                          bool
	DryRun                                        bool
	UpdateEvents                                  bool
	LogFormat                                     string
	MetricsAddress                                string
	LogLevel                                      string
	TXTCacheInterval                              time.Duration
	TXTWildcardReplacement                        string
	ExoscaleEndpoint                              string
	ExoscaleAPIKey                                string `secure:"yes"`
	ExoscaleAPISecret                             string `secure:"yes"`
	ExoscaleAPIEnvironment                        string
	ExoscaleAPIZone                               string
	ExoscaleZoneCacheDuration                     time.Duration
	ScalewayZonesCacheDuration                    time.Duration
	CRDSourceAPIVersion                           string
	CRDSourceKind                                 string
	ServiceTypeFilter                             []string
	ResolveServiceLoadBalancerHostname            bool
	RFC2136Host                                   []string
	RFC2136Port                                   int
	RFC2136Zone                                   []string
	RFC2136Insecure                               bool
	RFC2136AXFRInsecure                           bool
	RFC2136GSSTSIG                                bool
	RFC2136KerberosRealm                          string
	RFC2136KerberosUsername                       string
	RFC2136KerberosPassword                       string `secure:"yes"`
	RFC2136TSIGKeyName                            string
	RFC2136TSIGSecret                             string `secure:"yes"`
	RFC2136TSIGSecretAlg                          string
	RFC2136AXFR                                   bool
	RFC2136TAXFR                                  bool // deprecated, use RFC2136AXFR
	RFC2136MinTTL                                 time.Duration
	RFC2136LoadBalancingStrategy                  string
	RFC2136BatchChangeSize                        int
	RFC2136UseTLS                                 bool
	RFC2136SkipTLSVerify                          bool
	NS1Endpoint                                   string
	NS1IgnoreSSL                                  bool
	NS1MinTTLSeconds                              int
	ManagedDNSRecordTypes                         []string
	ExcludeDNSRecordTypes                         []string
	GoDaddyAPIKey                                 string `secure:"yes"`
	GoDaddySecretKey                              string `secure:"yes"`
	GoDaddyTTL                                    int64
	GoDaddyOTE                                    bool
	OCPRouterName                                 string
	PiholeServer                                  string
	PiholePassword                                string `secure:"yes"`
	PiholeTLSInsecureSkipVerify                   bool
	WebhookProviderURL                            string
	WebhookProviderReadTimeout                    time.Duration
	WebhookProviderWriteTimeout                   time.Duration
	WebhookProviderReadHeaderTimeout              time.Duration
	WebhookProviderIdleTimeout                    time.Duration
	WebhookProviderMaxBodySize                    int64
	WebhookServer                                 bool
	NAT64Networks                                 []string
	ExcludeUnschedulable                          bool
	EmitEvents                                    []string
	ForceDefaultTargets                           bool
	UnstructuredResources                         []string
	PreferAlias                                   bool
}

const (
	passwordMask  = "******"
	LogFormatText = "text"
	LogFormatJSON = "json"

	// defaultWebhookMaxBodySize caps decoded webhook bodies (~0.5 KiB per
	// record, so ~60k records) for the provider and the source webhook alike.
	defaultWebhookMaxBodySize int64 = 32 << 20 // 32 MiB
)

var defaultConfig = &Config{
	AlibabaCloudConfigFile:   "/etc/kubernetes/alibaba-cloud.json",
	AnnotationFilter:         "",
	AnnotationPrefix:         annotations.DefaultAnnotationPrefix,
	AnnotationValidationMode: "warn",
	APIServerURL:             "",
	AWSAPIRetries:            3,
	AWSAssumeRole:            "",
	AWSAssumeRoleExternalID:  "",
	AWSBatchChangeInterval:   time.Second,
	AWSBatchChangeSize:       1000,
	AWSBatchChangeSizeBytes:  32000,
	AWSBatchChangeSizeValues: 1000,
	AWSDynamoDBRegion:        "",
	AWSDynamoDBTable:         "external-dns",
	AWSEvaluateTargetHealth:  true,
	AWSPreferCNAME:           false,
	AWSSDCreateTag:           map[string]string{},
	AWSSDServiceCleanup:      false,
	AWSZoneCacheDuration:     0 * time.Second,
	AWSZoneMatchParent:       false,
	AWSZoneTagFilter:         []string{},
	AWSZoneType:              "",
	AzureConfigFile:          "/etc/kubernetes/azure.json",
	AzureResourceGroup:       "",
	AzureSubscriptionID:      "",
	AzureZonesCacheDuration:  0 * time.Second,
	AzureMaxRetriesCount:     3,
	BatchChangeSize:          200,
	BatchChangeInterval:      time.Second,
	CloudflareCustomHostnamesCertificateAuthority: "none",
	CloudflareCustomHostnames:                     false,
	CloudflareCustomHostnamesMinTLSVersion:        "1.0",
	CloudflareDNSRecordsPerPage:                   100,
	CloudflareProxied:                             false,
	CloudflareRegionalServices:                    false,
	CloudflareRegionKey:                           "earth",

	CombineFQDNAndAnnotation:         false,
	Compatibility:                    "",
	ConnectorSourceServer:            "localhost:8080",
	WebhookSourceURLs:                []string{"http://localhost:8889"},
	WebhookSourceTimeout:             15 * time.Second,
	WebhookSourceMaxBodySize:         defaultWebhookMaxBodySize,
	CoreDNSPrefix:                    "/skydns/",
	CoreDNSStrictlyOwned:             false,
	CRDSourceAPIVersion:              "externaldns.k8s.io/v1alpha1",
	CRDSourceKind:                    "DNSEndpoint",
	DefaultTargets:                   []string{},
	DomainFilter:                     []string{},
	DryRun:                           false,
	ExcludeDNSRecordTypes:            []string{},
	DomainExclude:                    []string{},
	ExcludeTargetNets:                []string{},
	EmitEvents:                       []string{},
	ExcludeUnschedulable:             true,
	ExoscaleAPIEnvironment:           "api",
	ExoscaleAPIKey:                   "",
	ExoscaleAPISecret:                "",
	ExoscaleAPIZone:                  "ch-gva-2",
	ExoscaleZoneCacheDuration:        0 * time.Second,
	ExposeInternalIPV6:               false,
	FQDNTemplate:                     nil,
	TargetTemplate:                   nil,
	FQDNTargetTemplate:               nil,
	GatewayLabelFilter:               "",
	GatewayName:                      "",
	GatewayNamespace:                 "",
	GlooNamespaces:                   []string{"gloo-system"},
	GoDaddyAPIKey:                    "",
	GoDaddyOTE:                       false,
	GoDaddySecretKey:                 "",
	GoDaddyTTL:                       600,
	GoogleBatchChangeInterval:        time.Second,
	GoogleBatchChangeSize:            1000,
	GoogleProject:                    "",
	GoogleRequestTimeout:             time.Minute,
	GoogleZoneVisibility:             "",
	IgnoreHostnameAnnotation:         false,
	IgnoreIngressRulesSpec:           false,
	IgnoreIngressTLSSpec:             false,
	IngressClassNames:                nil,
	InMemoryZones:                    []string{},
	Interval:                         time.Minute,
	KubeConfig:                       "",
	LabelFilter:                      labels.Everything().String(),
	LogFormat:                        "text",
	LogLevel:                         logrus.InfoLevel.String(),
	ManagedDNSRecordTypes:            []string{endpoint.RecordTypeA, endpoint.RecordTypeAAAA, endpoint.RecordTypeCNAME},
	MetricsAddress:                   ":7979",
	MinEventSyncInterval:             5 * time.Second,
	MinTTL:                           0,
	Namespaces:                       []string{},
	NAT64Networks:                    []string{},
	NS1Endpoint:                      "",
	NS1IgnoreSSL:                     false,
	OCIConfigFile:                    "/etc/kubernetes/oci.yaml",
	OCIZoneCacheDuration:             0 * time.Second,
	OCIZoneScope:                     "GLOBAL",
	Once:                             false,
	OVHApiRateLimit:                  20,
	OVHEnableCNAMERelative:           false,
	OVHEndpoint:                      "ovh-eu",
	PDNSAPIKey:                       "",
	PDNSServer:                       "http://localhost:8081",
	PDNSServerID:                     "localhost",
	PDNSSkipTLSVerify:                false,
	PiholePassword:                   "",
	PiholeServer:                     "",
	PiholeTLSInsecureSkipVerify:      false,
	PodSourceDomain:                  "",
	Policy:                           "",
	Provider:                         "",
	ProviderCacheTime:                0,
	CreatePTR:                        false,
	PublishHostIP:                    false,
	PublishInternal:                  false,
	RegexDomainExclude:               regexp.MustCompile(""),
	RegexDomainFilter:                regexp.MustCompile(""),
	Registry:                         RegistryTXT,
	RequestTimeout:                   time.Second * 30,
	KubeAPIRequestTimeout:            time.Second * 30,
	KubeAPIQPS:                       int(rest.DefaultQPS),
	KubeAPIBurst:                     rest.DefaultBurst,
	RFC2136AXFR:                      false,
	RFC2136BatchChangeSize:           50,
	RFC2136GSSTSIG:                   false,
	RFC2136Host:                      []string{""},
	RFC2136Insecure:                  false,
	RFC2136AXFRInsecure:              false,
	RFC2136KerberosPassword:          "",
	RFC2136KerberosRealm:             "",
	RFC2136KerberosUsername:          "",
	RFC2136LoadBalancingStrategy:     "disabled",
	RFC2136MinTTL:                    0,
	RFC2136Port:                      0,
	RFC2136SkipTLSVerify:             false,
	RFC2136TAXFR:                     false,
	RFC2136TSIGKeyName:               "",
	RFC2136TSIGSecret:                "",
	RFC2136TSIGSecretAlg:             "",
	RFC2136UseTLS:                    false,
	RFC2136Zone:                      []string{},
	ScalewayZonesCacheDuration:       0 * time.Second,
	ServiceTypeFilter:                []string{},
	Sources:                          nil,
	TargetNetFilter:                  []string{},
	TLSCA:                            "",
	TLSClientCert:                    "",
	TLSClientCertKey:                 "",
	TXTCacheInterval:                 0,
	TXTEncryptAESKey:                 "",
	TXTEncryptEnabled:                false,
	TXTOwnerID:                       "default",
	TXTOwnerOld:                      "",
	TXTPrefix:                        "",
	TXTSuffix:                        "",
	TXTWildcardReplacement:           "",
	UpdateEvents:                     false,
	WebhookProviderReadTimeout:       5 * time.Second,
	WebhookProviderURL:               "http://localhost:8888",
	WebhookProviderWriteTimeout:      10 * time.Second,
	WebhookProviderReadHeaderTimeout: 5 * time.Second,
	WebhookProviderIdleTimeout:       30 * time.Second,
	WebhookProviderMaxBodySize:       defaultWebhookMaxBodySize,
	WebhookServer:                    false,
	ZoneIDFilter:                     []string{},
	ForceDefaultTargets:              false,
	UnstructuredResources:            []string{},
	PreferAlias:                      false,
}

var ProviderNames = []string{
	ProviderAlibabaCloud,
	ProviderAWS,
	ProviderAWSSD,
	ProviderAzure,
	ProviderAzureDNS,
	ProviderAzurePrivate,
	ProviderCivo,
	ProviderCloudflare,
	ProviderCoreDNS,
	ProviderDNSimple,
	ProviderExoscale,
	ProviderGoDaddy,
	ProviderGoogle,
	ProviderInMemory,
	ProviderNS1,
	ProviderOCI,
	ProviderOVH,
	ProviderPDNS,
	ProviderPihole,
	ProviderRFC2136,
	ProviderScaleway,
	ProviderSkyDNS,
	ProviderWebhook,
}

// AllowedSources lists every value accepted by --source, alphabetically sorted.
var AllowedSources = sortedAllowedSources()

// multiNamespaceSources watch every --namespace value.
// Others ignore the flag or aren't migrated yet, so watch at most one.
var multiNamespaceSources = []string{
	"ambassador-host",
	"connector",
	"contour-httpproxy",
	"crd",
	"empty",
	"f5-transportserver",
	"f5-virtualserver",
	"fake",
	"gloo-proxy",
	"ingress",
	"istio-gateway",
	"istio-virtualservice",
	"kong-tcpingress",
	"node",
	"openshift-route",
	"pod",
	"service",
	"skipper-routegroup",
	"traefik-proxy",
	"unstructured",
	"webhook",
}

func sortedAllowedSources() []string {
	s := slices.Clone(types.All)
	slices.Sort(s)
	return s
}

// SourceSupportsMultipleNamespaces reports whether the source handles several --namespace values.
func SourceSupportsMultipleNamespaces(source string) bool {
	return slices.Contains(multiNamespaceSources, source)
}

// NewConfig returns new Config object
func NewConfig() *Config {
	return &Config{
		AnnotationPrefix: annotations.DefaultAnnotationPrefix,
		AWSSDCreateTag:   map[string]string{},
	}
}

func (cfg *Config) String() string {
	// prevent logging of sensitive information
	temp := *cfg

	t := reflect.TypeFor[Config]()
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		if val, ok := f.Tag.Lookup("secure"); ok && val == "yes" {
			v := reflect.ValueOf(&temp).Elem().Field(i)
			if v.String() != "" {
				v.SetString(passwordMask)
			}
		}
	}

	return fmt.Sprintf("%+v", temp)
}

// allLogLevelsAsStrings returns all logrus levels as a list of strings
func allLogLevelsAsStrings() []string {
	var levels []string
	for _, level := range logrus.AllLevels {
		levels = append(levels, level.String())
	}
	return levels
}

// ParseFlags adds and parses flags from command line
func (cfg *Config) ParseFlags(args []string) error {
	if _, err := App(cfg).Parse(args); err != nil {
		return err
	}
	cfg.resolveDeprecatedFlags()
	cfg.resolveZoneCacheDurations()
	cfg.Namespaces = uniqueCommaSeparated(cfg.Namespaces)
	cfg.ManagedDNSRecordTypes = uniqueRecordTypes(cfg.ManagedDNSRecordTypes)
	cfg.ExcludeDNSRecordTypes = uniqueRecordTypes(cfg.ExcludeDNSRecordTypes)
	return nil
}

// uniqueCommaSeparated expands the comma-separated values of a repeatable flag, dropping
// blanks and duplicates.
// Kingpin never splits on commas, only env vars on newlines.
func uniqueCommaSeparated(values []string) []string {
	seen := sets.New[string]()
	var result []string
	for _, value := range values {
		for item := range strings.SplitSeq(value, ",") {
			item = strings.TrimSpace(item)
			if item == "" || seen.Has(item) {
				continue
			}
			seen.Insert(item)
			result = append(result, item)
		}
	}
	return result
}

// Record types are matched case-sensitively downstream, so a lowercase value
// such as "cname" would otherwise be silently left unmanaged.
func uniqueRecordTypes(values []string) []string {
	upper := make([]string, len(values))
	for i, value := range values {
		upper[i] = strings.ToUpper(value)
	}
	return uniqueCommaSeparated(upper)
}

// IsPTRSupported returns true if PTR is included in ManagedDNSRecordTypes.
func (cfg *Config) IsPTRSupported() bool {
	return slices.Contains(cfg.ManagedDNSRecordTypes, endpoint.RecordTypePTR)
}

// resolveZoneCacheDurations makes the zone list caches follow --provider-cache-time unless
// they have a duration of their own. Their flags default to 0s, so an explicit 0s can't be
// told apart from an unset flag.
func (cfg *Config) resolveZoneCacheDurations() {
	cfg.AWSZoneCacheDuration = cmp.Or(cfg.AWSZoneCacheDuration, cfg.ProviderCacheTime)
	cfg.AzureZonesCacheDuration = cmp.Or(cfg.AzureZonesCacheDuration, cfg.ProviderCacheTime)
	cfg.ExoscaleZoneCacheDuration = cmp.Or(cfg.ExoscaleZoneCacheDuration, cfg.ProviderCacheTime)
}

// resolveDeprecatedFlags reconciles deprecated flags with their replacements.
// When --request-timeout is explicitly changed from its default and --kube-api-request-timeout
// was not, the deprecated value is promoted and a warning is logged.
// If both are explicitly set, --kube-api-request-timeout takes precedence.
//
// --rfc2136-tsig-axfr is OR'd into --rfc2136-axfr: either flag alone enables AXFR.
func (cfg *Config) resolveDeprecatedFlags() {
	if cfg.RequestTimeout != defaultConfig.RequestTimeout {
		logrus.Warn("--request-timeout is deprecated, use --kube-api-request-timeout instead")
		cfg.KubeAPIRequestTimeout = cfg.RequestTimeout
	}
	if cfg.RFC2136TAXFR {
		logrus.Warn("--rfc2136-tsig-axfr is deprecated, use --rfc2136-axfr instead")
		cfg.RFC2136AXFR = true
	}
}

func bindFlags(b flags.FlagBinder, cfg *Config) {
	// Flags related to Kubernetes
	b.StringVar("server", "The Kubernetes API server to connect to (default: auto-detect)", defaultConfig.APIServerURL, &cfg.APIServerURL)
	b.BoolVar("resolve-service-load-balancer-hostname", "Resolve the hostname of LoadBalancer-type Service object to IP addresses in order to create DNS A/AAAA records instead of CNAMEs", false, &cfg.ResolveServiceLoadBalancerHostname)
	b.BoolVar("listen-endpoint-events", "Trigger a reconcile on changes to EndpointSlices, for Service source (default: false)", false, &cfg.ListenEndpointEvents)

	// Flags related to Gloo
	b.StringsVar("gloo-namespace", "[DEPRECATED: gloo-proxy source is deprecated] The Gloo Proxy namespace; specify multiple times for multiple namespaces. (default: gloo-system)", []string{"gloo-system"}, &cfg.GlooNamespaces)

	// Flags related to processing source
	b.BoolVar("always-publish-not-ready-addresses", "Always publish also not ready addresses for headless services (optional)", false, &cfg.AlwaysPublishNotReadyAddresses)
	b.StringVar("annotation-filter", "Filter resources queried for endpoints by annotation, using label selector semantics", defaultConfig.AnnotationFilter, &cfg.AnnotationFilter)
	b.StringVar("annotation-prefix", "Annotation prefix for external-dns annotations (default: external-dns.kubernetes.io/)", defaultConfig.AnnotationPrefix, &cfg.AnnotationPrefix)
	b.EnumVar("annotation-validation-mode", "Validation mode for all annotations (default: warn, options: off, warn, strict)", defaultConfig.AnnotationValidationMode, &cfg.AnnotationValidationMode, "off", "warn", "strict")
	b.BoolVar("enable-legacy-annotation-prefix", "Also read annotations using the legacy prefix external-dns.alpha.kubernetes.io/ (default: disabled)", false, &cfg.EnableLegacyAnnotationPrefix)
	b.EnumVar("compatibility", "Process annotation semantics from legacy implementations (optional, options: mate, molecule, kops-dns-controller)", defaultConfig.Compatibility, &cfg.Compatibility, "", "mate", "molecule", "kops-dns-controller")
	b.StringVar("connector-source-server", "The server to connect for connector source, valid only when using connector source", defaultConfig.ConnectorSourceServer, &cfg.ConnectorSourceServer)
	b.StringsVar("webhook-source-url", "The base URL of a source webhook, valid only when using the webhook source; the http scheme and a loopback host are required. Specify multiple times for multiple webhooks (default: http://localhost:8889)", defaultConfig.WebhookSourceURLs, &cfg.WebhookSourceURLs)
	b.DurationVar("webhook-source-timeout", "The round-trip timeout for a source webhook request in duration format (default: 15s)", defaultConfig.WebhookSourceTimeout, &cfg.WebhookSourceTimeout)
	b.Int64Var("webhook-source-max-body-size", "Maximum size in bytes of a source webhook response body; larger payloads are rejected (default: 33554432, i.e. 32 MiB, 0 disables)", defaultConfig.WebhookSourceMaxBodySize, &cfg.WebhookSourceMaxBodySize)
	b.StringVar("crd-source-apiversion", "[DEPRECATED: only the default is accepted] API version of the CRD for crd source, e.g. `externaldns.k8s.io/v1alpha1`, valid only when using crd source", defaultConfig.CRDSourceAPIVersion, &cfg.CRDSourceAPIVersion)
	b.StringVar("crd-source-kind", "[DEPRECATED: only the default is accepted] Kind of the CRD for the crd source in API group and version specified by crd-source-apiversion", defaultConfig.CRDSourceKind, &cfg.CRDSourceKind)
	b.StringsVar("default-targets", "Set globally default host/IP used as a target for endpoints whose source provided none (typically crd DNSEndpoint resources); --force-default-targets also overrides source-provided targets. Specify multiple times for multiple targets (optional)", nil, &cfg.DefaultTargets)
	b.BoolVar("force-default-targets", "Force the application of --default-targets, overriding any targets provided by the source (DEPRECATED: This reverts to (improved) legacy behavior which allows empty CRD targets for migration to new state)", defaultConfig.ForceDefaultTargets, &cfg.ForceDefaultTargets)
	b.BoolVar("prefer-alias", "When enabled, CNAME records will have the alias annotation set, signaling providers that support ALIAS records to use them instead of CNAMEs. Supported by: PowerDNS, AWS (with --aws-prefer-cname disabled), Scaleway", defaultConfig.PreferAlias, &cfg.PreferAlias)
	b.StringsVar("exclude-record-types", "Record types to exclude from management; specify multiple times or as a comma-separated list (optional)", nil, &cfg.ExcludeDNSRecordTypes)
	b.StringsVar("exclude-target-net", "Exclude target nets. Only applies to A/AAAA records. (optional)", nil, &cfg.ExcludeTargetNets)
	b.BoolVar("exclude-unschedulable", "Exclude nodes that are cordoned or being removed (default: true)", defaultConfig.ExcludeUnschedulable, &cfg.ExcludeUnschedulable)
	b.BoolVar("expose-internal-ipv6", "When using the node source, expose internal IPv6 addresses (optional, default: false)", false, &cfg.ExposeInternalIPV6)
	b.StringVar("gateway-label-filter", "Filter Gateways of Route endpoints via label selector (default: all gateways)", defaultConfig.GatewayLabelFilter, &cfg.GatewayLabelFilter)
	b.StringVar("gateway-name", "Limit Gateways of Route endpoints to a specific name (default: all names)", defaultConfig.GatewayName, &cfg.GatewayName)
	b.StringVar("gateway-namespace", "Limit Gateways of Route endpoints to a specific namespace (default: all namespaces)", defaultConfig.GatewayNamespace, &cfg.GatewayNamespace)
	b.BoolVar("gateway-listener-sets", "Enable ListenerSet support for Gateway API sources (requires Gateway API v1.5+ CRDs) (default: false)", false, &cfg.GatewayListenerSets)
	b.BoolVar("ignore-hostname-annotation", "Ignore hostname annotation when generating DNS names, valid only when --fqdn-template is set (default: false)", false, &cfg.IgnoreHostnameAnnotation)
	b.BoolVar("ignore-ingress-rules-spec", "Ignore the spec.rules section in Ingress resources (default: false)", false, &cfg.IgnoreIngressRulesSpec)
	b.BoolVar("ignore-ingress-tls-spec", "Ignore the spec.tls section in Ingress resources (default: false)", false, &cfg.IgnoreIngressTLSSpec)
	b.BoolVar("ignore-non-host-network-pods", "Ignore pods not running on host network when using pod source (default: false)", false, &cfg.IgnoreNonHostNetworkPods)
	b.StringsVar("ingress-class", "Require an Ingress to have this class name; specify multiple times to allow more than one class (optional; defaults to any class)", nil, &cfg.IngressClassNames)
	b.StringVar("label-filter", "Filter resources queried for endpoints by label selector (default: all resources)", defaultConfig.LabelFilter, &cfg.LabelFilter)
	managedRecordTypesHelp := fmt.Sprintf("Record types to manage; specify multiple times or as a comma-separated list (default: %s) (supported records: %s)", strings.Join(defaultConfig.ManagedDNSRecordTypes, ","), strings.Join(endpoint.KnownRecordTypes, ", "))
	b.StringsVar("managed-record-types", managedRecordTypesHelp, defaultConfig.ManagedDNSRecordTypes, &cfg.ManagedDNSRecordTypes)
	b.StringsVar("namespace", "Limit resources queried for endpoints to specific namespaces; specify multiple times or as a comma-separated list (default: all namespaces)", defaultConfig.Namespaces, &cfg.Namespaces)
	b.StringsVar("nat64-networks", "Adding an A record for each AAAA record in NAT64-enabled networks; specify multiple times for multiple possible nets (optional)", nil, &cfg.NAT64Networks)
	b.StringVar("openshift-router-name", "if source is openshift-route then you can pass the ingress controller name. Based on this name external-dns will select the respective router from the route status and map that routerCanonicalHostname to the route host while creating a CNAME record.", defaultConfig.OCPRouterName, &cfg.OCPRouterName)
	b.StringVar("pod-source-domain", "Domain to use for pods records (optional)", defaultConfig.PodSourceDomain, &cfg.PodSourceDomain)
	b.BoolVar("publish-host-ip", "Allow external-dns to publish host-ip for headless services (optional)", false, &cfg.PublishHostIP)
	b.BoolVar("publish-internal-services", "Allow external-dns to publish DNS records for ClusterIP services (optional)", false, &cfg.PublishInternal)
	b.StringsVar("service-type-filter", "The service types to filter by. Specify multiple times for multiple filters to be applied. (optional, default: all, expected: ClusterIP, NodePort, LoadBalancer or ExternalName)", defaultConfig.ServiceTypeFilter, &cfg.ServiceTypeFilter)
	b.StringsVar("target-net-filter", "Limit possible targets by a net filter; specify multiple times for multiple possible nets. Only applies to A/AAAA records. (optional)", nil, &cfg.TargetNetFilter)

	b.StringsVar("unstructured-resource", "When using the unstructured source, specify resources in resource.version.group format (e.g., virtualmachineinstances.v1.kubevirt.io, configmap.v1); specify multiple times for multiple resources", nil, &cfg.UnstructuredResources)
	b.StringsVar("events-emit", "Events that should be emitted. Specify multiple times for multiple events support (optional, default: none, expected: RecordReady, RecordDeleted, RecordError)", defaultConfig.EmitEvents, &cfg.EmitEvents)
	b.DurationVar("provider-cache-time", "The time to cache the DNS provider record list requests. The aws, azure and exoscale providers also cache their zone list for this time, unless their zones cache duration flag is set.", defaultConfig.ProviderCacheTime, &cfg.ProviderCacheTime)
	b.BoolVar("create-ptr", "When enabled, automatically create PTR records for A/AAAA records. Per-resource annotations can override this default. The provider must have authority over the reverse DNS zones (e.g. in-addr.arpa). Include reverse zones in --domain-filter.", defaultConfig.CreatePTR, &cfg.CreatePTR)
	b.StringsVar("domain-filter", "Limit possible target zones by a domain suffix; specify multiple times for multiple domains (optional)", []string{""}, &cfg.DomainFilter)
	b.StringsVar("exclude-domains", "Exclude subdomains (optional)", []string{""}, &cfg.DomainExclude)
	b.RegexpVar("regex-domain-filter", "Limit possible domains and target zones by a Regex filter; Overrides domain-filter (optional)", defaultConfig.RegexDomainFilter, &cfg.RegexDomainFilter)
	b.RegexpVar("regex-domain-exclusion", "Regex filter that excludes domains and target zones matched by regex-domain-filter (optional)", defaultConfig.RegexDomainExclude, &cfg.RegexDomainExclude)
	b.StringsVar("zone-name-filter", "Filter target zones by zone domain (For now, only AzureDNS provider is using this flag); specify multiple times for multiple zones (optional)", []string{""}, &cfg.ZoneNameFilter)
	b.StringsVar("zone-id-filter", "Filter target zones by hosted zone id; specify multiple times for multiple zones (optional)", []string{""}, &cfg.ZoneIDFilter)
	b.StringVar("google-project", "When using the Google provider, current project is auto-detected, when running on GCP. Specify other project with this. Must be specified when running outside GCP.", defaultConfig.GoogleProject, &cfg.GoogleProject)
	b.IntVar("google-batch-change-size", "When using the Google provider, set the maximum number of changes that will be applied in each batch.", defaultConfig.GoogleBatchChangeSize, &cfg.GoogleBatchChangeSize)
	b.DurationVar("google-batch-change-interval", "When using the Google provider, set the interval between batch changes.", defaultConfig.GoogleBatchChangeInterval, &cfg.GoogleBatchChangeInterval)
	b.DurationVar("google-request-timeout", "When using the Google provider, set the timeout for API requests (0 disables the timeout).", defaultConfig.GoogleRequestTimeout, &cfg.GoogleRequestTimeout)
	b.EnumVar("google-zone-visibility", "When using the Google provider, filter for zones with this visibility (optional, options: public, private)", defaultConfig.GoogleZoneVisibility, &cfg.GoogleZoneVisibility, "", "public", "private")
	b.StringVar("alibaba-cloud-config-file", "When using the Alibaba Cloud provider, specify the Alibaba Cloud configuration file (required when --provider=alibabacloud)", defaultConfig.AlibabaCloudConfigFile, &cfg.AlibabaCloudConfigFile)
	b.EnumVar("alibaba-cloud-zone-type", "When using the Alibaba Cloud provider, filter for zones of this type (optional, options: public, private)", defaultConfig.AlibabaCloudZoneType, &cfg.AlibabaCloudZoneType, "", "public", "private")
	b.EnumVar("aws-zone-type", "When using the AWS provider, filter for zones of this type (optional, default: any, options: public, private)", defaultConfig.AWSZoneType, &cfg.AWSZoneType, "", "public", "private")
	b.StringsVar("aws-zone-tags", "When using the AWS provider, filter for zones with these tags", []string{""}, &cfg.AWSZoneTagFilter)
	b.StringsVar("aws-profile", "When using the AWS provider, name of the profile to use", []string{""}, &cfg.AWSProfiles)
	b.StringVar("aws-assume-role", "When using the AWS API, assume this IAM role. Useful for hosted zones in another AWS account. Specify the full ARN, e.g. `arn:aws:iam::123455567:role/external-dns` (optional)", defaultConfig.AWSAssumeRole, &cfg.AWSAssumeRole)
	b.StringVar("aws-assume-role-external-id", "When using the AWS API and assuming a role then specify this external ID` (optional)", defaultConfig.AWSAssumeRoleExternalID, &cfg.AWSAssumeRoleExternalID)
	b.IntVar("aws-batch-change-size", "When using the AWS provider, set the maximum number of changes that will be applied in each batch.", defaultConfig.AWSBatchChangeSize, &cfg.AWSBatchChangeSize)
	b.IntVar("aws-batch-change-size-bytes", "When using the AWS provider, set the maximum byte size that will be applied in each batch.", defaultConfig.AWSBatchChangeSizeBytes, &cfg.AWSBatchChangeSizeBytes)
	b.IntVar("aws-batch-change-size-values", "When using the AWS provider, set the maximum total record values that will be applied in each batch.", defaultConfig.AWSBatchChangeSizeValues, &cfg.AWSBatchChangeSizeValues)
	b.DurationVar("aws-batch-change-interval", "When using the AWS provider, set the interval between batch changes.", defaultConfig.AWSBatchChangeInterval, &cfg.AWSBatchChangeInterval)
	b.BoolVar("aws-evaluate-target-health", "When using the AWS provider, set whether to evaluate the health of a DNS target (default: enabled, disable with --no-aws-evaluate-target-health)", defaultConfig.AWSEvaluateTargetHealth, &cfg.AWSEvaluateTargetHealth)
	b.IntVar("aws-api-retries", "When using the AWS API, set the maximum number of retries before giving up.", defaultConfig.AWSAPIRetries, &cfg.AWSAPIRetries)
	b.BoolVar("aws-prefer-cname", "When using the AWS provider, prefer using CNAME instead of ALIAS (default: disabled)", defaultConfig.AWSPreferCNAME, &cfg.AWSPreferCNAME)
	b.DurationVar("aws-zones-cache-duration", "When using the AWS provider, set the zones list cache TTL (0s to use --provider-cache-time, disabled when both are 0s).", defaultConfig.AWSZoneCacheDuration, &cfg.AWSZoneCacheDuration)
	b.BoolVar("aws-zone-match-parent", "Expand limit possible target by sub-domains (default: disabled)", defaultConfig.AWSZoneMatchParent, &cfg.AWSZoneMatchParent)
	b.BoolVar("aws-sd-service-cleanup", "When using the AWS CloudMap provider, delete empty Services without endpoints (default: disabled)", defaultConfig.AWSSDServiceCleanup, &cfg.AWSSDServiceCleanup)
	b.StringMapVar("aws-sd-create-tag", "When using the AWS CloudMap provider, add tag to created services. The flag can be used multiple times", &cfg.AWSSDCreateTag)
	b.StringVar("azure-config-file", "When using the Azure provider, specify the Azure configuration file (required when --provider=azure)", defaultConfig.AzureConfigFile, &cfg.AzureConfigFile)
	b.StringVar("azure-resource-group", "When using the Azure provider, override the Azure resource group to use (optional)", defaultConfig.AzureResourceGroup, &cfg.AzureResourceGroup)
	b.StringVar("azure-subscription-id", "When using the Azure provider, override the Azure subscription to use (optional)", defaultConfig.AzureSubscriptionID, &cfg.AzureSubscriptionID)
	b.StringVar("azure-user-assigned-identity-client-id", "When using the Azure provider, override the client id of user assigned identity in config file (optional)", "", &cfg.AzureUserAssignedIdentityClientID)
	b.DurationVar("azure-zones-cache-duration", "When using the Azure provider, set the zones list cache TTL (0s to use --provider-cache-time, disabled when both are 0s).", defaultConfig.AzureZonesCacheDuration, &cfg.AzureZonesCacheDuration)
	b.IntVar("azure-maxretries-count", "When using the Azure provider, set the number of retries for API calls (When less than 0, it disables retries). (optional)", defaultConfig.AzureMaxRetriesCount, &cfg.AzureMaxRetriesCount)

	b.IntVar("batch-change-size", "Set the maximum number of DNS record changes that will be submitted to the provider in each batch (optional)", defaultConfig.BatchChangeSize, &cfg.BatchChangeSize)
	b.DurationVar("batch-change-interval", "Set the interval between batch changes (optional, default: 1s)", defaultConfig.BatchChangeInterval, &cfg.BatchChangeInterval)
	b.BoolVar("cloudflare-proxied", "When using the Cloudflare provider, specify if the proxy mode must be enabled (default: disabled)", false, &cfg.CloudflareProxied)
	b.BoolVar("cloudflare-custom-hostnames", "When using the Cloudflare provider, specify if the Custom Hostnames feature will be used. Requires \"Cloudflare for SaaS\" enabled. (default: disabled)", false, &cfg.CloudflareCustomHostnames)
	b.EnumVar("cloudflare-custom-hostnames-min-tls-version", "When using the Cloudflare provider with the Custom Hostnames, specify which Minimum TLS Version will be used by default. (default: 1.0, options: 1.0, 1.1, 1.2, 1.3)", "1.0", &cfg.CloudflareCustomHostnamesMinTLSVersion, "1.0", "1.1", "1.2", "1.3")
	b.EnumVar("cloudflare-custom-hostnames-certificate-authority", "When using the Cloudflare provider with the Custom Hostnames, specify which Certificate Authority will be used. A value of none indicates no Certificate Authority will be sent to the Cloudflare API (default: none, options: google, ssl_com, lets_encrypt, none)", "none", &cfg.CloudflareCustomHostnamesCertificateAuthority, "google", "ssl_com", "lets_encrypt", "none")
	b.IntVar("cloudflare-dns-records-per-page", "When using the Cloudflare provider, specify how many DNS records listed per page, max possible 5,000 (default: 100)", defaultConfig.CloudflareDNSRecordsPerPage, &cfg.CloudflareDNSRecordsPerPage)
	b.BoolVar("cloudflare-regional-services", "When using the Cloudflare provider, specify if Regional Services feature will be used (default: disabled)", defaultConfig.CloudflareRegionalServices, &cfg.CloudflareRegionalServices)
	b.StringVar("cloudflare-region-key", "When using the Cloudflare provider, specify the default region for Regional Services. Any value other than an empty string will enable the Regional Services feature (optional)", "", &cfg.CloudflareRegionKey)
	b.StringVar("cloudflare-record-comment", "When using the Cloudflare provider, specify the comment for the DNS records (default: '')", "", &cfg.CloudflareDNSRecordsComment)

	b.StringVar("coredns-prefix", "When using the CoreDNS provider, specify the prefix name", defaultConfig.CoreDNSPrefix, &cfg.CoreDNSPrefix)
	b.BoolVar("coredns-strictly-owned", "When using the CoreDNS provider, store and filter strictly by txt-owner-id using an extra field inside of the etcd service (default: false)", defaultConfig.CoreDNSStrictlyOwned, &cfg.CoreDNSStrictlyOwned)
	b.StringVar("oci-config-file", "When using the OCI provider, specify the OCI configuration file (required when --provider=oci", defaultConfig.OCIConfigFile, &cfg.OCIConfigFile)
	b.StringVar("oci-compartment-ocid", "When using the OCI provider, specify the OCID of the OCI compartment containing all managed zones and records.  Required when using OCI IAM instance principal authentication.", defaultConfig.OCICompartmentOCID, &cfg.OCICompartmentOCID)
	b.EnumVar("oci-zone-scope", "When using OCI provider, filter for zones with this scope (optional, options: GLOBAL, PRIVATE). Defaults to GLOBAL, setting to empty value will target both.", defaultConfig.OCIZoneScope, &cfg.OCIZoneScope, "", "GLOBAL", "PRIVATE")
	b.BoolVar("oci-auth-instance-principal", "When using the OCI provider, specify whether OCI IAM instance principal authentication should be used (instead of key-based auth via the OCI config file).", defaultConfig.OCIAuthInstancePrincipal, &cfg.OCIAuthInstancePrincipal)
	b.DurationVar("oci-zones-cache-duration", "When using the OCI provider, set the zones list cache TTL (0s to disable).", defaultConfig.OCIZoneCacheDuration, &cfg.OCIZoneCacheDuration)
	b.StringsVar("inmemory-zone", "Provide a list of pre-configured zones for the inmemory provider; specify multiple times for multiple zones (optional)", []string{""}, &cfg.InMemoryZones)
	b.StringVar("ovh-endpoint", "When using the OVH provider, specify the endpoint (default: ovh-eu)", defaultConfig.OVHEndpoint, &cfg.OVHEndpoint)
	b.IntVar("ovh-api-rate-limit", "When using the OVH provider, specify the API request rate limit, X operations by seconds (default: 20)", defaultConfig.OVHApiRateLimit, &cfg.OVHApiRateLimit)
	b.BoolVar("ovh-enable-cname-relative", "When using the OVH provider, specify if CNAME should be treated as relative on target without final dot (default: false)", defaultConfig.OVHEnableCNAMERelative, &cfg.OVHEnableCNAMERelative)
	b.StringVar("pdns-server", "When using the PowerDNS/PDNS provider, specify the URL to the pdns server (required when --provider=pdns)", defaultConfig.PDNSServer, &cfg.PDNSServer)
	b.StringVar("pdns-server-id", "When using the PowerDNS/PDNS provider, specify the id of the server to retrieve. Should be `localhost` except when the server is behind a proxy (optional when --provider=pdns) (default: localhost)", defaultConfig.PDNSServerID, &cfg.PDNSServerID)
	b.StringVar("pdns-api-key", "When using the PowerDNS/PDNS provider, specify the API key to use to authorize requests (required when --provider=pdns)", defaultConfig.PDNSAPIKey, &cfg.PDNSAPIKey)
	b.BoolVar("pdns-skip-tls-verify", "When using the PowerDNS/PDNS provider, disable verification of any TLS certificates (optional when --provider=pdns) (default: false)", defaultConfig.PDNSSkipTLSVerify, &cfg.PDNSSkipTLSVerify)
	b.StringVar("ns1-endpoint", "When using the NS1 provider, specify the URL of the API endpoint to target (default: https://api.nsone.net/v1/)", defaultConfig.NS1Endpoint, &cfg.NS1Endpoint)
	b.BoolVar("ns1-ignoressl", "When using the NS1 provider, specify whether to verify the SSL certificate (default: false)", defaultConfig.NS1IgnoreSSL, &cfg.NS1IgnoreSSL)
	b.IntVar("ns1-min-ttl", "Minimal TTL (in seconds) for records. This value will be used if the provided TTL for a service/ingress is lower than this.", cfg.NS1MinTTLSeconds, &cfg.NS1MinTTLSeconds)
	// GoDaddy flags
	b.StringVar("godaddy-api-key", "When using the GoDaddy provider, specify the API Key (required when --provider=godaddy)", defaultConfig.GoDaddyAPIKey, &cfg.GoDaddyAPIKey)
	b.StringVar("godaddy-api-secret", "When using the GoDaddy provider, specify the API secret (required when --provider=godaddy)", defaultConfig.GoDaddySecretKey, &cfg.GoDaddySecretKey)
	b.Int64Var("godaddy-api-ttl", "TTL (in seconds) for records. This value will be used if the provided TTL for a service/ingress is not provided.", cfg.GoDaddyTTL, &cfg.GoDaddyTTL)
	b.BoolVar("godaddy-api-ote", "When using the GoDaddy provider, use OTE api (optional, default: false, when --provider=godaddy)", defaultConfig.GoDaddyOTE, &cfg.GoDaddyOTE)

	// Flags related to TLS communication
	b.StringVar("tls-ca", "When using TLS communication, the path to the certificate authority to verify server communications (optionally specify --tls-client-cert for two-way TLS)", defaultConfig.TLSCA, &cfg.TLSCA)
	b.StringVar("tls-client-cert", "When using TLS communication, the path to the certificate to present as a client (not required for TLS)", defaultConfig.TLSClientCert, &cfg.TLSClientCert)
	b.StringVar("tls-client-cert-key", "When using TLS communication, the path to the certificate key to use with the client certificate (not required for TLS)", defaultConfig.TLSClientCertKey, &cfg.TLSClientCertKey)

	// Flags related to Exoscale provider
	b.StringVar("exoscale-apienv", "When using Exoscale provider, specify the API environment (optional)", defaultConfig.ExoscaleAPIEnvironment, &cfg.ExoscaleAPIEnvironment)
	b.StringVar("exoscale-apizone", "When using Exoscale provider, specify the API Zone (optional)", defaultConfig.ExoscaleAPIZone, &cfg.ExoscaleAPIZone)
	b.StringVar("exoscale-apikey", "Provide your API Key for the Exoscale provider", defaultConfig.ExoscaleAPIKey, &cfg.ExoscaleAPIKey)
	b.StringVar("exoscale-apisecret", "Provide your API Secret for the Exoscale provider", defaultConfig.ExoscaleAPISecret, &cfg.ExoscaleAPISecret)
	b.DurationVar("exoscale-zones-cache-duration", "When using Exoscale provider, set the zones list cache TTL (0s to use --provider-cache-time, disabled when both are 0s)", defaultConfig.ExoscaleZoneCacheDuration, &cfg.ExoscaleZoneCacheDuration)
	b.DurationVar("scaleway-zones-cache-duration", "When using the Scaleway provider, set the zones list cache TTL (0s to disable).", defaultConfig.ScalewayZonesCacheDuration, &cfg.ScalewayZonesCacheDuration)

	// Flags related to RFC2136 provider
	b.StringsVar("rfc2136-host", "When using the RFC2136 provider, specify the host of the DNS server (optionally specify multiple times when using --rfc2136-load-balancing-strategy)", []string{defaultConfig.RFC2136Host[0]}, &cfg.RFC2136Host)
	b.IntVar("rfc2136-port", "When using the RFC2136 provider, specify the port of the DNS server", defaultConfig.RFC2136Port, &cfg.RFC2136Port)
	b.StringsVar("rfc2136-zone", "When using the RFC2136 provider, specify zone entry of the DNS server to use (can be specified multiple times)", nil, &cfg.RFC2136Zone)
	b.BoolVar("rfc2136-insecure", "When using the RFC2136 provider, specify whether to attach TSIG or not (default: false, requires --rfc2136-tsig-keyname and rfc2136-tsig-secret)", defaultConfig.RFC2136Insecure, &cfg.RFC2136Insecure)
	b.StringVar("rfc2136-tsig-keyname", "When using the RFC2136 provider, specify the TSIG key to attached to DNS messages (required when --rfc2136-insecure=false)", defaultConfig.RFC2136TSIGKeyName, &cfg.RFC2136TSIGKeyName)
	b.StringVar("rfc2136-tsig-secret", "When using the RFC2136 provider, specify the TSIG (base64) value to attached to DNS messages (required when --rfc2136-insecure=false)", defaultConfig.RFC2136TSIGSecret, &cfg.RFC2136TSIGSecret)
	b.StringVar("rfc2136-tsig-secret-alg", "When using the RFC2136 provider, specify the TSIG (base64) value to attached to DNS messages (required when --rfc2136-insecure=false)", defaultConfig.RFC2136TSIGSecretAlg, &cfg.RFC2136TSIGSecretAlg)
	b.BoolVar("rfc2136-axfr", "When using the RFC2136 provider, enable zone transfers (AXFR) to list existing records (without it ExternalDNS cannot read records and behaves as if --policy=create-only)", defaultConfig.RFC2136AXFR, &cfg.RFC2136AXFR)
	b.BoolVar("rfc2136-axfr-insecure", "When using the RFC2136 provider, do not attach TSIG to AXFR/zone-transfer requests. Requires --rfc2136-axfr. UPDATE requests are still signed unless --rfc2136-insecure is set. Useful for split-role deployments where zone transfers are served unsigned from a separate endpoint while updates remain TSIG-gated.", defaultConfig.RFC2136AXFRInsecure, &cfg.RFC2136AXFRInsecure)
	b.BoolVar("rfc2136-tsig-axfr", "[DEPRECATED: use --rfc2136-axfr] When using the RFC2136 provider, enable zone transfers (AXFR) to list existing records", defaultConfig.RFC2136TAXFR, &cfg.RFC2136TAXFR)
	b.DurationVar("rfc2136-min-ttl", "When using the RFC2136 provider, specify minimal TTL (in duration format) for records. This value will be used if the provided TTL for a service/ingress is lower than this", defaultConfig.RFC2136MinTTL, &cfg.RFC2136MinTTL)
	b.BoolVar("rfc2136-gss-tsig", "When using the RFC2136 provider, specify whether to use secure updates with GSS-TSIG using Kerberos (default: false, requires --rfc2136-kerberos-realm, --rfc2136-kerberos-username, and rfc2136-kerberos-password)", defaultConfig.RFC2136GSSTSIG, &cfg.RFC2136GSSTSIG)
	b.StringVar("rfc2136-kerberos-username", "When using the RFC2136 provider with GSS-TSIG, specify the username of the user with permissions to update DNS records (required when --rfc2136-gss-tsig=true)", defaultConfig.RFC2136KerberosUsername, &cfg.RFC2136KerberosUsername)
	b.StringVar("rfc2136-kerberos-password", "When using the RFC2136 provider with GSS-TSIG, specify the password of the user with permissions to update DNS records (required when --rfc2136-gss-tsig=true)", defaultConfig.RFC2136KerberosPassword, &cfg.RFC2136KerberosPassword)
	b.StringVar("rfc2136-kerberos-realm", "When using the RFC2136 provider with GSS-TSIG, specify the realm of the user with permissions to update DNS records (required when --rfc2136-gss-tsig=true)", defaultConfig.RFC2136KerberosRealm, &cfg.RFC2136KerberosRealm)
	b.IntVar("rfc2136-batch-change-size", "When using the RFC2136 provider, set the maximum number of changes that will be applied in each batch.", defaultConfig.RFC2136BatchChangeSize, &cfg.RFC2136BatchChangeSize)
	b.BoolVar("rfc2136-use-tls", "When using the RFC2136 provider, communicate with name server over tls", defaultConfig.RFC2136UseTLS, &cfg.RFC2136UseTLS)
	b.BoolVar("rfc2136-skip-tls-verify", "When using TLS with the RFC2136 provider, disable verification of any TLS certificates", defaultConfig.RFC2136SkipTLSVerify, &cfg.RFC2136SkipTLSVerify)
	b.EnumVar("rfc2136-load-balancing-strategy", "When using the RFC2136 provider, specify the load balancing strategy (default: disabled, options: random, round-robin, disabled)", defaultConfig.RFC2136LoadBalancingStrategy, &cfg.RFC2136LoadBalancingStrategy, "random", "round-robin", "disabled")

	// Flags related to Pihole provider
	b.StringVar("pihole-server", "When using the Pihole provider, the base URL of the Pihole web server (required when --provider=pihole)", defaultConfig.PiholeServer, &cfg.PiholeServer)
	b.StringVar("pihole-password", "When using the Pihole provider, the password to the server if it is protected", defaultConfig.PiholePassword, &cfg.PiholePassword)
	b.BoolVar("pihole-tls-skip-verify", "When using the Pihole provider, disable verification of any TLS certificates", defaultConfig.PiholeTLSInsecureSkipVerify, &cfg.PiholeTLSInsecureSkipVerify)

	// Flags related to policies
	b.EnumVar("policy", "Modify how DNS records are synchronized between sources and providers (required, no default; options: sync, upsert-only, create-only)", defaultConfig.Policy, &cfg.Policy, "", "sync", "upsert-only", "create-only")

	// Flags related to the registry
	b.EnumVar("registry", "The registry implementation to use to keep track of DNS record ownership (default: txt, options: aws-sd, crd, dynamodb, noop, txt)", defaultConfig.Registry, &cfg.Registry, RegistryAWSSD, RegistryCRD, RegistryDynamoDB, RegistryNoop, RegistryTXT)
	b.StringVar("crd-registry-namespace", "When using the CRD registry, the namespace the DNSRecord objects are stored in (default: the namespace ExternalDNS runs in)", defaultConfig.CRDRegistryNamespace, &cfg.CRDRegistryNamespace)
	b.StringVar("txt-owner-id", "When using the TXT, DynamoDB or CRD registry, a name that identifies this instance of ExternalDNS (default: default)", defaultConfig.TXTOwnerID, &cfg.TXTOwnerID)
	b.StringVar("txt-prefix", "When using the TXT registry, a custom string that's prefixed to each ownership DNS record (optional). Could contain record type template like '%{record_type}-prefix-'. Mutual exclusive with txt-suffix!", defaultConfig.TXTPrefix, &cfg.TXTPrefix)
	b.StringVar("txt-suffix", "When using the TXT registry, a custom string that's suffixed to the host portion of each ownership DNS record (optional). Could contain record type template like '-%{record_type}-suffix'. Mutual exclusive with txt-prefix!", defaultConfig.TXTSuffix, &cfg.TXTSuffix)
	b.StringVar("txt-wildcard-replacement", "When using the TXT registry, a custom string that's used instead of an asterisk for TXT records corresponding to wildcard DNS records (optional)", defaultConfig.TXTWildcardReplacement, &cfg.TXTWildcardReplacement)
	b.BoolVar("txt-encrypt-enabled", "When using the TXT registry, set if TXT records should be encrypted before stored (default: disabled)", defaultConfig.TXTEncryptEnabled, &cfg.TXTEncryptEnabled)
	b.StringVar("txt-encrypt-aes-key", "When using the TXT registry, set TXT record decryption and encryption 32 byte aes key (required when --txt-encrypt=true)", defaultConfig.TXTEncryptAESKey, &cfg.TXTEncryptAESKey)
	b.StringVar("migrate-from-txt-owner", "When using the TXT registry, old txt-owner-id to migrate records from (optional)", defaultConfig.TXTOwnerOld, &cfg.TXTOwnerOld)
	b.StringVar("dynamodb-region", "When using the DynamoDB registry, the AWS region of the DynamoDB table (optional)", cfg.AWSDynamoDBRegion, &cfg.AWSDynamoDBRegion)
	b.StringVar("dynamodb-table", "When using the DynamoDB registry, the name of the DynamoDB table (default: \"external-dns\")", defaultConfig.AWSDynamoDBTable, &cfg.AWSDynamoDBTable)

	// Flags related to the main control loop
	b.DurationVar("txt-cache-interval", "The interval between cache synchronizations in duration format (default: disabled)", defaultConfig.TXTCacheInterval, &cfg.TXTCacheInterval)
	b.DurationVar("interval", "The interval between two consecutive synchronizations in duration format (default: 1m)", defaultConfig.Interval, &cfg.Interval)
	b.DurationVar("min-event-sync-interval", "The minimum interval between two consecutive synchronizations triggered from kubernetes events in duration format (default: 5s)", defaultConfig.MinEventSyncInterval, &cfg.MinEventSyncInterval)
	b.BoolVar("once", "When enabled, exits the synchronization loop after the first iteration (default: disabled)", defaultConfig.Once, &cfg.Once)
	b.BoolVar("dry-run", "When enabled, prints DNS record changes rather than actually performing them (default: disabled)", defaultConfig.DryRun, &cfg.DryRun)
	b.BoolVar("events", "When enabled, in addition to running every interval, the reconciliation loop will get triggered when supported sources change (default: disabled)", defaultConfig.UpdateEvents, &cfg.UpdateEvents)
	b.DurationVar("min-ttl", "Configure global TTL for records in duration format. This value is used when the TTL for a source is not set or set to 0. (optional; examples: 1m12s, 72s, 72)", defaultConfig.MinTTL, &cfg.MinTTL)

	// Miscellaneous flags
	b.EnumVar("log-format", "The format in which log messages are printed (default: text, options: text, json)", defaultConfig.LogFormat, &cfg.LogFormat, "text", "json")
	b.StringVar("metrics-address", "Specify where to serve the metrics and health check endpoint (default: :7979)", defaultConfig.MetricsAddress, &cfg.MetricsAddress)
	b.EnumVar("log-level", "Set the level of logging. (default: info, options: panic, debug, info, warning, error, fatal)", defaultConfig.LogLevel, &cfg.LogLevel, allLogLevelsAsStrings()...)

	// Webhook provider
	b.StringVar("webhook-provider-url", "The URL of the remote endpoint to call for the webhook provider (default: http://localhost:8888)", defaultConfig.WebhookProviderURL, &cfg.WebhookProviderURL)
	b.DurationVar("webhook-provider-read-timeout", "The read timeout for the webhook provider in duration format (default: 5s)", defaultConfig.WebhookProviderReadTimeout, &cfg.WebhookProviderReadTimeout)
	b.DurationVar("webhook-provider-write-timeout", "The write timeout for the webhook provider in duration format (default: 10s)", defaultConfig.WebhookProviderWriteTimeout, &cfg.WebhookProviderWriteTimeout)
	b.DurationVar("webhook-provider-read-header-timeout", "The header read timeout for the webhook server in duration format, bounding slow header sends independently of the read timeout (default: 5s)", defaultConfig.WebhookProviderReadHeaderTimeout, &cfg.WebhookProviderReadHeaderTimeout)
	b.DurationVar("webhook-provider-idle-timeout", "The idle timeout for the webhook server keep-alive connections in duration format (default: 30s)", defaultConfig.WebhookProviderIdleTimeout, &cfg.WebhookProviderIdleTimeout)
	b.Int64Var("webhook-provider-max-body-size", "Maximum size in bytes of a webhook request or response body; larger payloads are rejected (default: 33554432, i.e. 32 MiB, 0 disables)", defaultConfig.WebhookProviderMaxBodySize, &cfg.WebhookProviderMaxBodySize)
	b.BoolVar("webhook-server", "When enabled, runs as a webhook server instead of a controller. (default: false).", defaultConfig.WebhookServer, &cfg.WebhookServer)

	// FQDN Templating
	b.BoolVar("combine-fqdn-annotation", "Add FQDN template names to the names found on the resource (default: false)", false, &cfg.CombineFQDNAndAnnotation)
	b.StringsVar("fqdn-template", "A templated string that's used to generate DNS names from sources that don't define a hostname themselves, or to add a hostname suffix when paired with the fake source (optional). Specify multiple times for multiple templates.", defaultConfig.FQDNTemplate, &cfg.FQDNTemplate)
	b.StringsVar("target-template", "A templated string used to generate DNS targets (IP or hostname) for hostnames generated by --fqdn-template (optional). Specify multiple times for multiple targets.", defaultConfig.TargetTemplate, &cfg.TargetTemplate)
	b.StringsVar("fqdn-target-template", "A template that returns host:target pairs (e.g., '{{range .Object.endpoints}}{{.targetRef.name}}.svc.example.com:{{index .addresses 0}},{{end}}'). Specify multiple times for multiple pairs.", defaultConfig.FQDNTargetTemplate, &cfg.FQDNTargetTemplate)

	// kube client config flags
	b.StringVar("kubeconfig", "Retrieve target cluster configuration from a Kubernetes configuration file (default: $KUBECONFIG, ~/.kube/config, in-cluster)", defaultConfig.KubeConfig, &cfg.KubeConfig)
	b.DurationVar("request-timeout", "[DEPRECATED: use --kube-api-request-timeout] Request timeout when calling Kubernetes APIs. 0s means no timeout", defaultConfig.RequestTimeout, &cfg.RequestTimeout)
	b.DurationVar("kube-api-request-timeout", "Request timeout when calling Kubernetes APIs. 0s means no timeout", defaultConfig.KubeAPIRequestTimeout, &cfg.KubeAPIRequestTimeout)
	b.IntVar("kube-api-qps", "Maximum QPS to the Kubernetes API server from this client.", defaultConfig.KubeAPIQPS, &cfg.KubeAPIQPS)
	b.IntVar("kube-api-burst", "Maximum burst for throttle to the Kubernetes API server from this client.", defaultConfig.KubeAPIBurst, &cfg.KubeAPIBurst)
}

func App(cfg *Config) *kingpin.Application {
	app := kingpin.New("external-dns", "ExternalDNS synchronizes exposed Kubernetes Services and Ingresses with DNS providers.\n\nNote that all flags may be replaced with env vars - `--flag` -> `EXTERNAL_DNS_FLAG=1` or `--flag value` -> `EXTERNAL_DNS_FLAG=value`")
	app.Version(version.Version)
	app.DefaultEnvars()

	bindFlags(flags.NewKingpinBinder(app), cfg)

	// Kingpin-only semantics: preserve Required/PlaceHolder and enum validation
	// that Kingpin provided before the flags were migrated into the binder.
	providerHelp := "The DNS provider where the DNS records will be created (required, options: " + strings.Join(ProviderNames, ", ") + ")"
	app.Flag("provider", providerHelp).Required().PlaceHolder("provider").EnumVar(&cfg.Provider, ProviderNames...)

	// Reintroduce source enum/required validation in Kingpin to match previous behavior.
	sourceHelp := "The resource types that are queried for endpoints; specify multiple times for multiple sources (required, options: " + strings.Join(AllowedSources, ", ") + ")"
	app.Flag("source", sourceHelp).Required().PlaceHolder("source").EnumsVar(&cfg.Sources, AllowedSources...)

	return app
}
