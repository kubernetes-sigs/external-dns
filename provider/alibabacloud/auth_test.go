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

package alibabacloud

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"sigs.k8s.io/external-dns/endpoint"
	"sigs.k8s.io/external-dns/pkg/apis/externaldns"
	"sigs.k8s.io/external-dns/provider"
)

func TestBuildCredentialsProvider_RRSA_AssumeRoleWithOIDC(t *testing.T) {
	tokenFile := filepath.Join(t.TempDir(), "oidc-token")
	require.NoError(t, os.WriteFile(tokenFile, []byte("eyJhbGciOiJSUzI1NiJ9.test-oidc-jwt"), 0o600))

	const (
		roleARN         = "acs:ram::1234567890123456:role/external-dns-rrsa"
		oidcProviderARN = "acs:ram::1234567890123456:oidc-provider/ack-rrsa-cluster123"
	)

	var receivedAction, receivedRoleARN, receivedProviderARN, receivedToken, receivedSession string
	stsServer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.NoError(t, r.ParseForm())
		receivedAction = r.URL.Query().Get("Action")
		receivedRoleARN = r.PostFormValue("RoleArn")
		receivedProviderARN = r.PostFormValue("OIDCProviderArn")
		receivedToken = r.PostFormValue("OIDCToken")
		receivedSession = r.PostFormValue("RoleSessionName")

		exp := time.Now().UTC().Add(time.Hour).Format("2006-01-02T15:04:05Z")
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{
			"RequestId": "req-rrsa-1",
			"Credentials": {
				"AccessKeyId": "STS.RRSAKeyId",
				"AccessKeySecret": "RRSASecret",
				"SecurityToken": "RRSASecurityToken",
				"Expiration": %q
			}
		}`, exp)
	}))
	defer stsServer.Close()

	// OIDCCredentialsProvider clones http.DefaultTransport.(*http.Transport), so wire the test TLS root CA there.
	origTransport := http.DefaultTransport
	tlsTransport := origTransport.(*http.Transport).Clone()
	tlsTransport.TLSClientConfig = stsServer.Client().Transport.(*http.Transport).TLSClientConfig
	http.DefaultTransport = tlsTransport
	t.Cleanup(func() {
		http.DefaultTransport = origTransport
	})

	t.Setenv("ALIBABA_CLOUD_ROLE_ARN", roleARN)
	t.Setenv("ALIBABA_CLOUD_OIDC_PROVIDER_ARN", oidcProviderARN)
	t.Setenv("ALIBABA_CLOUD_OIDC_TOKEN_FILE", tokenFile)
	t.Setenv("ALIBABA_CLOUD_STS_ENDPOINT", "https://"+stsServer.Listener.Addr().String()+"/")

	credProvider, err := buildCredentialsProvider(alibabaCloudConfig{})
	require.NoError(t, err)
	assert.Equal(t, "oidc_role_arn", credProvider.GetProviderName())

	locked := newLockedCredentialsProvider(credProvider)
	assert.Equal(t, "oidc_role_arn", locked.GetProviderName())

	cred, err := locked.GetCredentials()
	require.NoError(t, err)
	assert.Equal(t, "AssumeRoleWithOIDC", receivedAction)
	assert.Equal(t, roleARN, receivedRoleARN)
	assert.Equal(t, oidcProviderARN, receivedProviderARN)
	assert.Equal(t, "eyJhbGciOiJSUzI1NiJ9.test-oidc-jwt", receivedToken)
	assert.Equal(t, defaultRoleSessionName, receivedSession)
	assert.Equal(t, "STS.RRSAKeyId", cred.AccessKeyId)
	assert.Equal(t, "RRSASecret", cred.AccessKeySecret)
	assert.Equal(t, "RRSASecurityToken", cred.SecurityToken)
}

func TestBuildCredentialsProvider_RRSA_TokenRotation(t *testing.T) {
	tokenFile := filepath.Join(t.TempDir(), "oidc-token")
	require.NoError(t, os.WriteFile(tokenFile, []byte("jwt-v1"), 0o600))

	callCount := 0
	var seenTokens []string
	stsServer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.NoError(t, r.ParseForm())
		callCount++
		seenTokens = append(seenTokens, r.PostFormValue("OIDCToken"))

		// Return an expiration within the 180s refresh window on the first call so
		// the next GetCredentials() re-reads the rotated projected token file.
		ttl := 2 * time.Minute
		if callCount > 1 {
			ttl = time.Hour
		}
		exp := time.Now().UTC().Add(ttl).Format("2006-01-02T15:04:05Z")
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{
			"RequestId": "req-%d",
			"Credentials": {
				"AccessKeyId": "STS.Key%d",
				"AccessKeySecret": "Secret%d",
				"SecurityToken": "Token%d",
				"Expiration": %q
			}
		}`, callCount, callCount, callCount, callCount, exp)
	}))
	defer stsServer.Close()

	origTransport := http.DefaultTransport
	tlsTransport := origTransport.(*http.Transport).Clone()
	tlsTransport.TLSClientConfig = stsServer.Client().Transport.(*http.Transport).TLSClientConfig
	http.DefaultTransport = tlsTransport
	t.Cleanup(func() {
		http.DefaultTransport = origTransport
	})

	t.Setenv("ALIBABA_CLOUD_ROLE_ARN", "acs:ram::123:role/external-dns")
	t.Setenv("ALIBABA_CLOUD_OIDC_PROVIDER_ARN", "acs:ram::123:oidc-provider/ack-rrsa-c1")
	t.Setenv("ALIBABA_CLOUD_OIDC_TOKEN_FILE", tokenFile)
	t.Setenv("ALIBABA_CLOUD_ROLE_SESSION_NAME", "custom-rrsa-session")
	t.Setenv("ALIBABA_CLOUD_STS_ENDPOINT", stsServer.Listener.Addr().String())

	credProvider, err := buildCredentialsProvider(alibabaCloudConfig{})
	require.NoError(t, err)

	cred1, err := credProvider.GetCredentials()
	require.NoError(t, err)
	assert.Equal(t, "STS.Key1", cred1.AccessKeyId)

	require.NoError(t, os.WriteFile(tokenFile, []byte("jwt-v2-rotated"), 0o600))

	cred2, err := credProvider.GetCredentials()
	require.NoError(t, err)
	assert.Equal(t, "STS.Key2", cred2.AccessKeyId)
	assert.Equal(t, []string{"jwt-v1", "jwt-v2-rotated"}, seenTokens)
}

func TestBuildCredentialsProvider_AdditionalVariants(t *testing.T) {
	t.Run("static STS token in config", func(t *testing.T) {
		p, err := buildCredentialsProvider(alibabaCloudConfig{
			AccessKeyID:     "ak",
			AccessKeySecret: "sk",
			SecurityToken:   "sts-tok",
		})
		require.NoError(t, err)
		assert.Equal(t, "static_sts", p.GetProviderName())
	})

	t.Run("static AK with roleArn in config", func(t *testing.T) {
		p, err := buildCredentialsProvider(alibabaCloudConfig{
			AccessKeyID:     "ak",
			AccessKeySecret: "sk",
			RoleARN:         "acs:ram::123:role/assume",
			STSEndpoint:     "https://sts-vpc.cn-hangzhou.aliyuncs.com",
		})
		require.NoError(t, err)
		assert.Equal(t, "ram_role_arn", p.GetProviderName())
	})

	t.Run("environment variable AK", func(t *testing.T) {
		t.Setenv("ALIBABA_CLOUD_ACCESS_KEY_ID", "env-ak")
		t.Setenv("ALIBABA_CLOUD_ACCESS_KEY_SECRET", "env-sk")

		p, err := buildCredentialsProvider(alibabaCloudConfig{})
		require.NoError(t, err)
		assert.Equal(t, "env", p.GetProviderName())
		cred, err := p.GetCredentials()
		require.NoError(t, err)
		assert.Equal(t, "env-ak", cred.AccessKeyId)
	})

	t.Run("environment variable AK with ALIBABA_CLOUD_ROLE_ARN", func(t *testing.T) {
		t.Setenv("ALIBABA_CLOUD_ACCESS_KEY_ID", "env-ak")
		t.Setenv("ALIBABA_CLOUD_ACCESS_KEY_SECRET", "env-sk")
		t.Setenv("ALIBABA_CLOUD_ROLE_ARN", "acs:ram::123:role/assume")

		p, err := buildCredentialsProvider(alibabaCloudConfig{})
		require.NoError(t, err)
		assert.Equal(t, "ram_role_arn", p.GetProviderName())
	})

	t.Run("credentials URI env", func(t *testing.T) {
		t.Setenv("ALIBABA_CLOUD_CREDENTIALS_URI", "http://127.0.0.1:19999/creds")

		p, err := buildCredentialsProvider(alibabaCloudConfig{})
		require.NoError(t, err)
		assert.Equal(t, "credential_uri", p.GetProviderName())
	})
}

func TestBuildCredentialsProvider_RRSA_ValidationErrors(t *testing.T) {
	tokenFile := filepath.Join(t.TempDir(), "token")
	require.NoError(t, os.WriteFile(tokenFile, []byte("jwt-token"), 0o600))

	tests := []struct {
		name        string
		env         map[string]string
		cfg         alibabaCloudConfig
		errContains string
	}{
		{
			name: "missing role ARN does not fall back to ECS RAM role",
			env: map[string]string{
				"ALIBABA_CLOUD_OIDC_PROVIDER_ARN": "acs:ram::123:oidc-provider/ack-rrsa-test",
				"ALIBABA_CLOUD_OIDC_TOKEN_FILE":   tokenFile,
			},
			errContains: "RoleArn",
		},
		{
			name: "missing OIDC provider ARN",
			env: map[string]string{
				"ALIBABA_CLOUD_ROLE_ARN":        "acs:ram::123:role/test",
				"ALIBABA_CLOUD_OIDC_TOKEN_FILE": tokenFile,
			},
			errContains: "OIDCProviderARN",
		},
		{
			name: "missing OIDC token file env",
			env: map[string]string{
				"ALIBABA_CLOUD_ROLE_ARN":          "acs:ram::123:role/test",
				"ALIBABA_CLOUD_OIDC_PROVIDER_ARN": "acs:ram::123:oidc-provider/ack-rrsa-test",
			},
			errContains: "OIDCTokenFilePath",
		},
		{
			name: "non-existent OIDC token file on disk",
			env: map[string]string{
				"ALIBABA_CLOUD_ROLE_ARN":          "acs:ram::123:role/test",
				"ALIBABA_CLOUD_OIDC_PROVIDER_ARN": "acs:ram::123:oidc-provider/ack-rrsa-test",
				"ALIBABA_CLOUD_OIDC_TOKEN_FILE":   filepath.Join(t.TempDir(), "does-not-exist"),
			},
			errContains: "OIDC token file",
		},
		{
			name: "config file accessKeyId without accessKeySecret",
			cfg: alibabaCloudConfig{
				AccessKeyID: "LTAI-only-id",
			},
			errContains: "accessKeySecret",
		},
		{
			name: "env ALIBABA_CLOUD_ACCESS_KEY_ID without secret",
			env: map[string]string{
				"ALIBABA_CLOUD_ACCESS_KEY_ID": "LTAI-only-id",
			},
			errContains: "ALIBABA_CLOUD_ACCESS_KEY_SECRET",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for k, v := range tt.env {
				t.Setenv(k, v)
			}
			_, err := buildCredentialsProvider(tt.cfg)
			require.Error(t, err)
			assert.ErrorContains(t, err, tt.errContains)
		})
	}
}

func TestNewProvider_AuthenticationModes(t *testing.T) {
	tokenFile := filepath.Join(t.TempDir(), "rrsa-token")
	require.NoError(t, os.WriteFile(tokenFile, []byte("rrsa-jwt-content"), 0o600))

	imdsV2Server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/latest/api/token":
			_, _ = w.Write([]byte("imds-token"))
		case "/latest/meta-data/region-id":
			if r.Header.Get(ecsMetadataTokenHeader) != "imds-token" {
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
			_, _ = w.Write([]byte("cn-hangzhou"))
		case "/latest/meta-data/vpc-id":
			if r.Header.Get(ecsMetadataTokenHeader) != "imds-token" {
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
			_, _ = w.Write([]byte("vpc-imds-v2"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer imdsV2Server.Close()

	t.Run("RRSA with empty config file and IMDSv2 private zone", func(t *testing.T) {
		t.Setenv("ALIBABA_CLOUD_ROLE_ARN", "acs:ram::123:role/external-dns")
		t.Setenv("ALIBABA_CLOUD_OIDC_PROVIDER_ARN", "acs:ram::123:oidc-provider/ack-rrsa-c1")
		t.Setenv("ALIBABA_CLOUD_OIDC_TOKEN_FILE", tokenFile)

		p, err := newProviderWithMetadata(
			t.Context(),
			"",
			endpoint.NewDomainFilter([]string{"example.com"}),
			provider.NewZoneIDFilter(nil),
			"private",
			true,
			newECSMetadataClient(imdsV2Server.URL),
		)
		require.NoError(t, err)
		assert.Equal(t, "vpc-imds-v2", p.vpcID)
		assert.True(t, p.privateZone)
	})

	if _, err := os.Stat(defaultAlibabaCloudConfigFile); err != nil {
		t.Run("RRSA without IMDS access succeeds for public zones using webhook env", func(t *testing.T) {
			t.Setenv("ALIBABA_CLOUD_ECS_METADATA_DISABLED", "true")
			t.Setenv("ALIBABA_CLOUD_ROLE_ARN", "acs:ram::123:role/external-dns")
			t.Setenv("ALIBABA_CLOUD_OIDC_PROVIDER_ARN", "acs:ram::123:oidc-provider/ack-rrsa-c1")
			t.Setenv("ALIBABA_CLOUD_OIDC_TOKEN_FILE", tokenFile)
			t.Setenv("ALIBABA_CLOUD_STS_REGION", "cn-shanghai")

			// Use New() with the default /etc/kubernetes/alibaba-cloud.json path (absent on disk)
			// to verify Helm/default-flag deployments work out of the box with RRSA.
			cfg := &externaldns.Config{
				AlibabaCloudConfigFile: defaultAlibabaCloudConfigFile,
				AlibabaCloudZoneType:   "public",
				DryRun:                 true,
			}
			p, err := New(t.Context(), cfg, endpoint.NewDomainFilter([]string{"example.com"}))
			require.NoError(t, err)
			require.NotNil(t, p)
		})
	}

	t.Run("RRSA with partial config file (regionId and vpcId only) and IMDS disabled", func(t *testing.T) {
		t.Setenv("ALIBABA_CLOUD_ECS_METADATA_DISABLED", "true")
		t.Setenv("ALIBABA_CLOUD_ROLE_ARN", "acs:ram::123:role/external-dns")
		t.Setenv("ALIBABA_CLOUD_OIDC_PROVIDER_ARN", "acs:ram::123:oidc-provider/ack-rrsa-c1")
		t.Setenv("ALIBABA_CLOUD_OIDC_TOKEN_FILE", tokenFile)

		cfgPath := filepath.Join(t.TempDir(), "alibaba-cloud.json")
		require.NoError(t, os.WriteFile(cfgPath, []byte(`{"regionId":"cn-beijing","vpcId":"vpc-from-file"}`), 0o600))

		p, err := newProviderWithMetadata(
			t.Context(),
			cfgPath,
			endpoint.NewDomainFilter([]string{"example.com"}),
			provider.NewZoneIDFilter(nil),
			"private",
			true,
			newECSMetadataClient(imdsV2Server.URL),
		)
		require.NoError(t, err)
		assert.Equal(t, "vpc-from-file", p.vpcID)
		assert.True(t, p.privateZone)
	})

	t.Run("RRSA configured via config file fields without env vars", func(t *testing.T) {
		t.Setenv("ALIBABA_CLOUD_ECS_METADATA_DISABLED", "true")

		cfgPath := filepath.Join(t.TempDir(), "alibaba-cloud.yaml")
		cfgYAML := fmt.Sprintf("regionId: cn-shenzhen\nroleArn: acs:ram::123:role/external-dns\noidcProviderArn: acs:ram::123:oidc-provider/ack-rrsa-c1\noidcTokenFile: %s\n", tokenFile)
		require.NoError(t, os.WriteFile(cfgPath, []byte(cfgYAML), 0o600))

		p, err := newProvider(
			t.Context(),
			cfgPath,
			endpoint.NewDomainFilter([]string{"example.com"}),
			provider.NewZoneIDFilter(nil),
			"public",
			true,
		)
		require.NoError(t, err)
		require.NotNil(t, p)
	})

	t.Run("RRSA private zone fails fast when VPC ID missing and IMDS disabled", func(t *testing.T) {
		t.Setenv("ALIBABA_CLOUD_ECS_METADATA_DISABLED", "true")
		t.Setenv("ALIBABA_CLOUD_ROLE_ARN", "acs:ram::123:role/external-dns")
		t.Setenv("ALIBABA_CLOUD_OIDC_PROVIDER_ARN", "acs:ram::123:oidc-provider/ack-rrsa-c1")
		t.Setenv("ALIBABA_CLOUD_OIDC_TOKEN_FILE", tokenFile)

		_, err := newProviderWithMetadata(
			t.Context(),
			"",
			endpoint.NewDomainFilter([]string{"example.com"}),
			provider.NewZoneIDFilter(nil),
			"private",
			true,
			newECSMetadataClient(imdsV2Server.URL),
		)
		require.Error(t, err)
		assert.ErrorContains(t, err, "VPC ID")
	})

	t.Run("ECS RAM role with IMDSv2 succeeds", func(t *testing.T) {
		p, err := newProviderWithMetadata(
			t.Context(),
			"",
			endpoint.NewDomainFilter([]string{"example.com"}),
			provider.NewZoneIDFilter(nil),
			"public",
			true,
			newECSMetadataClient(imdsV2Server.URL),
		)
		require.NoError(t, err)
		require.NotNil(t, p)
	})

	t.Run("static AccessKey config file succeeds without IMDS", func(t *testing.T) {
		t.Setenv("ALIBABA_CLOUD_ECS_METADATA_DISABLED", "true")

		cfgPath := filepath.Join(t.TempDir(), "alibaba-cloud.json")
		require.NoError(t, os.WriteFile(cfgPath, []byte(`{"regionId":"cn-beijing","accessKeyId":"ak","accessKeySecret":"sk","vpcId":"vpc-static"}`), 0o600))

		p, err := newProvider(
			t.Context(),
			cfgPath,
			endpoint.NewDomainFilter([]string{"example.com"}),
			provider.NewZoneIDFilter(nil),
			"private",
			true,
		)
		require.NoError(t, err)
		assert.Equal(t, "vpc-static", p.vpcID)
	})

	t.Run("default config file missing without env credentials fails fast", func(t *testing.T) {
		_, err := newProvider(
			t.Context(),
			filepath.Join(t.TempDir(), "missing-alibaba-cloud.json"),
			endpoint.NewDomainFilter([]string{"example.com"}),
			provider.NewZoneIDFilter(nil),
			"public",
			true,
		)
		require.Error(t, err)
		assert.ErrorContains(t, err, "failed to read Alibaba Cloud config file")
	})

	t.Run("explicit custom config file missing fails even when RRSA env vars are set", func(t *testing.T) {
		t.Setenv("ALIBABA_CLOUD_ROLE_ARN", "acs:ram::123:role/external-dns")
		t.Setenv("ALIBABA_CLOUD_OIDC_PROVIDER_ARN", "acs:ram::123:oidc-provider/ack-rrsa-c1")
		t.Setenv("ALIBABA_CLOUD_OIDC_TOKEN_FILE", tokenFile)

		_, err := newProvider(
			t.Context(),
			filepath.Join(t.TempDir(), "custom-missing.json"),
			endpoint.NewDomainFilter([]string{"example.com"}),
			provider.NewZoneIDFilter(nil),
			"public",
			true,
		)
		require.Error(t, err)
		assert.ErrorContains(t, err, "failed to read Alibaba Cloud config file")
	})
}
