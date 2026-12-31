# Annotations

ExternalDNS sources support a number of annotations on the Kubernetes resources that they examine.

The following table documents which sources support which annotations:

| Source       | controller | hostname | internal-hostname | target  | target-from | ttl     | (provider-specific) |
|--------------|------------|----------|-------------------|---------|-------------|---------|---------------------|
| Ambassador   |            |          |                   | Yes     |             | Yes     | Yes                 |
| Connector    |            |          |                   |         |             |         |                     |
| Contour      | Yes        | Yes[^1]  |                   | Yes     |             | Yes     | Yes                 |
| CRD          |            |          |                   |         |             |         |                     |
| F5           |            |          |                   | Yes     |             | Yes     |                     |
| Gateway      | Yes        | Yes[^1]  |                   | Yes[^4] |             | Yes     | Yes                 |
| Gloo         |            |          |                   | Yes     |             | Yes[^5] | Yes[^5]             |
| Ingress      | Yes        | Yes[^1]  |                   | Yes     | Yes         | Yes     | Yes                 |
| Istio        | Yes        | Yes[^1]  |                   | Yes     | Yes         | Yes     | Yes                 |
| Kong         |            | Yes[^1]  |                   | Yes     |             | Yes     | Yes                 |
| Node         | Yes        |          |                   | Yes     |             | Yes     |                     |
| OpenShift    | Yes        | Yes[^1]  |                   | Yes     |             | Yes     | Yes                 |
| Pod          |            | Yes      | Yes               | Yes     |             |         |                     |
| Service      | Yes        | Yes[^1]  | Yes[^1][^2]       | Yes[^3] |             | Yes     | Yes                 |
| Skipper      | Yes        | Yes[^1]  |                   | Yes     |             | Yes     | Yes                 |
| Traefik      |            | Yes[^1]  |                   | Yes[^6] | Yes         | Yes     | Yes                 |

[^1]: Unless the `--ignore-hostname-annotation` flag is specified.
[^2]: Only behaves differently than `hostname` for `Service`s of type `ClusterIP` or `LoadBalancer`.
[^3]: Also supported on `Pods` referenced from a headless `Service`'s `Endpoints`.
[^4]: For Gateway API sources, annotation placement differs by type. See [Gateway API Annotation Placement](#gateway-api-annotation-placement) for details.
[^5]: The annotation must be on the listener's `VirtualService`.
[^6]: Traefik CRDs require an explicit `target` or `target-from` value. They do not expose a load balancer IP or hostname in status, so no endpoint is generated without it and `--default-targets` cannot apply.

## Annotation prefix

Annotations below use the prefix set by `--annotation-prefix`, default `external-dns.kubernetes.io/`. Releases before v0.22.0
used `external-dns.alpha.kubernetes.io/`.

`--enable-legacy-annotation-prefix` adds the configured-prefix equivalent of every legacy-prefixed annotation before any
filter, indexer or source reads the resource, so resources can be migrated gradually. The legacy key is kept, so an
`--annotation-filter` or template written against either prefix keeps matching. On conflict the configured prefix wins and
the ignored value is logged with the resource. Nothing is written back to the cluster.

The flag is a migration aid and will be removed in a future release; drop it once no resource uses the legacy prefix.

## external-dns.kubernetes.io/access

Specifies which set of node IP addresses to use for a `Service` of type `NodePort`.

If the value is `public`, use the Nodes' addresses of type `ExternalIP`, plus IPv6 addresses of type `InternalIP`.

If the value is `private`, use the Nodes' addresses of type `InternalIP`.

If the annotation is not present and there is at least one address of type `ExternalIP`,
behave as if the value were `public`, otherwise behave as if the value were `private`.

This annotation is read only by the Service source. Every other source ignores it, including the
Ingress source — see
[the FAQ](../faq.md#how-do-i-specify-that-i-want-the-dns-record-to-point-to-either-the-nodes-public-or-private-ip-when-it-has-both)
for the alternatives available there.

## external-dns.kubernetes.io/controller

If this annotation exists and has a value other than `dns-controller` then the source ignores the resource.

## external-dns.kubernetes.io/endpoints-type

Specifies which set of addresses to use for a [`headless Service`](https://kubernetes.io/docs/concepts/services-networking/service/#headless-services).

Supported values:

- `NodeExternalIP`. Required `--service-type-filter=ClusterIP` and `--service-type-filter=Node` or no `--service-type-filter` flag specified.
- `HostIP`.

If the value is `NodeExternalIP`, use each relevant `Pod`'s `Node`'s address of type `ExternalIP`
plus each IPv6 address of type `InternalIP`.

Otherwise, if the value is `HostIP` or the `--publish-host-ip` flag is specified, use
each relevant `Pod`'s `Status.HostIP`.

Otherwise, use the `IP` of each of the `Service`'s `Endpoints`'s `Addresses`.

## external-dns.kubernetes.io/hostname

Specifies additional domains for the resource's DNS records.

Multiple hostnames can be specified through a comma-separated list, e.g.
`svc.mydomain1.com,svc.mydomain2.com`. Empty entries are ignored.

For `Pods`, uses the `Pod`'s `Status.PodIP`, unless they are `hostNetwork: true` in which case the NodeExternalIP is used for IPv4 and NodeInternalIP for IPv6.

Notes:

- This annotation can override or add extra hostnames alongside any automatically derived hostnames (e.g., from Ingress.spec.rules[].host).
- The [`ingress-hostname-source`](#external-dnskubernetesioingress-hostname-source) annotation may be used to specify where to get the domain for an `Ingress` resource.
- Hostnames must match the domain filter set in ExternalDNS (e.g., --domain-filter=example.com).
- This is an alpha annotation — subject to change; newer versions may support alternatives or deprecate it.
- This annotation is helpful for:
  - Services or other resources without native hostname fields.
  - Explicit overrides or multi-host situations.
  - Avoiding reliance on auto-detection or heuristics.

### Use Cases for `external-dns.kubernetes.io/hostname` annotation

#### Explicit Hostname Mapping for Services

You have a Service (e.g. of type LoadBalancer or ClusterIP) and want to expose it under a custom DNS name:

```yml
apiVersion: v1
kind: Service
metadata:
  name: my-service
  annotations:
    external-dns.kubernetes.io/hostname: app.example.com
spec:
  type: LoadBalancer
  ...
```

> ExternalDNS will create a A or CNAME record for app.example.com pointing to the external IP or hostname of the service.

#### Multi-Hostname Records

You can assign multiple hostnames by separating them with commas:

```yml
annotations:
  external-dns.kubernetes.io/hostname: api.example.com,api.internal.example.com
```

> ExternalDNS will create two DNS records for the same service.

#### Static DNS Assignment Without Ingress Rules

When using Ingress, you usually declare hostnames in the spec.rules[].host. But with this annotation, you can manage DNS independently:

```yml
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata:
  name: my-ingress
  annotations:
    external-dns.kubernetes.io/hostname: www.example.com
spec:
  rules:
    - http:
        paths:
          - path: /
            pathType: Prefix
            backend:
              service:
                name: my-service
                port:
                  number: 80
```

> Useful when DNS management is decoupled from routing logic.

## external-dns.kubernetes.io/ingress-hostname-source

Specifies where to get the domain for an `Ingress` resource.

If the value is `defined-hosts-only`, use only the domains from the `Ingress` spec.

If the value is `annotation-only`, use only the domains from the `Ingress` annotations.

If the annotation is not present, use the domains from both the spec and annotations.

## external-dns.kubernetes.io/ingress

This annotation allows ExternalDNS to work with Istio & GlooEdge Gateways that don't have a public IP.

It can be used to address a specific architectural pattern, when a Kubernetes Ingress directs all public traffic to an Istio or GlooEdge Gateway:

- **The Challenge**: By default, ExternalDNS sources the public IP address for a DNS record from a Service of type LoadBalancer.
However, in some setups, the Gateway's Service is of type ClusterIP, with all public traffic routed to it via a separate Kubernetes Ingress object. This setup leaves the Gateway without a public IP that ExternalDNS can discover.

- **The Solution**: The annotation on the Istio/GlooEdge Gateway tells ExternalDNS to ignore the Gateway's Service IP. Instead, it directs ExternalDNS to a specified Ingress resource to find the target LoadBalancer IP address.

> [!TIP]
> On Istio, [`target-from`](#external-dnskubernetesiotarget-from) covers this case and any other resource.

### Use Cases for `external-dns.kubernetes.io/ingress` annotation

#### Getting target from Ingress backed Gloo Gateway

```yml
apiVersion: gateway.solo.io/v1
kind: Gateway
metadata:
  annotations:
    external-dns.kubernetes.io/ingress: gateway-proxy
  labels:
    app: gloo
  name: gateway-proxy
  namespace: gloo-system
spec:
  bindAddress: '::'
  bindPort: 8080
  options: {}
  proxyNames:
  - gateway-proxy
  ssl: false
  useProxyProto: false
---
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata:
  name: gateway-proxy
  namespace: gloo-system
spec:
  ingressClassName: alb
  rules:
  - host: cool-service.example.com
    http:
      paths:
      - backend:
          service:
            name: gateway-proxy
            port:
              name: http
        path: /
        pathType: Prefix
status:
  loadBalancer:
    ingress:
    - hostname: k8s-alb-c4aa37c880-740590208.us-east-1.elb.amazonaws.com
---
# This object is generated by GlooEdge Control Plane from Gateway and VirtualService.
# We have no direct control on this resource
apiVersion: gloo.solo.io/v1
kind: Proxy
metadata:
  labels:
    created_by: gloo-gateway
  name: gateway-proxy
  namespace: gloo-system
spec:
  listeners:
  - bindAddress: '::'
    bindPort: 8080
    httpListener:
      virtualHosts:
      - domains:
        - cool-service.example.com
        metadataStatic:
          sources:
          - observedGeneration: "6652"
            resourceKind: '*v1.VirtualService'
            resourceRef:
              name: cool-service
              namespace: gloo-system
        name: cool-service
        routes:
        - matchers:
          - prefix: /
          metadataStatic:
            sources:
            - observedGeneration: "6652"
              resourceKind: '*v1.VirtualService'
              resourceRef:
                name: cool-service
                namespace: gloo-system
            upgrades:
            - websocket: {}
    metadataStatic:
      sources:
      - observedGeneration: "6111"
        resourceKind: '*v1.Gateway'
        resourceRef:
          name: gateway-proxy
          namespace: gloo-system
    name: listener-::-8080
    useProxyProto: false
```

## external-dns.kubernetes.io/internal-hostname

Specifies the domain for the resource's DNS records that are for use from internal networks.

For `Services` of type `LoadBalancer`, uses the `Service`'s `ClusterIP`.

For `Pods`, uses the `Pod`'s `Status.PodIP`.

### Use Cases for `external-dns.kubernetes.io/internal-hostname` annotation

#### Internal DNS Name for a LoadBalancer Service

Use this annotation when you want an internal DNS name that resolves to the Service `ClusterIP`, for
in-cluster workloads or private network clients.

```yml
apiVersion: v1
kind: Service
metadata:
  name: my-service
  annotations:
    external-dns.kubernetes.io/internal-hostname: my-service.internal.example.com
spec:
  type: LoadBalancer
  ...
```

> ExternalDNS will create an internal DNS record for `my-service.internal.example.com` targeting the Service `ClusterIP`.

#### Internal DNS Name for a Pod

Use this annotation on a Pod when you want an internal DNS name that resolves to that Pod's `Status.PodIP`.

```yml
apiVersion: v1
kind: Pod
metadata:
  name: my-pod
  annotations:
    external-dns.kubernetes.io/internal-hostname: my-pod.internal.example.com
spec:
  ...
```

> ExternalDNS will create an internal DNS record for `my-pod.internal.example.com` targeting the Pod `Status.PodIP`.

## external-dns.kubernetes.io/target

Specifies a comma-separated list of values to override the resource's DNS record targets (RDATA). Empty entries are ignored.

Targets that parse as IPv4 addresses are published as A records and
targets that parse as IPv6 addresses are published as AAAA records. All other targets
are published as CNAME records.

## external-dns.kubernetes.io/target-from

Reads the record's targets from a field on another resource, such as a load balancer,
accelerator or shared gateway status.
Supported on `Ingress`, Istio `Gateway` and `VirtualService`, and Traefik `IngressRoute`, `IngressRouteTCP` and `IngressRouteUDP`.

```text
<resource>[.<group>]/[<namespace>/]<name>#<template>
```

- `<resource>`: plural lowercase name (`services`, `gateways`). `<group>` is omitted for core resources.
- `<namespace>`: defaults to the annotated resource's namespace. Must be omitted for cluster-scoped resources.
- `<template>`: everything after the first `#`, a Go template evaluated against the referenced object,
  with the same functions as `--fqdn-template`. Its output is split on `,`, trimmed and de-duplicated.
  A missing map key is an error: use `with index . "<key>"` for optional fields.

The API version is the preferred one served by the cluster, like `kubectl`.

```yaml
# Gateway API Gateway in a shared namespace
external-dns.kubernetes.io/target-from: "gateways.gateway.networking.k8s.io/istio-ingress/central-gateway#{{ range .status.addresses }}{{ .value }},{{ end }}"
# AWS Global Accelerator
external-dns.kubernetes.io/target-from: "globalaccelerators.aga.k8s.aws/my-accelerator#{{ .status.dnsName }}"
# Shared LoadBalancer Service, hostname or IPv4
external-dns.kubernetes.io/target-from: "services/lb-ns/shared-lb#{{ range .status.loadBalancer.ingress }}{{ with index . "hostname" }}{{ . }},{{ end }}{{ with index . "ip" }}{{ if isIPv4 . }}{{ . }},{{ end }}{{ end }}{{ end }}"
```

`target` takes precedence. With `target-from`, the source's own discovery is never used:
an unresolved reference (missing object or field, empty or invalid output, unknown resource, missing RBAC)
logs a warning and produces no record, so `--policy=sync` deletes an existing one.

ExternalDNS reads referenced resources with its own ServiceAccount: grant `list` and `watch`,
a `Role` in the referenced namespace is enough. Access is checked once per resource and namespace,
so restart ExternalDNS after granting it. `secrets` cannot be referenced.

To create records from a resource's fields without a primary source, see the [unstructured source](../sources/unstructured.md).

## external-dns.kubernetes.io/ttl

Specifies the TTL (time to live) for the resource's DNS records.

The value may be specified as either a duration or an integer number of seconds.
It must be between `1` and `2,147,483,647` seconds.

> Note; setting the value to `0` means, that TTL is not configured and thus use default.

## external-dns.kubernetes.io/gateway-hostname-source

Specifies where to get the domain for a `Route` resource. This annotation should be present on the actual `Route` resource, not the `Gateway` resource itself.

If the value is `defined-hosts-only`, use only the domains from the `Route` spec.

If the value is `annotation-only`, use only the domains from the `Route` annotations.
These hostnames name DNS records rather than routed hosts, so they are published as
written and are not narrowed to the parent listener's `hostname`.

If the annotation is not present, use the domains from both the spec and annotations.

## external-dns.kubernetes.io/record-type

Controls whether ExternalDNS creates additional record types for a resource's A/AAAA endpoints.

Supported values:

- `"ptr"` — create PTR records for this resource (opt in).
- `""` (empty) — do not create additional records (opt out when `--create-ptr` is enabled).

This annotation overrides the `--create-ptr` CLI flag per the
standard [configuration precedence](../advanced/configuration-precedence.md).

See [Automatic PTR (Reverse DNS) Records](../advanced/ptr-records.md) for full documentation.

## Provider-specific annotations

Some providers define their own annotations. Cloud-specific annotations have keys prefixed as follows:

| Cloud      | Annotation prefix                              |
|------------|------------------------------------------------|
| AWS        | `external-dns.kubernetes.io/aws-`        |
| Azure      | `external-dns.kubernetes.io/azure-`      |
| CloudFlare | `external-dns.kubernetes.io/cloudflare-` |
| Scaleway   | `external-dns.kubernetes.io/scw-`        |

Additional annotations implemented by specific providers:

### external-dns.kubernetes.io/alias

If the value of this annotation is `true`, specifies that CNAME records generated by the
resource should instead be alias records.

Additionally, you can set the value to `A` or `AAAA` to create only one type of alias record:

- `A`: Creates only an A alias record (IPv4 only)
- `AAAA`: Creates only an AAAA alias record (IPv6 only)

This is useful when your alias target is IPv4-only (i.e., it does not have an AAAA target),
and creating an AAAA alias record would fail.

Note: The `A` and `AAAA` values are currently only supported by the AWS Route53 provider — AWS-SD does not support them (see below).

Set the value to `false` to keep a CNAME record for the resource, even when `--prefer-alias` is set
or, on AWS, when the target is a load balancer. A CNAME is not allowed at the zone apex, so do not
set `false` on an apex record.

Annotation values are case-insensitive.

#### Example: IPv4-only alias target

```yaml
apiVersion: v1
kind: Service
metadata:
  name: my-app
  namespace: default
  annotations:
    external-dns.kubernetes.io/hostname: app.example.com
    external-dns.kubernetes.io/target: ipv4-only-target.example.com
    # Create only an A (IPv4) alias record to avoid creating an AAAA alias record for an IPv4-only target.
    external-dns.kubernetes.io/alias: "A"
spec:
  type: LoadBalancer
  ports:
    - port: 80
  selector:
    app: my-app
```

This annotation is only supported on A, AAAA, and CNAME record types. Endpoints with other
record types (e.g. MX, SRV, TXT) that have this annotation set will be rejected.

**Supported providers:**

- **AWS**: `true`, `A` and `AAAA` are only relevant if the `--aws-prefer-cname` flag is specified,
  since load-balancer targets get alias records by default. `false` keeps a CNAME for a
  load-balancer target.
- **AWS-SD** (Cloud Map): For a CNAME endpoint whose target is a recognized AWS load-balancer
  hostname, `alias: "true"` requests a new Cloud Map service with both `A` and `AAAA` DNS
  records instead of the default `A`-only alias. `AWS_ALIAS_DNS_NAME` instance registration
  itself is unaffected either way — it remains based solely on the recognized load-balancer
  hostname. Only the literal value `"true"` is supported; the `A` and `AAAA` values are
  Route53-only and are not understood by AWS-SD. The underlying load balancer must actually
  support IPv6/dual-stack for the `AAAA` record to resolve correctly, and Cloud Map DNS record
  types are immutable — an existing service's record types are never changed in place. When
  ExternalDNS detects that the desired record types differ from an existing Cloud Map service,
  it logs a warning; recreate the service to apply the new record types. See the
  [AWS Cloud Map tutorial](../tutorials/aws-sd.md#dual-stack-load-balancer-aliases) for details.
- **PowerDNS**: When this annotation is set to `true`, CNAME records will be created as ALIAS records.
  This is useful when using PowerDNS with `expand-alias=yes` to resolve CNAME targets to IP addresses
  on the authoritative server side. Alternatively, use the `--prefer-alias` flag to convert all
  CNAME records to ALIAS globally.
- **Scaleway**: When this annotation is set to `true`, CNAME records will be created as ALIAS records.
  Alternatively, use the `--prefer-alias` flag to convert all CNAME records to ALIAS globally.

### external-dns.kubernetes.io/set-identifier

Specifies the set identifier for DNS records generated by the resource.

A set identifier differentiates among multiple DNS record sets that have the same combination of domain and type.
Which record set or sets are returned to queries is then determined by the configured routing policy.

Required for AWS Route53 routing policies (weighted, latency, failover, geolocation, geoproximity, multi-value).
See the [AWS tutorial — Routing policies](../tutorials/aws.md#routing-policies) for the full list of annotations
and examples.

Notes:

- The annotation is provider-agnostic in design but is primarily used with AWS Route53 routing policies.
- The value is arbitrary but must be **unique per record set** for the same domain and type combination.
- For Gateway API sources, this annotation must be placed on **Route resources** (e.g., `HTTPRoute`), not on
  the `Gateway` resource itself. See [Gateway API Annotation Placement](#gateway-api-annotation-placement).

### Gateway API with HTTPRoute

When using Gateway API, place `set-identifier` on the Route resource, not the Gateway:

```yaml
apiVersion: gateway.networking.k8s.io/v1
kind: Gateway
metadata:
  name: my-gateway
  annotations:
    # target goes on the Gateway
    external-dns.kubernetes.io/target: "alb-123.us-east-1.elb.amazonaws.com"
---
apiVersion: gateway.networking.k8s.io/v1
kind: HTTPRoute
metadata:
  name: my-route
  annotations:
    # set-identifier and routing policy go on the Route
    external-dns.kubernetes.io/set-identifier: backend-v1
    external-dns.kubernetes.io/aws-weight: "100"
spec:
  parentRefs:
    - name: my-gateway
  hostnames:
    - app.example.com
```

> Placing `set-identifier` on the Gateway instead of the Route is a common mistake — the Gateway source only reads the `target` annotation.

## Gateway API Annotation Placement

When using Gateway API sources (`gateway-httproute`, `gateway-grpcroute`, `gateway-tlsroute`, etc.), annotations
are read from different resources: **Gateway resource** reads only `target` annotation, while **Route resources**
(HTTPRoute, GRPCRoute, TLSRoute, etc.) read all other annotations (`hostname`, `ttl`, `controller`, and
provider-specific annotations like `cloudflare-*`, `aws-*`, `scw-*`).

**ListenerSet resources** also support the `target` annotation. When a Route references a ListenerSet
as its parent, the ListenerSet's target annotation takes precedence over the parent Gateway's target annotation.
ListenerSet support requires the `--gateway-listener-sets` flag to be enabled.

For more details and comprehensive examples, see the
[Gateway API documentation](../sources/gateway-api.md#annotations).
