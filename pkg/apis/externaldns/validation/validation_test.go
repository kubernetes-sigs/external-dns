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
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/client-go/rest"

	"sigs.k8s.io/external-dns/pkg/apis/externaldns"
	"sigs.k8s.io/external-dns/source/annotations"
)

func TestValidateFlags(t *testing.T) {
	cfg := newValidConfig(t)
	require.NoError(t, ValidateConfig(cfg))

	cfg = newValidConfig(t)
	cfg.LogFormat = "test"
	require.Error(t, ValidateConfig(cfg))

	cfg = newValidConfig(t)
	cfg.LogFormat = ""
	require.Error(t, ValidateConfig(cfg))

	for _, format := range []string{"text", "json"} {
		cfg = newValidConfig(t)
		cfg.LogFormat = format
		require.NoError(t, ValidateConfig(cfg))
	}

	cfg = newValidConfig(t)
	cfg.Sources = []string{}
	require.Error(t, ValidateConfig(cfg))

	cfg = newValidConfig(t)
	cfg.Provider = ""
	require.Error(t, ValidateConfig(cfg))

	cfg = newValidConfig(t)
	cfg.Policy = ""
	require.Error(t, ValidateConfig(cfg))

	for _, policy := range []string{"sync", "upsert-only", "create-only"} {
		cfg = newValidConfig(t)
		cfg.Policy = policy
		require.NoError(t, ValidateConfig(cfg))
	}

	cfg = newValidConfig(t)
	cfg.IgnoreHostnameAnnotation = true
	cfg.FQDNTemplate = []string{}
	require.Error(t, ValidateConfig(cfg))

	cfg = newValidConfig(t)
	cfg.TXTPrefix = "foo"
	cfg.TXTSuffix = "bar"
	require.Error(t, ValidateConfig(cfg))

	cfg = newValidConfig(t)
	cfg.LabelFilter = "foo"
	require.NoError(t, ValidateConfig(cfg))

	cfg = newValidConfig(t)
	cfg.LabelFilter = "foo=bar"
	require.NoError(t, ValidateConfig(cfg))

	cfg = newValidConfig(t)
	cfg.LabelFilter = "#invalid-selector"
	require.Error(t, ValidateConfig(cfg))

	cfg = newValidConfig(t)
	cfg.AnnotationFilter = "kubernetes.io/gateway.class in (alb, nginx)"
	require.NoError(t, ValidateConfig(cfg))

	cfg = newValidConfig(t)
	cfg.AnnotationFilter = "kubernetes.io/gateway.name in (a b)"
	require.Error(t, ValidateConfig(cfg))

	cfg = newValidConfig(t)
	cfg.AnnotationPrefix = ""
	require.Error(t, ValidateConfig(cfg))

	cfg = newValidConfig(t)
	cfg.AnnotationPrefix = "custom.io"
	require.Error(t, ValidateConfig(cfg))

	cfg = newValidConfig(t)
	cfg.AnnotationPrefix = "custom.io/"
	require.NoError(t, ValidateConfig(cfg))

	cfg = newValidConfig(t)
	cfg.AnnotationPrefix = "external-dns.kubernetes.io/"
	require.NoError(t, ValidateConfig(cfg))

	t.Run("enable-legacy-annotation-prefix", func(t *testing.T) {
		for _, tc := range []struct {
			prefix  string
			wantErr bool
		}{
			{prefix: "external-dns.kubernetes.io/"},
			{prefix: "custom.io/"},
			{prefix: annotations.LegacyAnnotationPrefix, wantErr: true},
			{prefix: annotations.LegacyAnnotationPrefix + "v2/", wantErr: true},
		} {
			t.Run(tc.prefix, func(t *testing.T) {
				cfg := newValidConfig(t)
				cfg.AnnotationPrefix = tc.prefix
				cfg.EnableLegacyAnnotationPrefix = true
				if tc.wantErr {
					require.ErrorContains(t, ValidateConfig(cfg), "--enable-legacy-annotation-prefix")
				} else {
					require.NoError(t, ValidateConfig(cfg))
				}
			})
		}
	})

	t.Run("enable-legacy-annotation-prefix accepts filters and templates that name the legacy prefix", func(t *testing.T) {
		// The legacy key is kept alongside its configured equivalent, so filters and templates written
		// against either prefix keep working while the flag is on.
		cfg := newValidConfig(t)
		cfg.EnableLegacyAnnotationPrefix = true
		cfg.AnnotationFilter = annotations.LegacyAnnotationPrefix + "controller=dns"
		cfg.FQDNTemplate = []string{`{{ index .Annotations "` + annotations.LegacyAnnotationPrefix + `hostname" }}`}
		cfg.TargetTemplate = []string{`{{ index .Annotations "` + annotations.LegacyAnnotationPrefix + `target" }}`}
		require.NoError(t, ValidateConfig(cfg))
	})

	t.Run("kube-api-qps and kube-api-burst", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			qps     int
			burst   int
			wantErr bool
		}{
			{name: "positive QPS and burst", qps: 10, burst: 20, wantErr: false},
			{name: "zero QPS", qps: 0, burst: 10, wantErr: true},
			{name: "zero burst", qps: 5, burst: 0, wantErr: true},
			{name: "negative QPS", qps: -1, burst: 10, wantErr: true},
			{name: "negative burst", qps: 5, burst: -1, wantErr: true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				cfg := newValidConfig(t)
				cfg.KubeAPIQPS = tc.qps
				cfg.KubeAPIBurst = tc.burst
				if tc.wantErr {
					require.Error(t, ValidateConfig(cfg))
				} else {
					require.NoError(t, ValidateConfig(cfg))
				}
			})
		}
	})
}

func newValidConfig(t *testing.T) *externaldns.Config {
	cfg := externaldns.NewConfig()

	cfg.LogFormat = "json"
	cfg.Sources = []string{"test-source"}
	cfg.Provider = "test-provider"
	cfg.Policy = "sync"
	cfg.KubeAPIQPS = int(rest.DefaultQPS)
	cfg.KubeAPIBurst = rest.DefaultBurst
	cfg.KubeAPICacheSyncTimeout = 60 * time.Second

	require.NoError(t, ValidateConfig(cfg))

	return cfg
}

func TestValidateGoogleProviderConfig(t *testing.T) {
	cfg := newValidConfig(t)
	cfg.Provider = externaldns.ProviderGoogle
	cfg.GoogleBatchChangeSize = 1
	cfg.GoogleBatchChangeInterval = time.Second
	cfg.GoogleRequestTimeout = time.Minute
	require.NoError(t, ValidateConfig(cfg))

	cfg.GoogleBatchChangeInterval = 0
	cfg.GoogleRequestTimeout = 0
	require.NoError(t, ValidateConfig(cfg))

	cfg.GoogleBatchChangeSize = -1
	require.ErrorContains(t, ValidateConfig(cfg), "--google-batch-change-size")

	cfg.GoogleBatchChangeSize = 1
	cfg.GoogleBatchChangeInterval = -time.Second
	require.ErrorContains(t, ValidateConfig(cfg), "--google-batch-change-interval")

	cfg.GoogleBatchChangeInterval = time.Second
	cfg.GoogleRequestTimeout = -time.Second
	require.ErrorContains(t, ValidateConfig(cfg), "--google-request-timeout")
}

func TestValidateBadIgnoreHostnameAnnotationsConfig(t *testing.T) {
	cfg := externaldns.NewConfig()
	cfg.IgnoreHostnameAnnotation = true
	cfg.FQDNTemplate = []string{}

	require.Error(t, ValidateConfig(cfg))
}

func TestValidateBadRfc2136Config(t *testing.T) {
	cfg := externaldns.NewConfig()

	cfg.LogFormat = "json"
	cfg.Sources = []string{"test-source"}
	cfg.Provider = "rfc2136"
	cfg.Policy = "sync"
	cfg.RFC2136MinTTL = -1
	cfg.RFC2136BatchChangeSize = 50

	err := ValidateConfig(cfg)

	require.Error(t, err)
}

func TestValidateBadRfc2136Batch(t *testing.T) {
	cfg := externaldns.NewConfig()

	cfg.LogFormat = "json"
	cfg.Sources = []string{"test-source"}
	cfg.Provider = "rfc2136"
	cfg.Policy = "sync"
	cfg.RFC2136MinTTL = 3600
	cfg.RFC2136BatchChangeSize = 0

	err := ValidateConfig(cfg)

	require.Error(t, err)
}

func TestValidateGoodRfc2136Config(t *testing.T) {
	cfg := externaldns.NewConfig()

	cfg.LogFormat = "json"
	cfg.Sources = []string{"test-source"}
	cfg.Provider = "rfc2136"
	cfg.Policy = "sync"
	cfg.RFC2136MinTTL = 3600
	cfg.RFC2136BatchChangeSize = 50
	cfg.KubeAPIQPS = int(rest.DefaultQPS)
	cfg.KubeAPIBurst = rest.DefaultBurst
	cfg.KubeAPICacheSyncTimeout = 60 * time.Second

	err := ValidateConfig(cfg)

	require.NoError(t, err)
}

func TestValidateBadRfc2136GssTsigConfig(t *testing.T) {
	invalidRfc2136GssTsigConfigs := []*externaldns.Config{
		{
			LogFormat:               "json",
			Sources:                 []string{"test-source"},
			Provider:                "rfc2136",
			Policy:                  "sync",
			AnnotationPrefix:        "external-dns.kubernetes.io/",
			RFC2136GSSTSIG:          true,
			RFC2136KerberosRealm:    "test-realm",
			RFC2136KerberosUsername: "test-user",
			RFC2136KerberosPassword: "",
			RFC2136MinTTL:           3600,
			RFC2136BatchChangeSize:  50,
		},
		{
			LogFormat:               "json",
			Sources:                 []string{"test-source"},
			Provider:                "rfc2136",
			Policy:                  "sync",
			AnnotationPrefix:        "external-dns.kubernetes.io/",
			RFC2136GSSTSIG:          true,
			RFC2136KerberosRealm:    "test-realm",
			RFC2136KerberosUsername: "",
			RFC2136KerberosPassword: "test-pass",
			RFC2136MinTTL:           3600,
			RFC2136BatchChangeSize:  50,
		},
		{
			LogFormat:               "json",
			Sources:                 []string{"test-source"},
			Provider:                "rfc2136",
			Policy:                  "sync",
			AnnotationPrefix:        "external-dns.kubernetes.io/",
			RFC2136GSSTSIG:          true,
			RFC2136Insecure:         true,
			RFC2136KerberosRealm:    "test-realm",
			RFC2136KerberosUsername: "test-user",
			RFC2136KerberosPassword: "test-pass",
			RFC2136MinTTL:           3600,
			RFC2136BatchChangeSize:  50,
		},
		{
			LogFormat:               "json",
			Sources:                 []string{"test-source"},
			Provider:                "rfc2136",
			Policy:                  "sync",
			AnnotationPrefix:        "external-dns.kubernetes.io/",
			RFC2136GSSTSIG:          true,
			RFC2136KerberosRealm:    "",
			RFC2136KerberosUsername: "test-user",
			RFC2136KerberosPassword: "",
			RFC2136MinTTL:           3600,
			RFC2136BatchChangeSize:  50,
		},
		{
			LogFormat:               "json",
			Sources:                 []string{"test-source"},
			Provider:                "rfc2136",
			Policy:                  "sync",
			AnnotationPrefix:        "external-dns.kubernetes.io/",
			RFC2136GSSTSIG:          true,
			RFC2136KerberosRealm:    "",
			RFC2136KerberosUsername: "",
			RFC2136KerberosPassword: "test-pass",
			RFC2136MinTTL:           3600,
			RFC2136BatchChangeSize:  50,
		},
		{
			LogFormat:               "json",
			Sources:                 []string{"test-source"},
			Provider:                "rfc2136",
			Policy:                  "sync",
			AnnotationPrefix:        "external-dns.kubernetes.io/",
			RFC2136GSSTSIG:          true,
			RFC2136Insecure:         true,
			RFC2136KerberosRealm:    "",
			RFC2136KerberosUsername: "test-user",
			RFC2136KerberosPassword: "test-pass",
			RFC2136MinTTL:           3600,
			RFC2136BatchChangeSize:  50,
		},
		{
			LogFormat:               "json",
			Sources:                 []string{"test-source"},
			Provider:                "rfc2136",
			Policy:                  "sync",
			AnnotationPrefix:        "external-dns.kubernetes.io/",
			RFC2136GSSTSIG:          true,
			RFC2136KerberosRealm:    "",
			RFC2136KerberosUsername: "test-user",
			RFC2136KerberosPassword: "test-pass",
			RFC2136MinTTL:           3600,
			RFC2136BatchChangeSize:  50,
		},
	}

	for _, cfg := range invalidRfc2136GssTsigConfigs {
		err := ValidateConfig(cfg)

		require.Error(t, err)
	}
}

func TestValidateGoodRfc2136GssTsigConfig(t *testing.T) {
	validRfc2136GssTsigConfigs := []*externaldns.Config{
		{
			LogFormat:               "json",
			Sources:                 []string{"test-source"},
			Provider:                "rfc2136",
			Policy:                  "sync",
			AnnotationPrefix:        "external-dns.kubernetes.io/",
			RFC2136GSSTSIG:          true,
			RFC2136Insecure:         false,
			RFC2136KerberosRealm:    "test-realm",
			RFC2136KerberosUsername: "test-user",
			RFC2136KerberosPassword: "test-pass",
			RFC2136MinTTL:           3600,
			RFC2136BatchChangeSize:  50,
			KubeAPIQPS:              int(rest.DefaultQPS),
			KubeAPIBurst:            rest.DefaultBurst,
			KubeAPICacheSyncTimeout: 60 * time.Second,
		},
	}

	for _, cfg := range validRfc2136GssTsigConfigs {
		err := ValidateConfig(cfg)

		require.NoError(t, err)
	}
}

func TestValidateConfigForRfc2136(t *testing.T) {
	tests := []struct {
		name    string
		cfg     externaldns.Config
		wantErr string
	}{
		{
			name: "minimal config passes",
			cfg: externaldns.Config{
				RFC2136MinTTL:          3600,
				RFC2136BatchChangeSize: 50,
			},
		},
		{
			name: "negative min ttl is rejected",
			cfg: externaldns.Config{
				RFC2136MinTTL:          -1,
				RFC2136BatchChangeSize: 50,
			},
			wantErr: "TTL specified for rfc2136 is negative",
		},
		{
			name: "insecure combined with gss-tsig is rejected",
			cfg: externaldns.Config{
				RFC2136Insecure:        true,
				RFC2136GSSTSIG:         true,
				RFC2136MinTTL:          3600,
				RFC2136BatchChangeSize: 50,
			},
			wantErr: "--rfc2136-insecure and --rfc2136-gss-tsig are mutually exclusive arguments",
		},
		{
			name: "axfr-insecure without axfr is rejected",
			cfg: externaldns.Config{
				RFC2136AXFRInsecure:    true,
				RFC2136AXFR:            false,
				RFC2136MinTTL:          3600,
				RFC2136BatchChangeSize: 50,
			},
			wantErr: "--rfc2136-axfr-insecure requires --rfc2136-axfr",
		},
		{
			name: "axfr-insecure with axfr passes",
			cfg: externaldns.Config{
				RFC2136AXFRInsecure:    true,
				RFC2136AXFR:            true,
				RFC2136MinTTL:          3600,
				RFC2136BatchChangeSize: 50,
			},
		},
		{
			name: "gss-tsig without kerberos credentials is rejected",
			cfg: externaldns.Config{
				RFC2136GSSTSIG:         true,
				RFC2136MinTTL:          3600,
				RFC2136BatchChangeSize: 50,
			},
			wantErr: "--rfc2136-kerberos-realm, --rfc2136-kerberos-username, and --rfc2136-kerberos-password are required when specifying --rfc2136-gss-tsig option",
		},
		{
			name: "gss-tsig combined with use-tls is rejected",
			cfg: externaldns.Config{
				RFC2136GSSTSIG:          true,
				RFC2136UseTLS:           true,
				RFC2136KerberosRealm:    "test-realm",
				RFC2136KerberosUsername: "test-user",
				RFC2136KerberosPassword: "test-pass",
				RFC2136MinTTL:           3600,
				RFC2136BatchChangeSize:  50,
			},
			wantErr: "--rfc2136-gss-tsig does not support --rfc2136-use-tls: the GSS-TSIG key exchange runs over plain TCP",
		},
		{
			name: "batch change size below one is rejected",
			cfg: externaldns.Config{
				RFC2136MinTTL:          3600,
				RFC2136BatchChangeSize: 0,
			},
			wantErr: "batch size specified for rfc2136 cannot be less than 1",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateConfigForRfc2136(&tt.cfg).ToAggregate()

			if tt.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, tt.wantErr)
		})
	}
}

func TestValidateBadAzureConfig(t *testing.T) {
	cfg := externaldns.NewConfig()

	cfg.LogFormat = "json"
	cfg.Sources = []string{"test-source"}
	cfg.Provider = "azure"
	cfg.Policy = "sync"
	cfg.AnnotationPrefix = "external-dns.kubernetes.io/"
	// AzureConfigFile is empty

	err := ValidateConfig(cfg)

	require.Error(t, err)
}

func TestValidateGoodAzureConfig(t *testing.T) {
	cfg := externaldns.NewConfig()

	cfg.LogFormat = "json"
	cfg.Sources = []string{"test-source"}
	cfg.Provider = "azure"
	cfg.Policy = "sync"
	cfg.AnnotationPrefix = "external-dns.kubernetes.io/"
	cfg.AzureConfigFile = "/path/to/azure.json"
	cfg.KubeAPIQPS = int(rest.DefaultQPS)
	cfg.KubeAPIBurst = rest.DefaultBurst
	cfg.KubeAPICacheSyncTimeout = 60 * time.Second

	err := ValidateConfig(cfg)

	require.NoError(t, err)
}

func TestValidateCreatePTRRequiresManagedRecordType(t *testing.T) {
	cfg := newValidConfig(t)
	cfg.CreatePTR = true
	// ManagedDNSRecordTypes defaults to [A, AAAA, CNAME] — no PTR

	err := ValidateConfig(cfg)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--create-ptr requires PTR in --managed-record-types")
}

func TestValidateCreatePTRWithPTRManagedPasses(t *testing.T) {
	cfg := newValidConfig(t)
	cfg.CreatePTR = true
	cfg.ManagedDNSRecordTypes = append(cfg.ManagedDNSRecordTypes, "PTR")

	err := ValidateConfig(cfg)
	require.NoError(t, err)
}

func TestValidateRecordTypes(t *testing.T) {
	tests := []struct {
		name        string
		managed     []string
		excluded    []string
		expectedErr string
	}{
		{
			name:     "known types",
			managed:  []string{"A", "PTR", "TLSA"},
			excluded: []string{"TXT"},
		},
		{
			name:        "unknown managed type",
			managed:     []string{"A", "CNMAE"},
			expectedErr: `managed-record-types: Unsupported value: "CNMAE"`,
		},
		{
			name:        "unknown excluded type",
			managed:     []string{"A"},
			excluded:    []string{"TXTT"},
			expectedErr: `exclude-record-types: Unsupported value: "TXTT"`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := newValidConfig(t)
			cfg.ManagedDNSRecordTypes = tt.managed
			cfg.ExcludeDNSRecordTypes = tt.excluded

			err := ValidateConfig(cfg)

			if tt.expectedErr == "" {
				assert.NoError(t, err)
				return
			}
			assert.ErrorContains(t, err, tt.expectedErr)
		})
	}
}

func TestValidateRecordTypesAfterParseFlags(t *testing.T) {
	baseArgs := []string{"--source=service", "--provider=inmemory", "--policy=sync"}

	t.Run("spellings normalised by ParseFlags are accepted", func(t *testing.T) {
		cfg := externaldns.NewConfig()
		require.NoError(t, cfg.ParseFlags(append(baseArgs, "--managed-record-types=cname, Txt", "--exclude-record-types=a")))

		assert.NoError(t, ValidateConfig(cfg))
	})

	t.Run("a typo is still rejected", func(t *testing.T) {
		cfg := externaldns.NewConfig()
		require.NoError(t, cfg.ParseFlags(append(baseArgs, "--managed-record-types=cnmae")))

		assert.ErrorContains(t, ValidateConfig(cfg), `managed-record-types: Unsupported value: "CNMAE"`)
	})
}

func TestValidateNamespaces(t *testing.T) {
	tests := []struct {
		name        string
		namespaces  []string
		sources     []string
		expectedErr string
	}{
		{
			name:       "no namespace",
			sources:    []string{"gateway-httproute"},
			namespaces: nil,
		},
		{
			name:       "single namespace with a source watching one",
			sources:    []string{"gateway-httproute"},
			namespaces: []string{"team-a"},
		},
		{
			name:       "several namespaces with sources watching many",
			sources:    []string{"node", "gloo-proxy"},
			namespaces: []string{"team-a", "team-b"},
		},
		{
			name:       "duplicated namespace with a source watching one",
			sources:    []string{"gateway-httproute"},
			namespaces: []string{"team-a", "team-a"},
		},
		{
			name:       "all namespaces subsuming another with a source watching one",
			sources:    []string{"gateway-httproute"},
			namespaces: []string{"team-a", ""},
		},
		{
			name:        "several namespaces with a source watching one",
			sources:     []string{"gateway-httproute"},
			namespaces:  []string{"team-a", "team-b"},
			expectedErr: "--namespace accepts a single value with the following sources: gateway-httproute",
		},
		{
			name:        "several namespaces report every unsupported source once",
			sources:     []string{"node", "gateway-httproute", "gateway-grpcroute", "gateway-httproute"},
			namespaces:  []string{"team-a", "team-b"},
			expectedErr: "--namespace accepts a single value with the following sources: gateway-httproute, gateway-grpcroute",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := newValidConfig(t)
			cfg.Sources = tt.sources
			cfg.Namespaces = tt.namespaces

			err := ValidateConfig(cfg)

			if tt.expectedErr == "" {
				assert.NoError(t, err)
				return
			}
			assert.ErrorContains(t, err, tt.expectedErr)
		})
	}
}

func TestValidateHostnameConfig(t *testing.T) {
	tests := []struct {
		name             string
		ignoreAnnotation bool
		fqdnTemplate     []string
		wantErr          bool
	}{
		{"not ignoring annotations", false, nil, false},
		{"ignoring annotations with template", true, []string{"{{.Name}}"}, false},
		{"ignoring annotations without template", true, nil, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := &externaldns.Config{IgnoreHostnameAnnotation: tt.ignoreAnnotation, FQDNTemplate: tt.fqdnTemplate}
			if tt.wantErr {
				require.NotEmpty(t, validateHostnameConfig(cfg))
			} else {
				require.Empty(t, validateHostnameConfig(cfg))
			}
		})
	}
}

func TestValidateTXTRegistryConfig(t *testing.T) {
	tests := []struct {
		name       string
		prefix     string
		suffix     string
		ownerID    string
		oldID      string
		wantFields []string
	}{
		{"neither set", "", "", "", "", nil},
		{"prefix only", "pre-", "", "", "", nil},
		{"suffix only", "", "-suf", "", "", nil},
		{"both set", "pre-", "-suf", "", "", []string{"txt-prefix"}},
		{"migrate owner differs", "", "", "new", "old", nil},
		{"migrate owner unset", "", "", "new", "", nil},
		{"migrate owner equals owner id", "", "", "same", "same", []string{"migrate-from-txt-owner"}},
		{"prefix and suffix set and migrate owner equals owner id", "pre-", "-suf", "same", "same", []string{"txt-prefix", "migrate-from-txt-owner"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := &externaldns.Config{TXTPrefix: tt.prefix, TXTSuffix: tt.suffix, TXTOwnerID: tt.ownerID, TXTOwnerOld: tt.oldID}
			errs := validateTXTRegistryConfig(cfg)
			var got []string
			for _, e := range errs {
				got = append(got, e.Field)
			}
			require.Equal(t, tt.wantFields, got)
		})
	}
}

func TestValidateLabelSelectors(t *testing.T) {
	tests := []struct {
		name             string
		labelFilter      string
		annotationFilter string
		wantErr          bool
	}{
		{"both empty", "", "", false},
		{"valid label filter", "foo=bar", "", false},
		{"invalid label filter", "#invalid-selector", "", true},
		{"invalid annotation filter", "", "kubernetes.io/gateway.name in (a b)", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := &externaldns.Config{LabelFilter: tt.labelFilter, AnnotationFilter: tt.annotationFilter}
			if tt.wantErr {
				require.NotEmpty(t, validateLabelSelectors(cfg))
			} else {
				require.Empty(t, validateLabelSelectors(cfg))
			}
		})
	}
}

func TestValidateAnnotationPrefix(t *testing.T) {
	tests := []struct {
		name    string
		prefix  string
		wantErr bool
	}{
		{"valid", "external-dns.kubernetes.io/", false},
		{"empty", "", true},
		{"missing trailing slash", "custom.io", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := &externaldns.Config{AnnotationPrefix: tt.prefix}
			if tt.wantErr {
				require.NotEmpty(t, validateAnnotationPrefix(cfg))
			} else {
				require.Empty(t, validateAnnotationPrefix(cfg))
			}
		})
	}
}

func TestValidateKubeAPILimits(t *testing.T) {
	tests := []struct {
		name    string
		qps     int
		burst   int
		timeout time.Duration
		wantErr bool
	}{
		{"valid", 5, 10, 60 * time.Second, false},
		{"zero qps", 0, 10, 60 * time.Second, true},
		{"negative qps", -1, 10, 60 * time.Second, true},
		{"zero burst", 5, 0, 60 * time.Second, true},
		{"negative burst", 5, -1, 60 * time.Second, true},
		{"zero cache sync timeout", 5, 10, 0, true},
		{"negative cache sync timeout", 5, 10, -5 * time.Second, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := &externaldns.Config{
				KubeAPIQPS:              tt.qps,
				KubeAPIBurst:            tt.burst,
				KubeAPICacheSyncTimeout: tt.timeout,
			}
			if tt.wantErr {
				require.NotEmpty(t, validateKubeAPILimits(cfg))
			} else {
				require.Empty(t, validateKubeAPILimits(cfg))
			}
		})
	}
}

func TestValidatePTRConfig(t *testing.T) {
	t.Run("create-ptr disabled", func(t *testing.T) {
		cfg := newValidConfig(t)
		cfg.CreatePTR = false
		require.Empty(t, validatePTRConfig(cfg))
	})
	t.Run("create-ptr without PTR managed", func(t *testing.T) {
		cfg := newValidConfig(t)
		cfg.CreatePTR = true
		require.NotEmpty(t, validatePTRConfig(cfg))
	})
	t.Run("create-ptr with PTR managed", func(t *testing.T) {
		cfg := newValidConfig(t)
		cfg.CreatePTR = true
		cfg.ManagedDNSRecordTypes = append(cfg.ManagedDNSRecordTypes, "PTR")
		require.Empty(t, validatePTRConfig(cfg))
	})
}

func TestValidateCRDSourceGVK(t *testing.T) {
	tests := []struct {
		name       string
		apiVersion string
		kind       string
		wantErrs   int
	}{
		{"unset", "", "", 0},
		{"default", "externaldns.k8s.io/v1alpha1", "DNSEndpoint", 0},
		{"custom apiVersion", "externaldns.nginx.org/v1", "DNSEndpoint", 1},
		{"custom kind", "externaldns.k8s.io/v1alpha1", "Endpoint", 1},
		{"custom both", "test.k8s.io/v1alpha1", "Endpoint", 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := newValidConfig(t)
			cfg.CRDSourceAPIVersion = tt.apiVersion
			cfg.CRDSourceKind = tt.kind
			assert.Len(t, validateCRDSourceGVK(cfg), tt.wantErrs)
		})
	}
}

func TestValidateWebhookSource(t *testing.T) {
	valid := [][]string{
		{"http://localhost:8889"},
		{"http://LOCALHOST:8889"},
		{"http://localhost.:8889"},
		{"http://127.1.2.3:8889/prefix"},
		{"http://[::1]:8889"},
		{"http://localhost:8889", "http://localhost:8890"},
	}
	for _, urls := range valid {
		cfg := &externaldns.Config{Sources: []string{"webhook"}, WebhookSourceURLs: urls, WebhookSourceTimeout: time.Second}
		assert.Empty(t, validateWebhookSource(cfg), urls)
	}

	invalid := map[string][]string{
		"the webhook source needs at least one URL":       nil,
		"missing protocol scheme":                         {"://bad"},
		"must use the http scheme":                        {"https://localhost:8889"},
		"must point at a loopback host":                   {"http://10.0.0.1:8889"},
		"must point at a loopback host (":                 {"http://webhook.svc:8889"},
		"must point at a loopback host (localhost":        {"http://localhost.io:8889"},
		"same webhook as an earlier URL (localhost:8889)": {"http://localhost:8889", "http://LOCALHOST:8889/other"},
		"same webhook as an earlier URL (127.0.0.1:80)":   {"http://127.0.0.1", "http://127.0.0.1:80"},
	}
	for want, urls := range invalid {
		cfg := &externaldns.Config{Sources: []string{"webhook"}, WebhookSourceURLs: urls, WebhookSourceTimeout: time.Second}
		errs := validateWebhookSource(cfg)
		require.Len(t, errs, 1, urls)
		assert.Contains(t, errs.ToAggregate().Error(), want, urls)
	}

	// Without the webhook source the flag keeps its default and is not checked.
	cfg := &externaldns.Config{Sources: []string{"service"}, WebhookSourceURLs: []string{"https://example.com"}}
	assert.Empty(t, validateWebhookSource(cfg))
}

func TestValidateWebhookSourceTimeout(t *testing.T) {
	for _, d := range []time.Duration{0, -time.Second} {
		cfg := &externaldns.Config{Sources: []string{"webhook"}, WebhookSourceURLs: []string{"http://localhost:8889"}, WebhookSourceTimeout: d}
		assert.NotEmpty(t, validateWebhookSource(cfg), d)
	}
}
