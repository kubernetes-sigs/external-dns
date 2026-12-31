# Pod Source

The pod source creates DNS entries based on `Pod` resources.

## Pods not running with host networking

By default, the pod source will consider the pods that aren't running with host networking enabled. You can override this behavior by using the `--ignore-non-host-network-pods` option to ignore non host networking pods.

## Using a default domain for pods

By default, the pod source will look into the pod annotations to find the FQDN associated with a pod. You can also use the option `--pod-source-domain=example.org` to build the FQDN of the pods. The pod named "test-pod" will then be registered as "test-pod.example.org".

## Routing policies

The pod source reads the `set-identifier` and provider-specific annotations (for example `aws-weight`).
Among the in-tree providers, `set-identifier` is only supported by AWS Route 53.

Records are grouped by hostname, record type, set identifier and TTL. Pods created by the same controller (Deployment,
StatefulSet, DaemonSet) share their annotations, so they end up in one record with all their IPs, not one record per
pod. If pods in one record have different provider-specific annotations, the values of the first pod by namespace and
name are used. To give pods their own record in a routing policy, set a different `set-identifier` on each pod, for
example with a separate single-replica workload per record:

```yaml
apiVersion: v1
kind: Pod
metadata:
  name: edge-a
  annotations:
    external-dns.kubernetes.io/hostname: edge.example.org
    external-dns.kubernetes.io/set-identifier: edge-a
    external-dns.kubernetes.io/aws-weight: "100"
spec:
  hostNetwork: true
  containers:
    - name: edge
      image: registry.k8s.io/pause:3.10
```

See [set-identifier](../annotations/annotations.md#external-dnskubernetesioset-identifier) and the
[AWS routing policies](../tutorials/aws.md#routing-policies).

## Configuration for registering all pods with their associated PTR record

A use case where combining these options can be pertinent is when you are running on-premise Kubernetes clusters without SNAT enabled for the pod network.
You might want to register all the pods in the DNS with their associated PTR record so that the source of some traffic outside of the cluster can be rapidly associated with a workload using the "nslookup" or "dig" command on the pod IP.
This can be particularly useful if you are running a large number of Kubernetes clusters.

You will then use the following mix of options:

- `--domain-filter=example.org`
- `--domain-filter=10.0.0.in-addr.arpa`
- `--source=pod`
- `--pod-source-domain=example.org`
- `--create-ptr`
- `--rfc2136-zone=example.org`
- `--rfc2136-zone=10.0.0.in-addr.arpa`
