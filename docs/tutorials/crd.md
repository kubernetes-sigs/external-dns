# Using CRD Source for DNS Records

This tutorial describes how to use the CRD source with ExternalDNS to manage DNS records. The CRD source allows you to define your desired DNS records declaratively using `DNSEndpoint` custom resources.

## Default Targets and CRD Targets

ExternalDNS has a `--default-targets` flag that sets the targets of `DNSEndpoint` endpoints without targets.

- If an endpoint has targets in `spec.endpoints[].targets`, ExternalDNS uses them and ignores `--default-targets`.
- If an endpoint has **empty** `targets`, ExternalDNS uses the default targets that match its `recordType`. This lets records point to a default load balancer or IP without listing it in every `DNSEndpoint` resource.

### `--force-default-targets`

`--force-default-targets` is deprecated. With it, ExternalDNS uses the targets from `--default-targets` for every endpoint, also when the endpoint has targets.

## Examples

Let's look at how this works in practice. Assume ExternalDNS is running with `--default-targets=1.2.3.4`.

### DNSEndpoint with Empty/No Targets

Here is a `DNSEndpoint` without any targets specified.

```yaml
---
apiVersion: externaldns.k8s.io/v1alpha1
kind: DNSEndpoint
metadata:
  name: no-targets
  namespace: default
spec:
  endpoints:
  - dnsName: smoke-nt.example.com
    recordTTL: 300
    recordType: A
```

- **Without `--default-targets`:** The endpoint is skipped.
- **With `--default-targets`:** An A record for `smoke-nt.example.com` will be created pointing to `1.2.3.4`, with or without `--force-default-targets`.

### DNSEndpoint with Targets

Here is a `DNSEndpoint` with a target specified.

```yaml
---
apiVersion: externaldns.k8s.io/v1alpha1
kind: DNSEndpoint
metadata:
  name: targets
  namespace: default
spec:
  endpoints:
  - dnsName: smoke-t.example.com
    recordTTL: 300
    recordType: A
    targets:
      - 5.6.7.8
```

- **Without `--force-default-targets`:** An A record for `smoke-t.example.com` will be created pointing to `5.6.7.8`.
- **With `--force-default-targets`:** An A record for `smoke-t.example.com` will be created pointing to `1.2.3.4`. The `5.6.7.8` target will be ignored.

### DNSEndpoint with an SRV record

Here's an example of a `DNSEndpoint` with an SRV record:

```yaml
---
apiVersion: externaldns.k8s.io/v1alpha1
kind: DNSEndpoint
metadata:
  name: test-srv
  namespace: default
spec:
  endpoints:
  - dnsName: _sip._udp.test.example.com
    recordTTL: 180
    recordType: SRV
    targets:
    - 1 50 5060 sip1-n1.test.example.com.
    - 1 50 5060 sip1-n2.test.example.com.
```

### DNSEndpoint with an NAPTR record

Here's an example of a `DNSEndpoint` with an NAPTR record:

```yaml
---
apiVersion: externaldns.k8s.io/v1alpha1
kind: DNSEndpoint
metadata:
  name: test-naptr
  namespace: default
spec:
  endpoints:
  - dnsName: test.example.com
    recordTTL: 180
    recordType: NAPTR
    targets:
    - 50 50 "S" "SIPS+D2T" "" _sips._tcp.test.example.com.
    - 100 50 "S" "SIP+D2U" "" _sip._udp.test.example.com.
```
