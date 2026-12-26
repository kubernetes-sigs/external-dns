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

	log "github.com/sirupsen/logrus"
	rgv1 "github.com/szuecs/routegroup-client/apis/zalando.org/v1"
	rgversioned "github.com/szuecs/routegroup-client/client/clientset/versioned"
	rginformers "github.com/szuecs/routegroup-client/client/informers/externalversions"
	rginformersv1 "github.com/szuecs/routegroup-client/client/informers/externalversions/zalando.org/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"sigs.k8s.io/external-dns/endpoint"
	"sigs.k8s.io/external-dns/pkg/events"
	"sigs.k8s.io/external-dns/source/annotations"
	"sigs.k8s.io/external-dns/source/config"
	"sigs.k8s.io/external-dns/source/informers"
	"sigs.k8s.io/external-dns/source/template"
	"sigs.k8s.io/external-dns/source/types"
)

// +externaldns:source:name=skipper-routegroup
// +externaldns:source:category=Ingress Controllers
// +externaldns:source:description=Creates DNS entries from Skipper RouteGroup resources
// +externaldns:source:resources=RouteGroup.zalando.org
// +externaldns:source:filters=annotation,label
// +externaldns:source:namespace=all,single,multiple
// +externaldns:source:fqdn-template=true
// +externaldns:source:provider-specific=true
// +externaldns:source:events=true
type routeGroupSource struct {
	templateEngine           template.Engine
	ignoreHostnameAnnotation bool
	rgInformers              *informers.Informers[rginformersv1.RouteGroupInformer]
}

// routeGroupWrapper adds a Metadata() accessor to *rgv1.RouteGroup so that
// fqdn templates using {{.Metadata.Name}} continue to work alongside the
// canonical {{.Name}} form.
//
// Deprecated: use top-level fields directly (e.g. {{.Name}} instead of {{.Metadata.Name}}).
type routeGroupWrapper struct {
	*rgv1.RouteGroup
}

// Metadata returns the ObjectMeta for backward-compatible template access.
//
// Deprecated: use top-level fields directly (e.g. {{.Name}} instead of {{.Metadata.Name}}).
func (w *routeGroupWrapper) Metadata() *metav1.ObjectMeta {
	return &w.ObjectMeta
}

// NewRouteGroupSource creates a new routeGroupSource with the given config.
func NewRouteGroupSource(ctx context.Context, client rgversioned.Interface, cfg *config.Config) (Source, error) {
	factories := informers.NewFactories(cfg.Namespaces, func(namespace string) rginformers.SharedInformerFactory {
		return rginformers.NewSharedInformerFactoryWithOptions(client, 0, rginformers.WithNamespace(namespace))
	})
	// The reflector retries a failing List until WaitForCacheSync gives up a minute later,
	// so probe up front: a missing CRD should fail startup at once, and say so.
	for _, namespace := range factories.Namespaces() {
		if _, err := client.ZalandoV1().RouteGroups(namespace).List(ctx, metav1.ListOptions{Limit: 1}); err != nil {
			if apierrors.IsNotFound(err) {
				return nil, fmt.Errorf("--source=skipper-routegroup requires the RouteGroup CRD (routegroups.zalando.org) to be installed: %w", err)
			}
			return nil, fmt.Errorf("failed to list RouteGroups: %w", err)
		}
	}

	rgInformers := informers.Map(factories, func(_ string, factory rginformers.SharedInformerFactory) rginformersv1.RouteGroupInformer {
		return factory.Zalando().V1().RouteGroups()
	})

	rgInformers.MustAddIndexers(informers.IndexerWithOptions[*rgv1.RouteGroup](
		informers.IndexSelectorWithAnnotationFilter(cfg.AnnotationFilter),
		informers.IndexSelectorWithLabelSelector(cfg.LabelFilter),
		informers.IndexSelectorWithConditions(annotations.IsControllerMatch[*rgv1.RouteGroup]),
	))

	rgInformers.MustSetTransform(informers.TransformerWithOptions[*rgv1.RouteGroup](
		informers.TransformRemoveManagedFields(),
		informers.TransformRemoveLastAppliedConfig(),
	))

	// Add default resource event handlers to properly initialize informer.
	rgInformers.MustAddEventHandler(informers.DefaultEventHandler())

	factories.Start(ctx.Done())

	// wait for the local caches to be populated.
	if err := informers.WaitForCacheSyncAll(ctx, factories, cfg.CacheSyncTimeout()); err != nil {
		return nil, err
	}

	return &routeGroupSource{
		templateEngine:           cfg.TemplateEngine,
		ignoreHostnameAnnotation: cfg.IgnoreHostnameAnnotation,
		rgInformers:              rgInformers,
	}, nil
}

// AddEventHandler adds an event handler that can be triggered on RouteGroup changes.
func (sc *routeGroupSource) AddEventHandler(_ context.Context, handler func()) {
	log.Debug("Adding event handler for routegroup")
	sc.rgInformers.MustAddEventHandler(eventHandlerFunc(handler))
}

// Endpoints returns endpoint objects for each host-target combination that should be processed.
// Retrieves all routeGroup resources on all namespaces.
// Logic is ported from ingress without fqdnTemplate
func (sc *routeGroupSource) Endpoints(_ context.Context) ([]*endpoint.Endpoint, error) {
	routeGroups := informers.ListIndexedAll[*rgv1.RouteGroup](sc.rgInformers.Indexers()...)

	var endpoints []*endpoint.Endpoint
	for _, rg := range routeGroups {
		eps := sc.endpointsFromRouteGroup(rg)

		annotationTargets := annotations.TargetsFromTargetAnnotation(rg.Annotations)
		rgTargets := annotationTargets
		if len(rgTargets) == 0 {
			rgTargets = targetsFromRouteGroupStatus(rg.Status)
		}

		var err error
		eps, err = sc.templateEngine.Apply(
			eps,
			&routeGroupWrapper{rg},
			template.WithResourceTargets(rgTargets),
			template.WithAnnotationTargets(annotationTargets),
			template.WithEndpointBuilder(func(hostnames, targets []string) ([]*endpoint.Endpoint, error) {
				return sc.endpointsFromTemplate(rg, hostnames, targets), nil
			}),
		)
		if err != nil {
			return nil, err
		}

		if endpoint.IsEmptyEndpoints(eps, types.SkipperRouteGroup, rg) {
			continue
		}

		endpoint.AttachRefObject(eps, events.NewObjectReference(rg, types.SkipperRouteGroup))

		log.Debugf("Endpoints generated from routegroup: %s/%s: %v", rg.Namespace, rg.Name, eps)
		endpoints = append(endpoints, eps...)
	}

	return endpoint.MergeEndpoints(endpoints), nil
}

func (sc *routeGroupSource) endpointsFromTemplate(rg *rgv1.RouteGroup, hostnames []string, targets endpoint.Targets) []*endpoint.Endpoint {
	resource := fmt.Sprintf("routegroup/%s/%s", rg.Namespace, rg.Name)

	// error handled in endpointsFromRouteGroup(), otherwise duplicate log
	ttl := annotations.TTLFromAnnotations(rg.Annotations, resource)

	providerSpecific, setIdentifier := annotations.ProviderSpecificAnnotations(rg.Annotations)

	var endpoints []*endpoint.Endpoint
	for _, hostname := range hostnames {
		endpoints = append(endpoints, endpoint.EndpointsForHostname(hostname, targets, ttl, providerSpecific, setIdentifier, resource)...)
	}
	return endpoints
}

func (sc *routeGroupSource) endpointsFromRouteGroup(rg *rgv1.RouteGroup) []*endpoint.Endpoint {
	endpoints := []*endpoint.Endpoint{}

	resource := fmt.Sprintf("routegroup/%s/%s", rg.Namespace, rg.Name)

	ttl := annotations.TTLFromAnnotations(rg.Annotations, resource)

	targets := annotations.TargetsFromTargetAnnotation(rg.Annotations)
	if len(targets) == 0 {
		for _, lb := range rg.Status.LoadBalancer.RouteGroup {
			if lb.IP != "" {
				targets = append(targets, lb.IP)
			}
			if lb.Hostname != "" {
				targets = append(targets, lb.Hostname)
			}
		}
	}

	providerSpecific, setIdentifier := annotations.ProviderSpecificAnnotations(rg.Annotations)

	for _, src := range rg.Spec.Hosts {
		if src == "" {
			continue
		}
		endpoints = append(endpoints, endpoint.EndpointsForHostname(src, targets, ttl, providerSpecific, setIdentifier, resource)...)
	}

	// Skip endpoints if we do not want entries from annotations
	if !sc.ignoreHostnameAnnotation {
		hostnameList := annotations.HostnamesFromAnnotations(rg.Annotations)
		for _, hostname := range hostnameList {
			endpoints = append(endpoints, endpoint.EndpointsForHostname(hostname, targets, ttl, providerSpecific, setIdentifier, resource)...)
		}
	}
	return endpoints
}

func targetsFromRouteGroupStatus(status rgv1.RouteGroupStatus) endpoint.Targets {
	var targets endpoint.Targets

	for _, lb := range status.LoadBalancer.RouteGroup {
		if lb.IP != "" {
			targets = append(targets, lb.IP)
		}
		if lb.Hostname != "" {
			targets = append(targets, lb.Hostname)
		}
	}

	return targets
}
