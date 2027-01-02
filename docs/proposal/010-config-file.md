```yaml
---
title: "Configuration File"
version: v1alpha1
authors: "@mloiseleur"
creation-date: 2026-09-26
status: draft
---
```

# Configuration File

## Table of Contents

<!-- toc -->
- [Summary](#summary)
- [Motivation](#motivation)
  - [Goals](#goals)
  - [Non-Goals](#non-goals)
- [Proposal](#proposal)
  - [User Stories](#user-stories)
  - [Format](#format)
  - [Behavior](#behavior)
    - [Loading](#loading)
    - [Schema Generation](#schema-generation)
    - [Flags and Secrets](#flags-and-secrets)
    - [Configuration Changes](#configuration-changes)
  - [Drawbacks](#drawbacks)
- [Alternatives](#alternatives)
- [Future Work](#future-work)
<!-- /toc -->

## Summary

Let ExternalDNS read its configuration from a YAML file (`--config=path`) instead of CLI flags, with a
JSON Schema generated from the flag definitions. Opt-in and non-breaking: without `--config`, nothing
changes.

The process model is unchanged: **one process, one configuration**. This keeps the isolation that led
to rejecting [proposal 006](https://github.com/kubernetes-sigs/external-dns/pull/6512).

## Motivation

Configuration is a list of CLI args (or `EXTERNAL_DNS_*` env vars) today:

- **No validation before start.** A wrong value or unknown flag surfaces as a `CrashLoopBackOff`.
- **Not machine-readable.** Helm and ArgoCD work on an args array, not a typed document.
- **Flags do not scale.** Per-source settings
  ([#5397](https://github.com/kubernetes-sigs/external-dns/issues/5397)) would multiply ~180 flags by the
  number of sources; the answer there was "a config file or a CR".

### Goals

- Configure one process from one YAML file, on Kubernetes (mounted `ConfigMap`) or not.
- Validate types and enum values before deploy, with a generated JSON Schema.
- Generate the JSON Schema, CLI flags and `docs/flags.md` from the **same** flag definitions.
- Keep flags working unchanged.

### Non-Goals

- Several configurations per process ([proposal 006](https://github.com/kubernetes-sigs/external-dns/pull/6512)).
- Credential values in the file.
- Deprecating flags.
- Per-source overrides ([#5397](https://github.com/kubernetes-sigs/external-dns/issues/5397)). The file
  gives them a place later (e.g. `source.service.labelFilter`) without new flags.

## Proposal

### User Stories

- **Fail before deploy** — `policy: upsert-onyl` is rejected by the editor or by CI against the JSON
  Schema, with the allowed values.
- **Outside a pod** — one file instead of a long command line.

### Format

YAML. Each flag maps to exactly one path, grouped by concern (`--aws-zone-type` →
`provider.aws.zoneType`, `--txt-owner-id` → `registry.txt.ownerId`); global flags stay at the top level:

```yaml
provider:
  name: aws
  domainFilter: [example.com]
  aws:
    zoneType: public
source:
  kinds: [service, ingress]
registry:
  type: txt
  txt:
    ownerId: my-cluster
policy: upsert-only
interval: 1m
```

### Behavior

#### Loading

With `--config` set, at startup:

1. Decode the file strictly: an unknown key or a wrong type exits non-zero.
2. Apply it onto the default `Config` through `bindFlags` (see [Schema Generation](#schema-generation)).
3. Run `validation.ValidateConfig`, then start as today.

#### Schema Generation

Every flag except `--provider` and `--source` is declared in `bindFlags` (`pkg/apis/externaldns/types.go`)
through the `flags.FlagBinder` interface (`internal/flags/binders.go`): name, type, default, help text, allowed enum
values. `docs/flags.md` is already generated from it.

Prerequisites:

- Move `--provider` and `--source` into `bindFlags`; they are declared on kingpin in `App()` to keep
  `Required()`.
- Add a `required` marker to `FlagBinder`, and expose the existing `secure:"yes"` tag on `Config`
  fields (already used to mask the startup log) as a `sensitive` marker.
- Declare a **group** for every flag in `bindFlags` (e.g. `provider.aws`, `registry.txt`, `source`).
  Explicit, because prefixes are ambiguous (`webhook-*` is both a provider and `--webhook-server`).

Path rule: group + flag name without the group's prefix, in camelCase (`--aws-zone-type` in
`provider.aws` → `provider.aws.zoneType`). A flag named like its group gets an explicit leaf
(`--provider` → `provider.name`, `--source` → `source.kinds`, `--registry` → `registry.type`).
One flag, one path, both ways; the generator fails on collisions. `docs/flags.md` gains a path column;
env var names are unchanged.

Two new binders then reuse `bindFlags`:

- **Schema binder** — emits one JSON Schema property per flag at its path (type, `enum`, `required`,
  `description`). Run by `make generate-flags-documentation`; CI fails when the schema is stale.
- **File binder** — sets each `Config` field from its path.

#### Flags and Secrets

With `--config` set, configuration comes **only** from the file: one source, no merge rules. Other flags
and `EXTERNAL_DNS_*` env vars are rejected at startup, except `--config` itself and the sensitive env
vars below.

**Sensitive flags**, the `Config` fields tagged `secure:"yes"` (API keys, passwords, TSIG secrets), have
no value field. They get a `<field>File` path, typically a mounted `Secret`:

```yaml
provider:
  name: pdns
  pdns:
    server: https://pdns.example.com
    apiKeyFile: /etc/external-dns/secrets/pdns-api-key
```

- **Less exposure** — flags show in the pod spec and `ps`, env vars in `/proc/<pid>/environ` and
  monitoring agents; a file keeps the value out of both.
- **No new RBAC** — the kubelet mounts the `Secret`; ExternalDNS does not read the API.
- **Env vars still work** for sensitive fields; setting both is an error.

Provider SDK credentials (`AWS_*`, `AZURE_*`, `GOOGLE_APPLICATION_CREDENTIALS`, …) are unchanged.

#### Configuration Changes

The file is read at startup only. A change takes effect at the next restart; on Kubernetes the chart
rolls the deployment with a checksum annotation on the `ConfigMap`, a common pattern.

### Drawbacks

- **No status.** Configuration and sync health stay in logs and metrics.
- **Validation is opt-in.** The schema catches errors only where users run it (editor, CI); otherwise
  they surface at startup, as today.
- **Group every flag.** A one-time pass over ~180 flags in `bindFlags`, and a group to pick for each new
  flag.
- **Two ways to configure**, both to document and support.

## Alternatives

| Alternative | Validation | Status | Secrets | Needs CRD install |
|---|---|---|---|---|
| **Config file** (this proposal) | 🟡 JSON Schema, before deploy | ❌ | ✅ mounted file, no RBAC | ✅ no |
| **CRD** (`--config-ref`) | ✅ at `kubectl apply` | ✅ `status.conditions` | 🟡 `secretRef`, `Secret` read RBAC | ❌ yes; Helm installs CRDs on first install only |
| **Status quo** (flags, env vars) | ❌ at startup | ❌ | ❌ pod spec, env | ✅ no |

Other choices:

- **Flat schema**, one top-level field per flag — no group to design, but ~180 fields at one level and
  no place for per-source overrides.
- **Hand-written schema** — drifts from ~180 flags; conflicts with moving providers out of tree
  ([#4347](https://github.com/kubernetes-sigs/external-dns/issues/4347)).
- **Hot reload** — a second lifecycle for informers and provider clients, partial config on failure.

## Future Work

A CRD, `ExternalDNSConfig`, with the same document as `spec`, if fleet health becomes a need: it adds
apply-time validation and `status`, and reuses the schema and file binders without rework.
