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

package template

import (
	"errors"
	"testing"

	log "github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"

	"sigs.k8s.io/external-dns/endpoint"
	logtest "sigs.k8s.io/external-dns/internal/testutils/log"
)

type testObject struct {
	metav1.TypeMeta
	metav1.ObjectMeta
}

type hostnamesSpec struct {
	Hostnames []string `json:"hostnames"`
}

// hostnamesObject mimics a typed API object with JSON tag names that differ
// from Go exported field names (same shape as Gateway API HTTPRouteSpec).
type hostnamesObject struct {
	metav1.TypeMeta
	metav1.ObjectMeta
	Spec hostnamesSpec `json:"spec"`
}

func TestNewEngine(t *testing.T) {
	for _, tt := range []struct {
		name        string
		fqdn        []string
		target      []string
		fqdnTarget  []string
		errContains string
	}{
		{
			name:        "invalid fqdn template",
			fqdn:        []string{"{{.Name"},
			errContains: `--fqdn-template[0] "{{.Name"`,
		},
		{
			name: "empty fqdn template",
		},
		{
			name: "valid fqdn template",
			fqdn: []string{"{{.Name}}-{{.Namespace}}.ext-dns.test.com"},
		},
		{
			name: "valid fqdn template with multiple hosts",
			fqdn: []string{"{{.Name}}-{{.Namespace}}.ext-dns.test.com, {{.Name}}-{{.Namespace}}.ext-dna.test.com"},
		},
		{
			name: "replace template function",
			fqdn: []string{`{{"hello.world" | replace "." "-"}}.ext-dns.test.com`},
		},
		{
			name: "isIPv4 template function with valid IPv4",
			fqdn: []string{`{{if isIPv4 "192.168.1.1"}}valid{{else}}invalid{{end}}.ext-dns.test.com`},
		},
		{
			name: "isIPv4 template function with invalid IPv4",
			fqdn: []string{`{{if isIPv4 "not.an.ip.addr"}}valid{{else}}invalid{{end}}.ext-dns.test.com`},
		},
		{
			name: "isIPv6 template function with valid IPv6",
			fqdn: []string{`{{if isIPv6 "2001:db8::1"}}valid{{else}}invalid{{end}}.ext-dns.test.com`},
		},
		{
			name: "isIPv6 template function with invalid IPv6",
			fqdn: []string{`{{if isIPv6 "not:ipv6:addr"}}valid{{else}}invalid{{end}}.ext-dns.test.com`},
		},
		{
			name:        "invalid target template",
			target:      []string{"{{.Status.LoadBalancer.Ingress"},
			errContains: `--target-template[0] "{{.Status.LoadBalancer.Ingress"`,
		},
		{
			name:   "valid target template",
			target: []string{"{{.Name}}.targets.example.com"},
		},
		{
			name:        "invalid fqdn-target template",
			fqdnTarget:  []string{"{{.Name}}.example.com:{{.Status"},
			errContains: `--fqdn-target-template[0] "{{.Name}}.example.com:{{.Status"`,
		},
		{
			name:       "valid fqdn-target template",
			fqdnTarget: []string{"{{.Name}}.example.com:{{.Name}}.targets.example.com"},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, err := NewEngine(tt.fqdn, tt.target, tt.fqdnTarget, false)
			if tt.errContains != "" {
				require.ErrorContains(t, err, tt.errContains)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestTemplateEngineIsConfigured(t *testing.T) {
	empty, err := NewEngine(nil, nil, nil, false)
	require.NoError(t, err)
	assert.False(t, empty.IsConfigured())

	configured, err := NewEngine([]string{"{{ .Name }}.example.com"}, nil, nil, false)
	require.NoError(t, err)
	assert.True(t, configured.IsConfigured())
}

func TestEngineHasDNSNameTemplate(t *testing.T) {
	tests := []struct {
		name       string
		fqdn       []string
		target     []string
		fqdnTarget []string
		want       bool
	}{
		{name: "no templates"},
		{name: "FQDN template", fqdn: []string{"{{ .Name }}.example.com"}, want: true},
		{name: "target template only", target: []string{"{{ .Name }}.example.com"}},
		{name: "FQDN-target template", fqdnTarget: []string{"{{ .Name }}.example.com:{{ .Name }}.target.example.com"}, want: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e, err := NewEngine(tt.fqdn, tt.target, tt.fqdnTarget, false)
			require.NoError(t, err)
			assert.Equal(t, tt.want, e.HasDNSNameTemplate())
		})
	}
}

func TestEngine_Combining(t *testing.T) {
	t.Run("false when not set", func(t *testing.T) {
		e, err := NewEngine([]string{"{{ .Name }}.example.com"}, nil, nil, false)
		require.NoError(t, err)
		assert.False(t, e.Combining())
	})
	t.Run("true when set", func(t *testing.T) {
		e, err := NewEngine([]string{"{{ .Name }}.example.com"}, nil, nil, true)
		require.NoError(t, err)
		assert.True(t, e.Combining())
	})
}

func TestEngine_WithSource(t *testing.T) {
	obj := &testObject{Name: "svc", Namespace: "default"}

	t.Run("isSource matches the bound name case-insensitively", func(t *testing.T) {
		e, err := NewEngine([]string{`{{ if isSource "Service" }}yes{{ else }}no{{ end }}.example.com`}, nil, nil, false)
		require.NoError(t, err)
		scoped, err := e.WithSource("service")
		require.NoError(t, err)
		got, err := scoped.ExecFQDN(obj)
		require.NoError(t, err)
		assert.Equal(t, []string{"yes.example.com"}, got)
	})

	t.Run("isSource is false for a non-matching name", func(t *testing.T) {
		e, err := NewEngine([]string{`{{ if isSource "pod" }}yes{{ else }}no{{ end }}.example.com`}, nil, nil, false)
		require.NoError(t, err)
		scoped, err := e.WithSource("service")
		require.NoError(t, err)
		got, err := scoped.ExecFQDN(obj)
		require.NoError(t, err)
		assert.Equal(t, []string{"no.example.com"}, got)
	})

	t.Run("isSource is always false when Engine is never scoped", func(t *testing.T) {
		e, err := NewEngine([]string{`{{ if isSource "service" }}yes{{ else }}no{{ end }}.example.com`}, nil, nil, false)
		require.NoError(t, err)
		got, err := e.ExecFQDN(obj)
		require.NoError(t, err)
		assert.Equal(t, []string{"no.example.com"}, got)
	})

	t.Run("isSource with an unknown source name errors when scoped", func(t *testing.T) {
		e, err := NewEngine([]string{`{{ if isSource "servics" }}yes{{ else }}no{{ end }}.example.com`}, nil, nil, false)
		require.NoError(t, err)
		scoped, err := e.WithSource("service")
		require.NoError(t, err)
		_, err = scoped.ExecFQDN(obj)
		require.ErrorContains(t, err, `isSource: unknown source "servics"`)
	})

	t.Run("isSource with an unknown source name errors when never scoped", func(t *testing.T) {
		e, err := NewEngine([]string{`{{ if isSource "servics" }}yes{{ else }}no{{ end }}.example.com`}, nil, nil, false)
		require.NoError(t, err)
		_, err = e.ExecFQDN(obj)
		require.ErrorContains(t, err, `isSource: unknown source "servics"`)
	})

	t.Run("scoping one source does not affect another built from the same base Engine", func(t *testing.T) {
		base, err := NewEngine([]string{`{{ if isSource "service" }}yes{{ else }}no{{ end }}.example.com`}, nil, nil, false)
		require.NoError(t, err)

		serviceScoped, err := base.WithSource("service")
		require.NoError(t, err)
		podScoped, err := base.WithSource("pod")
		require.NoError(t, err)

		gotService, err := serviceScoped.ExecFQDN(obj)
		require.NoError(t, err)
		assert.Equal(t, []string{"yes.example.com"}, gotService)

		gotPod, err := podScoped.ExecFQDN(obj)
		require.NoError(t, err)
		assert.Equal(t, []string{"no.example.com"}, gotPod)

		// Re-check service after scoping pod, to guard against in-place mutation of a shared template.
		gotServiceAgain, err := serviceScoped.ExecFQDN(obj)
		require.NoError(t, err)
		assert.Equal(t, []string{"yes.example.com"}, gotServiceAgain)
	})

	t.Run("safe to call on an unconfigured Engine", func(t *testing.T) {
		e, err := NewEngine(nil, nil, nil, false)
		require.NoError(t, err)
		scoped, err := e.WithSource("service")
		require.NoError(t, err)
		assert.False(t, scoped.IsConfigured())
	})
}

func TestEngine_execTarget(t *testing.T) {
	obj := &testObject{Name: "svc", Namespace: "default"}

	t.Run("returns targets from template", func(t *testing.T) {
		e, err := NewEngine(nil, []string{"{{ .Name }}.target.example.com"}, nil, false)
		require.NoError(t, err)
		got, err := e.execTarget(obj)
		require.NoError(t, err)
		assert.Equal(t, []string{"svc.target.example.com"}, got)
	})
	t.Run("returns empty when target template is unset", func(t *testing.T) {
		e, err := NewEngine(nil, nil, nil, false)
		require.NoError(t, err)
		got, err := e.execTarget(obj)
		require.NoError(t, err)
		assert.Empty(t, got)
	})
	t.Run("propagates execution error", func(t *testing.T) {
		e, err := NewEngine(nil, []string{"{{index . 0}}"}, nil, false)
		require.NoError(t, err)
		_, err = e.execTarget(obj)
		require.Error(t, err)
	})
}

func TestEngine_execFQDNTarget(t *testing.T) {
	obj := &testObject{Name: "svc", Namespace: "default"}

	t.Run("returns fqdn:target pairs from template", func(t *testing.T) {
		e, err := NewEngine(nil, nil, []string{"{{ .Name }}.example.com:1.2.3.4"}, false)
		require.NoError(t, err)
		got, err := e.execFQDNTarget(obj)
		require.NoError(t, err)
		assert.Equal(t, []string{"svc.example.com:1.2.3.4"}, got)
	})
	t.Run("returns empty when fqdn-target template is unset", func(t *testing.T) {
		e, err := NewEngine(nil, nil, nil, false)
		require.NoError(t, err)
		got, err := e.execFQDNTarget(obj)
		require.NoError(t, err)
		assert.Empty(t, got)
	})
	t.Run("propagates execution error", func(t *testing.T) {
		e, err := NewEngine(nil, nil, []string{"{{index . 0}}"}, false)
		require.NoError(t, err)
		_, err = e.execFQDNTarget(obj)
		require.Error(t, err)
	})
}

func TestExecFQDN(t *testing.T) {
	tests := []struct {
		name    string
		tmpl    string
		obj     kubeObject
		want    []string
		wantErr bool
	}{
		{
			name: "simple template",
			tmpl: "{{ .Name }}.example.com, {{ .Namespace }}.example.org",
			obj: &testObject{
				Name:      "test",
				Namespace: "default",
			},
			want: []string{"default.example.org", "test.example.com"},
		},
		{
			name: "multiple hostnames",
			tmpl: "{{.Name}}.example.com, {{.Name}}.example.org",
			obj: &testObject{

				Name:      "test",
				Namespace: "default",
			},
			want: []string{"test.example.com", "test.example.org"},
		},
		{
			name: "trim spaces",
			tmpl: "  {{ trim .Name}}.example.com. ",
			obj: &testObject{
				Name: " test ",
			},
			want: []string{"test.example.com"},
		},
		{
			name: "trim prefix",
			tmpl: `{{ trimPrefix .Name "the-" }}.example.com`,
			obj: &testObject{
				Name:      "the-test",
				Namespace: "default",
			},
			want: []string{"test.example.com"},
		},
		{
			name: "trim suffix",
			tmpl: `{{ trimSuffix .Name "-v2" }}.example.com`,
			obj: &testObject{
				Name:      "test-v2",
				Namespace: "default",
			},
			want: []string{"test.example.com"},
		},
		{
			name: "replace dash",
			tmpl: `{{ replace "-" "." .Name }}.example.com`,
			obj: &testObject{
				Name:      "test-v2",
				Namespace: "default",
			},
			want: []string{"test.v2.example.com"},
		},
		{
			name: "annotations and labels",
			tmpl: "{{.Labels.environment }}.example.com, {{ index .ObjectMeta.Annotations \"alb.ingress.kubernetes.io/scheme\" }}.{{ .Labels.environment }}.{{ index .ObjectMeta.Annotations \"dns.company.com/zone\" }}",
			obj: &testObject{
				Name:      "test",
				Namespace: "default",
				Annotations: map[string]string{
					"external-dns.kubernetes.io/hostname": "test.example.com, test.example.org",
					"kubernetes.io/role/internal-elb":     "true",
					"alb.ingress.kubernetes.io/scheme":    "internal",
					"dns.company.com/zone":                "company.org",
				},
				Labels: map[string]string{
					"environment": "production",
					"app":         "myapp",
					"tier":        "backend",
					"role":        "worker",
					"version":     "1",
				},
			},
			want: []string{"internal.production.company.org", "production.example.com"},
		},
		{
			name: "labels to lowercase",
			tmpl: "{{ toLower .Labels.department }}.example.org",
			obj: &testObject{
				Name:      "test",
				Namespace: "default",
				Labels: map[string]string{
					"department": "FINANCE",
					"app":        "myapp",
				},
			},
			want: []string{"finance.example.org"},
		},
		{
			name: "generate multiple hostnames with if condition",
			tmpl: "{{ if contains (index .ObjectMeta.Annotations \"external-dns.kubernetes.io/hostname\") \"example.com\" }}{{ toLower .Labels.hostoverride }}{{end}}",
			obj: &testObject{
				Name:      "test",
				Namespace: "default",
				Labels: map[string]string{
					"hostoverride": "abrakadabra.google.com",
					"app":          "myapp",
				},
				Annotations: map[string]string{
					"external-dns.kubernetes.io/hostname": "test.example.com",
				},
			},
			want: []string{"abrakadabra.google.com"},
		},
		{
			name: "ignore empty template output",
			tmpl: "{{ if eq .Name \"other\" }}{{ .Name }}.example.com{{ end }}",
			obj: &testObject{
				Name: "test",
			},
			want: []string{},
		},
		{
			name: "ignore trailing comma output",
			tmpl: "{{ .Name }}.example.com,",
			obj: &testObject{
				Name: "test",
			},
			want: []string{"test.example.com"},
		},
		{
			name: "contains label with empty value",
			tmpl: `{{if hasKey .Labels "service.kubernetes.io/headless"}}{{ .Name }}.example.com,{{end}}`,
			obj: &testObject{
				Name: "test",
				Labels: map[string]string{
					"service.kubernetes.io/headless": "",
				},
			},
			want: []string{"test.example.com"},
		},
		{
			name: "result only contains unique values",
			tmpl: `{{ .Name }}.example.com,{{ .Name }}.example.com,{{ .Name }}.example.com`,
			obj: &testObject{
				Name: "test",
				Labels: map[string]string{
					"service.kubernetes.io/headless": "",
				},
			},
			want: []string{"test.example.com"},
		},
		{
			name: "dns entries in labels",
			tmpl: `
{{ if hasKey .Labels "records" }}{{ range $entry := (index .Labels "records" | fromJson) }}{{ index $entry "dns" }},{{ end }}{{ end }}`,
			obj: &testObject{
				Name: "test",
				Labels: map[string]string{
					"records": `
[{"dns":"entry1.internal.tld","target":"10.10.10.10"},{"dns":"entry2.example.tld","target":"my.cluster.local"}]`,
				},
			},
			want: []string{"entry1.internal.tld", "entry2.example.tld"},
		},
		{
			name: "configmap with multiple entries",
			tmpl: `{{ range $entry := (index .Data "entries" | fromJson) }}{{ index $entry "dns" }},{{ end }}`,
			obj: &corev1.ConfigMap{
				Name: "test-configmap",
				Data: map[string]string{
					"entries": `
[{"dns":"entry1.internal.tld","target":"10.10.10.10"},{"dns":"entry2.example.tld","target":"my.cluster.local"}]`,
				},
			},
			want: []string{"entry1.internal.tld", "entry2.example.tld"},
		},
		{
			name: "rancher publicEndpoints annotation",
			tmpl: `
{{ range $entry := (index .Annotations "field.cattle.io/publicEndpoints" | fromJson) }}{{ index $entry "hostname" }},{{ end }}`,
			obj: &testObject{
				Name: "test",
				Annotations: map[string]string{
					"field.cattle.io/publicEndpoints": `
							[{"addresses":[""],"port":80,"protocol":"HTTP",
								"serviceName":"development:keycloak-ha-service",
								"ingressName":"development:keycloak-ha-ingress",
								"hostname":"keycloak.snip.com","allNodes":false
							}]`,
				},
			},
			want: []string{"keycloak.snip.com"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			engine, err := NewEngine([]string{tt.tmpl}, nil, nil, false)
			require.NoError(t, err)

			got, err := engine.ExecFQDN(tt.obj)
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestExecFQDNNilObject(t *testing.T) {
	engine, err := NewEngine([]string{"{{ toLower .Labels.department }}.example.org"}, nil, nil, false)
	require.NoError(t, err)
	_, err = engine.ExecFQDN(nil)
	require.Error(t, err)
}

// A shared --fqdn-template using JSON-style Spec keys must succeed on typed objects too.
func TestExecFQDNJSONFieldNamesOnTypedObject(t *testing.T) {
	tmpl := `{{ range .Spec.hostnames }}{{ . }},{{ end }}`
	engine, err := NewEngine([]string{tmpl}, nil, nil, false)
	require.NoError(t, err)

	typed := &hostnamesObject{
		Name:      "route",
		Namespace: "default",
		Spec: hostnamesSpec{
			Hostnames: []string{"a.example.com", "b.example.com"},
		},
	}
	got, err := engine.ExecFQDN(typed)
	require.NoError(t, err)
	assert.Equal(t, []string{"a.example.com", "b.example.com"}, got)

	empty := &hostnamesObject{
		Name:      "route",
		Namespace: "default",
	}
	got, err = engine.ExecFQDN(empty)
	require.NoError(t, err)
	assert.Empty(t, got)

	unstructuredObj := &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "gateway.networking.k8s.io/v1",
			"kind":       "HTTPRoute",
			"metadata": map[string]any{
				"name":      "route",
				"namespace": "default",
			},
			"spec": map[string]any{
				"hostnames": []any{"a.example.com", "b.example.com"},
			},
		},
	}
	got, err = engine.ExecFQDN(unstructuredObj)
	require.NoError(t, err)
	assert.Equal(t, []string{"a.example.com", "b.example.com"}, got)
}

func TestExecFQDNJSONFieldNamesKeepsNameAccess(t *testing.T) {
	// After a JSON-name retry, promoted Name must still work for templates
	// that mix metav1 fields with JSON keys under Spec.
	tmpl := `{{ .Name }}.{{ range .Spec.hostnames }}{{ . }}{{ end }}`
	engine, err := NewEngine([]string{tmpl}, nil, nil, false)
	require.NoError(t, err)

	obj := &hostnamesObject{
		Name:      "route",
		Namespace: "default",
		Spec: hostnamesSpec{
			Hostnames: []string{"example.com"},
		},
	}
	got, err := engine.ExecFQDN(obj)
	require.NoError(t, err)
	assert.Equal(t, []string{"route.example.com"}, got)
}

func TestExecFQDNPopulatesEmptyKind(t *testing.T) {
	// Test that Kind is populated when initially empty (simulates informer behavior)
	engine, err := NewEngine([]string{"{{ .Kind }}.{{ .Name }}.example.com"}, nil, nil, false)
	require.NoError(t, err)

	// Create object with empty TypeMeta (Kind == "")
	obj := &testObject{
		Name:      "test",
		Namespace: "default",
	}

	// Kind should be empty initially
	assert.Empty(t, obj.GetObjectKind().GroupVersionKind().Kind)

	got, err := engine.ExecFQDN(obj)
	require.NoError(t, err)

	// Kind should now be populated via reflection
	assert.Equal(t, "testObject", obj.GetObjectKind().GroupVersionKind().Kind)
	assert.Equal(t, []string{"testObject.test.example.com"}, got)
}

func TestExecFQDNPreservesExistingKind(t *testing.T) {
	// Test that existing Kind is not overwritten
	engine, err := NewEngine([]string{"{{ .Kind }}.{{ .Name }}.example.com"}, nil, nil, false)
	require.NoError(t, err)

	obj := &testObject{
		Kind:       "CustomKind",
		APIVersion: "v1",
		Name:       "test",
		Namespace:  "default",
	}

	got, err := engine.ExecFQDN(obj)
	require.NoError(t, err)

	// Kind should remain unchanged
	assert.Equal(t, "CustomKind", obj.GetObjectKind().GroupVersionKind().Kind)
	assert.Equal(t, []string{"CustomKind.test.example.com"}, got)
}

func TestExecFQDNExecutionError(t *testing.T) {
	engine, err := NewEngine([]string{"{{ call .Name }}"}, nil, nil, false)
	require.NoError(t, err)

	obj := &metav1.PartialObjectMetadata{
		Kind:      "TestKind",
		Name:      "test-name",
		Namespace: "default",
	}

	_, err = engine.ExecFQDN(obj)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to apply template on TestKind default/test-name")
}

func TestCombineWithEndpoints(t *testing.T) {
	configured, err := NewEngine([]string{"{{.Name}}"}, nil, nil, false)
	require.NoError(t, err)
	configuredCombine, err := NewEngine([]string{"{{.Name}}"}, nil, nil, true)
	require.NoError(t, err)
	unconfigured, err := NewEngine(nil, nil, nil, false)
	require.NoError(t, err)

	annotationEndpoints := []*endpoint.Endpoint{
		endpoint.NewEndpoint("annotation.example.com", endpoint.RecordTypeA, "1.2.3.4"),
	}
	templatedEndpoints := []*endpoint.Endpoint{
		endpoint.NewEndpoint("template.example.com", endpoint.RecordTypeA, "5.6.7.8"),
	}

	successTemplateFunc := func() ([]*endpoint.Endpoint, error) {
		return templatedEndpoints, nil
	}
	errorTemplateFunc := func() ([]*endpoint.Endpoint, error) {
		return nil, errors.New("template error")
	}

	tests := []struct {
		name         string
		endpoints    []*endpoint.Endpoint
		engine       Engine
		templateFunc func() ([]*endpoint.Endpoint, error)
		want         []*endpoint.Endpoint
		wantErr      bool
	}{
		{
			name:         "unconfigured engine returns original endpoints",
			endpoints:    annotationEndpoints,
			engine:       unconfigured,
			templateFunc: successTemplateFunc,
			want:         annotationEndpoints,
		},
		{
			name:         "combine=false with existing endpoints returns original",
			endpoints:    annotationEndpoints,
			engine:       configured,
			templateFunc: successTemplateFunc,
			want:         annotationEndpoints,
		},
		{
			name:         "combine=false with empty endpoints returns templated",
			endpoints:    []*endpoint.Endpoint{},
			engine:       configured,
			templateFunc: successTemplateFunc,
			want:         templatedEndpoints,
		},
		{
			name:         "combine=true appends templated to existing",
			endpoints:    annotationEndpoints,
			engine:       configuredCombine,
			templateFunc: successTemplateFunc,
			want:         append(annotationEndpoints, templatedEndpoints...),
		},
		{
			name:         "combine=true with empty endpoints returns templated",
			endpoints:    []*endpoint.Endpoint{},
			engine:       configuredCombine,
			templateFunc: successTemplateFunc,
			want:         templatedEndpoints,
		},
		{
			name:         "template error is propagated",
			endpoints:    []*endpoint.Endpoint{},
			engine:       configured,
			templateFunc: errorTemplateFunc,
			want:         nil,
			wantErr:      true,
		},
		{
			name:         "nil endpoints with combine=false returns templated",
			endpoints:    nil,
			engine:       configured,
			templateFunc: successTemplateFunc,
			want:         templatedEndpoints,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := tt.engine.combineWithEndpoints(
				tt.endpoints,
				tt.templateFunc,
			)
			if tt.wantErr {
				require.Error(t, err)
				require.ErrorContains(t, err, "failed to get endpoints from template")
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestApply(t *testing.T) {
	const resourceTarget = "10.0.0.1"
	svc := &corev1.Service{
		Name: "svc", Namespace: "ns",
	}
	existingEndpoints := []*endpoint.Endpoint{
		endpoint.NewEndpoint("annotation.example.com", endpoint.RecordTypeA, "1.2.3.4"),
	}

	tests := []struct {
		name               string
		fqdnTemplate       string
		targetTemplate     string
		fqdnTargetTemplate string
		combine            bool
		existing           []*endpoint.Endpoint
		wantBuildCalled    bool
		wantBuildTargets   []string
		want               []*endpoint.Endpoint
		wantErr            string
	}{
		{
			name:               "fqdn-target template routes each pair through build",
			fqdnTargetTemplate: "{{.Name}}.example.com:1.2.3.4",
			wantBuildCalled:    true,
			wantBuildTargets:   []string{"1.2.3.4"},
			want: []*endpoint.Endpoint{
				endpoint.NewEndpoint("svc.example.com", endpoint.RecordTypeA, "1.2.3.4"),
			},
		},
		{
			name:             "target template output is passed to build",
			fqdnTemplate:     "{{.Name}}.example.com",
			targetTemplate:   "lb.example.com",
			wantBuildCalled:  true,
			wantBuildTargets: []string{"lb.example.com"},
			want: []*endpoint.Endpoint{
				endpoint.NewEndpoint("svc.example.com", endpoint.RecordTypeCNAME, "lb.example.com"),
			},
		},
		{
			name:             "without target template build receives resource targets",
			fqdnTemplate:     "{{.Name}}.example.com",
			wantBuildCalled:  true,
			wantBuildTargets: []string{resourceTarget},
			want: []*endpoint.Endpoint{
				endpoint.NewEndpoint("svc.example.com", endpoint.RecordTypeA, resourceTarget),
			},
		},
		{
			name:           "target template alone has no hostnames so build is not called",
			targetTemplate: "lb.example.com",
			existing:       existingEndpoints,
			want:           existingEndpoints,
		},
		{
			name:         "existing endpoints without combine skip the template passes",
			fqdnTemplate: "{{.Name}}.example.com",
			existing:     existingEndpoints,
			want:         existingEndpoints,
		},
		{
			name:               "combine appends fqdn-target and fqdn template endpoints",
			fqdnTemplate:       "{{.Name}}.tmpl.example.com",
			targetTemplate:     "lb.example.com",
			fqdnTargetTemplate: "{{.Name}}.pair.example.com:5.6.7.8",
			combine:            true,
			existing:           existingEndpoints,
			wantBuildCalled:    true,
			wantBuildTargets:   []string{"lb.example.com"},
			want: []*endpoint.Endpoint{
				endpoint.NewEndpoint("annotation.example.com", endpoint.RecordTypeA, "1.2.3.4"),
				endpoint.NewEndpoint("svc.pair.example.com", endpoint.RecordTypeA, "5.6.7.8"),
				endpoint.NewEndpoint("svc.tmpl.example.com", endpoint.RecordTypeCNAME, "lb.example.com"),
			},
		},
		{
			name:           "target template execution error is propagated",
			fqdnTemplate:   "{{.Name}}.example.com",
			targetTemplate: "{{ .Spec.address }}",
			wantErr:        "can't evaluate field address",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			engine, err := NewEngine([]string{tt.fqdnTemplate}, []string{tt.targetTemplate}, []string{tt.fqdnTargetTemplate}, tt.combine)
			require.NoError(t, err)

			buildCalled := false
			var buildTargets []string
			build := func(hostnames, targets []string) ([]*endpoint.Endpoint, error) {
				buildCalled = true
				buildTargets = targets
				return endpoint.EndpointsForHostsAndTargets(hostnames, targets), nil
			}

			got, err := engine.Apply(tt.existing, svc,
				WithResourceTargets([]string{resourceTarget}),
				WithEndpointBuilder(build),
			)
			assert.Equal(t, tt.wantBuildCalled, buildCalled)
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				assert.Empty(t, got)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.wantBuildTargets, buildTargets)
			assert.Equal(t, tt.want, got)
		})
	}
}

// WithAnnotationTargets wins over --target-template unless --combine-fqdn-annotation
// is set, matching the hostname-annotation precedence governed by the same flag.
func TestApplyAnnotationTargetsPrecedence(t *testing.T) {
	svc := &corev1.Service{Name: "svc", Namespace: "ns"}
	for _, tt := range []struct {
		title       string
		combine     bool
		wantTargets []string
	}{
		{title: "annotation wins without combine", combine: false, wantTargets: []string{"1.2.3.4"}},
		{title: "template wins with combine", combine: true, wantTargets: []string{"lb.example.com"}},
	} {
		t.Run(tt.title, func(t *testing.T) {
			engine, err := NewEngine([]string{"{{.Name}}.example.com"}, []string{"lb.example.com"}, nil, tt.combine)
			require.NoError(t, err)

			var gotTargets []string
			build := func(hostnames, targets []string) ([]*endpoint.Endpoint, error) {
				gotTargets = append([]string(nil), targets...)
				return endpoint.EndpointsForHostsAndTargets(hostnames, targets), nil
			}

			_, err = engine.Apply(nil, svc,
				WithAnnotationTargets([]string{"1.2.3.4"}),
				WithEndpointBuilder(build),
			)
			require.NoError(t, err)
			assert.Equal(t, tt.wantTargets, gotTargets)
		})
	}
}

// Pairs run through the configured builder once each so source metadata (TTL,
// set-identifier, provider-specific, resource label) lands on pair records too.
func TestApplyPairsInvokeBuilderPerPair(t *testing.T) {
	svc := &corev1.Service{Name: "svc", Namespace: "ns"}
	engine, err := NewEngine(nil, nil, []string{"{{.Name}}-a.example.com:1.2.3.4,{{.Name}}-b.example.com:5.6.7.8"}, false)
	require.NoError(t, err)

	var calls [][2][]string
	build := func(hostnames, targets []string) ([]*endpoint.Endpoint, error) {
		calls = append(calls, [2][]string{append([]string(nil), hostnames...), append([]string(nil), targets...)})
		eps := endpoint.EndpointsForHostsAndTargets(hostnames, targets)
		for _, ep := range eps {
			ep.RecordTTL = 300
			ep.WithLabel(endpoint.ResourceLabelKey, "service/ns/svc")
		}
		return eps, nil
	}

	got, err := engine.Apply(nil, svc, WithEndpointBuilder(build))
	require.NoError(t, err)

	assert.Equal(t, [][2][]string{
		{{"svc-a.example.com"}, {"1.2.3.4"}},
		{{"svc-b.example.com"}, {"5.6.7.8"}},
	}, calls)
	require.Len(t, got, 2)
	for _, ep := range got {
		assert.Equal(t, endpoint.TTL(300), ep.RecordTTL)
		assert.Equal(t, "service/ns/svc", ep.Labels[endpoint.ResourceLabelKey])
	}
}

func TestNewEngine_DebugLogging(t *testing.T) {
	fqdn := []string{"{{.Name}}.example.com"}
	target := []string{"{{.Name}}.targets.example.com"}
	fqdnTarget := []string{"{{.Name}}.example.com:{{.Name}}.targets.example.com"}

	t.Run("logs templates at debug level", func(t *testing.T) {
		hook := logtest.LogsUnderTestWithLogLevel(log.DebugLevel, t)
		_, err := NewEngine(fqdn, target, fqdnTarget, false)
		require.NoError(t, err)
		logtest.TestHelperLogContainsWithLogLevel("--fqdn-template: {{.Name}}.example.com", log.DebugLevel, hook, t)
		logtest.TestHelperLogContainsWithLogLevel("--target-template: {{.Name}}.targets.example.com", log.DebugLevel, hook, t)
		logtest.TestHelperLogContainsWithLogLevel("--fqdn-target-template: {{.Name}}.example.com:{{.Name}}.targets.example.com", log.DebugLevel, hook, t)
	})

	t.Run("does not log templates below debug level", func(t *testing.T) {
		hook := logtest.LogsUnderTestWithLogLevel(log.InfoLevel, t)
		_, err := NewEngine(fqdn, target, fqdnTarget, false)
		require.NoError(t, err)
		logtest.TestHelperLogNotContains("--fqdn-template:", hook, t)
		logtest.TestHelperLogNotContains("--target-template:", hook, t)
		logtest.TestHelperLogNotContains("--fqdn-target-template:", hook, t)
	})
}

func TestValidateTemplates(t *testing.T) {
	for _, tt := range []struct {
		name        string
		templates   []string
		flagName    string
		errContains string
	}{
		{
			name:      "nil slice is valid",
			templates: nil,
			flagName:  "--fqdn-template",
		},
		{
			name:      "empty strings skipped",
			templates: []string{"", "  "},
			flagName:  "--fqdn-template",
		},
		{
			name:      "valid single template",
			templates: []string{"{{.Name}}.example.com"},
			flagName:  "--fqdn-template",
		},
		{
			name:      "valid multiple templates",
			templates: []string{"{{.Name}}.a.com", "{{.Name}}.b.com"},
			flagName:  "--fqdn-template",
		},
		{
			name:        "syntax error in first template reported with index",
			templates:   []string{"{{.Name"},
			flagName:    "--fqdn-template",
			errContains: `--fqdn-template[0] "{{.Name"`,
		},
		{
			name:        "syntax error in second template reported with index",
			templates:   []string{"{{.Name}}.a.com", "{{.Name"},
			flagName:    "--fqdn-template",
			errContains: `--fqdn-template[1] "{{.Name"`,
		},
		{
			name: "duplicate define block conflict detected",
			templates: []string{
				`{{ define "foo" }}bar{{ end }}{{ template "foo" }}`,
				`{{ define "foo" }}foobar{{ end }}{{ template "foo" }}`,
			},
			flagName:    "--fqdn-template",
			errContains: `--fqdn-template[1]`,
		},
		{
			name:      "duplicate template strings are silently skipped",
			templates: []string{"{{.Name}}.a.com", "{{.Name}}.a.com"},
			flagName:  "--fqdn-template",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			err := validateTemplates(tt.templates, tt.flagName)
			if tt.errContains != "" {
				require.Error(t, err)
				require.ErrorContains(t, err, tt.errContains)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func (t *testObject) DeepCopyObject() runtime.Object {
	return &testObject{
		TypeMeta:   t.TypeMeta,
		ObjectMeta: *t.ObjectMeta.DeepCopy(),
	}
}

func (h *hostnamesObject) DeepCopyObject() runtime.Object {
	c := *h
	c.ObjectMeta = *h.ObjectMeta.DeepCopy()
	if h.Spec.Hostnames != nil {
		c.Spec.Hostnames = append([]string(nil), h.Spec.Hostnames...)
	}
	return &c
}

// TestExecFQDNFailsClosedOnUnknownField guards the unstructured retry
// against text/template's default missingkey mode, which renders a missing
// map key as "<no value>" instead of erroring.
func TestExecFQDNFailsClosedOnUnknownField(t *testing.T) {
	svc := &corev1.Service{
		Name: "svc", Namespace: "ns",
	}

	t.Run("fqdn template", func(t *testing.T) {
		engine, err := NewEngine([]string{"{{ .Spec.hostname }}.example.com"}, nil, nil, false)
		require.NoError(t, err)

		got, err := engine.ExecFQDN(svc)

		require.Error(t, err, "unknown field must not render as %q", "<no value>")
		assert.Contains(t, err.Error(), "can't evaluate field hostname")
		assert.Empty(t, got)
	})

	t.Run("target template", func(t *testing.T) {
		// Same hole on --target-template: the endpoint would otherwise get
		// "<no value>" as its target, which SuitableType classifies as a CNAME.
		engine, err := NewEngine([]string{"{{ .Name }}.example.com"}, []string{"{{ .Spec.address }}"}, nil, false)
		require.NoError(t, err)

		eps, err := engine.Apply(nil, svc)

		require.Error(t, err)
		assert.Contains(t, err.Error(), "can't evaluate field address")
		assert.Empty(t, eps)
	})

	t.Run("fqdn-target template", func(t *testing.T) {
		// endpointsFromFQDNTargetTemplate skips pairs with an empty host or
		// target, but "<no value>" is non-empty, so that guard cannot catch this.
		engine, err := NewEngine(nil, nil, []string{"{{ .Name }}.example.com:{{ .Spec.address }}"}, false)
		require.NoError(t, err)

		eps, err := engine.Apply(nil, svc)

		require.Error(t, err)
		assert.Contains(t, err.Error(), "can't evaluate field address")
		assert.Empty(t, eps)
	})
}

func TestExecUnstructured(t *testing.T) {
	content := map[string]any{"status": map[string]any{
		"addresses": []any{map[string]any{"value": "1.2.3.4"}, map[string]any{"value": " lb.example.com. "}, map[string]any{"value": "1.2.3.4"}},
	}}

	got, err := ExecUnstructured(`{{ range .status.addresses }}{{ .value }},{{ end }}`, content)
	require.NoError(t, err)
	assert.Equal(t, []string{"1.2.3.4", "lb.example.com"}, got)

	_, err = ExecUnstructured(`{{ .status.hostname }}`, content)
	require.ErrorContains(t, err, `map has no entry for key "hostname"`)

	got, err = ExecUnstructured(`{{ with index .status "hostname" }}{{ . }}{{ end }}`, content)
	require.NoError(t, err)
	assert.Empty(t, got)

	_, err = ExecUnstructured(`{{ .status`, content)
	require.Error(t, err)
}
