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
	"regexp"
	"testing"
	"time"

	"sigs.k8s.io/external-dns/endpoint"
	"sigs.k8s.io/external-dns/internal/flags"
	"sigs.k8s.io/external-dns/internal/testutils"

	"github.com/alecthomas/kingpin/v2"
	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/client-go/rest"
)

var (
	minimalConfig = &Config{
		APIServerURL:                           "",
		KubeConfig:                             "",
		RequestTimeout:                         time.Second * 30,
		KubeAPIRequestTimeout:                  time.Second * 30,
		KubeAPIQPS:                             int(rest.DefaultQPS),
		KubeAPIBurst:                           rest.DefaultBurst,
		GlooNamespaces:                         []string{"gloo-system"},
		Sources:                                []string{"service"},
		Namespaces:                             nil,
		AnnotationPrefix:                       "external-dns.kubernetes.io/",
		AnnotationValidationMode:               "warn",
		EnableLegacyAnnotationPrefix:           false,
		FQDNTemplate:                           nil,
		Compatibility:                          "",
		Provider:                               ProviderGoogle,
		GoogleProject:                          "",
		GoogleBatchChangeSize:                  1000,
		GoogleBatchChangeInterval:              time.Second,
		GoogleRequestTimeout:                   time.Minute,
		GoogleZoneVisibility:                   "",
		DomainFilter:                           []string{""},
		DomainExclude:                          []string{""},
		RegexDomainFilter:                      regexp.MustCompile(""),
		RegexDomainExclude:                     regexp.MustCompile(""),
		ZoneNameFilter:                         []string{""},
		ZoneIDFilter:                           []string{""},
		AlibabaCloudConfigFile:                 "/etc/kubernetes/alibaba-cloud.json",
		AWSZoneType:                            "",
		AWSZoneTagFilter:                       []string{""},
		AWSZoneMatchParent:                     false,
		AWSAssumeRole:                          "",
		AWSAssumeRoleExternalID:                "",
		AWSBatchChangeSize:                     1000,
		AWSBatchChangeSizeBytes:                32000,
		AWSBatchChangeSizeValues:               1000,
		AWSBatchChangeInterval:                 time.Second,
		AWSEvaluateTargetHealth:                true,
		AWSAPIRetries:                          3,
		AWSPreferCNAME:                         false,
		AWSProfiles:                            []string{""},
		AWSZoneCacheDuration:                   0 * time.Second,
		AWSSDServiceCleanup:                    false,
		AWSSDCreateTag:                         map[string]string{},
		AWSDynamoDBTable:                       "external-dns",
		AzureConfigFile:                        "/etc/kubernetes/azure.json",
		AzureResourceGroup:                     "",
		AzureSubscriptionID:                    "",
		AzureMaxRetriesCount:                   3,
		BatchChangeSize:                        200,
		BatchChangeInterval:                    time.Second,
		CloudflareProxied:                      false,
		CloudflareCustomHostnames:              false,
		CloudflareCustomHostnamesMinTLSVersion: "1.0",
		CloudflareCustomHostnamesCertificateAuthority: "none",
		CloudflareDNSRecordsPerPage:                   100,
		CloudflareDNSRecordsComment:                   "",
		CloudflareRegionKey:                           "",
		CoreDNSPrefix:                                 "/skydns/",
		OCIConfigFile:                                 "/etc/kubernetes/oci.yaml",
		OCIZoneScope:                                  "GLOBAL",
		OCIZoneCacheDuration:                          0 * time.Second,
		InMemoryZones:                                 []string{""},
		OVHEndpoint:                                   "ovh-eu",
		OVHApiRateLimit:                               20,
		PDNSServer:                                    "http://localhost:8081",
		PDNSServerID:                                  "localhost",
		PDNSAPIKey:                                    "",
		Policy:                                        "",
		Registry:                                      "txt",
		TXTOwnerID:                                    "default",
		TXTOwnerOld:                                   "",
		TXTPrefix:                                     "",
		TXTCacheInterval:                              0,
		Interval:                                      time.Minute,
		MinEventSyncInterval:                          5 * time.Second,
		Once:                                          false,
		DryRun:                                        false,
		UpdateEvents:                                  false,
		LogFormat:                                     "text",
		MetricsAddress:                                ":7979",
		LogLevel:                                      logrus.InfoLevel.String(),
		ConnectorSourceServer:                         "localhost:8080",
		WebhookSourceURLs:                             []string{"http://localhost:8889"},
		WebhookSourceTimeout:                          15 * time.Second,
		WebhookSourceMaxBodySize:                      32 << 20,
		ExoscaleAPIEnvironment:                        "api",
		ExoscaleAPIZone:                               "ch-gva-2",
		ExoscaleAPIKey:                                "",
		ExoscaleAPISecret:                             "",
		CRDSourceAPIVersion:                           "externaldns.k8s.io/v1alpha1",
		CRDSourceKind:                                 "DNSEndpoint",
		ManagedDNSRecordTypes:                         []string{endpoint.RecordTypeA, endpoint.RecordTypeAAAA, endpoint.RecordTypeCNAME},
		RFC2136BatchChangeSize:                        50,
		RFC2136Host:                                   []string{""},
		RFC2136LoadBalancingStrategy:                  "disabled",
		OCPRouterName:                                 "default",
		WebhookProviderURL:                            "http://localhost:8888",
		WebhookProviderReadTimeout:                    5 * time.Second,
		WebhookProviderWriteTimeout:                   10 * time.Second,
		WebhookProviderReadHeaderTimeout:              5 * time.Second,
		WebhookProviderIdleTimeout:                    30 * time.Second,
		WebhookProviderMaxBodySize:                    32 << 20,
		ExcludeUnschedulable:                          true,
	}

	overriddenConfig = &Config{
		APIServerURL:                           "http://127.0.0.1:8080",
		KubeConfig:                             "/some/path",
		RequestTimeout:                         time.Second * 77,
		KubeAPIRequestTimeout:                  time.Second * 77,
		KubeAPIQPS:                             int(rest.DefaultQPS),
		KubeAPIBurst:                           rest.DefaultBurst,
		GlooNamespaces:                         []string{"gloo-not-system", "gloo-second-system"},
		Sources:                                []string{"service", "ingress", "connector"},
		Namespaces:                             []string{"namespace"},
		AnnotationPrefix:                       "external-dns.kubernetes.io/",
		AnnotationValidationMode:               "warn",
		EnableLegacyAnnotationPrefix:           true,
		IgnoreHostnameAnnotation:               true,
		IgnoreNonHostNetworkPods:               true,
		IgnoreIngressTLSSpec:                   true,
		IgnoreIngressRulesSpec:                 true,
		FQDNTemplate:                           []string{"{{.Name}}.service.example.com"},
		Compatibility:                          "mate",
		Provider:                               ProviderGoogle,
		GoogleProject:                          "project",
		GoogleBatchChangeSize:                  100,
		GoogleBatchChangeInterval:              time.Second * 2,
		GoogleRequestTimeout:                   time.Second * 17,
		GoogleZoneVisibility:                   "private",
		DomainFilter:                           []string{"example.org", "company.com"},
		DomainExclude:                          []string{"xapi.example.org", "xapi.company.com"},
		RegexDomainFilter:                      regexp.MustCompile("(example\\.org|company\\.com)$"),
		RegexDomainExclude:                     regexp.MustCompile("xapi\\.(example\\.org|company\\.com)$"),
		ZoneNameFilter:                         []string{"yapi.example.org", "yapi.company.com"},
		ZoneIDFilter:                           []string{"/hostedzone/ZTST1", "/hostedzone/ZTST2"},
		TargetNetFilter:                        []string{"10.0.0.0/9", "10.1.0.0/9"},
		ExcludeTargetNets:                      []string{"1.0.0.0/9", "1.1.0.0/9"},
		AlibabaCloudConfigFile:                 "/etc/kubernetes/alibaba-cloud.json",
		AWSZoneType:                            "private",
		AWSZoneTagFilter:                       []string{"tag=foo"},
		AWSZoneMatchParent:                     true,
		AWSAssumeRole:                          "some-other-role",
		AWSAssumeRoleExternalID:                "pg2000",
		AWSBatchChangeSize:                     100,
		AWSBatchChangeSizeBytes:                16000,
		AWSBatchChangeSizeValues:               100,
		AWSBatchChangeInterval:                 time.Second * 2,
		AWSEvaluateTargetHealth:                false,
		AWSAPIRetries:                          13,
		AWSPreferCNAME:                         true,
		AWSProfiles:                            []string{"profile1", "profile2"},
		AWSZoneCacheDuration:                   10 * time.Second,
		AWSSDServiceCleanup:                    true,
		AWSSDCreateTag:                         map[string]string{"key1": "value1", "key2": "value2"},
		AWSDynamoDBTable:                       "custom-table",
		AzureConfigFile:                        "azure.json",
		AzureResourceGroup:                     "arg",
		AzureSubscriptionID:                    "arg",
		AzureMaxRetriesCount:                   4,
		BatchChangeSize:                        200,
		BatchChangeInterval:                    time.Second,
		CloudflareProxied:                      true,
		CloudflareCustomHostnames:              true,
		CloudflareCustomHostnamesMinTLSVersion: "1.3",
		CloudflareCustomHostnamesCertificateAuthority: "google",
		CloudflareDNSRecordsPerPage:                   5000,
		CloudflareRegionalServices:                    true,
		CloudflareRegionKey:                           "us",
		CoreDNSPrefix:                                 "/coredns/",
		OCIConfigFile:                                 "oci.yaml",
		OCIZoneScope:                                  "PRIVATE",
		OCIZoneCacheDuration:                          30 * time.Second,
		InMemoryZones:                                 []string{"example.org", "company.com"},
		OVHEndpoint:                                   "ovh-ca",
		OVHApiRateLimit:                               42,
		PDNSServer:                                    "http://ns.example.com:8081",
		PDNSServerID:                                  "localhost",
		PDNSAPIKey:                                    "some-secret-key",
		PDNSSkipTLSVerify:                             true,
		TLSCA:                                         "/path/to/ca.crt",
		TLSClientCert:                                 "/path/to/cert.pem",
		TLSClientCertKey:                              "/path/to/key.pem",
		PodSourceDomain:                               "example.org",
		Policy:                                        "sync",
		Registry:                                      "noop",
		TXTOwnerID:                                    "owner-1",
		TXTPrefix:                                     "associated-txt-record",
		TXTOwnerOld:                                   "old-owner",
		TXTCacheInterval:                              12 * time.Hour,
		Interval:                                      10 * time.Minute,
		MinEventSyncInterval:                          50 * time.Second,
		MinTTL:                                        40 * time.Second,
		Once:                                          true,
		DryRun:                                        true,
		UpdateEvents:                                  true,
		LogFormat:                                     "json",
		MetricsAddress:                                "127.0.0.1:9099",
		LogLevel:                                      logrus.DebugLevel.String(),
		ConnectorSourceServer:                         "localhost:8081",
		WebhookSourceURLs:                             []string{"http://127.0.0.1:9999", "http://localhost:9998"},
		WebhookSourceTimeout:                          20 * time.Second,
		WebhookSourceMaxBodySize:                      1024,
		ExoscaleAPIEnvironment:                        "api1",
		ExoscaleAPIZone:                               "zone1",
		ExoscaleAPIKey:                                "1",
		ExoscaleAPISecret:                             "2",
		CRDSourceAPIVersion:                           "test.k8s.io/v1alpha1",
		CRDSourceKind:                                 "Endpoint",
		NS1Endpoint:                                   "https://api.example.com/v1",
		NS1IgnoreSSL:                                  true,
		ManagedDNSRecordTypes:                         []string{endpoint.RecordTypeA, endpoint.RecordTypeAAAA, endpoint.RecordTypeCNAME, endpoint.RecordTypeNS},
		RFC2136BatchChangeSize:                        100,
		RFC2136Host:                                   []string{"rfc2136-host1", "rfc2136-host2"},
		RFC2136LoadBalancingStrategy:                  "round-robin",
		WebhookProviderURL:                            "http://localhost:8888",
		WebhookProviderReadTimeout:                    5 * time.Second,
		WebhookProviderWriteTimeout:                   10 * time.Second,
		WebhookProviderReadHeaderTimeout:              5 * time.Second,
		WebhookProviderIdleTimeout:                    30 * time.Second,
		WebhookProviderMaxBodySize:                    32 << 20,
		ExcludeUnschedulable:                          false,
	}
)

func TestParseFlags(t *testing.T) {
	for _, ti := range []struct {
		title    string
		args     []string
		envVars  map[string]string
		expected func(*Config)
	}{
		{
			title: "default config with minimal flags defined",
			args: []string{
				"--source=service",
				"--provider=google",
				"--openshift-router-name=default",
			},
			envVars: map[string]string{},
			expected: func(cfg *Config) {
				assert.Equal(t, minimalConfig, cfg)
			},
		},
		{
			title: "validate bool flags work as expected",
			args: []string{
				"--source=service",
				"--provider=google",
				"--aws-evaluate-target-health",
				"--exclude-unschedulable",
			},
			envVars: map[string]string{},
			expected: func(cfg *Config) {
				assert.True(t, cfg.AWSEvaluateTargetHealth)
				assert.True(t, cfg.ExcludeUnschedulable)
			},
		},
		{
			title: "validate negation flags work as expected",
			args: []string{
				"--source=service",
				"--provider=aws",
				"--no-aws-evaluate-target-health",
				"--no-exclude-unschedulable",
			},
			envVars: map[string]string{},
			expected: func(cfg *Config) {
				assert.False(t, cfg.AWSEvaluateTargetHealth)
				assert.False(t, cfg.ExcludeUnschedulable)
			},
		},
		{
			title: "override everything via flags",
			args: []string{
				"--server=http://127.0.0.1:8080",
				"--kubeconfig=/some/path",
				"--request-timeout=77s",
				"--gloo-namespace=gloo-not-system",
				"--gloo-namespace=gloo-second-system",
				"--source=service",
				"--source=ingress",
				"--source=connector",
				"--namespace=namespace",
				"--fqdn-template={{.Name}}.service.example.com",
				"--ignore-non-host-network-pods",
				"--ignore-hostname-annotation",
				"--ignore-ingress-tls-spec",
				"--ignore-ingress-rules-spec",
				"--compatibility=mate",
				"--provider=google",
				"--google-project=project",
				"--google-batch-change-size=100",
				"--google-batch-change-interval=2s",
				"--google-request-timeout=17s",
				"--google-zone-visibility=private",
				"--azure-config-file=azure.json",
				"--azure-resource-group=arg",
				"--azure-subscription-id=arg",
				"--azure-maxretries-count=4",
				"--cloudflare-proxied",
				"--cloudflare-custom-hostnames",
				"--cloudflare-custom-hostnames-min-tls-version=1.3",
				"--cloudflare-custom-hostnames-certificate-authority=google",
				"--cloudflare-dns-records-per-page=5000",
				"--cloudflare-regional-services",
				"--cloudflare-region-key=us",
				"--coredns-prefix=/coredns/",
				"--inmemory-zone=example.org",
				"--inmemory-zone=company.com",
				"--ovh-endpoint=ovh-ca",
				"--ovh-api-rate-limit=42",
				"--pdns-server=http://ns.example.com:8081",
				"--pdns-server-id=localhost",
				"--pdns-api-key=some-secret-key",
				"--pdns-skip-tls-verify",
				"--oci-config-file=oci.yaml",
				"--oci-zone-scope=PRIVATE",
				"--oci-zones-cache-duration=30s",
				"--tls-ca=/path/to/ca.crt",
				"--tls-client-cert=/path/to/cert.pem",
				"--tls-client-cert-key=/path/to/key.pem",
				"--pod-source-domain=example.org",
				"--domain-filter=example.org",
				"--domain-filter=company.com",
				"--exclude-domains=xapi.example.org",
				"--exclude-domains=xapi.company.com",
				"--regex-domain-filter=(example\\.org|company\\.com)$",
				"--regex-domain-exclusion=xapi\\.(example\\.org|company\\.com)$",
				"--zone-name-filter=yapi.example.org",
				"--zone-name-filter=yapi.company.com",
				"--zone-id-filter=/hostedzone/ZTST1",
				"--zone-id-filter=/hostedzone/ZTST2",
				"--target-net-filter=10.0.0.0/9",
				"--target-net-filter=10.1.0.0/9",
				"--exclude-target-net=1.0.0.0/9",
				"--exclude-target-net=1.1.0.0/9",
				"--aws-zone-type=private",
				"--aws-zone-tags=tag=foo",
				"--aws-zone-match-parent",
				"--aws-assume-role=some-other-role",
				"--aws-assume-role-external-id=pg2000",
				"--aws-batch-change-size=100",
				"--aws-batch-change-size-bytes=16000",
				"--aws-batch-change-size-values=100",
				"--aws-batch-change-interval=2s",
				"--aws-api-retries=13",
				"--aws-prefer-cname",
				"--aws-profile=profile1",
				"--aws-profile=profile2",
				"--aws-zones-cache-duration=10s",
				"--aws-sd-service-cleanup",
				"--aws-sd-create-tag=key1=value1",
				"--aws-sd-create-tag=key2=value2",
				"--no-aws-evaluate-target-health",
				"--policy=sync",
				"--registry=noop",
				"--txt-owner-id=owner-1",
				"--migrate-from-txt-owner=old-owner",
				"--txt-prefix=associated-txt-record",
				"--txt-cache-interval=12h",
				"--dynamodb-table=custom-table",
				"--interval=10m",
				"--min-event-sync-interval=50s",
				"--min-ttl=40s",
				"--once",
				"--dry-run",
				"--events",
				"--enable-legacy-annotation-prefix",
				"--log-format=json",
				"--metrics-address=127.0.0.1:9099",
				"--log-level=debug",
				"--connector-source-server=localhost:8081",
				"--webhook-source-url=http://127.0.0.1:9999",
				"--webhook-source-url=http://localhost:9998",
				"--webhook-source-timeout=20s",
				"--webhook-source-max-body-size=1024",
				"--exoscale-apienv=api1",
				"--exoscale-apizone=zone1",
				"--exoscale-apikey=1",
				"--exoscale-apisecret=2",
				"--crd-source-apiversion=test.k8s.io/v1alpha1",
				"--crd-source-kind=Endpoint",
				"--ns1-endpoint=https://api.example.com/v1",
				"--ns1-ignoressl",
				"--managed-record-types=A",
				"--managed-record-types=AAAA",
				"--managed-record-types=CNAME",
				"--managed-record-types=NS",
				"--no-exclude-unschedulable",
				"--rfc2136-batch-change-size=100",
				"--rfc2136-load-balancing-strategy=round-robin",
				"--rfc2136-host=rfc2136-host1",
				"--rfc2136-host=rfc2136-host2",
				"--batch-change-size=200",
			},
			envVars: map[string]string{},
			expected: func(cfg *Config) {
				assert.Equal(t, overriddenConfig, cfg)
			},
		},
		{
			title: "override everything via environment variables",
			args:  []string{},
			envVars: map[string]string{
				"EXTERNAL_DNS_SERVER":                                            "http://127.0.0.1:8080",
				"EXTERNAL_DNS_KUBECONFIG":                                        "/some/path",
				"EXTERNAL_DNS_REQUEST_TIMEOUT":                                   "77s",
				"EXTERNAL_DNS_CONTOUR_LOAD_BALANCER":                             "heptio-contour-other/contour-other",
				"EXTERNAL_DNS_GLOO_NAMESPACE":                                    "gloo-not-system\ngloo-second-system",
				"EXTERNAL_DNS_SKIPPER_ROUTEGROUP_GROUPVERSION":                   "zalando.org/v2",
				"EXTERNAL_DNS_SOURCE":                                            "service\ningress\nconnector",
				"EXTERNAL_DNS_NAMESPACE":                                         "namespace",
				"EXTERNAL_DNS_FQDN_TEMPLATE":                                     "{{.Name}}.service.example.com",
				"EXTERNAL_DNS_IGNORE_NON_HOST_NETWORK_PODS":                      "1",
				"EXTERNAL_DNS_IGNORE_HOSTNAME_ANNOTATION":                        "1",
				"EXTERNAL_DNS_IGNORE_INGRESS_TLS_SPEC":                           "1",
				"EXTERNAL_DNS_IGNORE_INGRESS_RULES_SPEC":                         "1",
				"EXTERNAL_DNS_COMPATIBILITY":                                     "mate",
				"EXTERNAL_DNS_PROVIDER":                                          "google",
				"EXTERNAL_DNS_GOOGLE_PROJECT":                                    "project",
				"EXTERNAL_DNS_GOOGLE_BATCH_CHANGE_SIZE":                          "100",
				"EXTERNAL_DNS_GOOGLE_BATCH_CHANGE_INTERVAL":                      "2s",
				"EXTERNAL_DNS_GOOGLE_REQUEST_TIMEOUT":                            "17s",
				"EXTERNAL_DNS_GOOGLE_ZONE_VISIBILITY":                            "private",
				"EXTERNAL_DNS_AZURE_CONFIG_FILE":                                 "azure.json",
				"EXTERNAL_DNS_AZURE_RESOURCE_GROUP":                              "arg",
				"EXTERNAL_DNS_AZURE_SUBSCRIPTION_ID":                             "arg",
				"EXTERNAL_DNS_AZURE_MAXRETRIES_COUNT":                            "4",
				"EXTERNAL_DNS_CLOUDFLARE_PROXIED":                                "1",
				"EXTERNAL_DNS_CLOUDFLARE_CUSTOM_HOSTNAMES":                       "1",
				"EXTERNAL_DNS_CLOUDFLARE_CUSTOM_HOSTNAMES_MIN_TLS_VERSION":       "1.3",
				"EXTERNAL_DNS_CLOUDFLARE_CUSTOM_HOSTNAMES_CERTIFICATE_AUTHORITY": "google",
				"EXTERNAL_DNS_CLOUDFLARE_DNS_RECORDS_PER_PAGE":                   "5000",
				"EXTERNAL_DNS_CLOUDFLARE_REGIONAL_SERVICES":                      "1",
				"EXTERNAL_DNS_CLOUDFLARE_REGION_KEY":                             "us",
				"EXTERNAL_DNS_COREDNS_PREFIX":                                    "/coredns/",
				"EXTERNAL_DNS_OCI_CONFIG_FILE":                                   "oci.yaml",
				"EXTERNAL_DNS_OCI_ZONE_SCOPE":                                    "PRIVATE",
				"EXTERNAL_DNS_OCI_ZONES_CACHE_DURATION":                          "30s",
				"EXTERNAL_DNS_INMEMORY_ZONE":                                     "example.org\ncompany.com",
				"EXTERNAL_DNS_OVH_ENDPOINT":                                      "ovh-ca",
				"EXTERNAL_DNS_OVH_API_RATE_LIMIT":                                "42",
				"EXTERNAL_DNS_POD_SOURCE_DOMAIN":                                 "example.org",
				"EXTERNAL_DNS_DOMAIN_FILTER":                                     "example.org\ncompany.com",
				"EXTERNAL_DNS_EXCLUDE_DOMAINS":                                   "xapi.example.org\nxapi.company.com",
				"EXTERNAL_DNS_REGEX_DOMAIN_FILTER":                               "(example\\.org|company\\.com)$",
				"EXTERNAL_DNS_REGEX_DOMAIN_EXCLUSION":                            "xapi\\.(example\\.org|company\\.com)$",
				"EXTERNAL_DNS_TARGET_NET_FILTER":                                 "10.0.0.0/9\n10.1.0.0/9",
				"EXTERNAL_DNS_EXCLUDE_TARGET_NET":                                "1.0.0.0/9\n1.1.0.0/9",
				"EXTERNAL_DNS_PDNS_SERVER":                                       "http://ns.example.com:8081",
				"EXTERNAL_DNS_PDNS_ID":                                           "localhost",
				"EXTERNAL_DNS_PDNS_API_KEY":                                      "some-secret-key",
				"EXTERNAL_DNS_PDNS_SKIP_TLS_VERIFY":                              "1",
				"EXTERNAL_DNS_RDNS_ROOT_DOMAIN":                                  "lb.rancher.cloud",
				"EXTERNAL_DNS_TLS_CA":                                            "/path/to/ca.crt",
				"EXTERNAL_DNS_TLS_CLIENT_CERT":                                   "/path/to/cert.pem",
				"EXTERNAL_DNS_TLS_CLIENT_CERT_KEY":                               "/path/to/key.pem",
				"EXTERNAL_DNS_ZONE_NAME_FILTER":                                  "yapi.example.org\nyapi.company.com",
				"EXTERNAL_DNS_ZONE_ID_FILTER":                                    "/hostedzone/ZTST1\n/hostedzone/ZTST2",
				"EXTERNAL_DNS_AWS_ZONE_TYPE":                                     "private",
				"EXTERNAL_DNS_AWS_ZONE_TAGS":                                     "tag=foo",
				"EXTERNAL_DNS_AWS_ZONE_MATCH_PARENT":                             "true",
				"EXTERNAL_DNS_AWS_ASSUME_ROLE":                                   "some-other-role",
				"EXTERNAL_DNS_AWS_ASSUME_ROLE_EXTERNAL_ID":                       "pg2000",
				"EXTERNAL_DNS_AWS_BATCH_CHANGE_SIZE":                             "100",
				"EXTERNAL_DNS_AWS_BATCH_CHANGE_SIZE_BYTES":                       "16000",
				"EXTERNAL_DNS_AWS_BATCH_CHANGE_SIZE_VALUES":                      "100",
				"EXTERNAL_DNS_AWS_BATCH_CHANGE_INTERVAL":                         "2s",
				"EXTERNAL_DNS_AWS_EVALUATE_TARGET_HEALTH":                        "0",
				"EXTERNAL_DNS_AWS_API_RETRIES":                                   "13",
				"EXTERNAL_DNS_AWS_PREFER_CNAME":                                  "true",
				"EXTERNAL_DNS_AWS_PROFILE":                                       "profile1\nprofile2",
				"EXTERNAL_DNS_AWS_ZONES_CACHE_DURATION":                          "10s",
				"EXTERNAL_DNS_AWS_SD_SERVICE_CLEANUP":                            "true",
				"EXTERNAL_DNS_AWS_SD_CREATE_TAG":                                 "key1=value1\nkey2=value2",
				"EXTERNAL_DNS_DYNAMODB_TABLE":                                    "custom-table",
				"EXTERNAL_DNS_PIHOLE_API_VERSION":                                "6",
				"EXTERNAL_DNS_POLICY":                                            "sync",
				"EXTERNAL_DNS_REGISTRY":                                          "noop",
				"EXTERNAL_DNS_TXT_OWNER_ID":                                      "owner-1",
				"EXTERNAL_DNS_TXT_PREFIX":                                        "associated-txt-record",
				"EXTERNAL_DNS_MIGRATE_FROM_TXT_OWNER":                            "old-owner",
				"EXTERNAL_DNS_TXT_CACHE_INTERVAL":                                "12h",
				"EXTERNAL_DNS_TXT_NEW_FORMAT_ONLY":                               "1",
				"EXTERNAL_DNS_INTERVAL":                                          "10m",
				"EXTERNAL_DNS_MIN_EVENT_SYNC_INTERVAL":                           "50s",
				"EXTERNAL_DNS_MIN_TTL":                                           "40s",
				"EXTERNAL_DNS_ONCE":                                              "1",
				"EXTERNAL_DNS_DRY_RUN":                                           "1",
				"EXTERNAL_DNS_EVENTS":                                            "1",
				"EXTERNAL_DNS_ENABLE_LEGACY_ANNOTATION_PREFIX":                   "1",
				"EXTERNAL_DNS_LOG_FORMAT":                                        "json",
				"EXTERNAL_DNS_METRICS_ADDRESS":                                   "127.0.0.1:9099",
				"EXTERNAL_DNS_LOG_LEVEL":                                         "debug",
				"EXTERNAL_DNS_CONNECTOR_SOURCE_SERVER":                           "localhost:8081",
				"EXTERNAL_DNS_WEBHOOK_SOURCE_URL":                                "http://127.0.0.1:9999\nhttp://localhost:9998",
				"EXTERNAL_DNS_WEBHOOK_SOURCE_TIMEOUT":                            "20s",
				"EXTERNAL_DNS_WEBHOOK_SOURCE_MAX_BODY_SIZE":                      "1024",
				"EXTERNAL_DNS_EXOSCALE_APIENV":                                   "api1",
				"EXTERNAL_DNS_EXOSCALE_APIZONE":                                  "zone1",
				"EXTERNAL_DNS_EXOSCALE_APIKEY":                                   "1",
				"EXTERNAL_DNS_EXOSCALE_APISECRET":                                "2",
				"EXTERNAL_DNS_CRD_SOURCE_APIVERSION":                             "test.k8s.io/v1alpha1",
				"EXTERNAL_DNS_CRD_SOURCE_KIND":                                   "Endpoint",
				"EXTERNAL_DNS_NS1_ENDPOINT":                                      "https://api.example.com/v1",
				"EXTERNAL_DNS_NS1_IGNORESSL":                                     "1",
				"EXTERNAL_DNS_MANAGED_RECORD_TYPES":                              "A\nAAAA\nCNAME\nNS",
				"EXTERNAL_DNS_EXCLUDE_UNSCHEDULABLE":                             "false",
				"EXTERNAL_DNS_RFC2136_BATCH_CHANGE_SIZE":                         "100",
				"EXTERNAL_DNS_RFC2136_LOAD_BALANCING_STRATEGY":                   "round-robin",
				"EXTERNAL_DNS_RFC2136_HOST":                                      "rfc2136-host1\nrfc2136-host2",
				"EXTERNAL_DNS_BATCH_CHANGE_SIZE":                                 "200",
			},
			expected: func(cfg *Config) {
				assert.Equal(t, overriddenConfig, cfg)
			},
		},
	} {
		t.Run(ti.title, func(t *testing.T) {
			testutils.TestHelperEnvSetter(t, ti.envVars)

			cfg := NewConfig()
			require.NoError(t, cfg.ParseFlags(ti.args))
			ti.expected(cfg)
		})
	}
}

func TestParseFlagsKingpinParseError(t *testing.T) {
	cfg := NewConfig()
	err := cfg.ParseFlags([]string{"--unknown-flag"})
	require.Error(t, err)
}

func TestConfigStringMasksSecureFields(t *testing.T) {
	cfg := NewConfig()
	cfg.AWSAssumeRoleExternalID = "sensitive-value"
	cfg.GoDaddyAPIKey = "another-secret"

	s := cfg.String()
	require.NotContains(t, s, "sensitive-value")
	require.NotContains(t, s, "another-secret")
	require.Contains(t, s, passwordMask)
}

// Default path should use kingpin and parse flags correctly
func TestParseFlagsDefaultKingpin(t *testing.T) {
	args := []string{
		"--provider=aws",
		"--source=service",
		"--source=ingress",
		"--server=http://127.0.0.1:8080",
		"--kubeconfig=/some/path",
		"--request-timeout=2s",
		"--namespace=ns",
		"--domain-filter=example.org",
		"--domain-filter=company.com",
		"--openshift-router-name=default",
	}

	cfg := NewConfig()
	require.NoError(t, cfg.ParseFlags(args))

	assert.Equal(t, ProviderAWS, cfg.Provider)
	assert.ElementsMatch(t, []string{"service", "ingress"}, cfg.Sources)
	assert.Equal(t, "http://127.0.0.1:8080", cfg.APIServerURL)
	assert.Equal(t, "/some/path", cfg.KubeConfig)
	assert.Equal(t, 2*time.Second, cfg.KubeAPIRequestTimeout)
	assert.Equal(t, []string{"ns"}, cfg.Namespaces)
	assert.ElementsMatch(t, []string{"example.org", "company.com"}, cfg.DomainFilter)
	assert.Equal(t, "default", cfg.OCPRouterName)
}

func TestParseFlagsCliFlagSeparatedValue(t *testing.T) {
	args := []string{
		"--provider=aws",
		"--source=service",
	}
	cfg := NewConfig()
	require.NoError(t, cfg.ParseFlags(args))
	assert.Equal(t, ProviderAWS, cfg.Provider)
	assert.ElementsMatch(t, []string{"service"}, cfg.Sources)
}

func TestParseFlagsCRDRegistryNamespace(t *testing.T) {
	cfg := NewConfig()
	require.NoError(t, cfg.ParseFlags([]string{"--provider=aws", "--source=service"}))
	assert.Empty(t, cfg.CRDRegistryNamespace, "unset, so the current namespace is resolved at startup")

	cfg = NewConfig()
	require.NoError(t, cfg.ParseFlags([]string{"--provider=aws", "--source=service", "--crd-registry-namespace=external-dns"}))
	assert.Equal(t, "external-dns", cfg.CRDRegistryNamespace)
}

func TestParseFlagsNamespaces(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want []string
	}{
		{
			name: "unset watches all namespaces",
			want: nil,
		},
		{
			name: "single value",
			args: []string{"--namespace=team-a"},
			want: []string{"team-a"},
		},
		{
			name: "repeated flag",
			args: []string{"--namespace=team-a", "--namespace=team-b"},
			want: []string{"team-a", "team-b"},
		},
		{
			name: "comma-separated list",
			args: []string{"--namespace=team-a,team-b"},
			want: []string{"team-a", "team-b"},
		},
		{
			name: "both forms combined, with spaces and duplicates",
			args: []string{"--namespace=team-a, team-b", "--namespace=team-b,team-c"},
			want: []string{"team-a", "team-b", "team-c"},
		},
		{
			name: "blank values are dropped",
			args: []string{"--namespace=,team-a,"},
			want: []string{"team-a"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := NewConfig()
			require.NoError(t, cfg.ParseFlags(append([]string{"--provider=aws", "--source=service"}, tt.args...)))
			assert.Equal(t, tt.want, cfg.Namespaces)
		})
	}
}

func TestParseFlagsNamespacesFromEnv(t *testing.T) {
	t.Setenv("EXTERNAL_DNS_NAMESPACE", "team-a,team-b")

	cfg := NewConfig()
	require.NoError(t, cfg.ParseFlags([]string{"--provider=aws", "--source=service"}))

	assert.Equal(t, []string{"team-a", "team-b"}, cfg.Namespaces)
}

func TestParseFlagsRecordTypes(t *testing.T) {
	cfg := NewConfig()
	require.NoError(t, cfg.ParseFlags([]string{"--provider=aws", "--source=service",
		"--managed-record-types=a, CNAME", "--managed-record-types=cname,NS",
		"--exclude-record-types=AAAA,txt"}))
	assert.Equal(t, []string{"A", "CNAME", "NS"}, cfg.ManagedDNSRecordTypes)
	assert.Equal(t, []string{"AAAA", "TXT"}, cfg.ExcludeDNSRecordTypes)
}

func TestManagedRecordTypesHelpListsKnownTypes(t *testing.T) {
	help := App(NewConfig()).GetFlag("managed-record-types").Model().Help
	for _, recordType := range endpoint.KnownRecordTypes {
		assert.Regexp(t, `\b`+recordType+`\b`, help)
	}
}

func TestPasswordsNotLogged(t *testing.T) {
	cfg := Config{
		PDNSAPIKey:        "pdns-api-key",
		RFC2136TSIGSecret: "tsig-secret",
	}

	s := cfg.String()

	assert.NotContains(t, s, "pdns-api-key")
	assert.NotContains(t, s, "tsig-secret")
}

// Additional assertions to cover previously unasserted flags. These focus on
// exercising Kingpin flag bindings for a wide set of providers/features.
// parseCfg builds a Config by parsing base flags plus any extras.
func parseCfg(t *testing.T, extra ...string) *Config {
	t.Helper()
	cfg := NewConfig()
	args := append([]string{"--provider=google", "--source=service"}, extra...)
	require.NoError(t, cfg.ParseFlags(args))
	return cfg
}

func TestParseFlagsAlibabaCloud(t *testing.T) {
	t.Parallel()
	cfg := parseCfg(t,
		"--alibaba-cloud-config-file=/etc/kubernetes/alibaba-override.json",
		"--alibaba-cloud-zone-type=private",
	)
	assert.Equal(t, "/etc/kubernetes/alibaba-override.json", cfg.AlibabaCloudConfigFile)
	assert.Equal(t, "private", cfg.AlibabaCloudZoneType)
}

func TestParseFlagsPublishingAndFilters(t *testing.T) {
	t.Parallel()
	cfg := parseCfg(t,
		"--always-publish-not-ready-addresses",
		"--annotation-filter=key=value",
		"--combine-fqdn-annotation",
		"--default-targets=1.2.3.4",
		"--default-targets=5.6.7.8",
		"--exclude-record-types=TXT",
		"--exclude-record-types=CNAME",
		"--expose-internal-ipv6",
		"--force-default-targets",
		"--ingress-class=nginx",
		"--ingress-class=internal",
		"--label-filter=environment=prod",
		"--nat64-networks=64:ff9b::/96",
		"--nat64-networks=64:ff9b:1::/48",
		"--publish-host-ip",
		"--publish-internal-services",
		"--resolve-service-load-balancer-hostname",
		"--service-type-filter=ClusterIP",
		"--service-type-filter=NodePort",
		"--events-emit=RecordReady",
		"--events-emit=RecordDeleted",
	)
	assert.True(t, cfg.AlwaysPublishNotReadyAddresses)
	assert.Equal(t, "key=value", cfg.AnnotationFilter)
	assert.True(t, cfg.CombineFQDNAndAnnotation)
	assert.ElementsMatch(t, []string{"1.2.3.4", "5.6.7.8"}, cfg.DefaultTargets)
	assert.ElementsMatch(t, []string{"TXT", "CNAME"}, cfg.ExcludeDNSRecordTypes)
	assert.True(t, cfg.ExposeInternalIPV6)
	assert.True(t, cfg.ForceDefaultTargets)
	assert.ElementsMatch(t, []string{"nginx", "internal"}, cfg.IngressClassNames)
	assert.Equal(t, "environment=prod", cfg.LabelFilter)
	assert.ElementsMatch(t, []string{"64:ff9b::/96", "64:ff9b:1::/48"}, cfg.NAT64Networks)
	assert.True(t, cfg.PublishHostIP)
	assert.True(t, cfg.PublishInternal)
	assert.True(t, cfg.ResolveServiceLoadBalancerHostname)
	assert.ElementsMatch(t, []string{"ClusterIP", "NodePort"}, cfg.ServiceTypeFilter)
	assert.ElementsMatch(t, []string{"RecordReady", "RecordDeleted"}, cfg.EmitEvents)
}

func TestParseFlagsGateway(t *testing.T) {
	t.Parallel()
	cfg := parseCfg(t,
		"--gateway-label-filter=app=gateway",
		"--gateway-listener-sets",
		"--gateway-name=gw-1",
		"--gateway-namespace=gw-ns",
	)
	assert.Equal(t, "app=gateway", cfg.GatewayLabelFilter)
	assert.True(t, cfg.GatewayListenerSets)
	assert.Equal(t, "gw-1", cfg.GatewayName)
	assert.Equal(t, "gw-ns", cfg.GatewayNamespace)
}

func TestParseFlagsAzure(t *testing.T) {
	t.Parallel()
	cfg := parseCfg(t,
		"--azure-user-assigned-identity-client-id=00000000-0000-0000-0000-000000000000",
		"--azure-zones-cache-duration=30s",
	)
	assert.Equal(t, "00000000-0000-0000-0000-000000000000", cfg.AzureUserAssignedIdentityClientID)
	assert.Equal(t, 30*time.Second, cfg.AzureZonesCacheDuration)
}

func TestParseFlagsCloudflare(t *testing.T) {
	t.Parallel()
	cfg := parseCfg(t, "--cloudflare-record-comment=managed-by-external-dns")
	assert.Equal(t, "managed-by-external-dns", cfg.CloudflareDNSRecordsComment)
}

func TestParseFlagsNS1(t *testing.T) {
	t.Parallel()
	cfg := parseCfg(t, "--ns1-min-ttl=60")
	assert.Equal(t, 60, cfg.NS1MinTTLSeconds)
}

func TestParseFlagsOVH(t *testing.T) {
	t.Parallel()
	cfg := parseCfg(t, "--ovh-enable-cname-relative")
	assert.True(t, cfg.OVHEnableCNAMERelative)
}

func TestParseFlagsPihole(t *testing.T) {
	t.Parallel()
	cfg := parseCfg(t,
		"--pihole-server=https://pi.example",
		"--pihole-password=pw",
		"--pihole-tls-skip-verify",
	)
	assert.Equal(t, "https://pi.example", cfg.PiholeServer)
	assert.Equal(t, "pw", cfg.PiholePassword)
	assert.True(t, cfg.PiholeTLSInsecureSkipVerify)
}

func TestParseFlagsOCI(t *testing.T) {
	t.Parallel()
	cfg := parseCfg(t,
		"--oci-auth-instance-principal",
		"--oci-compartment-ocid=ocid1.compartment.oc1..aaaa",
	)
	assert.True(t, cfg.OCIAuthInstancePrincipal)
	assert.Equal(t, "ocid1.compartment.oc1..aaaa", cfg.OCICompartmentOCID)
}

func TestParseFlagsProviderCacheAndDynamoDB(t *testing.T) {
	t.Parallel()
	cfg := parseCfg(t,
		"--provider-cache-time=20s",
		"--dynamodb-region=us-east-2",
	)
	assert.Equal(t, 20*time.Second, cfg.ProviderCacheTime)
	assert.Equal(t, "us-east-2", cfg.AWSDynamoDBRegion)
}

func TestParseFlagsGoDaddy(t *testing.T) {
	t.Parallel()
	cfg := parseCfg(t,
		"--godaddy-api-key=key",
		"--godaddy-api-secret=secret",
		"--godaddy-api-ttl=1234",
		"--godaddy-api-ote",
	)
	assert.Equal(t, "key", cfg.GoDaddyAPIKey)
	assert.Equal(t, "secret", cfg.GoDaddySecretKey)
	assert.Equal(t, int64(1234), cfg.GoDaddyTTL)
	assert.True(t, cfg.GoDaddyOTE)
}

func TestParseFlagsRFC2136(t *testing.T) {
	t.Parallel()
	cfg := parseCfg(t,
		"--rfc2136-port=5353",
		"--rfc2136-zone=example.org.",
		"--rfc2136-zone=example.com.",
		"--rfc2136-insecure",
		"--rfc2136-axfr-insecure",
		"--rfc2136-kerberos-realm=EXAMPLE.COM",
		"--rfc2136-kerberos-username=svc-externaldns",
		"--rfc2136-kerberos-password=secret",
		"--rfc2136-tsig-keyname=keyname.",
		"--rfc2136-tsig-secret=base64secret",
		"--rfc2136-tsig-secret-alg=hmac-sha256",
		"--rfc2136-axfr",
		"--rfc2136-min-ttl=30s",
		"--rfc2136-gss-tsig",
		"--rfc2136-use-tls",
		"--rfc2136-skip-tls-verify",
	)
	assert.Equal(t, 5353, cfg.RFC2136Port)
	assert.ElementsMatch(t, []string{"example.org.", "example.com."}, cfg.RFC2136Zone)
	assert.True(t, cfg.RFC2136Insecure)
	assert.True(t, cfg.RFC2136AXFRInsecure)
	assert.Equal(t, "EXAMPLE.COM", cfg.RFC2136KerberosRealm)
	assert.Equal(t, "svc-externaldns", cfg.RFC2136KerberosUsername)
	assert.Equal(t, "secret", cfg.RFC2136KerberosPassword)
	assert.Equal(t, "keyname.", cfg.RFC2136TSIGKeyName)
	assert.Equal(t, "base64secret", cfg.RFC2136TSIGSecret)
	assert.Equal(t, "hmac-sha256", cfg.RFC2136TSIGSecretAlg)
	assert.True(t, cfg.RFC2136AXFR)
	assert.Equal(t, 30*time.Second, cfg.RFC2136MinTTL)
	assert.True(t, cfg.RFC2136GSSTSIG)
	assert.True(t, cfg.RFC2136UseTLS)
	assert.True(t, cfg.RFC2136SkipTLSVerify)
}

func TestParseFlagsRFC2136AXFR(t *testing.T) {
	for _, tc := range []struct {
		name           string
		args           []string
		wantAXFR       bool
		wantDeprecated bool
	}{
		{
			name:     "neither flag leaves AXFR disabled",
			args:     nil,
			wantAXFR: false,
		},
		{
			name:     "new flag enables AXFR",
			args:     []string{"--rfc2136-axfr"},
			wantAXFR: true,
		},
		{
			name:           "deprecated flag is promoted",
			args:           []string{"--rfc2136-tsig-axfr"},
			wantAXFR:       true,
			wantDeprecated: true,
		},
		{
			name:           "both flags enable AXFR",
			args:           []string{"--rfc2136-tsig-axfr", "--rfc2136-axfr"},
			wantAXFR:       true,
			wantDeprecated: true,
		},
		{
			name:           "deprecated flag wins over --no-rfc2136-axfr",
			args:           []string{"--rfc2136-tsig-axfr", "--no-rfc2136-axfr"},
			wantAXFR:       true,
			wantDeprecated: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := NewConfig()
			require.NoError(t, cfg.ParseFlags(append([]string{"--provider=rfc2136", "--source=service"}, tc.args...)))
			assert.Equal(t, tc.wantAXFR, cfg.RFC2136AXFR)
			assert.Equal(t, tc.wantDeprecated, cfg.RFC2136TAXFR)
		})
	}
}

func TestParseFlagsTXTRegistry(t *testing.T) {
	t.Parallel()
	cfg := parseCfg(t,
		"--txt-encrypt-enabled",
		"--txt-encrypt-aes-key=0123456789abcdef0123456789abcdef",
		"--txt-suffix=-suffix",
		"--txt-wildcard-replacement=X",
	)
	assert.True(t, cfg.TXTEncryptEnabled)
	assert.Equal(t, "0123456789abcdef0123456789abcdef", cfg.TXTEncryptAESKey)
	assert.Equal(t, "-suffix", cfg.TXTSuffix)
	assert.Equal(t, "X", cfg.TXTWildcardReplacement)
}

func TestParseFlagsWebhookProvider(t *testing.T) {
	t.Parallel()
	cfg := parseCfg(t,
		"--webhook-provider-url=http://127.0.0.1:9999",
		"--webhook-provider-read-timeout=7s",
		"--webhook-provider-write-timeout=8s",
		"--webhook-provider-read-header-timeout=3s",
		"--webhook-provider-idle-timeout=15s",
		"--webhook-provider-max-body-size=1048576",
		"--webhook-server",
	)
	assert.Equal(t, "http://127.0.0.1:9999", cfg.WebhookProviderURL)
	assert.Equal(t, 7*time.Second, cfg.WebhookProviderReadTimeout)
	assert.Equal(t, 8*time.Second, cfg.WebhookProviderWriteTimeout)
	assert.Equal(t, 3*time.Second, cfg.WebhookProviderReadHeaderTimeout)
	assert.Equal(t, 15*time.Second, cfg.WebhookProviderIdleTimeout)
	assert.Equal(t, int64(1<<20), cfg.WebhookProviderMaxBodySize)
	assert.True(t, cfg.WebhookServer)
}

func TestParseFlagsMiscListeners(t *testing.T) {
	t.Parallel()
	cfg := parseCfg(t, "--listen-endpoint-events")
	assert.True(t, cfg.ListenEndpointEvents)
}

// Helpers to run bindFlags + parse for each binder.
func runWithKingpin(t *testing.T, args []string) *Config {
	t.Helper()
	cfg := &Config{}
	cfg.AWSSDCreateTag = map[string]string{}
	cfg.RegexDomainFilter = defaultConfig.RegexDomainFilter
	app := kingpin.New("test", "")
	bindFlags(flags.NewKingpinBinder(app), cfg)
	_, err := app.Parse(args)
	require.NoError(t, err)
	return cfg
}

func TestBinderParityRepeatable(t *testing.T) {
	args := []string{"--managed-record-types=A", "--managed-record-types=TXT"}
	cfgK := runWithKingpin(t, args)
	assert.ElementsMatch(t, []string{"A", "TXT"}, cfgK.ManagedDNSRecordTypes)
}

func TestBinderParityMapAndRegexp(t *testing.T) {
	args := []string{"--regex-domain-filter=^ex.*$", "--aws-sd-create-tag=foo=bar"}
	cfgK := runWithKingpin(t, args)

	require.NotNil(t, cfgK.RegexDomainFilter)
	require.NotNil(t, cfgK.AWSSDCreateTag)
	assert.Equal(t, map[string]string{"foo": "bar"}, cfgK.AWSSDCreateTag)
}

func TestParseFlagsKubeAPIRequestTimeout(t *testing.T) {
	for _, tc := range []struct {
		name           string
		args           []string
		wantTimeout    time.Duration
		wantDeprecated time.Duration
	}{
		{
			name:           "new flag sets KubeAPIRequestTimeout",
			args:           []string{"--kube-api-request-timeout=60s"},
			wantTimeout:    60 * time.Second,
			wantDeprecated: 30 * time.Second,
		},
		{
			name:           "deprecated flag is promoted",
			args:           []string{"--request-timeout=45s"},
			wantTimeout:    45 * time.Second,
			wantDeprecated: 45 * time.Second,
		},
		{
			name:           "new flag wins when both are set",
			args:           []string{"--request-timeout=45s", "--kube-api-request-timeout=90s"},
			wantTimeout:    45 * time.Second,
			wantDeprecated: 45 * time.Second,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := NewConfig()
			require.NoError(t, cfg.ParseFlags(append([]string{"--provider=aws", "--source=service"}, tc.args...)))
			assert.Equal(t, tc.wantTimeout, cfg.KubeAPIRequestTimeout)
			assert.Equal(t, tc.wantDeprecated, cfg.RequestTimeout)
		})
	}
}

func TestParseFlagsKubeAPIRateLimit(t *testing.T) {
	cfg := NewConfig()
	require.NoError(t, cfg.ParseFlags([]string{
		"--provider=aws",
		"--source=service",
		"--kube-api-qps=10",
		"--kube-api-burst=20",
	}))

	assert.Equal(t, 10, cfg.KubeAPIQPS)
	assert.Equal(t, 20, cfg.KubeAPIBurst)
}

func TestParseFlagsKubeAPIRateLimitDefaults(t *testing.T) {
	cfg := NewConfig()
	require.NoError(t, cfg.ParseFlags([]string{
		"--provider=aws",
		"--source=service",
	}))

	assert.Equal(t, int(rest.DefaultQPS), cfg.KubeAPIQPS)
	assert.Equal(t, rest.DefaultBurst, cfg.KubeAPIBurst)
}

// Kingpin validates enum values at parse time
func TestBinderEnumValidationDifference(t *testing.T) {
	// Kingpin should reject unknown enum values
	appArgs := []string{"--google-zone-visibility=bogus"}
	app := kingpin.New("test", "")
	cfgK := &Config{}
	bindFlags(flags.NewKingpinBinder(app), cfgK)
	_, err := app.Parse(appArgs)
	require.Error(t, err)
}

func TestIsPTRSupported(t *testing.T) {
	cfg := &Config{ManagedDNSRecordTypes: []string{endpoint.RecordTypeA}}
	assert.False(t, cfg.IsPTRSupported())

	cfg.ManagedDNSRecordTypes = append(cfg.ManagedDNSRecordTypes, endpoint.RecordTypePTR)
	assert.True(t, cfg.IsPTRSupported())
}

func TestParseFlagsZoneCacheDurationFallsBackToProviderCacheTime(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name string
		args []string
		want time.Duration
	}{
		{name: "no cache flag keeps the zone caches disabled", want: 0},
		{name: "provider cache time is used when the zone cache flag is unset", args: []string{"--provider-cache-time=20s"}, want: 20 * time.Second},
		{
			name: "provider cache time is used when the zone cache flag is 0s",
			args: []string{"--provider-cache-time=20s", "--aws-zones-cache-duration=0s", "--azure-zones-cache-duration=0s", "--exoscale-zones-cache-duration=0s"},
			want: 20 * time.Second,
		},
		{
			name: "zone cache flag wins over provider cache time",
			args: []string{"--provider-cache-time=20s", "--aws-zones-cache-duration=1h", "--azure-zones-cache-duration=1h", "--exoscale-zones-cache-duration=1h"},
			want: time.Hour,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			cfg := parseCfg(t, tt.args...)
			assert.Equal(t, tt.want, cfg.AWSZoneCacheDuration)
			assert.Equal(t, tt.want, cfg.AzureZonesCacheDuration)
			assert.Equal(t, tt.want, cfg.ExoscaleZoneCacheDuration)
		})
	}
}
