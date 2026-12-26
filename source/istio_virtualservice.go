/*
Copyright 2020 The Kubernetes Authors.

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
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	log "github.com/sirupsen/logrus"
	networkingv1 "istio.io/client-go/pkg/apis/networking/v1"
	istioclient "istio.io/client-go/pkg/clientset/versioned"
	istioinformers "istio.io/client-go/pkg/informers/externalversions"
	networkingv1informer "istio.io/client-go/pkg/informers/externalversions/networking/v1"
	corev1 "k8s.io/api/core/v1"
	networkv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	kubeinformers "k8s.io/client-go/informers"
	coreinformers "k8s.io/client-go/informers/core/v1"
	netinformers "k8s.io/client-go/informers/networking/v1"
	"k8s.io/client-go/kubernetes"

	"sigs.k8s.io/external-dns/source/config"
	"sigs.k8s.io/external-dns/source/types"

	"sigs.k8s.io/external-dns/endpoint"
	"sigs.k8s.io/external-dns/pkg/events"
	"sigs.k8s.io/external-dns/source/annotations"
	"sigs.k8s.io/external-dns/source/informers"
	"sigs.k8s.io/external-dns/source/targetfrom"
	"sigs.k8s.io/external-dns/source/template"
)

// virtualServiceSource is an implementation of Source for Istio VirtualService objects.
// The implementation uses the spec.hosts values for the hostnames.
// Use annotations.TargetKey to explicitly set Endpoint.
//
// +externaldns:source:name=istio-virtualservice
// +externaldns:source:category=Service Mesh
// +externaldns:source:description=Creates DNS entries from Istio VirtualService resources
// +externaldns:source:resources=VirtualService.networking.istio.io
// +externaldns:source:filters=annotation,label
// +externaldns:source:namespace=all,single,multiple
// +externaldns:source:fqdn-template=true
// +externaldns:source:events=true
// +externaldns:source:provider-specific=true
type virtualServiceSource struct {
	templateEngine           template.Engine
	ignoreHostnameAnnotation bool
	serviceInformers         *informers.Informers[coreinformers.ServiceInformer]
	vServiceInformers        *informers.Informers[networkingv1informer.VirtualServiceInformer]
	gatewayInformers         *informers.Informers[networkingv1informer.GatewayInformer]
	ingressInformers         *informers.Informers[netinformers.IngressInformer]
	targetFrom               *targetfrom.Resolver
}

// IstioMeshGateway is the built in gateway for all sidecars
const IstioMeshGateway = "mesh"

// NewIstioVirtualServiceSource creates a new virtualServiceSource with the given config.
func NewIstioVirtualServiceSource(
	ctx context.Context,
	kubeClient kubernetes.Interface,
	istioClient istioclient.Interface,
	cfg *config.Config,
) (Source, error) {
	// Use shared informers to listen for add/update/delete of services/pods/nodes in the specified namespace.
	// Set resync period to 0, to prevent processing when nothing has changed
	kubeFactories := informers.NewFactories(cfg.Namespaces, func(namespace string) kubeinformers.SharedInformerFactory {
		return kubeinformers.NewSharedInformerFactoryWithOptions(kubeClient, 0, kubeinformers.WithNamespace(namespace))
	})
	istioFactories := informers.NewFactories(cfg.Namespaces, func(namespace string) istioinformers.SharedInformerFactory {
		return istioinformers.NewSharedInformerFactoryWithOptions(istioClient, 0, istioinformers.WithNamespace(namespace))
	})
	serviceInformers := informers.Map(kubeFactories, func(_ string, factory kubeinformers.SharedInformerFactory) coreinformers.ServiceInformer {
		return factory.Core().V1().Services()
	})
	virtualServiceInformers := informers.Map(istioFactories, func(_ string, factory istioinformers.SharedInformerFactory) networkingv1informer.VirtualServiceInformer {
		return factory.Networking().V1().VirtualServices()
	})
	gatewayInformers := informers.Map(istioFactories, func(_ string, factory istioinformers.SharedInformerFactory) networkingv1informer.GatewayInformer {
		return factory.Networking().V1().Gateways()
	})
	ingressInformers := informers.Map(kubeFactories, func(_ string, factory kubeinformers.SharedInformerFactory) netinformers.IngressInformer {
		return factory.Networking().V1().Ingresses()
	})

	serviceInformers.MustSetTransform(informers.TransformerWithOptions[*corev1.Service](
		informers.TransformRemoveManagedFields(),
		informers.TransformRemoveLastAppliedConfig(),
		informers.TransformRemoveStatusConditions(),
	))
	ingressInformers.MustSetTransform(informers.TransformerWithOptions[*networkv1.Ingress](
		informers.TransformRemoveManagedFields(),
		informers.TransformRemoveLastAppliedConfig(),
	))
	virtualServiceInformers.MustSetTransform(informers.TransformerWithOptions[*networkingv1.VirtualService](
		informers.TransformRemoveManagedFields(),
		informers.TransformRemoveLastAppliedConfig(),
	))
	gatewayInformers.MustSetTransform(informers.TransformerWithOptions[*networkingv1.Gateway](
		informers.TransformRemoveManagedFields(),
		informers.TransformRemoveLastAppliedConfig(),
	))

	virtualServiceInformers.MustAddIndexers(informers.IndexerWithOptions[*networkingv1.VirtualService](
		informers.IndexSelectorWithAnnotationFilter(cfg.AnnotationFilter),
		informers.IndexSelectorWithLabelSelector(cfg.LabelFilter),
		informers.IndexSelectorWithConditions(annotations.IsControllerMatch[*networkingv1.VirtualService]),
	))

	// Add default resource event handlers to properly initialize informer.
	ingressInformers.MustAddEventHandler(informers.DefaultEventHandler())
	serviceInformers.MustAddEventHandler(informers.DefaultEventHandler())
	virtualServiceInformers.MustAddEventHandler(informers.DefaultEventHandler())
	gatewayInformers.MustAddEventHandler(informers.DefaultEventHandler())

	kubeFactories.Start(ctx.Done())
	istioFactories.Start(ctx.Done())

	// wait for the local caches to be populated.
	if err := informers.WaitForCacheSyncAll(ctx, kubeFactories, cfg.CacheSyncTimeout()); err != nil {
		return nil, err
	}
	if err := informers.WaitForCacheSyncAll(ctx, istioFactories, cfg.CacheSyncTimeout()); err != nil {
		return nil, err
	}

	return &virtualServiceSource{
		templateEngine:           cfg.TemplateEngine,
		ignoreHostnameAnnotation: cfg.IgnoreHostnameAnnotation,
		serviceInformers:         serviceInformers,
		vServiceInformers:        virtualServiceInformers,
		gatewayInformers:         gatewayInformers,
		ingressInformers:         ingressInformers,
		targetFrom:               targetFromResolver(ctx, cfg),
	}, nil
}

// Endpoints returns endpoint objects for each host-target combination that should be processed.
// Retrieves all VirtualService resources in the source's namespace(s).
func (sc *virtualServiceSource) Endpoints(ctx context.Context) ([]*endpoint.Endpoint, error) {
	objs := informers.ListIndexedAll[*networkingv1.VirtualService](sc.vServiceInformers.Indexers()...)

	endpoints := make([]*endpoint.Endpoint, 0, len(objs))

	for _, vService := range objs {
		gwEndpoints, err := sc.endpointsFromVirtualService(ctx, vService)
		if err != nil {
			return nil, err
		}

		// apply template if host is missing on VirtualService
		gwEndpoints, err = sc.templateEngine.Apply(
			gwEndpoints,
			vService,
			template.WithAnnotationTargets(annotations.TargetsFromTargetAnnotation(vService.Annotations)),
			template.WithEndpointBuilder(func(hostnames, targets []string) ([]*endpoint.Endpoint, error) {
				return sc.endpointsFromTemplate(ctx, vService, hostnames, targets)
			}),
		)
		if err != nil {
			return nil, err
		}

		if endpoint.IsEmptyEndpoints(gwEndpoints, types.IstioVirtualService, vService) {
			continue
		}

		endpoint.AttachRefObject(gwEndpoints, events.NewObjectReference(vService, types.IstioVirtualService))

		log.Debugf("Endpoints generated from '%s/%s/%s': %q", strings.ToLower(vService.Kind), vService.Namespace, vService.Name, gwEndpoints)
		endpoints = append(endpoints, gwEndpoints...)
	}

	return endpoint.MergeEndpoints(endpoints), nil
}

// AddEventHandler adds an event handler that should be triggered if the watched Istio VirtualService changes.
func (sc *virtualServiceSource) AddEventHandler(_ context.Context, handler func()) {
	log.Debug("Adding event handler for Istio VirtualService")

	sc.vServiceInformers.MustAddEventHandler(eventHandlerFunc(handler))
	sc.targetFrom.AddEventHandler(handler)
}

func (sc *virtualServiceSource) getGateway(_ context.Context, gatewayStr string, virtualService *networkingv1.VirtualService) (*networkingv1.Gateway, error) {
	if gatewayStr == "" || gatewayStr == IstioMeshGateway {
		// This refers to "all sidecars in the mesh"; ignore.
		return nil, nil
	}

	namespace, name, err := ParseIngress(gatewayStr)
	if err != nil {
		log.Debugf("Failed parsing gatewayStr %s of VirtualService %s/%s", gatewayStr, virtualService.Namespace, virtualService.Name)
		return nil, err
	}
	namespace = cmp.Or(namespace, virtualService.Namespace)

	gateway, err := sc.lookupGateway(namespace, name)
	if errors.IsNotFound(err) {
		log.Warnf("VirtualService (%s/%s) references non-existent gateway: %s ", virtualService.Namespace, virtualService.Name, gatewayStr)
		return gateway, nil
	} else if err != nil {
		log.Errorf("Failed retrieving gateway %s referenced by VirtualService %s/%s: %v", gatewayStr, virtualService.Namespace, virtualService.Name, err)
		return nil, err
	}
	if gateway == nil {
		log.Debugf("Gateway %s referenced by VirtualService %s/%s not found: %v", gatewayStr, virtualService.Namespace, virtualService.Name, err)
		return gateway, nil
	}
	return gateway, nil
}

// lookupGateway returns NotFound for an unwatched namespace, as a namespaced lister does.
func (sc *virtualServiceSource) lookupGateway(namespace, name string) (*networkingv1.Gateway, error) {
	gatewayInformer, ok := sc.gatewayInformers.For(namespace)
	if !ok {
		return nil, errors.NewNotFound(networkingv1.Resource("gateways"), name)
	}
	return gatewayInformer.Lister().Gateways(namespace).Get(name)
}

func (sc *virtualServiceSource) endpointsFromTemplate(ctx context.Context, virtualService *networkingv1.VirtualService, hostnames []string, templateTargets endpoint.Targets) ([]*endpoint.Endpoint, error) {
	resource := fmt.Sprintf("virtualservice/%s/%s", virtualService.Namespace, virtualService.Name)

	ttl := annotations.TTLFromAnnotations(virtualService.Annotations, resource)

	providerSpecific, setIdentifier := annotations.ProviderSpecificAnnotations(virtualService.Annotations)

	var endpoints []*endpoint.Endpoint
	for _, hostname := range hostnames {
		targets := templateTargets
		if len(targets) == 0 {
			var err error
			targets, err = sc.targetsFromVirtualService(ctx, virtualService, hostname)
			if err != nil {
				return endpoints, err
			}
		}
		endpoints = append(endpoints, endpoint.EndpointsForHostname(hostname, targets, ttl, providerSpecific, setIdentifier, resource)...)
	}
	return endpoints, nil
}

// append a target to the list of targets unless it's already in the list
func (sc *virtualServiceSource) targetsFromVirtualService(ctx context.Context, vService *networkingv1.VirtualService, vsHost string) ([]string, error) {
	var targets []string
	// for each host we need to iterate through the gateways because each host might match for only one of the gateways
	for _, gateway := range vService.Spec.Gateways {
		gw, err := sc.getGateway(ctx, gateway, vService)
		if err != nil {
			return nil, err
		}
		if gw == nil {
			continue
		}
		if !virtualServiceBindsToGateway(vService, gw, vsHost) {
			continue
		}
		tgs, err := sc.targetsFromGateway(ctx, gw)
		if err != nil {
			return targets, err
		}
		for _, target := range tgs {
			if !slices.Contains(targets, target) {
				targets = append(targets, target)
			}
		}
	}
	return targets, nil
}

// endpointsFromVirtualService extracts the endpoints from an Istio VirtualService Config object
func (sc *virtualServiceSource) endpointsFromVirtualService(ctx context.Context, vService *networkingv1.VirtualService) ([]*endpoint.Endpoint, error) {
	var endpoints []*endpoint.Endpoint
	var err error

	resource := fmt.Sprintf("virtualservice/%s/%s", vService.Namespace, vService.Name)

	ttl := annotations.TTLFromAnnotations(vService.Annotations, resource)

	targetsFromAnnotation := annotations.TargetsFromTargetAnnotation(vService.Annotations)
	pinned := len(targetsFromAnnotation) > 0
	if !pinned {
		targetsFromAnnotation, pinned = sc.targetFrom.TargetsFromAnnotations(ctx, types.IstioVirtualService, vService)
	}

	providerSpecific, setIdentifier := annotations.ProviderSpecificAnnotations(vService.Annotations)

	for _, host := range vService.Spec.Hosts {
		if host == "" || host == "*" {
			continue
		}

		parts := strings.Split(host, "/")

		// If the input hostname is of the form my-namespace/foo.bar.com, remove the namespace
		// before appending it to the list of endpoints to create
		if len(parts) == 2 {
			host = parts[1]
		}

		targets := targetsFromAnnotation
		if !pinned {
			targets, err = sc.targetsFromVirtualService(ctx, vService, host)
			if err != nil {
				return endpoints, err
			}
		}

		endpoints = append(endpoints, endpoint.EndpointsForHostname(host, targets, ttl, providerSpecific, setIdentifier, resource)...)
	}

	// Skip endpoints if we do not want entries from annotations
	if !sc.ignoreHostnameAnnotation {
		hostnameList := annotations.HostnamesFromAnnotations(vService.Annotations)
		for _, hostname := range hostnameList {
			targets := targetsFromAnnotation
			if !pinned {
				targets, err = sc.targetsFromVirtualService(ctx, vService, hostname)
				if err != nil {
					return endpoints, err
				}
			}
			endpoints = append(endpoints, endpoint.EndpointsForHostname(hostname, targets, ttl, providerSpecific, setIdentifier, resource)...)
		}
	}

	return endpoints, nil
}

// checks if the given VirtualService should actually bind to the given gateway
// see requirements here: https://istio.io/docs/reference/config/networking/gateway/#Server
func virtualServiceBindsToGateway(vService *networkingv1.VirtualService, gateway *networkingv1.Gateway, vsHost string) bool {
	if !virtualServiceExportedToNamespace(vService, gateway.Namespace) {
		return false
	}
	return gatewayServerHostMatches(vService, gateway, vsHost)
}

// Empty exportTo means visible in every namespace.
func virtualServiceExportedToNamespace(vService *networkingv1.VirtualService, namespace string) bool {
	if len(vService.Spec.ExportTo) == 0 {
		return true
	}
	for _, ns := range vService.Spec.ExportTo {
		if ns == "*" || ns == namespace || (ns == "." && namespace == vService.Namespace) {
			return true
		}
	}
	return false
}

func gatewayServerHostMatches(vService *networkingv1.VirtualService, gateway *networkingv1.Gateway, vsHost string) bool {
	for _, server := range gateway.Spec.Servers {
		for _, host := range server.Hosts {
			namespace, hostPattern, ok := splitGatewayHost(host)
			if !ok {
				log.Debugf("Gateway %s/%s has invalid host %s", gateway.Namespace, gateway.Name, host)
				continue
			}
			if namespace == "*" || namespace == vService.Namespace || (namespace == "." && vService.Namespace == gateway.Namespace) {
				if hostPatternMatches(hostPattern, vsHost) {
					return true
				}
			}
		}
	}
	return false
}

// splitGatewayHost splits "namespace/host"; a bare host means "*/host".
func splitGatewayHost(host string) (string, string, bool) {
	parts := strings.Split(host, "/")
	switch len(parts) {
	case 2:
		return parts[0], parts[1], true
	case 1:
		return "*", host, true
	default:
		return "", "", false
	}
}

// hostPatternMatches supports exact, "*" and "*.domain" patterns.
func hostPatternMatches(hostPattern, vsHost string) bool {
	if hostPattern == "*" {
		return true
	}

	suffixMatch := strings.HasPrefix(hostPattern, "*.")

	return hostPattern == vsHost || (suffixMatch && strings.HasSuffix(vsHost, hostPattern[1:]))
}

func (sc *virtualServiceSource) targetsFromIngress(ingressStr string, gateway *networkingv1.Gateway) (endpoint.Targets, error) {
	namespace, name, err := ParseIngress(ingressStr)
	if err != nil {
		return nil, fmt.Errorf("failed to parse Ingress annotation on Gateway (%s/%s): %w", gateway.Namespace, gateway.Name, err)
	}
	if namespace == "" {
		namespace = gateway.Namespace
	}

	ingress, err := getIngress(sc.ingressInformers, namespace, name)
	if err != nil {
		log.Error(err)
		return nil, err
	}

	targets := make(endpoint.Targets, 0)

	for _, lb := range ingress.Status.LoadBalancer.Ingress {
		if lb.IP != "" {
			targets = append(targets, lb.IP)
		} else if lb.Hostname != "" {
			targets = append(targets, lb.Hostname)
		}
	}
	return targets, nil
}

func (sc *virtualServiceSource) targetsFromGateway(ctx context.Context, gateway *networkingv1.Gateway) (endpoint.Targets, error) {
	targets := annotations.TargetsFromTargetAnnotation(gateway.Annotations)
	if len(targets) > 0 {
		return targets, nil
	}

	if targets, ok := sc.targetFrom.TargetsFromAnnotations(ctx, types.IstioGateway, gateway); ok {
		return targets, nil
	}

	ingressStr, ok := gateway.Annotations[annotations.Ingress]
	if ok && ingressStr != "" {
		return sc.targetsFromIngress(ingressStr, gateway)
	}

	return endpointTargetsFromServiceInformers(sc.serviceInformers, gateway.Spec.Selector)
}
