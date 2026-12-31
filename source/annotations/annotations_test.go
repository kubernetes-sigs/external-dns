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
	"testing"

	log "github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	logtest "sigs.k8s.io/external-dns/internal/testutils/log"
)

func TestSetAnnotationPrefix(t *testing.T) {
	t.Cleanup(func() { SetAnnotationPrefix(DefaultAnnotationPrefix) })

	// Test custom prefix
	customPrefix := "custom.io/"
	SetAnnotationPrefix(customPrefix)

	assert.Equal(t, customPrefix, AnnotationKeyPrefix)
	assert.Equal(t, "custom.io/hostname", HostnameKey)
	assert.Equal(t, "custom.io/internal-hostname", InternalHostnameKey)
	assert.Equal(t, "custom.io/ttl", TtlKey)
	assert.Equal(t, "custom.io/target", TargetKey)
	assert.Equal(t, "custom.io/controller", ControllerKey)
	assert.Equal(t, "custom.io/aws-", AWSPrefix)
	assert.Equal(t, "custom.io/coredns-", CoreDNSPrefix)
	assert.Equal(t, "custom.io/scw-", SCWPrefix)
	assert.Equal(t, "custom.io/webhook-", WebhookPrefix)
	assert.Equal(t, "custom.io/cloudflare-", CloudflarePrefix)
	assert.Equal(t, "custom.io/set-identifier", SetIdentifierKey)
	assert.Equal(t, "custom.io/alias", AliasKey)
	assert.Equal(t, "custom.io/access", AccessKey)
	assert.Equal(t, "custom.io/endpoints-type", EndpointsTypeKey)
	assert.Equal(t, "custom.io/ingress", Ingress)
	assert.Equal(t, "custom.io/ingress-hostname-source", IngressHostnameSourceKey)

	// ControllerValue should remain constant
	assert.Equal(t, "dns-controller", ControllerValue)
}

func TestDefaultAnnotationPrefix(t *testing.T) {
	t.Cleanup(func() { SetAnnotationPrefix(DefaultAnnotationPrefix) })
	SetAnnotationPrefix(DefaultAnnotationPrefix)
	assert.Equal(t, DefaultAnnotationPrefix, AnnotationKeyPrefix)
	assert.Equal(t, DefaultAnnotationPrefix+"hostname", HostnameKey)
	assert.Equal(t, DefaultAnnotationPrefix+"internal-hostname", InternalHostnameKey)
	assert.Equal(t, DefaultAnnotationPrefix+"ttl", TtlKey)
	assert.Equal(t, DefaultAnnotationPrefix+"controller", ControllerKey)
}

func TestSetAnnotationPrefixMultipleTimes(t *testing.T) {
	t.Cleanup(func() { SetAnnotationPrefix(DefaultAnnotationPrefix) })

	// Set first custom prefix
	SetAnnotationPrefix("first.io/")
	assert.Equal(t, "first.io/", AnnotationKeyPrefix)
	assert.Equal(t, "first.io/hostname", HostnameKey)

	// Set second custom prefix
	SetAnnotationPrefix("second.io/")
	assert.Equal(t, "second.io/", AnnotationKeyPrefix)
	assert.Equal(t, "second.io/hostname", HostnameKey)

	// Restore to default
	SetAnnotationPrefix(DefaultAnnotationPrefix)
	assert.Equal(t, DefaultAnnotationPrefix, AnnotationKeyPrefix)
	assert.Equal(t, DefaultAnnotationPrefix+"hostname", HostnameKey)
}

func TestSetLegacyAnnotationPrefix(t *testing.T) {
	t.Cleanup(func() { SetLegacyAnnotationPrefix("") })

	anns := map[string]string{LegacyAnnotationPrefix + "hostname": "example.org"}

	t.Run("disabled by default", func(t *testing.T) {
		assert.False(t, ResolveLegacyAnnotations("Service", "default", "svc", anns))
		assert.Equal(t, map[string]string{LegacyAnnotationPrefix + "hostname": "example.org"}, anns)
	})

	t.Run("a legacy prefix equal to the configured prefix disables resolution", func(t *testing.T) {
		// A key under the configured prefix would be deleted and re-inserted (and reported as a change)
		// if the guard were missing, so it has to be in the fixture for this test to prove anything.
		anns := map[string]string{LegacyAnnotationPrefix + "hostname": "example.org", HostnameKey: "configured.example.org"}
		SetLegacyAnnotationPrefix(AnnotationKeyPrefix)
		assert.False(t, LegacyAnnotationPrefixEnabled())
		assert.False(t, ResolveLegacyAnnotations("Service", "default", "svc", anns))
		assert.Equal(t, map[string]string{LegacyAnnotationPrefix + "hostname": "example.org", HostnameKey: "configured.example.org"}, anns)
	})

	t.Run("a configured prefix starting with the legacy prefix disables resolution", func(t *testing.T) {
		SetAnnotationPrefix(LegacyAnnotationPrefix + "v2-")
		t.Cleanup(func() { SetAnnotationPrefix(DefaultAnnotationPrefix) })

		SetLegacyAnnotationPrefix(LegacyAnnotationPrefix)
		assert.False(t, ResolveLegacyAnnotations("Service", "default", "svc", anns))
		assert.Equal(t, map[string]string{LegacyAnnotationPrefix + "hostname": "example.org"}, anns)
	})
}

func TestResolveLegacyAnnotations(t *testing.T) {
	SetLegacyAnnotationPrefix(LegacyAnnotationPrefix)
	t.Cleanup(func() { SetLegacyAnnotationPrefix("") })

	for _, tc := range []struct {
		name        string
		annotations map[string]string
		expected    map[string]string
		resolved    bool
		warning     string
	}{
		{
			name: "nil annotations",
		},
		{
			name:        "no legacy annotations",
			annotations: map[string]string{HostnameKey: "example.org", "description": "kept"},
			expected:    map[string]string{HostnameKey: "example.org", "description": "kept"},
		},
		{
			name:        "legacy annotation is copied to the configured prefix and kept",
			annotations: map[string]string{LegacyAnnotationPrefix + "hostname": "example.org"},
			expected:    map[string]string{LegacyAnnotationPrefix + "hostname": "example.org", HostnameKey: "example.org"},
			resolved:    true,
		},
		{
			name: "every legacy annotation is copied, other annotations are untouched",
			annotations: map[string]string{
				LegacyAnnotationPrefix + "hostname": "example.org",
				LegacyAnnotationPrefix + "ttl":      "60",
				TargetKey:                           "1.2.3.4",
				"description":                       "kept",
			},
			expected: map[string]string{
				LegacyAnnotationPrefix + "hostname": "example.org",
				LegacyAnnotationPrefix + "ttl":      "60",
				HostnameKey:                         "example.org",
				TtlKey:                              "60",
				TargetKey:                           "1.2.3.4",
				"description":                       "kept",
			},
			resolved: true,
		},
		{
			name: "same value under both prefixes is not a conflict and nothing changes",
			annotations: map[string]string{
				LegacyAnnotationPrefix + "hostname": "example.org",
				HostnameKey:                         "example.org",
			},
			expected: map[string]string{LegacyAnnotationPrefix + "hostname": "example.org", HostnameKey: "example.org"},
		},
		{
			name: "the configured prefix wins on conflict and the conflict is logged",
			annotations: map[string]string{
				LegacyAnnotationPrefix + "hostname": "legacy.example.org",
				HostnameKey:                         "example.org",
			},
			expected: map[string]string{LegacyAnnotationPrefix + "hostname": "legacy.example.org", HostnameKey: "example.org"},
			warning:  `Ingress default/web: ignoring annotation external-dns.alpha.kubernetes.io/hostname="legacy.example.org" because external-dns.kubernetes.io/hostname="example.org" is set`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hook := logtest.LogsUnderTestWithLogLevel(log.WarnLevel, t)

			assert.Equal(t, tc.resolved, ResolveLegacyAnnotations("Ingress", "default", "web", tc.annotations))
			assert.Equal(t, tc.expected, tc.annotations)
			// Informers run the transformer on every delta, so a second pass must be a no-op.
			assert.False(t, ResolveLegacyAnnotations("Ingress", "default", "web", tc.annotations))
			assert.Equal(t, tc.expected, tc.annotations)
			if tc.warning != "" {
				logtest.TestHelperLogContains(tc.warning, hook, t)
			} else {
				assert.Empty(t, hook.AllEntries())
			}
		})
	}
}

func TestWarnIgnoredLegacyAnnotations(t *testing.T) {
	legacy := map[string]string{LegacyAnnotationPrefix + "hostname": "example.org"}
	const msg = "--enable-legacy-annotation-prefix"
	warnedIgnoredLegacy.Clear()

	t.Run("warns once per object", func(t *testing.T) {
		hook := logtest.LogsUnderTestWithLogLevel(log.WarnLevel, t)
		WarnIgnoredLegacyAnnotations("Ingress", "default", "warn-once", "uid-once", legacy)
		WarnIgnoredLegacyAnnotations("Ingress", "default", "warn-once", "uid-once", legacy)
		require.Len(t, hook.AllEntries(), 1)
		assert.Contains(t, hook.LastEntry().Message, "Ingress default/warn-once")
		assert.Contains(t, hook.LastEntry().Message, msg)
	})

	t.Run("warns for each object and again when recreated", func(t *testing.T) {
		hook := logtest.LogsUnderTestWithLogLevel(log.WarnLevel, t)
		WarnIgnoredLegacyAnnotations("Ingress", "default", "first", "uid-first", legacy)
		WarnIgnoredLegacyAnnotations("Ingress", "default", "second", "uid-second", legacy)
		WarnIgnoredLegacyAnnotations("Ingress", "default", "first", "uid-first", legacy)
		WarnIgnoredLegacyAnnotations("Ingress", "default", "first", "uid-first-recreated", legacy)
		require.Len(t, hook.AllEntries(), 3)
		assert.Contains(t, hook.AllEntries()[0].Message, "Ingress default/first")
		assert.Contains(t, hook.AllEntries()[1].Message, "Ingress default/second")
		assert.Contains(t, hook.AllEntries()[2].Message, "Ingress default/first")
	})

	t.Run("same kind and name in different groups warn separately", func(t *testing.T) {
		hook := logtest.LogsUnderTestWithLogLevel(log.WarnLevel, t)
		WarnIgnoredLegacyAnnotations("Gateway", "default", "gw", "uid-gateway-api", legacy)
		WarnIgnoredLegacyAnnotations("Gateway", "default", "gw", "uid-istio", legacy)
		WarnIgnoredLegacyAnnotations("Gateway", "default", "gw", "uid-gateway-api", legacy)
		WarnIgnoredLegacyAnnotations("Gateway", "default", "gw", "uid-istio", legacy)
		require.Len(t, hook.AllEntries(), 2)
	})

	t.Run("cluster-scoped objects have no namespace separator", func(t *testing.T) {
		hook := logtest.LogsUnderTestWithLogLevel(log.WarnLevel, t)
		WarnIgnoredLegacyAnnotations("Node", "", "my-node", "uid-node", legacy)
		require.Len(t, hook.AllEntries(), 1)
		assert.Contains(t, hook.LastEntry().Message, "Node my-node:")
	})

	t.Run("silent without legacy annotations", func(t *testing.T) {
		hook := logtest.LogsUnderTestWithLogLevel(log.WarnLevel, t)
		WarnIgnoredLegacyAnnotations("Ingress", "default", "configured", "uid-1", map[string]string{HostnameKey: "example.org"})
		assert.Empty(t, hook.AllEntries())
	})

	t.Run("silent when the configured prefix is the legacy one", func(t *testing.T) {
		SetAnnotationPrefix(LegacyAnnotationPrefix)
		t.Cleanup(func() { SetAnnotationPrefix(DefaultAnnotationPrefix) })
		hook := logtest.LogsUnderTestWithLogLevel(log.WarnLevel, t)
		WarnIgnoredLegacyAnnotations("Ingress", "default", "legacy-configured", "uid-1", legacy)
		assert.Empty(t, hook.AllEntries())
	})

	t.Run("silent when the legacy prefix is enabled", func(t *testing.T) {
		SetLegacyAnnotationPrefix(LegacyAnnotationPrefix)
		t.Cleanup(func() { SetLegacyAnnotationPrefix("") })
		hook := logtest.LogsUnderTestWithLogLevel(log.WarnLevel, t)
		WarnIgnoredLegacyAnnotations("Ingress", "default", "legacy-enabled", "uid-1", legacy)
		assert.Empty(t, hook.AllEntries())
	})
}
