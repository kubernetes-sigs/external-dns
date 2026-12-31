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

package source

import (
	"context"
	"fmt"
	"time"

	routev1 "github.com/openshift/api/route/v1"
	"github.com/openshift/client-go/route/clientset/versioned"
	extInformers "github.com/openshift/client-go/route/informers/externalversions"
	routeInformer "github.com/openshift/client-go/route/informers/externalversions/route/v1"
	log "github.com/sirupsen/logrus"
	corev1 "k8s.io/api/core/v1"

	"sigs.k8s.io/external-dns/source/config"
	"sigs.k8s.io/external-dns/source/types"

	"sigs.k8s.io/external-dns/endpoint"
	"sigs.k8s.io/external-dns/pkg/events"
	"sigs.k8s.io/external-dns/source/annotations"
	"sigs.k8s.io/external-dns/source/informers"
	"sigs.k8s.io/external-dns/source/template"
)

// ocpRouteSource is an implementation of Source for OpenShift Route objects.
// The Route implementation will use the Route spec.host field for the hostname,
// and the Route status' canonicalHostname field as the target.
// The annotations.TargetKey can be used to explicitly set an alternative
// endpoint, if desired.
//
// +externaldns:source:name=openshift-route
// +externaldns:source:category=OpenShift
// +externaldns:source:description=Creates DNS entries from OpenShift Route resources
// +externaldns:source:resources=Route.route.openshift.io
// +externaldns:source:filters=annotation,label
// +externaldns:source:namespace=all,single,multiple
// +externaldns:source:fqdn-template=true
// +externaldns:source:events=true
// +externaldns:source:provider-specific=true
type ocpRouteSource struct {
	templateEngine           template.Engine
	ignoreHostnameAnnotation bool
	routeInformers           *informers.Informers[routeInformer.RouteInformer]
	ocpRouterName            string
}

// NewOcpRouteSource creates a new ocpRouteSource with the given config.
func NewOcpRouteSource(
	ctx context.Context,
	ocpClient versioned.Interface,
	cfg *config.Config,
) (Source, error) {
	// Use a shared informer to listen for add/update/delete of Routes in the specified namespace.
	// Set resync period to 0, to prevent processing when nothing has changed.
	factories := informers.NewFactories(cfg.Namespaces, func(namespace string) extInformers.SharedInformerFactory {
		return extInformers.NewSharedInformerFactoryWithOptions(ocpClient, 0*time.Second, extInformers.WithNamespace(namespace))
	})
	routeInformers := informers.Map(factories, func(_ string, factory extInformers.SharedInformerFactory) routeInformer.RouteInformer {
		return factory.Route().V1().Routes()
	})

	routeInformers.MustSetTransform(informers.TransformerWithOptions[*routev1.Route](
		informers.TransformRemoveManagedFields(),
		informers.TransformRemoveLastAppliedConfig(),
	))

	routeInformers.MustAddIndexers(informers.IndexerWithOptions[*routev1.Route](
		informers.IndexSelectorWithAnnotationFilter(cfg.AnnotationFilter),
		informers.IndexSelectorWithLabelSelector(cfg.LabelFilter),
		informers.IndexSelectorWithConditions(annotations.IsControllerMatch[*routev1.Route]),
	))

	// Add default resource event handlers to properly initialize informer.
	routeInformers.MustAddEventHandler(informers.DefaultEventHandler())

	factories.Start(ctx.Done())

	// wait for the local caches to be populated.
	if err := informers.WaitForCacheSyncAll(ctx, factories, cfg.CacheSyncTimeout()); err != nil {
		return nil, err
	}

	return &ocpRouteSource{
		templateEngine:           cfg.TemplateEngine,
		ignoreHostnameAnnotation: cfg.IgnoreHostnameAnnotation,
		routeInformers:           routeInformers,
		ocpRouterName:            cfg.OCPRouterName,
	}, nil
}

func (ors *ocpRouteSource) AddEventHandler(_ context.Context, handler func()) {
	log.Debug("Adding event handler for openshift route")

	// Right now there is no way to remove event handler from informer, see:
	// https://github.com/kubernetes/kubernetes/issues/79610
	ors.routeInformers.MustAddEventHandler(eventHandlerFunc(handler))
}

// Endpoints returns endpoint objects for each host-target combination that should be processed.
// Retrieves all OpenShift Route resources on all namespaces, unless an explicit namespace
// is specified in ocpRouteSource.
func (ors *ocpRouteSource) Endpoints(_ context.Context) ([]*endpoint.Endpoint, error) {
	ocpRoutes := informers.ListIndexedAll[*routev1.Route](ors.routeInformers.Indexers()...)

	var endpoints []*endpoint.Endpoint

	for _, ocpRoute := range ocpRoutes {
		annotationTargets := annotations.TargetsFromTargetAnnotation(ocpRoute.Annotations)
		routeTargets := annotationTargets
		if len(routeTargets) == 0 {
			routeTargets, _ = ors.getTargetsFromRouteStatus(ocpRoute.Status)
		}

		// apply template if host is missing on OpenShift Route
		orEndpoints, err := ors.templateEngine.Apply(
			ors.endpointsFromOcpRoute(ocpRoute, ors.ignoreHostnameAnnotation),
			ocpRoute,
			template.WithResourceTargets(routeTargets),
			template.WithAnnotationTargets(annotationTargets),
			template.WithEndpointBuilder(func(hostnames, targets []string) ([]*endpoint.Endpoint, error) {
				return ors.endpointsFromTemplate(ocpRoute, hostnames, targets), nil
			}),
		)
		if err != nil {
			return nil, err
		}

		if endpoint.IsEmptyEndpoints(orEndpoints, types.OpenShiftRoute, ocpRoute) {
			continue
		}

		endpoint.AttachRefObject(orEndpoints, events.NewObjectReference(ocpRoute, types.OpenShiftRoute))

		log.Debugf("Endpoints generated from OpenShift Route: %s/%s: %v", ocpRoute.Namespace, ocpRoute.Name, orEndpoints)
		endpoints = append(endpoints, orEndpoints...)
	}

	return endpoint.MergeEndpoints(endpoints), nil
}

func (ors *ocpRouteSource) endpointsFromTemplate(ocpRoute *routev1.Route, hostnames []string, targets endpoint.Targets) []*endpoint.Endpoint {
	resource := fmt.Sprintf("route/%s/%s", ocpRoute.Namespace, ocpRoute.Name)

	ttl := annotations.TTLFromAnnotations(ocpRoute.Annotations, resource)

	providerSpecific, setIdentifier := annotations.ProviderSpecificAnnotations(ocpRoute.Annotations)

	var endpoints []*endpoint.Endpoint
	for _, hostname := range hostnames {
		endpoints = append(endpoints, endpoint.EndpointsForHostname(hostname, targets, ttl, providerSpecific, setIdentifier, resource)...)
	}
	return endpoints
}

// endpointsFromOcpRoute extracts the endpoints from a OpenShift Route object
func (ors *ocpRouteSource) endpointsFromOcpRoute(ocpRoute *routev1.Route, ignoreHostnameAnnotation bool) []*endpoint.Endpoint {
	var endpoints []*endpoint.Endpoint

	resource := fmt.Sprintf("route/%s/%s", ocpRoute.Namespace, ocpRoute.Name)

	ttl := annotations.TTLFromAnnotations(ocpRoute.Annotations, resource)

	targets := annotations.TargetsFromTargetAnnotation(ocpRoute.Annotations)
	targetsFromRoute, host := ors.getTargetsFromRouteStatus(ocpRoute.Status)

	if len(targets) == 0 {
		targets = targetsFromRoute
	}

	providerSpecific, setIdentifier := annotations.ProviderSpecificAnnotations(ocpRoute.Annotations)

	if host != "" {
		endpoints = append(endpoints, endpoint.EndpointsForHostname(host, targets, ttl, providerSpecific, setIdentifier, resource)...)
	}

	// Skip endpoints if we do not want entries from annotations
	if !ignoreHostnameAnnotation {
		hostnameList := annotations.HostnamesFromAnnotations(ocpRoute.Annotations)
		for _, hostname := range hostnameList {
			endpoints = append(endpoints, endpoint.EndpointsForHostname(hostname, targets, ttl, providerSpecific, setIdentifier, resource)...)
		}
	}
	return endpoints
}

// getTargetsFromRouteStatus returns the router's canonical hostname and host
// either for the given router if it admitted the route
// or for the first (in the status list) router that admitted the route.
func (ors *ocpRouteSource) getTargetsFromRouteStatus(status routev1.RouteStatus) (endpoint.Targets, string) {
	for _, ing := range status.Ingress {
		// if this Ingress didn't admit the route or it doesn't have the canonical hostname, then ignore it
		if ingressConditionStatus(&ing, routev1.RouteAdmitted) != corev1.ConditionTrue || ing.RouterCanonicalHostname == "" {
			continue
		}

		// if the router name is specified for the Route source and it matches the route's ingress name, then return it
		if ors.ocpRouterName != "" && ors.ocpRouterName == ing.RouterName {
			return endpoint.Targets{ing.RouterCanonicalHostname}, ing.Host
		}

		// if the router name is not specified in the Route source then return the first ingress
		if ors.ocpRouterName == "" {
			return endpoint.Targets{ing.RouterCanonicalHostname}, ing.Host
		}
	}
	return endpoint.Targets{}, ""
}

func ingressConditionStatus(ingress *routev1.RouteIngress, t routev1.RouteIngressConditionType) corev1.ConditionStatus {
	for _, condition := range ingress.Conditions {
		if t != condition.Type {
			continue
		}
		return condition.Status
	}
	return corev1.ConditionUnknown
}
