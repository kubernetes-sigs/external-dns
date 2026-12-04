/*
Copyright 2021 The Kubernetes Authors.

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

package source

import (
	"context"
	"maps"
	"testing"
	"time"

	log "github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	kubefake "k8s.io/client-go/kubernetes/fake"
	v1 "sigs.k8s.io/gateway-api/apis/v1"
	gatewayfake "sigs.k8s.io/gateway-api/pkg/client/clientset/versioned/fake"

	"sigs.k8s.io/external-dns/internal/testutils"

	"sigs.k8s.io/external-dns/endpoint"
	logtest "sigs.k8s.io/external-dns/internal/testutils/log"
	"sigs.k8s.io/external-dns/source/annotations"
	"sigs.k8s.io/external-dns/source/config"
	templatetest "sigs.k8s.io/external-dns/source/template/testutil"
	"sigs.k8s.io/external-dns/source/types"
)

type gwParentRefOption func(*v1.ParentReference)

func mustGetLabelSelector(s string) labels.Selector {
	v, err := annotations.ParseFilter(s)
	if err != nil {
		panic(err)
	}
	return v
}

func gatewayStatus(ips ...string) v1.GatewayStatus {
	typ := v1.IPAddressType
	addrs := make([]v1.GatewayStatusAddress, len(ips))
	for i, ip := range ips {
		addrs[i] = v1.GatewayStatusAddress{Type: &typ, Value: ip}
	}
	return v1.GatewayStatus{Addresses: addrs}
}

func httpRouteStatus(refs ...v1.ParentReference) v1.HTTPRouteStatus {
	return v1.HTTPRouteStatus{RouteStatus: gwRouteStatus(refs...)}
}

func gwRouteStatus(refs ...v1.ParentReference) v1.RouteStatus {
	var v v1.RouteStatus
	for _, ref := range refs {
		v.Parents = append(v.Parents, v1.RouteParentStatus{
			ParentRef: ref,
			Conditions: []metav1.Condition{
				{
					Type:   string(v1.RouteConditionAccepted),
					Status: metav1.ConditionTrue,
				},
			},
		})
	}
	return v
}

func omWithGeneration(meta metav1.ObjectMeta, generation int64) metav1.ObjectMeta {
	meta.Generation = generation
	return meta
}

func rsWithoutAccepted(routeStatus v1.HTTPRouteStatus) v1.HTTPRouteStatus {
	for _, parent := range routeStatus.Parents {
		for j := range parent.Conditions {
			cond := &parent.Conditions[j]
			if cond.Type == string(v1.RouteConditionAccepted) {
				cond.Type = "NotAccepted" // fake type to test for having no accepted condition
			}
		}
	}

	return routeStatus
}

func gwParentRef(namespace, name string, options ...gwParentRefOption) v1.ParentReference {
	group := v1.Group("gateway.networking.k8s.io")
	kind := v1.Kind("Gateway")
	ref := v1.ParentReference{
		Group:     &group,
		Kind:      &kind,
		Name:      v1.ObjectName(name),
		Namespace: (*v1.Namespace)(&namespace),
	}
	for _, opt := range options {
		opt(&ref)
	}
	return ref
}

func withSectionName(name v1.SectionName) gwParentRefOption {
	return func(ref *v1.ParentReference) { ref.SectionName = &name }
}

func withPortNumber(port v1.PortNumber) gwParentRefOption {
	return func(ref *v1.ParentReference) { ref.Port = &port }
}

func withGroup(group v1.Group) gwParentRefOption {
	return func(ref *v1.ParentReference) { ref.Group = &group }
}

func gwRouteParentStatus(ref v1.ParentReference, observedGeneration int64) v1.RouteParentStatus {
	return v1.RouteParentStatus{
		ParentRef: ref,
		Conditions: []metav1.Condition{
			// Put another condition first, so Accepted must be looked up by type.
			{Type: string(v1.RouteConditionResolvedRefs), Status: metav1.ConditionTrue},
			{Type: string(v1.RouteConditionAccepted), Status: metav1.ConditionTrue, ObservedGeneration: observedGeneration},
		},
	}
}

func withControllerName(rps v1.RouteParentStatus, name v1.GatewayController) v1.RouteParentStatus {
	rps.ControllerName = name
	return rps
}

func httpListeners(names ...v1.SectionName) []v1.Listener {
	listeners := make([]v1.Listener, 0, len(names))
	for _, name := range names {
		listeners = append(listeners, v1.Listener{
			Name:     name,
			Protocol: v1.HTTPProtocolType,
			Hostname: new(v1.Hostname(string(name) + ".example.internal")),
		})
	}
	return listeners
}

func newTestEndpoint(dnsName string, targets ...string) *endpoint.Endpoint {
	return newTestEndpointWithTTL(dnsName, endpoint.RecordTypeA, 0, targets...)
}

func newTestEndpointWithTTL(dnsName, recordType string, ttl int64, targets ...string) *endpoint.Endpoint {
	return &endpoint.Endpoint{
		DNSName:    dnsName,
		Targets:    append([]string(nil), targets...), // clone targets
		RecordType: recordType,
		RecordTTL:  endpoint.TTL(ttl),
	}
}

func TestGatewayHTTPRouteSourceEndpoints(t *testing.T) {
	fromAll := v1.NamespacesFromAll
	fromSame := v1.NamespacesFromSame
	fromSelector := v1.NamespacesFromSelector
	allowAllNamespaces := &v1.AllowedRoutes{
		Namespaces: &v1.RouteNamespaces{
			From: &fromAll,
		},
	}
	coreGroup := v1.Group("")
	allowCoreGroupHTTPRoute := &v1.AllowedRoutes{
		Namespaces: &v1.RouteNamespaces{From: &fromAll},
		// The core API group holds no HTTPRoute, so this listener accepts none.
		Kinds: []v1.RouteGroupKind{{Group: &coreGroup, Kind: "HTTPRoute"}},
	}
	allowOmittedGroupHTTPRoute := &v1.AllowedRoutes{
		Namespaces: &v1.RouteNamespaces{From: &fromAll},
		Kinds:      []v1.RouteGroupKind{{Kind: "HTTPRoute"}},
	}
	objectMeta := func(namespace, name string) metav1.ObjectMeta {
		return metav1.ObjectMeta{
			Name:      name,
			Namespace: namespace,
		}
	}
	namespaces := func(names ...string) []*corev1.Namespace {
		v := make([]*corev1.Namespace, len(names))
		for i, name := range names {
			v[i] = &corev1.Namespace{ObjectMeta: objectMeta("", name)}
		}
		return v
	}
	hostnames := func(names ...v1.Hostname) []v1.Hostname { return names }

	tests := []struct {
		title           string
		config          *config.Config
		namespaces      []*corev1.Namespace
		gateways        []*v1.Gateway
		routes          []*v1.HTTPRoute
		endpoints       []*endpoint.Endpoint
		logExpectations []string
	}{
		{
			title: "GatewayName",
			config: &config.Config{
				GatewayName: "gateway-name",
			},
			namespaces: namespaces("gateway-namespace", "route-namespace"),
			gateways: []*v1.Gateway{
				{
					ObjectMeta: objectMeta("gateway-namespace", "gateway-name"),
					Spec: v1.GatewaySpec{
						Listeners: []v1.Listener{{
							Protocol:      v1.HTTPProtocolType,
							AllowedRoutes: allowAllNamespaces,
						}},
					},
					Status: gatewayStatus("1.2.3.4"),
				},
				{
					ObjectMeta: objectMeta("gateway-namespace", "not-gateway-name"),
					Spec: v1.GatewaySpec{
						Listeners: []v1.Listener{{
							Protocol:      v1.HTTPProtocolType,
							AllowedRoutes: allowAllNamespaces,
						}},
					},
					Status: gatewayStatus("2.3.4.5"),
				},
			},
			routes: []*v1.HTTPRoute{{
				Name:      "test",
				Namespace: "route-namespace",
				UID:       "httproute-uid",
				Spec: v1.HTTPRouteSpec{
					Hostnames: hostnames("test.example.internal"),
					CommonRouteSpec: v1.CommonRouteSpec{
						ParentRefs: []v1.ParentReference{
							gwParentRef("gateway-namespace", "gateway-name"),
							gwParentRef("gateway-namespace", "not-gateway-name"),
						},
					},
				},
				Status: httpRouteStatus( // The route is attached to both gateways.
					gwParentRef("gateway-namespace", "gateway-name"),
					gwParentRef("gateway-namespace", "not-gateway-name"),
				),
			}},
			endpoints: []*endpoint.Endpoint{
				newTestEndpoint("test.example.internal", "1.2.3.4").
					WithRefObject(testutils.RefSource(string(types.GatewayHttpRoute))),
			},
			logExpectations: []string{
				"Gateway gateway-namespace/not-gateway-name does not match gateway-name route-namespace/test",
			},
		},
		{
			title:      "HostnameWithImplementationSpecificAddress",
			config:     &config.Config{},
			namespaces: namespaces("default"),
			gateways: []*v1.Gateway{{
				ObjectMeta: objectMeta("default", "test"),
				Spec: v1.GatewaySpec{
					Listeners: []v1.Listener{{Protocol: v1.HTTPProtocolType}},
				},
				Status: v1.GatewayStatus{Addresses: []v1.GatewayStatusAddress{
					{Type: new(v1.HostnameAddressType), Value: "alb-123.example.com"},
					{Type: new(v1.AddressType("alb.gateway.k8s.alibaba/LoadBalancerID")), Value: "alb-123"},
				}},
			}},
			routes: []*v1.HTTPRoute{{
				ObjectMeta: objectMeta("default", "test"),
				Spec: v1.HTTPRouteSpec{
					Hostnames: hostnames("test.example.internal"),
					CommonRouteSpec: v1.CommonRouteSpec{
						ParentRefs: []v1.ParentReference{
							gwParentRef("default", "test"),
						},
					},
				},
				Status: httpRouteStatus(gwParentRef("default", "test")),
			}},
			endpoints: []*endpoint.Endpoint{
				newTestEndpointWithTTL("test.example.internal", endpoint.RecordTypeCNAME, 0, "alb-123.example.com"),
			},
			logExpectations: []string{
				`Skipping Gateway default/test address "alb-123" of type alb.gateway.k8s.alibaba/LoadBalancerID`,
			},
		},
		{
			title:      "UntypedIPAddress",
			config:     &config.Config{},
			namespaces: namespaces("default"),
			gateways: []*v1.Gateway{{
				ObjectMeta: objectMeta("default", "test"),
				Spec: v1.GatewaySpec{
					Listeners: []v1.Listener{{Protocol: v1.HTTPProtocolType}},
				},
				Status: v1.GatewayStatus{Addresses: []v1.GatewayStatusAddress{
					{Value: "1.2.3.4"},
				}},
			}},
			routes: []*v1.HTTPRoute{{
				ObjectMeta: objectMeta("default", "test"),
				Spec: v1.HTTPRouteSpec{
					Hostnames: hostnames("test.example.internal"),
					CommonRouteSpec: v1.CommonRouteSpec{
						ParentRefs: []v1.ParentReference{
							gwParentRef("default", "test"),
						},
					},
				},
				Status: httpRouteStatus(gwParentRef("default", "test")),
			}},
			endpoints: []*endpoint.Endpoint{
				newTestEndpoint("test.example.internal", "1.2.3.4"),
			},
		},
		{
			title:      "OnlyImplementationSpecificAddress",
			config:     &config.Config{},
			namespaces: namespaces("default"),
			gateways: []*v1.Gateway{{
				ObjectMeta: objectMeta("default", "test"),
				Spec: v1.GatewaySpec{
					Listeners: []v1.Listener{{Protocol: v1.HTTPProtocolType}},
				},
				Status: v1.GatewayStatus{Addresses: []v1.GatewayStatusAddress{
					{Type: new(v1.AddressType("alb.gateway.k8s.alibaba/LoadBalancerID")), Value: "alb-123"},
				}},
			}},
			routes: []*v1.HTTPRoute{{
				ObjectMeta: objectMeta("default", "test"),
				Spec: v1.HTTPRouteSpec{
					Hostnames: hostnames("test.example.internal"),
					CommonRouteSpec: v1.CommonRouteSpec{
						ParentRefs: []v1.ParentReference{
							gwParentRef("default", "test"),
						},
					},
				},
				Status: httpRouteStatus(gwParentRef("default", "test")),
			}},
			endpoints: []*endpoint.Endpoint{},
			logExpectations: []string{
				`Skipping Gateway default/test address "alb-123" of type alb.gateway.k8s.alibaba/LoadBalancerID`,
			},
		},
		{
			title: "GatewayNameNoneAccepted",
			config: &config.Config{
				GatewayName: "gateway-name",
			},
			namespaces: namespaces("gateway-namespace", "route-namespace"),
			gateways: []*v1.Gateway{
				{
					ObjectMeta: omWithGeneration(objectMeta("gateway-namespace", "gateway-name"), 2),
					Spec: v1.GatewaySpec{
						Listeners: []v1.Listener{{
							Protocol:      v1.HTTPProtocolType,
							AllowedRoutes: allowAllNamespaces,
						}},
					},
					Status: gatewayStatus("1.2.3.4"),
				},
			},
			routes: []*v1.HTTPRoute{{
				ObjectMeta: omWithGeneration(objectMeta("route-namespace", "old-test"), 5),
				Spec: v1.HTTPRouteSpec{
					Hostnames: hostnames("test.example.internal"),
					CommonRouteSpec: v1.CommonRouteSpec{
						ParentRefs: []v1.ParentReference{
							gwParentRef("gateway-namespace", "gateway-name"),
						},
					},
				},
				Status: rsWithoutAccepted(httpRouteStatus(gwParentRef("gateway-namespace", "gateway-name"))),
			}},
			endpoints: []*endpoint.Endpoint{},
			logExpectations: []string{
				"Gateway gateway-namespace/gateway-name has not accepted the current generation HTTPRoute route-namespace/old-test",
			},
		},
		{
			title: "GatewayNamespace",
			config: &config.Config{
				GatewayNamespace: "gateway-namespace",
			},
			namespaces: namespaces("gateway-namespace", "not-gateway-namespace", "route-namespace"),
			gateways: []*v1.Gateway{
				{
					ObjectMeta: objectMeta("gateway-namespace", "test"),
					Spec: v1.GatewaySpec{
						Listeners: []v1.Listener{{
							Protocol:      v1.HTTPProtocolType,
							AllowedRoutes: allowAllNamespaces,
						}},
					},
					Status: gatewayStatus("1.2.3.4"),
				},
				{
					ObjectMeta: objectMeta("not-gateway-namespace", "test"),
					Spec: v1.GatewaySpec{
						Listeners: []v1.Listener{{Protocol: v1.HTTPProtocolType}},
					},
					Status: gatewayStatus("2.3.4.5"),
				},
			},
			routes: []*v1.HTTPRoute{{
				ObjectMeta: objectMeta("route-namespace", "test"),
				Spec: v1.HTTPRouteSpec{
					Hostnames: hostnames("test.example.internal"),
					CommonRouteSpec: v1.CommonRouteSpec{
						ParentRefs: []v1.ParentReference{
							gwParentRef("gateway-namespace", "test"),
							gwParentRef("not-gateway-namespace", "test"),
						},
					},
				},
				Status: httpRouteStatus( // The route is attached to both gateways.
					gwParentRef("gateway-namespace", "test"),
					gwParentRef("not-gateway-namespace", "test"),
				),
			}},
			endpoints: []*endpoint.Endpoint{
				newTestEndpoint("test.example.internal", "1.2.3.4"),
			},
		},
		{
			title: "RouteNamespace",
			config: &config.Config{
				Namespaces: []string{"route-namespace"},
			},
			namespaces: namespaces("gateway-namespace", "route-namespace", "not-route-namespace"),
			gateways: []*v1.Gateway{{
				ObjectMeta: objectMeta("gateway-namespace", "test"),
				Spec: v1.GatewaySpec{
					Listeners: []v1.Listener{{
						Protocol:      v1.HTTPProtocolType,
						AllowedRoutes: allowAllNamespaces,
					}},
				},
				Status: gatewayStatus("1.2.3.4"),
			}},
			routes: []*v1.HTTPRoute{
				{
					ObjectMeta: objectMeta("route-namespace", "test"),
					Spec: v1.HTTPRouteSpec{
						Hostnames: hostnames("route-namespace.example.internal"),
						CommonRouteSpec: v1.CommonRouteSpec{
							ParentRefs: []v1.ParentReference{
								gwParentRef("gateway-namespace", "test"),
							},
						},
					},
					Status: httpRouteStatus(gwParentRef("gateway-namespace", "test")),
				},
				{
					ObjectMeta: objectMeta("not-route-namespace", "test"),
					Spec: v1.HTTPRouteSpec{
						Hostnames: hostnames("not-route-namespace.example.internal"),
					},
					Status: httpRouteStatus(gwParentRef("gateway-namespace", "test")),
				},
			},
			endpoints: []*endpoint.Endpoint{
				newTestEndpoint("route-namespace.example.internal", "1.2.3.4"),
			},
		},
		{
			title: "GatewayLabelFilter",
			config: &config.Config{
				GatewayLabelFilter: "foo=bar",
			},
			namespaces: namespaces("default"),
			gateways: []*v1.Gateway{
				{
					Name:      "labels-match",
					Namespace: "default",
					Labels:    map[string]string{"foo": "bar"},
					Spec: v1.GatewaySpec{
						Listeners: []v1.Listener{{Protocol: v1.HTTPProtocolType}},
					},
					Status: gatewayStatus("1.2.3.4"),
				},
				{
					Name:      "labels-dont-match",
					Namespace: "default",
					Labels:    map[string]string{"foo": "qux"},
					Spec: v1.GatewaySpec{
						Listeners: []v1.Listener{{Protocol: v1.HTTPProtocolType}},
					},
					Status: gatewayStatus("2.3.4.5"),
				},
			},
			routes: []*v1.HTTPRoute{{
				ObjectMeta: objectMeta("default", "test"),
				Spec: v1.HTTPRouteSpec{
					Hostnames: hostnames("test.example.internal"),
					CommonRouteSpec: v1.CommonRouteSpec{
						ParentRefs: []v1.ParentReference{
							gwParentRef("default", "labels-match"),
							gwParentRef("default", "labels-dont-match"),
						},
					},
				},
				Status: httpRouteStatus( // The route is attached to both gateways.
					gwParentRef("default", "labels-match"),
					gwParentRef("default", "labels-dont-match"),
				),
			}},
			endpoints: []*endpoint.Endpoint{
				newTestEndpoint("test.example.internal", "1.2.3.4"),
			},
		},
		{
			title: "RouteLabelFilter",
			config: &config.Config{
				LabelFilter: mustGetLabelSelector("foo=bar"),
			},
			namespaces: namespaces("default"),
			gateways: []*v1.Gateway{{
				ObjectMeta: objectMeta("default", "test"),
				Spec: v1.GatewaySpec{
					Listeners: []v1.Listener{{Protocol: v1.HTTPProtocolType}},
				},
				Status: gatewayStatus("1.2.3.4"),
			}},
			routes: []*v1.HTTPRoute{
				{
					Name:      "labels-match",
					Namespace: "default",
					Labels:    map[string]string{"foo": "bar"},
					Spec: v1.HTTPRouteSpec{
						Hostnames: hostnames("labels-match.example.internal"),
						CommonRouteSpec: v1.CommonRouteSpec{
							ParentRefs: []v1.ParentReference{
								gwParentRef("default", "test"),
							},
						},
					},
					Status: httpRouteStatus(gwParentRef("default", "test")),
				},
				{
					Name:      "labels-dont-match",
					Namespace: "default",
					Labels:    map[string]string{"foo": "qux"},
					Spec: v1.HTTPRouteSpec{
						Hostnames: hostnames("labels-dont-match.example.internal"),
						CommonRouteSpec: v1.CommonRouteSpec{
							ParentRefs: []v1.ParentReference{
								gwParentRef("default", "test"),
							},
						},
					},
					Status: httpRouteStatus(gwParentRef("default", "test")),
				},
			},
			endpoints: []*endpoint.Endpoint{
				newTestEndpoint("labels-match.example.internal", "1.2.3.4"),
			},
		},
		{
			title: "RouteAnnotationFilter",
			config: &config.Config{
				AnnotationFilter: parseAnnotationFilterOrNil("foo=bar"),
			},
			namespaces: namespaces("default"),
			gateways: []*v1.Gateway{{
				ObjectMeta: objectMeta("default", "test"),
				Spec: v1.GatewaySpec{
					Listeners: []v1.Listener{{Protocol: v1.HTTPProtocolType}},
				},
				Status: gatewayStatus("1.2.3.4"),
			}},
			routes: []*v1.HTTPRoute{
				{
					Name:        "annotations-match",
					Namespace:   "default",
					Annotations: map[string]string{"foo": "bar"},
					Spec: v1.HTTPRouteSpec{
						Hostnames: hostnames("annotations-match.example.internal"),
						CommonRouteSpec: v1.CommonRouteSpec{
							ParentRefs: []v1.ParentReference{
								gwParentRef("default", "test"),
							},
						},
					},
					Status: httpRouteStatus(gwParentRef("default", "test")),
				},
				{
					Name:        "annotations-dont-match",
					Namespace:   "default",
					Annotations: map[string]string{"foo": "qux"},
					Spec: v1.HTTPRouteSpec{
						Hostnames: hostnames("annotations-dont-match.example.internal"),
						CommonRouteSpec: v1.CommonRouteSpec{
							ParentRefs: []v1.ParentReference{
								gwParentRef("default", "test"),
							},
						},
					},
					Status: httpRouteStatus(gwParentRef("default", "test")),
				},
			},
			endpoints: []*endpoint.Endpoint{
				newTestEndpoint("annotations-match.example.internal", "1.2.3.4"),
			},
		},
		{
			title:      "SkipControllerAnnotation",
			config:     &config.Config{},
			namespaces: namespaces("default"),
			gateways: []*v1.Gateway{{
				ObjectMeta: objectMeta("default", "test"),
				Spec: v1.GatewaySpec{
					Listeners: []v1.Listener{{Protocol: v1.HTTPProtocolType}},
				},
				Status: gatewayStatus("1.2.3.4"),
			}},
			routes: []*v1.HTTPRoute{{
				Name:      "api",
				Namespace: "default",
				Annotations: map[string]string{
					annotations.ControllerKey: "something-else",
				},
				Spec: v1.HTTPRouteSpec{
					CommonRouteSpec: v1.CommonRouteSpec{
						ParentRefs: []v1.ParentReference{
							gwParentRef("default", "test"),
						},
					},
					Hostnames: hostnames("api.example.internal"),
				},
				Status: httpRouteStatus(gwParentRef("default", "test")),
			}},
			endpoints: nil,
		},
		{
			title:      "MultipleGateways",
			config:     &config.Config{},
			namespaces: namespaces("default"),
			gateways: []*v1.Gateway{
				{
					ObjectMeta: objectMeta("default", "one"),
					Spec: v1.GatewaySpec{
						Listeners: []v1.Listener{{Protocol: v1.HTTPProtocolType}},
					},
					Status: gatewayStatus("1.2.3.4"),
				},
				{
					ObjectMeta: objectMeta("default", "two"),
					Spec: v1.GatewaySpec{
						Listeners: []v1.Listener{{Protocol: v1.HTTPProtocolType}},
					},
					Status: gatewayStatus("2.3.4.5"),
				},
			},
			routes: []*v1.HTTPRoute{{
				ObjectMeta: objectMeta("default", "test"),
				Spec: v1.HTTPRouteSpec{
					Hostnames: hostnames("test.example.internal"),
					CommonRouteSpec: v1.CommonRouteSpec{
						ParentRefs: []v1.ParentReference{
							gwParentRef("default", "one"),
							gwParentRef("default", "two"),
						},
					},
				},
				Status: httpRouteStatus(
					gwParentRef("default", "one"),
					gwParentRef("default", "two"),
				),
			}},
			endpoints: []*endpoint.Endpoint{
				newTestEndpoint("test.example.internal", "1.2.3.4", "2.3.4.5"),
			},
		},
		{
			title:      "MultipleListeners",
			config:     &config.Config{},
			namespaces: namespaces("default"),
			gateways: []*v1.Gateway{{
				ObjectMeta: objectMeta("default", "one"),
				Spec: v1.GatewaySpec{
					Listeners: []v1.Listener{
						{
							Name:     "foo",
							Protocol: v1.HTTPProtocolType,
							Hostname: new(v1.Hostname("foo.example.internal")),
						},
						{
							Name:     "bar",
							Protocol: v1.HTTPProtocolType,
							Hostname: new(v1.Hostname("bar.example.internal")),
						},
					},
				},
				Status: gatewayStatus("1.2.3.4"),
			}},
			routes: []*v1.HTTPRoute{{
				ObjectMeta: objectMeta("default", "test"),
				Spec: v1.HTTPRouteSpec{
					Hostnames: hostnames("*.example.internal"),
					CommonRouteSpec: v1.CommonRouteSpec{
						ParentRefs: []v1.ParentReference{
							gwParentRef("default", "one"),
						},
					},
				},
				Status: httpRouteStatus(
					gwParentRef("default", "one"),
				),
			}},
			endpoints: []*endpoint.Endpoint{
				newTestEndpoint("foo.example.internal", "1.2.3.4"),
				newTestEndpoint("bar.example.internal", "1.2.3.4"),
			},
		},
		{
			title:      "SectionNameMatch",
			config:     &config.Config{},
			namespaces: namespaces("default"),
			gateways: []*v1.Gateway{{
				ObjectMeta: objectMeta("default", "test"),
				Spec: v1.GatewaySpec{
					Listeners: []v1.Listener{
						{
							Name:     "foo",
							Protocol: v1.HTTPProtocolType,
							Hostname: new(v1.Hostname("foo.example.internal")),
						},
						{
							Name:     "bar",
							Protocol: v1.HTTPProtocolType,
							Hostname: new(v1.Hostname("bar.example.internal")),
						},
					},
				},
				Status: gatewayStatus("1.2.3.4"),
			}},
			routes: []*v1.HTTPRoute{{
				ObjectMeta: objectMeta("default", "test"),
				Spec: v1.HTTPRouteSpec{
					Hostnames: hostnames("*.example.internal"),
					CommonRouteSpec: v1.CommonRouteSpec{
						ParentRefs: []v1.ParentReference{
							gwParentRef("default", "test", withSectionName("foo")),
						},
					},
				},
				Status: httpRouteStatus(
					gwParentRef("default", "test", withSectionName("foo")),
				),
			}},
			endpoints: []*endpoint.Endpoint{
				newTestEndpoint("foo.example.internal", "1.2.3.4"),
			},
		},
		{
			// The Route moved from foo to bar and the controller kept the foo entry.
			title:      "SectionNameChangedWithStaleParentStatus",
			config:     &config.Config{},
			namespaces: namespaces("default"),
			gateways: []*v1.Gateway{{
				ObjectMeta: objectMeta("default", "test"),
				Spec:       v1.GatewaySpec{Listeners: httpListeners("foo", "bar")},
				Status:     gatewayStatus("1.2.3.4"),
			}},
			routes: []*v1.HTTPRoute{{
				ObjectMeta: omWithGeneration(objectMeta("default", "test"), 2),
				Spec: v1.HTTPRouteSpec{
					Hostnames: hostnames("*.example.internal"),
					CommonRouteSpec: v1.CommonRouteSpec{
						ParentRefs: []v1.ParentReference{
							gwParentRef("default", "test", withSectionName("bar")),
						},
					},
				},
				Status: v1.HTTPRouteStatus{RouteStatus: v1.RouteStatus{Parents: []v1.RouteParentStatus{
					gwRouteParentStatus(gwParentRef("default", "test", withSectionName("foo")), 1),
					gwRouteParentStatus(gwParentRef("default", "test", withSectionName("bar")), 2),
				}}},
			}},
			endpoints: []*endpoint.Endpoint{
				newTestEndpoint("bar.example.internal", "1.2.3.4"),
			},
			logExpectations: []string{
				`Gateway default/test section "foo" port 0 is superseded for HTTPRoute default/test`,
			},
		},
		{
			// An unrelated edit bumps the generation, so foo is published again until the controller catches up.
			title:      "SupersededStatusReturnsWhileAnUnrelatedUpdateIsPending",
			config:     &config.Config{},
			namespaces: namespaces("default"),
			gateways: []*v1.Gateway{{
				ObjectMeta: objectMeta("default", "test"),
				Spec:       v1.GatewaySpec{Listeners: httpListeners("foo", "bar")},
				Status:     gatewayStatus("1.2.3.4"),
			}},
			routes: []*v1.HTTPRoute{{
				ObjectMeta: omWithGeneration(objectMeta("default", "test"), 3),
				Spec: v1.HTTPRouteSpec{
					Hostnames: hostnames("*.example.internal"),
					CommonRouteSpec: v1.CommonRouteSpec{
						ParentRefs: []v1.ParentReference{
							gwParentRef("default", "test", withSectionName("bar")),
						},
					},
				},
				Status: v1.HTTPRouteStatus{RouteStatus: v1.RouteStatus{Parents: []v1.RouteParentStatus{
					gwRouteParentStatus(gwParentRef("default", "test", withSectionName("foo")), 1),
					gwRouteParentStatus(gwParentRef("default", "test", withSectionName("bar")), 2),
				}}},
			}},
			endpoints: []*endpoint.Endpoint{
				newTestEndpoint("bar.example.internal", "1.2.3.4"),
				newTestEndpoint("foo.example.internal", "1.2.3.4"),
			},
		},
		{
			// Two controllers confirm one selector each, and together they retire the old entry.
			title:      "SelectorsConfirmedByDifferentControllersRetireSupersededStatus",
			config:     &config.Config{},
			namespaces: namespaces("default"),
			gateways: []*v1.Gateway{{
				ObjectMeta: objectMeta("default", "test"),
				Spec:       v1.GatewaySpec{Listeners: httpListeners("stable", "extra", "old")},
				Status:     gatewayStatus("1.2.3.4"),
			}},
			routes: []*v1.HTTPRoute{{
				ObjectMeta: omWithGeneration(objectMeta("default", "test"), 2),
				Spec: v1.HTTPRouteSpec{
					Hostnames: hostnames("*.example.internal"),
					CommonRouteSpec: v1.CommonRouteSpec{
						ParentRefs: []v1.ParentReference{
							gwParentRef("default", "test", withSectionName("stable")),
							gwParentRef("default", "test", withSectionName("extra")),
						},
					},
				},
				Status: v1.HTTPRouteStatus{RouteStatus: v1.RouteStatus{Parents: []v1.RouteParentStatus{
					withControllerName(gwRouteParentStatus(gwParentRef("default", "test", withSectionName("stable")), 2), "a.example.com/gateway-controller"),
					withControllerName(gwRouteParentStatus(gwParentRef("default", "test", withSectionName("extra")), 2), "b.example.com/gateway-controller"),
					gwRouteParentStatus(gwParentRef("default", "test", withSectionName("old")), 1),
				}}},
			}},
			endpoints: []*endpoint.Endpoint{
				newTestEndpoint("stable.example.internal", "1.2.3.4"),
				newTestEndpoint("extra.example.internal", "1.2.3.4"),
			},
		},
		{
			// Without observedGeneration nothing is confirmed, so nothing is dropped.
			title:      "SectionNameChangedWithoutAnObservedGeneration",
			config:     &config.Config{},
			namespaces: namespaces("default"),
			gateways: []*v1.Gateway{{
				ObjectMeta: objectMeta("default", "test"),
				Spec:       v1.GatewaySpec{Listeners: httpListeners("foo", "bar")},
				Status:     gatewayStatus("1.2.3.4"),
			}},
			routes: []*v1.HTTPRoute{{
				ObjectMeta: omWithGeneration(objectMeta("default", "test"), 2),
				Spec: v1.HTTPRouteSpec{
					Hostnames: hostnames("*.example.internal"),
					CommonRouteSpec: v1.CommonRouteSpec{
						ParentRefs: []v1.ParentReference{
							gwParentRef("default", "test", withSectionName("bar")),
						},
					},
				},
				Status: httpRouteStatus(
					gwParentRef("default", "test", withSectionName("foo")),
					gwParentRef("default", "test", withSectionName("bar")),
				),
			}},
			endpoints: []*endpoint.Endpoint{
				newTestEndpoint("foo.example.internal", "1.2.3.4"),
				newTestEndpoint("bar.example.internal", "1.2.3.4"),
			},
		},
		{
			// The cached Gateway has no bar listener yet, so foo is kept.
			title:      "SectionNameChangedWithCurrentListenerMissing",
			config:     &config.Config{},
			namespaces: namespaces("default"),
			gateways: []*v1.Gateway{{
				ObjectMeta: objectMeta("default", "test"),
				Spec:       v1.GatewaySpec{Listeners: httpListeners("foo")},
				Status:     gatewayStatus("1.2.3.4"),
			}},
			routes: []*v1.HTTPRoute{{
				ObjectMeta: omWithGeneration(objectMeta("default", "test"), 2),
				Spec: v1.HTTPRouteSpec{
					Hostnames: hostnames("*.example.internal"),
					CommonRouteSpec: v1.CommonRouteSpec{
						ParentRefs: []v1.ParentReference{
							gwParentRef("default", "test", withSectionName("bar")),
						},
					},
				},
				Status: v1.HTTPRouteStatus{RouteStatus: v1.RouteStatus{Parents: []v1.RouteParentStatus{
					gwRouteParentStatus(gwParentRef("default", "test", withSectionName("foo")), 1),
					gwRouteParentStatus(gwParentRef("default", "test", withSectionName("bar")), 2),
				}}},
			}},
			endpoints: []*endpoint.Endpoint{
				newTestEndpoint("foo.example.internal", "1.2.3.4"),
			},
		},
		{
			// bar is accepted but matches no Route hostname, so only stable is confirmed and foo is kept.
			title:      "SectionNameChangedWithCurrentListenerMatchingNoHostname",
			config:     &config.Config{},
			namespaces: namespaces("default"),
			gateways: []*v1.Gateway{{
				ObjectMeta: objectMeta("default", "test"),
				Spec: v1.GatewaySpec{
					Listeners: []v1.Listener{
						{
							Name:     "stable",
							Protocol: v1.HTTPProtocolType,
							Hostname: new(v1.Hostname("stable.example.internal")),
						},
						{
							Name:     "foo",
							Protocol: v1.HTTPProtocolType,
							Hostname: new(v1.Hostname("foo.example.internal")),
						},
						{
							Name:     "bar",
							Protocol: v1.HTTPProtocolType,
							Hostname: new(v1.Hostname("bar.example.org")),
						},
					},
				},
				Status: gatewayStatus("1.2.3.4"),
			}},
			routes: []*v1.HTTPRoute{{
				ObjectMeta: omWithGeneration(objectMeta("default", "test"), 2),
				Spec: v1.HTTPRouteSpec{
					Hostnames: hostnames("*.example.internal"),
					CommonRouteSpec: v1.CommonRouteSpec{
						ParentRefs: []v1.ParentReference{
							gwParentRef("default", "test", withSectionName("stable")),
							gwParentRef("default", "test", withSectionName("bar")),
						},
					},
				},
				Status: v1.HTTPRouteStatus{RouteStatus: v1.RouteStatus{Parents: []v1.RouteParentStatus{
					gwRouteParentStatus(gwParentRef("default", "test", withSectionName("stable")), 2),
					gwRouteParentStatus(gwParentRef("default", "test", withSectionName("foo")), 1),
					gwRouteParentStatus(gwParentRef("default", "test", withSectionName("bar")), 2),
				}}},
			}},
			endpoints: []*endpoint.Endpoint{
				newTestEndpoint("stable.example.internal", "1.2.3.4"),
				newTestEndpoint("foo.example.internal", "1.2.3.4"),
			},
		},
		{
			// Each Gateway is judged on its own status, and only gateway-a has caught up.
			title:      "SectionNameChangedOnTwoGatewaysWithOneStatusBehind",
			config:     &config.Config{},
			namespaces: namespaces("default", "gateway-a", "gateway-b"),
			gateways: []*v1.Gateway{
				{
					ObjectMeta: objectMeta("gateway-a", "gw"),
					Spec: v1.GatewaySpec{
						Listeners: []v1.Listener{
							{
								Name:          "foo",
								Protocol:      v1.HTTPProtocolType,
								Hostname:      new(v1.Hostname("foo-a.example.internal")),
								AllowedRoutes: allowAllNamespaces,
							},
							{
								Name:          "bar",
								Protocol:      v1.HTTPProtocolType,
								Hostname:      new(v1.Hostname("bar-a.example.internal")),
								AllowedRoutes: allowAllNamespaces,
							},
						},
					},
					Status: gatewayStatus("1.2.3.4"),
				},
				{
					ObjectMeta: objectMeta("gateway-b", "gw"),
					Spec: v1.GatewaySpec{
						Listeners: []v1.Listener{
							{
								Name:          "foo",
								Protocol:      v1.HTTPProtocolType,
								Hostname:      new(v1.Hostname("foo-b.example.internal")),
								AllowedRoutes: allowAllNamespaces,
							},
							{
								Name:          "bar",
								Protocol:      v1.HTTPProtocolType,
								Hostname:      new(v1.Hostname("bar-b.example.internal")),
								AllowedRoutes: allowAllNamespaces,
							},
						},
					},
					Status: gatewayStatus("2.3.4.5"),
				},
			},
			routes: []*v1.HTTPRoute{{
				ObjectMeta: omWithGeneration(objectMeta("default", "test"), 2),
				Spec: v1.HTTPRouteSpec{
					Hostnames: hostnames("*.example.internal"),
					CommonRouteSpec: v1.CommonRouteSpec{
						ParentRefs: []v1.ParentReference{
							gwParentRef("gateway-a", "gw", withSectionName("bar")),
							gwParentRef("gateway-b", "gw", withSectionName("bar")),
						},
					},
				},
				Status: v1.HTTPRouteStatus{RouteStatus: v1.RouteStatus{Parents: []v1.RouteParentStatus{
					gwRouteParentStatus(gwParentRef("gateway-a", "gw", withSectionName("foo")), 1),
					gwRouteParentStatus(gwParentRef("gateway-a", "gw", withSectionName("bar")), 2),
					gwRouteParentStatus(gwParentRef("gateway-b", "gw", withSectionName("foo")), 1),
				}}},
			}},
			endpoints: []*endpoint.Endpoint{
				newTestEndpoint("bar-a.example.internal", "1.2.3.4"),
				newTestEndpoint("foo-b.example.internal", "2.3.4.5"),
			},
		},
		{
			// EXPERIMENTAL: https://gateway-api.sigs.k8s.io/geps/gep-957/
			title:      "PortNumberMatch",
			config:     &config.Config{},
			namespaces: namespaces("default"),
			gateways: []*v1.Gateway{{
				ObjectMeta: objectMeta("default", "test"),
				Spec: v1.GatewaySpec{
					Listeners: []v1.Listener{
						{
							Name:     "foo",
							Protocol: v1.HTTPProtocolType,
							Hostname: new(v1.Hostname("foo.example.internal")),
							Port:     80,
						},
						{
							Name:     "bar",
							Protocol: v1.HTTPProtocolType,
							Hostname: new(v1.Hostname("bar.example.internal")),
							Port:     80,
						},
						{
							Name:     "qux",
							Protocol: v1.HTTPProtocolType,
							Hostname: new(v1.Hostname("qux.example.internal")),
							Port:     8080,
						},
					},
				},
				Status: gatewayStatus("1.2.3.4"),
			}},
			routes: []*v1.HTTPRoute{{
				ObjectMeta: objectMeta("default", "test"),
				Spec: v1.HTTPRouteSpec{
					Hostnames: hostnames("*.example.internal"),
					CommonRouteSpec: v1.CommonRouteSpec{
						ParentRefs: []v1.ParentReference{
							gwParentRef("default", "test", withPortNumber(80)),
						},
					},
				},
				Status: httpRouteStatus(
					gwParentRef("default", "test", withPortNumber(80)),
				),
			}},
			endpoints: []*endpoint.Endpoint{
				newTestEndpoint("foo.example.internal", "1.2.3.4"),
				newTestEndpoint("bar.example.internal", "1.2.3.4"),
			},
		},
		{
			// The Route moved from port 80 to 8080; the stale 80 entry goes even at the current generation.
			title:      "PortChangedWithStaleParentStatus",
			config:     &config.Config{},
			namespaces: namespaces("default"),
			gateways: []*v1.Gateway{{
				ObjectMeta: objectMeta("default", "test"),
				Spec: v1.GatewaySpec{
					Listeners: []v1.Listener{
						{
							Name:     "foo",
							Protocol: v1.HTTPProtocolType,
							Hostname: new(v1.Hostname("foo.example.internal")),
							Port:     80,
						},
						{
							Name:     "bar",
							Protocol: v1.HTTPProtocolType,
							Hostname: new(v1.Hostname("bar.example.internal")),
							Port:     8080,
						},
					},
				},
				Status: gatewayStatus("1.2.3.4"),
			}},
			routes: []*v1.HTTPRoute{{
				ObjectMeta: omWithGeneration(objectMeta("default", "test"), 2),
				Spec: v1.HTTPRouteSpec{
					Hostnames: hostnames("*.example.internal"),
					CommonRouteSpec: v1.CommonRouteSpec{
						ParentRefs: []v1.ParentReference{
							gwParentRef("default", "test", withPortNumber(8080)),
						},
					},
				},
				Status: v1.HTTPRouteStatus{RouteStatus: v1.RouteStatus{Parents: []v1.RouteParentStatus{
					gwRouteParentStatus(gwParentRef("default", "test", withPortNumber(80)), 2),
					gwRouteParentStatus(gwParentRef("default", "test", withPortNumber(8080)), 2),
				}}},
			}},
			endpoints: []*endpoint.Endpoint{
				newTestEndpoint("bar.example.internal", "1.2.3.4"),
			},
		},
		{
			title:      "WildcardInGateway",
			config:     &config.Config{},
			namespaces: namespaces("default"),
			gateways: []*v1.Gateway{{
				ObjectMeta: objectMeta("default", "test"),
				Spec: v1.GatewaySpec{
					Listeners: []v1.Listener{{
						Protocol: v1.HTTPProtocolType,
						Hostname: new(v1.Hostname("*.example.internal")),
					}},
				},
				Status: gatewayStatus("1.2.3.4"),
			}},
			routes: []*v1.HTTPRoute{{
				ObjectMeta: objectMeta("default", "no-hostname"),
				Spec: v1.HTTPRouteSpec{
					CommonRouteSpec: v1.CommonRouteSpec{
						ParentRefs: []v1.ParentReference{
							gwParentRef("default", "test"),
						},
					},
					Hostnames: []v1.Hostname{
						"foo.example.internal",
					},
				},
				Status: httpRouteStatus(gwParentRef("default", "test")),
			}},
			endpoints: []*endpoint.Endpoint{
				newTestEndpoint("foo.example.internal", "1.2.3.4"),
			},
		},
		{
			title:      "WildcardInRoute",
			config:     &config.Config{},
			namespaces: namespaces("default"),
			gateways: []*v1.Gateway{{
				ObjectMeta: objectMeta("default", "test"),
				Spec: v1.GatewaySpec{
					Listeners: []v1.Listener{{
						Protocol: v1.HTTPProtocolType,
						Hostname: new(v1.Hostname("foo.example.internal")),
					}},
				},
				Status: gatewayStatus("1.2.3.4"),
			}},
			routes: []*v1.HTTPRoute{{
				ObjectMeta: objectMeta("default", "no-hostname"),
				Spec: v1.HTTPRouteSpec{
					CommonRouteSpec: v1.CommonRouteSpec{
						ParentRefs: []v1.ParentReference{
							gwParentRef("default", "test"),
						},
					},
					Hostnames: []v1.Hostname{
						"*.example.internal",
					},
				},
				Status: httpRouteStatus(gwParentRef("default", "test")),
			}},
			endpoints: []*endpoint.Endpoint{
				newTestEndpoint("foo.example.internal", "1.2.3.4"),
			},
		},
		{
			title:      "WildcardInRouteAndGateway",
			config:     &config.Config{},
			namespaces: namespaces("default"),
			gateways: []*v1.Gateway{{
				ObjectMeta: objectMeta("default", "test"),
				Spec: v1.GatewaySpec{
					Listeners: []v1.Listener{{
						Protocol: v1.HTTPProtocolType,
						Hostname: new(v1.Hostname("*.example.internal")),
					}},
				},
				Status: gatewayStatus("1.2.3.4"),
			}},
			routes: []*v1.HTTPRoute{{
				ObjectMeta: objectMeta("default", "no-hostname"),
				Spec: v1.HTTPRouteSpec{
					CommonRouteSpec: v1.CommonRouteSpec{
						ParentRefs: []v1.ParentReference{
							gwParentRef("default", "test"),
						},
					},
					Hostnames: []v1.Hostname{
						"*.example.internal",
					},
				},
				Status: httpRouteStatus(gwParentRef("default", "test")),
			}},
			endpoints: []*endpoint.Endpoint{
				newTestEndpoint("*.example.internal", "1.2.3.4"),
			},
		},
		{
			title:      "NoRouteHostname",
			config:     &config.Config{},
			namespaces: namespaces("default"),
			gateways: []*v1.Gateway{{
				ObjectMeta: objectMeta("default", "test"),
				Spec: v1.GatewaySpec{
					Listeners: []v1.Listener{{
						Protocol: v1.HTTPProtocolType,
						Hostname: new(v1.Hostname("foo.example.internal")),
					}},
				},
				Status: gatewayStatus("1.2.3.4"),
			}},
			routes: []*v1.HTTPRoute{{
				ObjectMeta: objectMeta("default", "no-hostname"),
				Spec: v1.HTTPRouteSpec{
					CommonRouteSpec: v1.CommonRouteSpec{
						ParentRefs: []v1.ParentReference{
							gwParentRef("default", "test"),
						},
					},
					Hostnames: nil,
				},
				Status: httpRouteStatus(gwParentRef("default", "test")),
			}},
			endpoints: []*endpoint.Endpoint{
				newTestEndpoint("foo.example.internal", "1.2.3.4"),
			},
		},
		{
			title:      "NoGateways",
			config:     &config.Config{},
			namespaces: namespaces("default"),
			gateways:   nil,
			routes: []*v1.HTTPRoute{{
				ObjectMeta: objectMeta("default", "test"),
				Spec: v1.HTTPRouteSpec{
					Hostnames: hostnames("example.internal"),
					CommonRouteSpec: v1.CommonRouteSpec{
						ParentRefs: []v1.ParentReference{},
					},
				},
				Status: httpRouteStatus(),
			}},
			endpoints: nil,
		},
		{
			title:      "NoHostnames",
			config:     &config.Config{},
			namespaces: namespaces("default"),
			gateways: []*v1.Gateway{{
				ObjectMeta: objectMeta("default", "test"),
				Spec: v1.GatewaySpec{
					Listeners: []v1.Listener{{Protocol: v1.HTTPProtocolType}},
				},
				Status: gatewayStatus("1.2.3.4"),
			}},
			routes: []*v1.HTTPRoute{{
				ObjectMeta: objectMeta("default", "no-hostname"),
				Spec: v1.HTTPRouteSpec{
					CommonRouteSpec: v1.CommonRouteSpec{
						ParentRefs: []v1.ParentReference{
							gwParentRef("default", "test"),
						},
					},
					Hostnames: nil,
				},
				Status: httpRouteStatus(gwParentRef("default", "test")),
			}},
			endpoints: nil,
		},
		{
			title:      "HostnameAnnotation",
			config:     &config.Config{},
			namespaces: namespaces("default"),
			gateways: []*v1.Gateway{{
				ObjectMeta: objectMeta("default", "test"),
				Spec: v1.GatewaySpec{
					Listeners: []v1.Listener{{Protocol: v1.HTTPProtocolType}},
				},
				Status: gatewayStatus("1.2.3.4"),
			}},
			routes: []*v1.HTTPRoute{
				{
					Name:      "without-hostame",
					Namespace: "default",
					Annotations: map[string]string{
						annotations.HostnameKey: "annotation.without-hostname.internal",
					},
					Spec: v1.HTTPRouteSpec{
						CommonRouteSpec: v1.CommonRouteSpec{
							ParentRefs: []v1.ParentReference{
								gwParentRef("default", "test"),
							},
						},
						Hostnames: nil,
					},
					Status: httpRouteStatus(gwParentRef("default", "test")),
				},
				{
					Name:      "with-hostame",
					Namespace: "default",
					Annotations: map[string]string{
						annotations.HostnameKey: "annotation.with-hostname.internal",
					},
					Spec: v1.HTTPRouteSpec{
						CommonRouteSpec: v1.CommonRouteSpec{
							ParentRefs: []v1.ParentReference{
								gwParentRef("default", "test"),
							},
						},
						Hostnames: hostnames("with-hostname.internal"),
					},
					Status: httpRouteStatus(gwParentRef("default", "test")),
				},
			},
			endpoints: []*endpoint.Endpoint{
				newTestEndpoint("annotation.without-hostname.internal", "1.2.3.4"),
				newTestEndpoint("annotation.with-hostname.internal", "1.2.3.4"),
				newTestEndpoint("with-hostname.internal", "1.2.3.4"),
			},
		},
		{
			// A wildcard listener hostname must not become a record of its own when the route
			// named a hostname through the annotation (#6596).
			title:      "WildcardListenerWithHostnameAnnotation",
			config:     &config.Config{},
			namespaces: namespaces("default"),
			gateways: []*v1.Gateway{{
				ObjectMeta: objectMeta("default", "test"),
				Spec: v1.GatewaySpec{
					Listeners: []v1.Listener{{
						Protocol: v1.HTTPProtocolType,
						Hostname: new(v1.Hostname("*.example.internal")),
					}},
				},
				Status: gatewayStatus("1.2.3.4"),
			}},
			routes: []*v1.HTTPRoute{{
				Name:      "annotated-route",
				Namespace: "default",
				Annotations: map[string]string{
					annotations.HostnameKey: "service.example.internal",
				},
				Spec: v1.HTTPRouteSpec{
					CommonRouteSpec: v1.CommonRouteSpec{
						ParentRefs: []v1.ParentReference{
							gwParentRef("default", "test"),
						},
					},
					Hostnames: nil,
				},
				Status: httpRouteStatus(gwParentRef("default", "test")),
			}},
			endpoints: []*endpoint.Endpoint{
				newTestEndpoint("service.example.internal", "1.2.3.4"),
			},
		},
		{
			// The FQDN template names the route, so the wildcard listener hostname must not become
			// a record of its own either.
			title: "WildcardListenerWithFQDNTemplate",
			config: &config.Config{
				TemplateEngine: templatetest.MustEngine(t, "{{.Name}}.example.internal", "", "", false),
			},
			namespaces: namespaces("default"),
			gateways: []*v1.Gateway{{
				ObjectMeta: objectMeta("default", "test"),
				Spec: v1.GatewaySpec{
					Listeners: []v1.Listener{{
						Protocol: v1.HTTPProtocolType,
						Hostname: new(v1.Hostname("*.example.internal")),
					}},
				},
				Status: gatewayStatus("1.2.3.4"),
			}},
			routes: []*v1.HTTPRoute{{
				ObjectMeta: objectMeta("default", "templated-route"),
				Spec: v1.HTTPRouteSpec{
					CommonRouteSpec: v1.CommonRouteSpec{
						ParentRefs: []v1.ParentReference{
							gwParentRef("default", "test"),
						},
					},
					Hostnames: nil,
				},
				Status: httpRouteStatus(gwParentRef("default", "test")),
			}},
			endpoints: []*endpoint.Endpoint{
				newTestEndpoint("templated-route.example.internal", "1.2.3.4"),
			},
		},
		{
			// The annotation names a hostname the listener does not serve. Nothing is published:
			// the annotation does not match the listener, and it also suppresses the fallback that
			// used to publish the listener's own hostname.
			title:      "HostnameAnnotationOutsideListenerDomain",
			config:     &config.Config{},
			namespaces: namespaces("default"),
			gateways: []*v1.Gateway{{
				ObjectMeta: objectMeta("default", "test"),
				Spec: v1.GatewaySpec{
					Listeners: []v1.Listener{{
						Protocol: v1.HTTPProtocolType,
						Hostname: new(v1.Hostname("*.example.internal")),
					}},
				},
				Status: gatewayStatus("1.2.3.4"),
			}},
			routes: []*v1.HTTPRoute{{
				Name:      "annotated-route",
				Namespace: "default",
				Annotations: map[string]string{
					annotations.HostnameKey: "service.other.internal",
				},
				Spec: v1.HTTPRouteSpec{
					CommonRouteSpec: v1.CommonRouteSpec{
						ParentRefs: []v1.ParentReference{
							gwParentRef("default", "test"),
						},
					},
					Hostnames: nil,
				},
				Status: httpRouteStatus(gwParentRef("default", "test")),
			}},
			endpoints: nil,
		},
		{
			// The annotation already named the record, so the template must not fire.
			title: "AnnotationBeforeFQDNTemplate",
			config: &config.Config{
				TemplateEngine: templatetest.MustEngine(t, "{{.Name}}.template.internal", "", "", false),
			},
			namespaces: namespaces("default"),
			gateways: []*v1.Gateway{{
				ObjectMeta: objectMeta("default", "test"),
				Spec: v1.GatewaySpec{
					Listeners: []v1.Listener{{Protocol: v1.HTTPProtocolType}},
				},
				Status: gatewayStatus("1.2.3.4"),
			}},
			routes: []*v1.HTTPRoute{{
				Name:      "annotated-route",
				Namespace: "default",
				Annotations: map[string]string{
					annotations.HostnameKey: "service.example.com",
				},
				Spec: v1.HTTPRouteSpec{
					CommonRouteSpec: v1.CommonRouteSpec{
						ParentRefs: []v1.ParentReference{
							gwParentRef("default", "test"),
						},
					},
					Hostnames: nil,
				},
				Status: httpRouteStatus(gwParentRef("default", "test")),
			}},
			endpoints: []*endpoint.Endpoint{
				newTestEndpoint("service.example.com", "1.2.3.4"),
			},
		},
		{
			// An empty annotation names no record, so it must not suppress the template either.
			title: "EmptyHostnameAnnotationFallsBackToFQDNTemplate",
			config: &config.Config{
				TemplateEngine: templatetest.MustEngine(t, "{{.Name}}.template.internal", "", "", false),
			},
			namespaces: namespaces("default"),
			gateways: []*v1.Gateway{{
				ObjectMeta: objectMeta("default", "test"),
				Spec: v1.GatewaySpec{
					Listeners: []v1.Listener{{Protocol: v1.HTTPProtocolType}},
				},
				Status: gatewayStatus("1.2.3.4"),
			}},
			routes: []*v1.HTTPRoute{{
				Name:      "empty-annotated-route",
				Namespace: "default",
				Annotations: map[string]string{
					annotations.HostnameKey: "",
				},
				Spec: v1.HTTPRouteSpec{
					CommonRouteSpec: v1.CommonRouteSpec{
						ParentRefs: []v1.ParentReference{
							gwParentRef("default", "test"),
						},
					},
					Hostnames: nil,
				},
				Status: httpRouteStatus(gwParentRef("default", "test")),
			}},
			endpoints: []*endpoint.Endpoint{
				newTestEndpoint("empty-annotated-route.template.internal", "1.2.3.4"),
			},
		},
		{
			title: "IgnoreHostnameAnnotation",
			config: &config.Config{
				IgnoreHostnameAnnotation: true,
			},
			namespaces: namespaces("default"),
			gateways: []*v1.Gateway{{
				ObjectMeta: objectMeta("default", "test"),
				Spec: v1.GatewaySpec{
					Listeners: []v1.Listener{{Protocol: v1.HTTPProtocolType}},
				},
				Status: gatewayStatus("1.2.3.4"),
			}},
			routes: []*v1.HTTPRoute{{
				Name:      "with-hostame",
				Namespace: "default",
				Annotations: map[string]string{
					annotations.HostnameKey: "annotation.with-hostname.internal",
				},
				Spec: v1.HTTPRouteSpec{
					Hostnames: hostnames("with-hostname.internal"),
					CommonRouteSpec: v1.CommonRouteSpec{
						ParentRefs: []v1.ParentReference{
							gwParentRef("default", "test"),
						},
					},
				},
				Status: httpRouteStatus(gwParentRef("default", "test")),
			}},
			endpoints: []*endpoint.Endpoint{
				newTestEndpoint("with-hostname.internal", "1.2.3.4"),
			},
		},
		{
			title: "IgnoreHostnameAnnotationWithAnnotationOnly",
			config: &config.Config{
				IgnoreHostnameAnnotation: true,
			},
			namespaces: namespaces("default"),
			gateways: []*v1.Gateway{{
				ObjectMeta: objectMeta("default", "test"),
				Spec: v1.GatewaySpec{
					Listeners: []v1.Listener{{Protocol: v1.HTTPProtocolType}},
				},
				Status: gatewayStatus("1.2.3.4"),
			}},
			routes: []*v1.HTTPRoute{{
				Name:      "annotation-only-route",
				Namespace: "default",
				Annotations: map[string]string{
					annotations.GatewayHostnameSourceKey: "annotation-only",
					annotations.HostnameKey:              "annotation.with-hostname.internal",
				},
				Spec: v1.HTTPRouteSpec{
					Hostnames: hostnames("with-hostname.internal"),
					CommonRouteSpec: v1.CommonRouteSpec{
						ParentRefs: []v1.ParentReference{
							gwParentRef("default", "test"),
						},
					},
				},
				Status: httpRouteStatus(gwParentRef("default", "test")),
			}},
			endpoints: nil,
			logExpectations: []string{
				`"external-dns.kubernetes.io/gateway-hostname-source" is "annotation-only" on HTTPRoute default/annotation-only-route, but --ignore-hostname-annotation is set, so the route has no hostnames.`,
			},
		},
		{
			title: "FQDNTemplate",
			config: &config.Config{
				TemplateEngine: templatetest.MustEngine(t, "{{.Name}}.zero.internal, {{.Name}}.one.internal. ,  {{.Name}}.two.internal  ", "", "", false),
			},
			namespaces: namespaces("default"),
			gateways: []*v1.Gateway{{
				ObjectMeta: objectMeta("default", "test"),
				Spec: v1.GatewaySpec{
					Listeners: []v1.Listener{{Protocol: v1.HTTPProtocolType}},
				},
				Status: gatewayStatus("1.2.3.4"),
			}},
			routes: []*v1.HTTPRoute{
				{
					ObjectMeta: objectMeta("default", "fqdn-with-hostnames"),
					Spec: v1.HTTPRouteSpec{
						Hostnames: hostnames("fqdn-with-hostnames.internal"),
						CommonRouteSpec: v1.CommonRouteSpec{
							ParentRefs: []v1.ParentReference{
								gwParentRef("default", "test"),
							},
						},
					},
					Status: httpRouteStatus(gwParentRef("default", "test")),
				},
				{
					ObjectMeta: objectMeta("default", "fqdn-without-hostnames"),
					Spec: v1.HTTPRouteSpec{
						CommonRouteSpec: v1.CommonRouteSpec{
							ParentRefs: []v1.ParentReference{
								gwParentRef("default", "test"),
							},
						},
						Hostnames: nil,
					},
					Status: httpRouteStatus(gwParentRef("default", "test")),
				},
			},
			endpoints: []*endpoint.Endpoint{
				newTestEndpoint("fqdn-without-hostnames.zero.internal", "1.2.3.4"),
				newTestEndpoint("fqdn-without-hostnames.one.internal", "1.2.3.4"),
				newTestEndpoint("fqdn-without-hostnames.two.internal", "1.2.3.4"),
				newTestEndpoint("fqdn-with-hostnames.internal", "1.2.3.4"),
			},
		},
		{
			// combine so the template runs even though Spec.Hostnames is already set.
			title: "FQDNTemplate with JSON-style Spec access on typed HTTPRoute",
			config: &config.Config{
				TemplateEngine: templatetest.MustEngine(t, "{{range .Spec.hostnames}}{{.}}.json.internal,{{end}}", "", "", true),
			},
			namespaces: namespaces("default"),
			gateways: []*v1.Gateway{{
				ObjectMeta: objectMeta("default", "test"),
				Spec: v1.GatewaySpec{
					Listeners: []v1.Listener{{Protocol: v1.HTTPProtocolType}},
				},
				Status: gatewayStatus("1.2.3.4"),
			}},
			routes: []*v1.HTTPRoute{{
				ObjectMeta: objectMeta("default", "fqdn-json-style"),
				Spec: v1.HTTPRouteSpec{
					Hostnames: hostnames("fqdn-json-style.internal"),
					CommonRouteSpec: v1.CommonRouteSpec{
						ParentRefs: []v1.ParentReference{
							gwParentRef("default", "test"),
						},
					},
				},
				Status: httpRouteStatus(gwParentRef("default", "test")),
			}},
			endpoints: []*endpoint.Endpoint{
				newTestEndpoint("fqdn-json-style.internal", "1.2.3.4"),
				newTestEndpoint("fqdn-json-style.internal.json.internal", "1.2.3.4"),
			},
		},
		{
			title: "CombineFQDN",
			config: &config.Config{
				TemplateEngine: templatetest.MustEngine(t, "combine-{{.Name}}.internal", "", "", true),
			},
			namespaces: namespaces("default"),
			gateways: []*v1.Gateway{{
				ObjectMeta: objectMeta("default", "test"),
				Spec: v1.GatewaySpec{
					Listeners: []v1.Listener{{Protocol: v1.HTTPProtocolType}},
				},
				Status: gatewayStatus("1.2.3.4"),
			}},
			routes: []*v1.HTTPRoute{{
				ObjectMeta: objectMeta("default", "fqdn-with-hostnames"),
				Spec: v1.HTTPRouteSpec{
					CommonRouteSpec: v1.CommonRouteSpec{
						ParentRefs: []v1.ParentReference{
							gwParentRef("default", "test"),
						},
					},
					Hostnames: hostnames("fqdn-with-hostnames.internal"),
				},
				Status: httpRouteStatus(gwParentRef("default", "test")),
			}},
			endpoints: []*endpoint.Endpoint{
				newTestEndpoint("fqdn-with-hostnames.internal", "1.2.3.4"),
				newTestEndpoint("combine-fqdn-with-hostnames.internal", "1.2.3.4"),
			},
		},
		{
			title:      "TTL",
			config:     &config.Config{},
			namespaces: namespaces("default"),
			gateways: []*v1.Gateway{{
				ObjectMeta: objectMeta("default", "test"),
				Spec: v1.GatewaySpec{
					Listeners: []v1.Listener{{Protocol: v1.HTTPProtocolType}},
				},
				Status: gatewayStatus("1.2.3.4"),
			}},
			routes: []*v1.HTTPRoute{
				{
					Name:        "valid-ttl",
					Namespace:   "default",
					Annotations: map[string]string{annotations.TtlKey: "15s"},
					Spec: v1.HTTPRouteSpec{
						Hostnames: hostnames("valid-ttl.internal"),
						CommonRouteSpec: v1.CommonRouteSpec{
							ParentRefs: []v1.ParentReference{
								gwParentRef("default", "test"),
							},
						},
					},
					Status: httpRouteStatus(gwParentRef("default", "test")),
				},
				{
					Name:        "invalid-ttl",
					Namespace:   "default",
					Annotations: map[string]string{annotations.TtlKey: "abc"},
					Spec: v1.HTTPRouteSpec{
						Hostnames: hostnames("invalid-ttl.internal"),
						CommonRouteSpec: v1.CommonRouteSpec{
							ParentRefs: []v1.ParentReference{
								gwParentRef("default", "test"),
							},
						},
					},
					Status: httpRouteStatus(gwParentRef("default", "test")),
				},
			},
			endpoints: []*endpoint.Endpoint{
				newTestEndpoint("invalid-ttl.internal", "1.2.3.4"),
				newTestEndpointWithTTL("valid-ttl.internal", endpoint.RecordTypeA, 15, "1.2.3.4"),
			},
		},
		{
			title:      "ProviderAnnotations",
			config:     &config.Config{},
			namespaces: namespaces("default"),
			gateways: []*v1.Gateway{{
				ObjectMeta: objectMeta("default", "test"),
				Spec: v1.GatewaySpec{
					Listeners: []v1.Listener{{Protocol: v1.HTTPProtocolType}},
				},
				Status: gatewayStatus("1.2.3.4"),
			}},
			routes: []*v1.HTTPRoute{{
				Name:      "provider-annotations",
				Namespace: "default",
				Annotations: map[string]string{
					annotations.SetIdentifierKey: "test-set-identifier",
					annotations.AliasKey:         "true",
				},
				Spec: v1.HTTPRouteSpec{
					CommonRouteSpec: v1.CommonRouteSpec{
						ParentRefs: []v1.ParentReference{
							gwParentRef("default", "test"),
						},
					},
					Hostnames: hostnames("provider-annotations.com"),
				},
				Status: httpRouteStatus(gwParentRef("default", "test")),
			}},
			endpoints: []*endpoint.Endpoint{
				newTestEndpoint("provider-annotations.com", "1.2.3.4").
					WithAliasProperty(endpoint.AliasTrue).
					WithSetIdentifier("test-set-identifier"),
			},
		},
		{
			title:      "DifferentHostnameDifferentGateway",
			config:     &config.Config{},
			namespaces: namespaces("default"),
			gateways: []*v1.Gateway{
				{
					ObjectMeta: objectMeta("default", "one"),
					Spec: v1.GatewaySpec{
						Listeners: []v1.Listener{{
							Hostname: new(v1.Hostname("*.one.internal")),
							Protocol: v1.HTTPProtocolType,
						}},
					},
					Status: gatewayStatus("1.2.3.4"),
				},
				{
					ObjectMeta: objectMeta("default", "two"),
					Spec: v1.GatewaySpec{
						Listeners: []v1.Listener{{
							Hostname: new(v1.Hostname("*.two.internal")),
							Protocol: v1.HTTPProtocolType,
						}},
					},
					Status: gatewayStatus("2.3.4.5"),
				},
			},
			routes: []*v1.HTTPRoute{{
				ObjectMeta: objectMeta("default", "test"),
				Spec: v1.HTTPRouteSpec{
					CommonRouteSpec: v1.CommonRouteSpec{
						ParentRefs: []v1.ParentReference{
							gwParentRef("default", "one"),
							gwParentRef("default", "two"),
						},
					},
					Hostnames: hostnames("test.one.internal", "test.two.internal"),
				},
				Status: httpRouteStatus(
					gwParentRef("default", "one"),
					gwParentRef("default", "two"),
				),
			}},
			endpoints: []*endpoint.Endpoint{
				newTestEndpoint("test.one.internal", "1.2.3.4"),
				newTestEndpoint("test.two.internal", "2.3.4.5"),
			},
		},
		{
			title:      "AllowedRoutesSameNamespace",
			config:     &config.Config{},
			namespaces: namespaces("same-namespace", "other-namespace"),
			gateways: []*v1.Gateway{{
				ObjectMeta: objectMeta("same-namespace", "test"),
				Spec: v1.GatewaySpec{
					Listeners: []v1.Listener{{
						Protocol: v1.HTTPProtocolType,
						AllowedRoutes: &v1.AllowedRoutes{
							Namespaces: &v1.RouteNamespaces{
								From: &fromSame,
							},
						},
					}},
				},
				Status: gatewayStatus("1.2.3.4"),
			}},
			routes: []*v1.HTTPRoute{
				{
					ObjectMeta: objectMeta("same-namespace", "test"),
					Spec: v1.HTTPRouteSpec{
						Hostnames: hostnames("same-namespace.example.internal"),
						CommonRouteSpec: v1.CommonRouteSpec{
							ParentRefs: []v1.ParentReference{
								gwParentRef("same-namespace", "test"),
							},
						},
					},
					Status: httpRouteStatus(gwParentRef("same-namespace", "test")),
				},
				{
					ObjectMeta: objectMeta("other-namespace", "test"),
					Spec: v1.HTTPRouteSpec{
						Hostnames: hostnames("other-namespace.example.internal"),
						CommonRouteSpec: v1.CommonRouteSpec{
							ParentRefs: []v1.ParentReference{
								gwParentRef("same-namespace", "test"),
							},
						},
					},
					Status: httpRouteStatus(gwParentRef("same-namespace", "test")),
				},
			},
			endpoints: []*endpoint.Endpoint{
				newTestEndpoint("same-namespace.example.internal", "1.2.3.4"),
			},
		},
		{
			title:  "AllowedRoutesNamespaceSelector",
			config: &config.Config{},
			namespaces: []*corev1.Namespace{
				{
					Name: "default",
				},
				{
					Name:   "foo",
					Labels: map[string]string{"team": "foo"},
				},
				{
					Name:   "bar",
					Labels: map[string]string{"team": "bar"},
				},
			},
			gateways: []*v1.Gateway{{
				ObjectMeta: objectMeta("default", "test"),
				Spec: v1.GatewaySpec{
					Listeners: []v1.Listener{{
						Protocol: v1.HTTPProtocolType,
						AllowedRoutes: &v1.AllowedRoutes{
							Namespaces: &v1.RouteNamespaces{
								From: &fromSelector,
								Selector: &metav1.LabelSelector{
									MatchLabels: map[string]string{"team": "foo"},
								},
							},
						},
					}},
				},
				Status: gatewayStatus("1.2.3.4"),
			}},
			routes: []*v1.HTTPRoute{
				{
					ObjectMeta: objectMeta("foo", "test"),
					Spec: v1.HTTPRouteSpec{
						Hostnames: hostnames("foo.example.internal"),
						CommonRouteSpec: v1.CommonRouteSpec{
							ParentRefs: []v1.ParentReference{
								gwParentRef("default", "test"),
							},
						},
					},
					Status: httpRouteStatus(gwParentRef("default", "test")),
				},
				{
					ObjectMeta: objectMeta("bar", "test"),
					Spec: v1.HTTPRouteSpec{
						Hostnames: hostnames("bar.example.internal"),
						CommonRouteSpec: v1.CommonRouteSpec{
							ParentRefs: []v1.ParentReference{
								gwParentRef("default", "test"),
							},
						},
					},
					Status: httpRouteStatus(gwParentRef("default", "test")),
				},
			},
			endpoints: []*endpoint.Endpoint{
				newTestEndpoint("foo.example.internal", "1.2.3.4"),
			},
		},
		{
			title:      "MissingNamespace",
			config:     &config.Config{},
			namespaces: nil,
			gateways: []*v1.Gateway{{
				ObjectMeta: objectMeta("default", "test"),
				Spec: v1.GatewaySpec{
					Listeners: []v1.Listener{{
						Protocol: v1.HTTPProtocolType,
						AllowedRoutes: &v1.AllowedRoutes{
							Namespaces: &v1.RouteNamespaces{
								// Namespace selector triggers namespace lookup.
								From: &fromSelector,
								Selector: &metav1.LabelSelector{
									MatchLabels: map[string]string{"foo": "bar"},
								},
							},
						},
					}},
				},
				Status: gatewayStatus("1.2.3.4"),
			}},
			routes: []*v1.HTTPRoute{{
				ObjectMeta: objectMeta("default", "test"),
				Spec: v1.HTTPRouteSpec{
					CommonRouteSpec: v1.CommonRouteSpec{
						ParentRefs: []v1.ParentReference{
							gwParentRef("default", "test"),
						},
					},
					Hostnames: hostnames("example.internal"),
				},
				Status: httpRouteStatus(gwParentRef("default", "test")),
			}},
			endpoints: nil,
		},
		{
			title: "AnnotationOverride",
			config: &config.Config{
				GatewayNamespace: "gateway-namespace",
			},
			namespaces: namespaces("gateway-namespace", "route-namespace"),
			gateways: []*v1.Gateway{
				{
					Name:      "overridden-gateway",
					Namespace: "gateway-namespace",
					Annotations: map[string]string{
						annotations.TargetKey: "4.3.2.1",
					},
					Spec: v1.GatewaySpec{
						Listeners: []v1.Listener{{
							Protocol:      v1.HTTPProtocolType,
							AllowedRoutes: allowAllNamespaces,
						}},
					},
					Status: gatewayStatus("1.2.3.4"),
				},
			},
			routes: []*v1.HTTPRoute{{
				ObjectMeta: objectMeta("route-namespace", "test"),
				Spec: v1.HTTPRouteSpec{
					Hostnames: hostnames("test.example.internal"),
					CommonRouteSpec: v1.CommonRouteSpec{
						ParentRefs: []v1.ParentReference{
							gwParentRef("gateway-namespace", "overridden-gateway"),
						},
					},
				},
				Status: httpRouteStatus( // The route is attached to both gateways.
					gwParentRef("gateway-namespace", "overridden-gateway"),
				),
			}},
			endpoints: []*endpoint.Endpoint{
				newTestEndpoint("test.example.internal", "4.3.2.1"),
			},
		},
		{
			title: "MutlipleGatewaysOneAnnotationOverride",
			config: &config.Config{
				GatewayNamespace: "gateway-namespace",
			},
			namespaces: namespaces("gateway-namespace", "route-namespace"),
			gateways: []*v1.Gateway{
				{
					Name:      "overridden-gateway",
					Namespace: "gateway-namespace",
					Annotations: map[string]string{
						annotations.TargetKey: "4.3.2.1",
					},
					Spec: v1.GatewaySpec{
						Listeners: []v1.Listener{{
							Protocol:      v1.HTTPProtocolType,
							AllowedRoutes: allowAllNamespaces,
						}},
					},
					Status: gatewayStatus("1.2.3.4"),
				},
				{
					ObjectMeta: objectMeta("gateway-namespace", "test"),
					Spec: v1.GatewaySpec{
						Listeners: []v1.Listener{{
							Protocol:      v1.HTTPProtocolType,
							AllowedRoutes: allowAllNamespaces,
						}},
					},
					Status: gatewayStatus("2.3.4.5"),
				},
			},
			routes: []*v1.HTTPRoute{{
				ObjectMeta: objectMeta("route-namespace", "test"),
				Spec: v1.HTTPRouteSpec{
					Hostnames: hostnames("test.example.internal"),
					CommonRouteSpec: v1.CommonRouteSpec{
						ParentRefs: []v1.ParentReference{
							gwParentRef("gateway-namespace", "overridden-gateway"),
							gwParentRef("gateway-namespace", "test"),
						},
					},
				},
				Status: httpRouteStatus(
					gwParentRef("gateway-namespace", "overridden-gateway"),
					gwParentRef("gateway-namespace", "test"),
				),
			}},
			endpoints: []*endpoint.Endpoint{
				newTestEndpoint("test.example.internal", "4.3.2.1", "2.3.4.5"),
			},
		},
		{
			title:      "MultipleGatewaysMultipleRoutes",
			config:     &config.Config{},
			namespaces: namespaces("default"),
			gateways: []*v1.Gateway{
				{
					ObjectMeta: objectMeta("default", "one"),
					Spec: v1.GatewaySpec{
						Listeners: []v1.Listener{{Protocol: v1.HTTPProtocolType}},
					},
					Status: gatewayStatus("1.2.3.4"),
				},
				{
					ObjectMeta: objectMeta("default", "two"),
					Spec: v1.GatewaySpec{
						Listeners: []v1.Listener{{Protocol: v1.HTTPProtocolType}},
					},
					Status: gatewayStatus("2.3.4.5"),
				},
			},
			routes: []*v1.HTTPRoute{
				{
					ObjectMeta: objectMeta("default", "one"),
					Spec: v1.HTTPRouteSpec{
						Hostnames: hostnames("test.one.internal"),
						CommonRouteSpec: v1.CommonRouteSpec{
							ParentRefs: []v1.ParentReference{
								gwParentRef("default", "one"),
							},
						},
					},
					Status: httpRouteStatus(
						gwParentRef("default", "one"),
					),
				},
				{
					ObjectMeta: objectMeta("default", "two"),
					Spec: v1.HTTPRouteSpec{
						Hostnames: hostnames("test.two.internal"),
						CommonRouteSpec: v1.CommonRouteSpec{
							ParentRefs: []v1.ParentReference{
								gwParentRef("default", "two"),
							},
						},
					},
					Status: httpRouteStatus(
						gwParentRef("default", "two"),
					),
				},
			},
			endpoints: []*endpoint.Endpoint{
				newTestEndpoint("test.one.internal", "1.2.3.4"),
				newTestEndpoint("test.two.internal", "2.3.4.5"),
			},
			logExpectations: []string{
				"Endpoints generated from HTTPRoute default/one: [test.one.internal 0 IN A  1.2.3.4 []]",
				"Endpoints generated from HTTPRoute default/two: [test.two.internal 0 IN A  2.3.4.5 []]",
			},
		},
		{
			title: "NoParentRefs",
			config: &config.Config{
				GatewayNamespace: "gateway-namespace",
			},
			namespaces: namespaces("gateway-namespace", "route-namespace"),
			gateways: []*v1.Gateway{
				{
					ObjectMeta: objectMeta("gateway-namespace", "test"),
					Spec: v1.GatewaySpec{
						Listeners: []v1.Listener{{
							Protocol:      v1.HTTPProtocolType,
							AllowedRoutes: allowAllNamespaces,
						}},
					},
					Status: gatewayStatus("1.2.3.4"),
				},
			},
			routes: []*v1.HTTPRoute{{
				ObjectMeta: objectMeta("route-namespace", "test"),
				Spec: v1.HTTPRouteSpec{
					Hostnames: hostnames("test.example.internal"),
				},
				Status: httpRouteStatus(gwParentRef("gateway-namespace", "test")),
			}},
			endpoints: []*endpoint.Endpoint{},
			logExpectations: []string{
				"No parent references found for HTTPRoute route-namespace/test",
			},
		},
		{
			title: "ParentRefsMismatch",
			config: &config.Config{
				GatewayNamespace: "gateway-namespace",
			},
			namespaces: namespaces("gateway-namespace", "route-namespace"),
			gateways: []*v1.Gateway{
				{
					ObjectMeta: objectMeta("gateway-namespace", "test"),
					Spec: v1.GatewaySpec{
						Listeners: []v1.Listener{{
							Protocol:      v1.HTTPProtocolType,
							AllowedRoutes: allowAllNamespaces,
						}},
					},
					Status: gatewayStatus("1.2.3.4"),
				},
			},
			routes: []*v1.HTTPRoute{{
				ObjectMeta: objectMeta("route-namespace", "test"),
				Spec: v1.HTTPRouteSpec{
					Hostnames: hostnames("test.example.internal"),
					CommonRouteSpec: v1.CommonRouteSpec{
						ParentRefs: []v1.ParentReference{
							gwParentRef("gateway-namespace", "default-gateway"),
						},
					},
				},
				Status: httpRouteStatus(gwParentRef("gateway-namespace", "other-gateway")),
			}},
			endpoints: []*endpoint.Endpoint{},
			logExpectations: []string{
				"Parent reference gateway-namespace/other-gateway not found in routeParentRefs for HTTPRoute route-namespace/test",
			},
		},
		{
			title: "ExplicitCoreGroupParentIsNotAGateway",
			config: &config.Config{
				GatewayNamespace: "gateway-namespace",
			},
			namespaces: namespaces("gateway-namespace", "route-namespace"),
			gateways: []*v1.Gateway{
				{
					ObjectMeta: objectMeta("gateway-namespace", "test"),
					Spec: v1.GatewaySpec{
						Listeners: []v1.Listener{{
							Protocol:      v1.HTTPProtocolType,
							AllowedRoutes: allowAllNamespaces,
						}},
					},
					Status: gatewayStatus("1.2.3.4"),
				},
			},
			routes: []*v1.HTTPRoute{{
				ObjectMeta: objectMeta("route-namespace", "test"),
				Spec: v1.HTTPRouteSpec{
					Hostnames: hostnames("test.example.internal"),
					CommonRouteSpec: v1.CommonRouteSpec{
						ParentRefs: []v1.ParentReference{
							gwParentRef("gateway-namespace", "test", withGroup(v1.Group(""))),
						},
					},
				},
				Status: httpRouteStatus(
					// The spec selects the core API group, which holds no Gateway.
					gwParentRef("gateway-namespace", "test", withGroup(v1.Group(""))),
					// A stale entry on the Gateway API group, from before the group was set.
					gwParentRef("gateway-namespace", "test"),
				),
			}},
			endpoints: []*endpoint.Endpoint{},
		},
		{
			title: "ExplicitCoreGroupAllowedRouteKindTakesNoRoute",
			config: &config.Config{
				GatewayNamespace: "gateway-namespace",
			},
			namespaces: namespaces("gateway-namespace", "route-namespace"),
			gateways: []*v1.Gateway{
				{
					ObjectMeta: objectMeta("gateway-namespace", "test"),
					Spec: v1.GatewaySpec{
						Listeners: []v1.Listener{{
							Protocol:      v1.HTTPProtocolType,
							AllowedRoutes: allowCoreGroupHTTPRoute,
						}},
					},
					Status: gatewayStatus("1.2.3.4"),
				},
			},
			routes: []*v1.HTTPRoute{{
				ObjectMeta: objectMeta("route-namespace", "test"),
				Spec: v1.HTTPRouteSpec{
					Hostnames: hostnames("test.example.internal"),
					CommonRouteSpec: v1.CommonRouteSpec{
						ParentRefs: []v1.ParentReference{gwParentRef("gateway-namespace", "test")},
					},
				},
				Status: httpRouteStatus(gwParentRef("gateway-namespace", "test")),
			}},
			endpoints: []*endpoint.Endpoint{},
		},
		{
			title: "ExplicitCoreGroupListenerSkippedWhenAnotherAcceptsTheRoute",
			config: &config.Config{
				GatewayNamespace: "gateway-namespace",
			},
			namespaces: namespaces("gateway-namespace", "route-namespace"),
			gateways: []*v1.Gateway{
				{
					ObjectMeta: objectMeta("gateway-namespace", "test"),
					Spec: v1.GatewaySpec{
						Listeners: []v1.Listener{
							{
								Name:          "gateway-api",
								Protocol:      v1.HTTPProtocolType,
								Hostname:      new(v1.Hostname("foo.example.internal")),
								AllowedRoutes: allowOmittedGroupHTTPRoute,
							},
							{
								Name:          "core",
								Protocol:      v1.HTTPProtocolType,
								Hostname:      new(v1.Hostname("bar.example.internal")),
								AllowedRoutes: allowCoreGroupHTTPRoute,
							},
						},
					},
					Status: gatewayStatus("1.2.3.4"),
				},
			},
			routes: []*v1.HTTPRoute{{
				ObjectMeta: objectMeta("route-namespace", "test"),
				Spec: v1.HTTPRouteSpec{
					Hostnames: hostnames("foo.example.internal", "bar.example.internal"),
					CommonRouteSpec: v1.CommonRouteSpec{
						ParentRefs: []v1.ParentReference{gwParentRef("gateway-namespace", "test")},
					},
				},
				// A conformant controller accepts the route through the first listener only.
				Status: httpRouteStatus(gwParentRef("gateway-namespace", "test")),
			}},
			endpoints: []*endpoint.Endpoint{
				newTestEndpoint("foo.example.internal", "1.2.3.4"),
			},
		},
		{
			title: "OmittedGroupAllowedRouteKindTakesTheGatewayAPIRoute",
			config: &config.Config{
				GatewayNamespace: "gateway-namespace",
			},
			namespaces: namespaces("gateway-namespace", "route-namespace"),
			gateways: []*v1.Gateway{
				{
					ObjectMeta: objectMeta("gateway-namespace", "test"),
					Spec: v1.GatewaySpec{
						Listeners: []v1.Listener{{
							Protocol:      v1.HTTPProtocolType,
							AllowedRoutes: allowOmittedGroupHTTPRoute,
						}},
					},
					Status: gatewayStatus("1.2.3.4"),
				},
			},
			routes: []*v1.HTTPRoute{{
				ObjectMeta: objectMeta("route-namespace", "test"),
				Spec: v1.HTTPRouteSpec{
					Hostnames: hostnames("test.example.internal"),
					CommonRouteSpec: v1.CommonRouteSpec{
						ParentRefs: []v1.ParentReference{gwParentRef("gateway-namespace", "test")},
					},
				},
				Status: httpRouteStatus(gwParentRef("gateway-namespace", "test")),
			}},
			endpoints: []*endpoint.Endpoint{
				newTestEndpoint("test.example.internal", "1.2.3.4"),
			},
		},
		{
			title: "SourceAnnotation",
			config: &config.Config{
				GatewayNamespace: "gateway-namespace",
			},
			namespaces: namespaces("gateway-namespace", "route-namespace"),
			gateways: []*v1.Gateway{
				{
					ObjectMeta: objectMeta("gateway-namespace", "test"),
					Spec: v1.GatewaySpec{
						Listeners: []v1.Listener{{
							Protocol:      v1.HTTPProtocolType,
							AllowedRoutes: allowAllNamespaces,
						}},
					},
					Status: gatewayStatus("1.2.3.4"),
				},
			},
			routes: []*v1.HTTPRoute{
				{
					Name:        "route-test",
					Namespace:   "test",
					Annotations: map[string]string{annotations.GatewayHostnameSourceKey: "defined-hosts-only", annotations.HostnameKey: "test.org.internal"},
					Spec: v1.HTTPRouteSpec{
						Hostnames: hostnames("test.example.internal"),
						CommonRouteSpec: v1.CommonRouteSpec{
							ParentRefs: []v1.ParentReference{
								gwParentRef("gateway-namespace", "test"),
							},
						},
					},
					Status: httpRouteStatus(gwParentRef("gateway-namespace", "test")),
				},
			},
			endpoints: []*endpoint.Endpoint{
				newTestEndpoint("test.example.internal", "1.2.3.4"),
			},
		},
		{
			title: "OnlyAnnotationHost",
			config: &config.Config{
				GatewayNamespace: "gateway-namespace",
			},
			namespaces: namespaces("gateway-namespace", "route-namespace"),
			gateways: []*v1.Gateway{
				{
					ObjectMeta: objectMeta("gateway-namespace", "test"),
					Spec: v1.GatewaySpec{
						Listeners: []v1.Listener{{
							Protocol:      v1.HTTPProtocolType,
							AllowedRoutes: allowAllNamespaces,
						}},
					},
					Status: gatewayStatus("1.2.3.4"),
				},
			},
			routes: []*v1.HTTPRoute{
				{
					Name:        "route-test",
					Namespace:   "test",
					Annotations: map[string]string{annotations.GatewayHostnameSourceKey: "annotation-only", annotations.HostnameKey: "test.org.internal"},
					Spec: v1.HTTPRouteSpec{
						Hostnames: hostnames("test.example.internal"),
						CommonRouteSpec: v1.CommonRouteSpec{
							ParentRefs: []v1.ParentReference{
								gwParentRef("gateway-namespace", "test"),
							},
						},
					},
					Status: httpRouteStatus(gwParentRef("gateway-namespace", "test")),
				},
			},
			endpoints: []*endpoint.Endpoint{
				newTestEndpoint("test.org.internal", "1.2.3.4"),
			},
		},
		{
			// An empty entry would act as the listener-fallback sentinel and publish the wildcard.
			title:      "OnlyAnnotationHostTrailingCommaWildcardListener",
			config:     &config.Config{},
			namespaces: namespaces("default"),
			gateways: []*v1.Gateway{{
				ObjectMeta: objectMeta("default", "test"),
				Spec: v1.GatewaySpec{
					Listeners: []v1.Listener{{
						Protocol: v1.HTTPProtocolType,
						Hostname: new(v1.Hostname("*.example.internal")),
					}},
				},
				Status: gatewayStatus("1.2.3.4"),
			}},
			routes: []*v1.HTTPRoute{{
				Name:      "annotated-route",
				Namespace: "default",
				Annotations: map[string]string{
					annotations.GatewayHostnameSourceKey: "annotation-only",
					annotations.HostnameKey:              "app.example.internal,",
				},
				Spec: v1.HTTPRouteSpec{
					CommonRouteSpec: v1.CommonRouteSpec{
						ParentRefs: []v1.ParentReference{
							gwParentRef("default", "test"),
						},
					},
				},
				Status: httpRouteStatus(gwParentRef("default", "test")),
			}},
			endpoints: []*endpoint.Endpoint{
				newTestEndpoint("app.example.internal", "1.2.3.4"),
			},
		},
		{
			title:      "OnlyAnnotationHostEmptyValue",
			config:     &config.Config{},
			namespaces: namespaces("default"),
			gateways: []*v1.Gateway{{
				ObjectMeta: objectMeta("default", "test"),
				Spec: v1.GatewaySpec{
					Listeners: []v1.Listener{{
						Protocol: v1.HTTPProtocolType,
						Hostname: new(v1.Hostname("listener.example.internal")),
					}},
				},
				Status: gatewayStatus("1.2.3.4"),
			}},
			routes: []*v1.HTTPRoute{{
				Name:      "annotated-route",
				Namespace: "default",
				Annotations: map[string]string{
					annotations.GatewayHostnameSourceKey: "annotation-only",
					annotations.HostnameKey:              "",
				},
				Spec: v1.HTTPRouteSpec{
					Hostnames: hostnames("listener.example.internal"),
					CommonRouteSpec: v1.CommonRouteSpec{
						ParentRefs: []v1.ParentReference{
							gwParentRef("default", "test"),
						},
					},
				},
				Status: httpRouteStatus(gwParentRef("default", "test")),
			}},
			endpoints: nil,
		},
		{
			title:      "OnlyAnnotationHostNonMatchingListener",
			config:     &config.Config{},
			namespaces: namespaces("default"),
			gateways: []*v1.Gateway{{
				ObjectMeta: objectMeta("default", "test"),
				Spec: v1.GatewaySpec{
					Listeners: []v1.Listener{{
						Protocol: v1.HTTPProtocolType,
						Hostname: new(v1.Hostname("mywebsite.example.com")),
					}},
				},
				Status: gatewayStatus("1.2.3.4"),
			}},
			routes: []*v1.HTTPRoute{{
				Name:      "annotated-route",
				Namespace: "default",
				Annotations: map[string]string{
					annotations.GatewayHostnameSourceKey: "annotation-only",
					annotations.HostnameKey:              "mywebsite.gtw.prod.example.com",
				},
				Spec: v1.HTTPRouteSpec{
					Hostnames: hostnames("mywebsite.example.com"),
					CommonRouteSpec: v1.CommonRouteSpec{
						ParentRefs: []v1.ParentReference{
							gwParentRef("default", "test"),
						},
					},
				},
				Status: httpRouteStatus(gwParentRef("default", "test")),
			}},
			endpoints: []*endpoint.Endpoint{
				newTestEndpoint("mywebsite.gtw.prod.example.com", "1.2.3.4"),
			},
		},
		{
			title:      "OnlyAnnotationHostMixedCase",
			config:     &config.Config{},
			namespaces: namespaces("default"),
			gateways: []*v1.Gateway{{
				ObjectMeta: objectMeta("default", "test"),
				Spec: v1.GatewaySpec{
					Listeners: []v1.Listener{{
						Protocol: v1.HTTPProtocolType,
						Hostname: new(v1.Hostname("mywebsite.example.com")),
					}},
				},
				Status: gatewayStatus("1.2.3.4"),
			}},
			routes: []*v1.HTTPRoute{{
				Name:      "annotated-route",
				Namespace: "default",
				Annotations: map[string]string{
					annotations.GatewayHostnameSourceKey: "Annotation-Only",
					annotations.HostnameKey:              "MyWebsite.GTW.Prod.Example.com",
				},
				Spec: v1.HTTPRouteSpec{
					Hostnames: hostnames("mywebsite.example.com"),
					CommonRouteSpec: v1.CommonRouteSpec{
						ParentRefs: []v1.ParentReference{
							gwParentRef("default", "test"),
						},
					},
				},
				Status: httpRouteStatus(gwParentRef("default", "test")),
			}},
			endpoints: []*endpoint.Endpoint{
				newTestEndpoint("mywebsite.gtw.prod.example.com", "1.2.3.4"),
			},
		},
		{
			// An invalid value falls back to the default, which narrows the annotation to the listener.
			title:      "InvalidSourceAnnotationNonMatchingListener",
			config:     &config.Config{},
			namespaces: namespaces("default"),
			gateways: []*v1.Gateway{{
				ObjectMeta: objectMeta("default", "test"),
				Spec: v1.GatewaySpec{
					Listeners: []v1.Listener{{
						Protocol: v1.HTTPProtocolType,
						Hostname: new(v1.Hostname("mywebsite.example.com")),
					}},
				},
				Status: gatewayStatus("1.2.3.4"),
			}},
			routes: []*v1.HTTPRoute{{
				Name:      "annotated-route",
				Namespace: "default",
				Annotations: map[string]string{
					annotations.GatewayHostnameSourceKey: "annotation_only",
					annotations.HostnameKey:              "mywebsite.gtw.prod.example.com",
				},
				Spec: v1.HTTPRouteSpec{
					Hostnames: hostnames("mywebsite.example.com"),
					CommonRouteSpec: v1.CommonRouteSpec{
						ParentRefs: []v1.ParentReference{
							gwParentRef("default", "test"),
						},
					},
				},
				Status: httpRouteStatus(gwParentRef("default", "test")),
			}},
			endpoints: []*endpoint.Endpoint{
				newTestEndpoint("mywebsite.example.com", "1.2.3.4"),
			},
		},
		{
			// The annotation is published as written, not narrowed to the listener hostname.
			title:      "OnlyAnnotationWildcardHostNonWildcardListener",
			config:     &config.Config{},
			namespaces: namespaces("default"),
			gateways: []*v1.Gateway{{
				ObjectMeta: objectMeta("default", "test"),
				Spec: v1.GatewaySpec{
					Listeners: []v1.Listener{{
						Protocol: v1.HTTPProtocolType,
						Hostname: new(v1.Hostname("foo.example.internal")),
					}},
				},
				Status: gatewayStatus("1.2.3.4"),
			}},
			routes: []*v1.HTTPRoute{{
				Name:      "annotated-route",
				Namespace: "default",
				Annotations: map[string]string{
					annotations.GatewayHostnameSourceKey: "annotation-only",
					annotations.HostnameKey:              "*.example.internal",
				},
				Spec: v1.HTTPRouteSpec{
					CommonRouteSpec: v1.CommonRouteSpec{
						ParentRefs: []v1.ParentReference{
							gwParentRef("default", "test"),
						},
					},
				},
				Status: httpRouteStatus(gwParentRef("default", "test")),
			}},
			endpoints: []*endpoint.Endpoint{
				newTestEndpoint("*.example.internal", "1.2.3.4"),
			},
		},
		{
			title:      "OnlyAnnotationHostIPAddress",
			config:     &config.Config{},
			namespaces: namespaces("default"),
			gateways: []*v1.Gateway{{
				ObjectMeta: objectMeta("default", "test"),
				Spec: v1.GatewaySpec{
					Listeners: []v1.Listener{{
						Protocol: v1.HTTPProtocolType,
						Hostname: new(v1.Hostname("foo.example.internal")),
					}},
				},
				Status: gatewayStatus("1.2.3.4"),
			}},
			routes: []*v1.HTTPRoute{{
				Name:      "annotated-route",
				Namespace: "default",
				Annotations: map[string]string{
					annotations.GatewayHostnameSourceKey: "annotation-only",
					annotations.HostnameKey:              "1.2.3.4",
				},
				Spec: v1.HTTPRouteSpec{
					CommonRouteSpec: v1.CommonRouteSpec{
						ParentRefs: []v1.ParentReference{
							gwParentRef("default", "test"),
						},
					},
				},
				Status: httpRouteStatus(gwParentRef("default", "test")),
			}},
			endpoints: nil,
		},
		{
			title:      "OnlyAnnotationHostRouteNotAccepted",
			config:     &config.Config{},
			namespaces: namespaces("default"),
			gateways: []*v1.Gateway{{
				ObjectMeta: objectMeta("default", "test"),
				Spec: v1.GatewaySpec{
					Listeners: []v1.Listener{{
						Protocol: v1.HTTPProtocolType,
						Hostname: new(v1.Hostname("foo.example.internal")),
					}},
				},
				Status: gatewayStatus("1.2.3.4"),
			}},
			routes: []*v1.HTTPRoute{{
				Name:      "annotated-route",
				Namespace: "default",
				Annotations: map[string]string{
					annotations.GatewayHostnameSourceKey: "annotation-only",
					annotations.HostnameKey:              "app.other.internal",
				},
				Spec: v1.HTTPRouteSpec{
					CommonRouteSpec: v1.CommonRouteSpec{
						ParentRefs: []v1.ParentReference{
							gwParentRef("default", "test"),
						},
					},
				},
				Status: rsWithoutAccepted(httpRouteStatus(gwParentRef("default", "test"))),
			}},
			endpoints: nil,
		},
		{
			title:      "OnlyAnnotationHostSectionNameMatch",
			config:     &config.Config{},
			namespaces: namespaces("default"),
			gateways: []*v1.Gateway{{
				ObjectMeta: objectMeta("default", "test"),
				Spec: v1.GatewaySpec{
					Listeners: []v1.Listener{
						{
							Name:          "foo",
							Protocol:      v1.HTTPProtocolType,
							Hostname:      new(v1.Hostname("foo.example.internal")),
							AllowedRoutes: allowCoreGroupHTTPRoute,
						},
						{
							Name:     "bar",
							Protocol: v1.HTTPProtocolType,
							Hostname: new(v1.Hostname("bar.example.internal")),
						},
					},
				},
				Status: gatewayStatus("1.2.3.4"),
			}},
			routes: []*v1.HTTPRoute{{
				Name:      "annotated-route",
				Namespace: "default",
				Annotations: map[string]string{
					annotations.GatewayHostnameSourceKey: "annotation-only",
					annotations.HostnameKey:              "app.other.internal",
				},
				Spec: v1.HTTPRouteSpec{
					CommonRouteSpec: v1.CommonRouteSpec{
						ParentRefs: []v1.ParentReference{
							gwParentRef("default", "test", withSectionName("bar")),
						},
					},
				},
				Status: httpRouteStatus(gwParentRef("default", "test", withSectionName("bar"))),
			}},
			endpoints: []*endpoint.Endpoint{
				newTestEndpoint("app.other.internal", "1.2.3.4"),
			},
		},
		{
			// annotation-only skips hostname matching, not the listener's allowedRoutes.
			title:      "OnlyAnnotationHostSectionNameNotAllowed",
			config:     &config.Config{},
			namespaces: namespaces("default"),
			gateways: []*v1.Gateway{{
				ObjectMeta: objectMeta("default", "test"),
				Spec: v1.GatewaySpec{
					Listeners: []v1.Listener{
						{
							Name:          "foo",
							Protocol:      v1.HTTPProtocolType,
							Hostname:      new(v1.Hostname("foo.example.internal")),
							AllowedRoutes: allowCoreGroupHTTPRoute,
						},
						{
							Name:     "bar",
							Protocol: v1.HTTPProtocolType,
							Hostname: new(v1.Hostname("bar.example.internal")),
						},
					},
				},
				Status: gatewayStatus("1.2.3.4"),
			}},
			routes: []*v1.HTTPRoute{{
				Name:      "annotated-route",
				Namespace: "default",
				Annotations: map[string]string{
					annotations.GatewayHostnameSourceKey: "annotation-only",
					annotations.HostnameKey:              "app.other.internal",
				},
				Spec: v1.HTTPRouteSpec{
					CommonRouteSpec: v1.CommonRouteSpec{
						ParentRefs: []v1.ParentReference{
							gwParentRef("default", "test", withSectionName("foo")),
						},
					},
				},
				Status: httpRouteStatus(gwParentRef("default", "test", withSectionName("foo"))),
			}},
			endpoints: nil,
		},
		{
			// The annotation does not say which parent a hostname belongs to, so every
			// hostname gets the targets of every parent that accepts the route.
			title:      "OnlyAnnotationHostTwoParents",
			config:     &config.Config{},
			namespaces: namespaces("default"),
			gateways: []*v1.Gateway{
				{
					ObjectMeta: objectMeta("default", "public"),
					Spec: v1.GatewaySpec{
						Listeners: []v1.Listener{{
							Protocol: v1.HTTPProtocolType,
							Hostname: new(v1.Hostname("public.example.internal")),
						}},
					},
					Status: gatewayStatus("1.1.1.1"),
				},
				{
					ObjectMeta: objectMeta("default", "private"),
					Spec: v1.GatewaySpec{
						Listeners: []v1.Listener{{
							Protocol: v1.HTTPProtocolType,
							Hostname: new(v1.Hostname("private.example.internal")),
						}},
					},
					Status: gatewayStatus("10.0.0.1"),
				},
			},
			routes: []*v1.HTTPRoute{{
				Name:      "annotated-route",
				Namespace: "default",
				Annotations: map[string]string{
					annotations.GatewayHostnameSourceKey: "annotation-only",
					annotations.HostnameKey:              "app.one.internal, app.two.internal",
				},
				Spec: v1.HTTPRouteSpec{
					CommonRouteSpec: v1.CommonRouteSpec{
						ParentRefs: []v1.ParentReference{
							gwParentRef("default", "public"),
							gwParentRef("default", "private"),
						},
					},
				},
				Status: httpRouteStatus(
					gwParentRef("default", "public"),
					gwParentRef("default", "private"),
				),
			}},
			endpoints: []*endpoint.Endpoint{
				newTestEndpoint("app.one.internal", "1.1.1.1", "10.0.0.1"),
				newTestEndpoint("app.two.internal", "1.1.1.1", "10.0.0.1"),
			},
		},
		{
			title:      "InvalidSourceAnnotation",
			config:     &config.Config{},
			namespaces: namespaces("default"),
			gateways: []*v1.Gateway{{
				ObjectMeta: objectMeta("default", "test"),
				Spec: v1.GatewaySpec{
					Listeners: []v1.Listener{{Protocol: v1.HTTPProtocolType}},
				},
				Status: gatewayStatus("1.2.3.4"),
			}},
			routes: []*v1.HTTPRoute{{
				Name:      "invalid-annotation",
				Namespace: "default",
				Annotations: map[string]string{
					annotations.GatewayHostnameSourceKey: "invalid-value",
					annotations.HostnameKey:              "annotation.invalid.internal",
				},
				Spec: v1.HTTPRouteSpec{
					Hostnames: hostnames("route.invalid.internal"),
					CommonRouteSpec: v1.CommonRouteSpec{
						ParentRefs: []v1.ParentReference{
							gwParentRef("default", "test"),
						},
					},
				},
				Status: httpRouteStatus(gwParentRef("default", "test")),
			}},
			endpoints: []*endpoint.Endpoint{
				newTestEndpoint("route.invalid.internal", "1.2.3.4"),
				newTestEndpoint("annotation.invalid.internal", "1.2.3.4"),
			},
			logExpectations: []string{
				"Invalid value for \"external-dns.kubernetes.io/gateway-hostname-source\" on default/invalid-annotation: \"invalid-value\". Falling back to default behavior.",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.title, func(t *testing.T) {
			if len(tt.logExpectations) == 0 {
				t.Parallel()
			}

			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()

			gwClient := gatewayfake.NewSimpleClientset()
			for _, gw := range tt.gateways {
				_, err := gwClient.GatewayV1().Gateways(gw.Namespace).Create(ctx, gw, metav1.CreateOptions{})
				require.NoError(t, err, "failed to create Gateway")

			}
			for _, rt := range tt.routes {
				_, err := gwClient.GatewayV1().HTTPRoutes(rt.Namespace).Create(ctx, rt, metav1.CreateOptions{})
				require.NoError(t, err, "failed to create HTTPRoute")
			}
			kubeClient := kubefake.NewClientset()
			for _, ns := range tt.namespaces {
				_, err := kubeClient.CoreV1().Namespaces().Create(ctx, ns, metav1.CreateOptions{})
				require.NoError(t, err, "failed to create Namespace")
			}

			clients := new(testutils.MockClientGenerator)
			clients.On("GatewayClient").Return(gwClient, nil)
			clients.On("KubeClient").Return(kubeClient, nil)

			src, err := NewGatewayHTTPRouteSource(ctx, clients, tt.config)
			require.NoError(t, err, "failed to create Gateway HTTPRoute Source")

			hook := logtest.LogsUnderTestWithLogLevel(log.DebugLevel, t)

			endpoints, err := src.Endpoints(ctx)
			require.NoError(t, err, "failed to get Endpoints")
			testutils.ValidateEndpoints(t, endpoints, tt.endpoints)

			for _, msg := range tt.logExpectations {
				logtest.TestHelperLogContains(msg, hook, t)
			}
		})
	}
}

func TestGatewayHTTPRouteSource_RouteInformerTransform(t *testing.T) {
	t.Parallel()

	gwClient := gatewayfake.NewSimpleClientset()
	kubeClient := kubefake.NewClientset()

	rt := &v1.HTTPRoute{ObjectMeta: informerTransformObjectMeta()}
	require.Contains(t, rt.GetAnnotations(), corev1.LastAppliedConfigAnnotation)
	require.NotEmpty(t, rt.GetManagedFields())

	_, err := gwClient.GatewayV1().HTTPRoutes(rt.GetNamespace()).Create(t.Context(), rt, metav1.CreateOptions{})
	require.NoError(t, err)

	clients := new(testutils.MockClientGenerator)
	clients.On("GatewayClient").Return(gwClient, nil)
	clients.On("KubeClient").Return(kubeClient, nil)

	source, err := NewGatewayHTTPRouteSource(t.Context(), clients, &config.Config{})
	require.NoError(t, err)
	require.IsType(t, &gatewayRouteSource{}, source)

	testInformerTransformHelper(t,
		source.(*gatewayRouteSource).rtInformer.Informer(),
		rt,
		withRemovedLastAppliedConfigAnnotation(),
		withRemovedManagedFields(),
	)
}

func TestGatewayHTTPRouteSource_InformerTransform(t *testing.T) {
	t.Parallel()

	gwClient := gatewayfake.NewSimpleClientset()
	kubeClient := kubefake.NewClientset()

	// Create Gateway with fields that the transformer should strip.
	gw := &v1.Gateway{
		ObjectMeta: informerTransformObjectMeta(),
		Spec:       v1.GatewaySpec{GatewayClassName: "test"},
		Status: v1.GatewayStatus{
			Conditions: []metav1.Condition{{Type: "Ready", Status: metav1.ConditionTrue}},
		},
	}
	require.Contains(t, gw.GetAnnotations(), corev1.LastAppliedConfigAnnotation)
	require.NotEmpty(t, gw.GetManagedFields())
	require.NotEmpty(t, gw.Status.Conditions)

	_, err := gwClient.GatewayV1().Gateways(gw.GetNamespace()).Create(t.Context(), gw, metav1.CreateOptions{})
	require.NoError(t, err)

	clients := new(testutils.MockClientGenerator)
	clients.On("GatewayClient").Return(gwClient, nil)
	clients.On("KubeClient").Return(kubeClient, nil)

	source, err := NewGatewayHTTPRouteSource(t.Context(), clients, &config.Config{})
	require.NoError(t, err)
	require.IsType(t, &gatewayRouteSource{}, source)

	gatewaySrc := source.(*gatewayRouteSource)

	testInformerTransformHelper(t,
		gatewaySrc.gwInformer.Informer(),
		gw,
		withRemovedLastAppliedConfigAnnotation(),
		withRemovedManagedFields(),
		withRemovedStatusConditions(),
	)
}

func TestGatewayHTTPRouteIndexer(t *testing.T) {
	t.Parallel()

	fromAll := v1.NamespacesFromAll

	makeRoute := func(namespace, name string, ann, lbls map[string]string) *v1.HTTPRoute {
		allAnn := map[string]string{annotations.HostnameKey: name + ".example.com"}
		maps.Copy(allAnn, ann)
		return &v1.HTTPRoute{
			Namespace:   namespace,
			Name:        name,
			Annotations: allAnn,
			Labels:      lbls,
			Spec: v1.HTTPRouteSpec{
				CommonRouteSpec: v1.CommonRouteSpec{
					ParentRefs: []v1.ParentReference{gwParentRef("default", "gw")},
				},
			},
			Status: httpRouteStatus(gwParentRef("default", "gw")),
		}
	}

	for _, tc := range []struct {
		name             string
		annotationFilter string
		labelFilter      string
		routes           []*v1.HTTPRoute
		wantCount        int
	}{
		{
			name: "no filters — all namespaces included",
			routes: []*v1.HTTPRoute{
				makeRoute("default", "r1", nil, nil),
				makeRoute("staging", "r2", nil, nil),
				makeRoute("production", "r3", nil, nil),
			},
			wantCount: 3,
		},
		{
			name:             "annotation filter matches",
			annotationFilter: "external-dns.kubernetes.io/managed=true",
			routes: []*v1.HTTPRoute{
				makeRoute("default", "r1", map[string]string{"external-dns.kubernetes.io/managed": "true"}, nil),
				makeRoute("default", "r2", nil, nil),
			},
			wantCount: 1,
		},
		{
			name:        "label filter matches",
			labelFilter: "tier=external",
			routes: []*v1.HTTPRoute{
				makeRoute("default", "r1", nil, map[string]string{"tier": "external"}),
				makeRoute("default", "r2", nil, map[string]string{"tier": "internal"}),
			},
			wantCount: 1,
		},
		{
			name:             "annotation and label filter combined",
			annotationFilter: "external-dns.kubernetes.io/managed=true",
			labelFilter:      "tier=external",
			routes: []*v1.HTTPRoute{
				makeRoute("default", "r1",
					map[string]string{"external-dns.kubernetes.io/managed": "true"},
					map[string]string{"tier": "external"}),
				makeRoute("default", "r2",
					map[string]string{"external-dns.kubernetes.io/managed": "true"},
					map[string]string{"tier": "internal"}),
			},
			wantCount: 1,
		},
		{
			name:             "no-match annotation filter",
			annotationFilter: "external-dns.kubernetes.io/managed=true",
			routes: []*v1.HTTPRoute{
				makeRoute("default", "r1", nil, nil),
				makeRoute("default", "r2", nil, nil),
			},
			wantCount: 0,
		},
		{
			name: "controller mismatch is excluded",
			routes: []*v1.HTTPRoute{
				makeRoute("default", "r1",
					map[string]string{annotations.ControllerKey: "other-controller"},
					nil),
			},
			wantCount: 0,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()

			gwClient := gatewayfake.NewSimpleClientset()
			kubeClient := kubefake.NewClientset()

			gw := &v1.Gateway{
				Namespace: "default", Name: "gw",
				Spec: v1.GatewaySpec{
					Listeners: []v1.Listener{{
						Protocol: v1.HTTPProtocolType,
						AllowedRoutes: &v1.AllowedRoutes{
							Namespaces: &v1.RouteNamespaces{From: &fromAll},
						},
					}},
				},
				Status: gatewayStatus("1.2.3.4"),
			}
			_, err := gwClient.GatewayV1().Gateways("default").Create(ctx, gw, metav1.CreateOptions{})
			require.NoError(t, err)

			for _, rt := range tc.routes {
				_, err := gwClient.GatewayV1().HTTPRoutes(rt.Namespace).Create(ctx, rt, metav1.CreateOptions{})
				require.NoError(t, err)
			}

			clients := new(testutils.MockClientGenerator)
			clients.On("GatewayClient").Return(gwClient, nil)
			clients.On("KubeClient").Return(kubeClient, nil)

			src, err := NewGatewayHTTPRouteSource(ctx, clients, &config.Config{
				AnnotationFilter: parseLabelSelectorOrEverything(t, tc.annotationFilter),
				LabelFilter:      parseLabelSelectorOrEverything(t, tc.labelFilter),
			})
			require.NoError(t, err)

			endpoints, err := src.Endpoints(ctx)
			require.NoError(t, err)
			assert.Len(t, endpoints, tc.wantCount)
		})
	}
}
