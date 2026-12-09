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
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"

	"github.com/aliyun/alibaba-cloud-sdk-go/sdk/auth/credentials"
	"github.com/goccy/go-yaml"
	log "github.com/sirupsen/logrus"
)

// lockedCredentialsProvider serializes token refreshes across the shared DNS
// and PrivateZone SDK clients, since alibaba-cloud-sdk-go's built-in credential
// providers mutate cached session state without synchronization.
type lockedCredentialsProvider struct {
	mu    sync.Mutex
	inner credentials.CredentialsProvider
}

const (
	defaultAlibabaCloudConfigFile = "/etc/kubernetes/alibaba-cloud.json"
	defaultPvtzRegionID           = "cn-hangzhou"
	defaultRoleSessionName        = "external-dns"
	privateZoneType               = "private"
)

func newLockedCredentialsProvider(inner credentials.CredentialsProvider) *lockedCredentialsProvider {
	return &lockedCredentialsProvider{inner: inner}
}

func (p *lockedCredentialsProvider) GetCredentials() (*credentials.Credentials, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.inner.GetCredentials()
}

func (p *lockedCredentialsProvider) GetProviderName() string {
	return p.inner.GetProviderName()
}

func loadConfig(ctx context.Context, configFile, zoneType string, meta *ecsMetadataClient) (alibabaCloudConfig, error) {
	cfg := alibabaCloudConfig{}
	if configFile != "" {
		contents, err := os.ReadFile(configFile)
		if err != nil {
			// The CLI flag defaults to /etc/kubernetes/alibaba-cloud.json; allow RRSA
			// and environment-credential deployments (such as the Helm chart) to omit
			// mounting that file without needing --alibaba-cloud-config-file="".
			if configFile == defaultAlibabaCloudConfigFile && errors.Is(err, os.ErrNotExist) && hasEnvCredentials() {
				log.Debugf("Alibaba Cloud default config file %q not found; using environment credentials", configFile)
			} else {
				return cfg, fmt.Errorf("failed to read Alibaba Cloud config file '%s': %w", configFile, err)
			}
		} else if err := yaml.Unmarshal(contents, &cfg); err != nil {
			return cfg, fmt.Errorf("failed to parse Alibaba Cloud config file '%s': %w", configFile, err)
		}
	}

	if cfg.RegionID == "" {
		cfg.RegionID = firstNonEmpty(os.Getenv("ALIBABA_CLOUD_REGION_ID"), os.Getenv("ALIBABA_CLOUD_STS_REGION"))
	}
	if cfg.VPCID == "" {
		cfg.VPCID = os.Getenv("ALIBABA_CLOUD_VPC_ID")
	}

	if zoneType == privateZoneType && cfg.VPCID == "" {
		vpcID, err := meta.VPCID(ctx)
		if err != nil {
			return cfg, fmt.Errorf("failed to get VPC ID from Metadata Service: %w", err)
		}
		cfg.VPCID = vpcID
	}

	if cfg.RegionID == "" && cfg.AccessKeyID == "" && cfg.AccessKeySecret == "" {
		regionID, err := meta.RegionID(ctx)
		if err != nil {
			if !hasExplicitNonIMDSCredentials(cfg) {
				return cfg, fmt.Errorf("failed to get Region ID from Metadata Service: %w", err)
			}
			log.Debugf("Unable to get Region ID from Metadata Service, using default endpoint: %v", err)
		} else {
			cfg.RegionID = regionID
		}
	}

	return cfg, nil
}

// buildCredentialsProvider selects an explicit credential provider rather than
// delegating to alibaba-cloud-sdk-go's DefaultCredentialsProvider, which would
// silently fall back to the worker node's ECS RAM role if RRSA/OIDC fails.
func buildCredentialsProvider(cfg alibabaCloudConfig) (credentials.CredentialsProvider, error) {
	if cfg.AccessKeyID != "" || cfg.AccessKeySecret != "" {
		return buildStaticConfigCredentials(cfg)
	}

	envAccessKeyID := os.Getenv("ALIBABA_CLOUD_ACCESS_KEY_ID")
	envAccessKeySecret := os.Getenv("ALIBABA_CLOUD_ACCESS_KEY_SECRET")
	if envAccessKeyID != "" || envAccessKeySecret != "" {
		return buildEnvAKCredentials(cfg, envAccessKeyID, envAccessKeySecret)
	}

	if hasOIDCConfig(cfg) {
		return buildOIDCCredentials(cfg)
	}

	if os.Getenv("ALIBABA_CLOUD_CREDENTIALS_URI") != "" {
		uriProvider, err := credentials.NewURLCredentialsProviderBuilderBuilder().Build()
		if err != nil {
			return nil, fmt.Errorf("building Alibaba Cloud URI credentials provider: %w", err)
		}
		return uriProvider, nil
	}

	ecsProvider, err := credentials.NewECSRAMRoleCredentialsProviderBuilder().Build()
	if err != nil {
		return nil, fmt.Errorf("building Alibaba Cloud ECS RAM role credentials provider: %w", err)
	}
	return ecsProvider, nil
}

func buildStaticConfigCredentials(cfg alibabaCloudConfig) (credentials.CredentialsProvider, error) {
	if cfg.AccessKeyID == "" || cfg.AccessKeySecret == "" {
		return nil, errors.New("both accessKeyId and accessKeySecret must be provided in Alibaba Cloud config")
	}

	var base credentials.CredentialsProvider
	if cfg.SecurityToken != "" {
		base = credentials.NewStaticSTSCredentialsProvider(cfg.AccessKeyID, cfg.AccessKeySecret, cfg.SecurityToken)
	} else {
		base = credentials.NewStaticAKCredentialsProvider(cfg.AccessKeyID, cfg.AccessKeySecret)
	}

	if cfg.RoleARN != "" {
		return buildAssumeRoleCredentials(
			base,
			cfg.RoleARN,
			firstNonEmpty(cfg.RoleSessionName, os.Getenv("ALIBABA_CLOUD_ROLE_SESSION_NAME"), defaultRoleSessionName),
			firstNonEmpty(cfg.STSEndpoint, os.Getenv("ALIBABA_CLOUD_STS_ENDPOINT")),
		)
	}
	return base, nil
}

func buildEnvAKCredentials(cfg alibabaCloudConfig, accessKeyID, accessKeySecret string) (credentials.CredentialsProvider, error) {
	if accessKeyID == "" || accessKeySecret == "" {
		return nil, errors.New("both ALIBABA_CLOUD_ACCESS_KEY_ID and ALIBABA_CLOUD_ACCESS_KEY_SECRET must be set")
	}

	roleARN := firstNonEmpty(cfg.RoleARN, os.Getenv("ALIBABA_CLOUD_ROLE_ARN"))
	hasOIDCFields := firstNonEmpty(
		cfg.OIDCProviderARN,
		cfg.OIDCTokenFile,
		os.Getenv("ALIBABA_CLOUD_OIDC_PROVIDER_ARN"),
		os.Getenv("ALIBABA_CLOUD_OIDC_TOKEN_FILE"),
	) != ""

	if roleARN != "" && !hasOIDCFields {
		var base credentials.CredentialsProvider
		if securityToken := os.Getenv("ALIBABA_CLOUD_SECURITY_TOKEN"); securityToken != "" {
			base = credentials.NewStaticSTSCredentialsProvider(accessKeyID, accessKeySecret, securityToken)
		} else {
			base = credentials.NewStaticAKCredentialsProvider(accessKeyID, accessKeySecret)
		}
		return buildAssumeRoleCredentials(
			base,
			roleARN,
			firstNonEmpty(cfg.RoleSessionName, os.Getenv("ALIBABA_CLOUD_ROLE_SESSION_NAME"), defaultRoleSessionName),
			firstNonEmpty(cfg.STSEndpoint, os.Getenv("ALIBABA_CLOUD_STS_ENDPOINT")),
		)
	}

	return credentials.NewEnvironmentVariableCredentialsProvider(), nil
}

func buildOIDCCredentials(cfg alibabaCloudConfig) (credentials.CredentialsProvider, error) {
	roleARN := firstNonEmpty(cfg.RoleARN, os.Getenv("ALIBABA_CLOUD_ROLE_ARN"))
	oidcProviderARN := firstNonEmpty(cfg.OIDCProviderARN, os.Getenv("ALIBABA_CLOUD_OIDC_PROVIDER_ARN"))
	oidcTokenFile := firstNonEmpty(cfg.OIDCTokenFile, os.Getenv("ALIBABA_CLOUD_OIDC_TOKEN_FILE"))
	roleSessionName := firstNonEmpty(cfg.RoleSessionName, os.Getenv("ALIBABA_CLOUD_ROLE_SESSION_NAME"), defaultRoleSessionName)
	stsEndpoint := normalizeEndpointHost(firstNonEmpty(cfg.STSEndpoint, os.Getenv("ALIBABA_CLOUD_STS_ENDPOINT")))

	builder := credentials.NewOIDCCredentialsProviderBuilder().
		WithRoleArn(roleARN).
		WithOIDCProviderARN(oidcProviderARN).
		WithOIDCTokenFilePath(oidcTokenFile).
		WithRoleSessionName(roleSessionName)
	if stsEndpoint != "" {
		builder = builder.WithSTSEndpoint(stsEndpoint)
	}

	oidcProvider, err := builder.Build()
	if err != nil {
		return nil, fmt.Errorf("building Alibaba Cloud OIDC credentials provider: %w", err)
	}

	if _, err := os.Stat(oidcTokenFile); err != nil {
		return nil, fmt.Errorf("reading Alibaba Cloud OIDC token file %q: %w", oidcTokenFile, err)
	}
	return oidcProvider, nil
}

func buildAssumeRoleCredentials(pre credentials.CredentialsProvider, roleARN, roleSessionName, stsEndpoint string) (credentials.CredentialsProvider, error) {
	builder := credentials.NewRAMRoleARNCredentialsProviderBuilder().
		WithCredentialsProvider(pre).
		WithRoleArn(roleARN).
		WithRoleSessionName(roleSessionName)
	if host := normalizeEndpointHost(stsEndpoint); host != "" {
		builder = builder.WithStsEndpoint(host)
	}
	roleProvider, err := builder.Build()
	if err != nil {
		return nil, fmt.Errorf("building Alibaba Cloud RAM role ARN credentials provider: %w", err)
	}
	return roleProvider, nil
}

func hasEnvCredentials() bool {
	return firstNonEmpty(
		os.Getenv("ALIBABA_CLOUD_ACCESS_KEY_ID"),
		os.Getenv("ALIBABA_CLOUD_ACCESS_KEY_SECRET"),
		os.Getenv("ALIBABA_CLOUD_ROLE_ARN"),
		os.Getenv("ALIBABA_CLOUD_OIDC_PROVIDER_ARN"),
		os.Getenv("ALIBABA_CLOUD_OIDC_TOKEN_FILE"),
		os.Getenv("ALIBABA_CLOUD_CREDENTIALS_URI"),
		os.Getenv("ALIBABA_CLOUD_ECS_METADATA"),
	) != ""
}

func hasOIDCConfig(cfg alibabaCloudConfig) bool {
	return firstNonEmpty(
		cfg.RoleARN,
		cfg.OIDCProviderARN,
		cfg.OIDCTokenFile,
		os.Getenv("ALIBABA_CLOUD_ROLE_ARN"),
		os.Getenv("ALIBABA_CLOUD_OIDC_PROVIDER_ARN"),
		os.Getenv("ALIBABA_CLOUD_OIDC_TOKEN_FILE"),
	) != ""
}

func hasExplicitNonIMDSCredentials(cfg alibabaCloudConfig) bool {
	return cfg.AccessKeyID != "" ||
		cfg.AccessKeySecret != "" ||
		hasOIDCConfig(cfg) ||
		os.Getenv("ALIBABA_CLOUD_ACCESS_KEY_ID") != "" ||
		os.Getenv("ALIBABA_CLOUD_ACCESS_KEY_SECRET") != "" ||
		os.Getenv("ALIBABA_CLOUD_CREDENTIALS_URI") != ""
}

// normalizeEndpointHost strips an optional URL scheme and trailing slash because
// alibaba-cloud-sdk-go interpolates STS endpoints directly into "https://%s/?%s".
func normalizeEndpointHost(endpoint string) string {
	endpoint = strings.TrimSpace(endpoint)
	endpoint = strings.TrimPrefix(endpoint, "https://")
	endpoint = strings.TrimPrefix(endpoint, "http://")
	return strings.TrimRight(endpoint, "/")
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}
