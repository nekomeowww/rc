# Warm Pools & Progressive Rollouts

This guide covers two orthogonal operational capabilities:

1. **`WorkspaceWarmPool`** — pre-booted Pods and pre-formatted PVCs for `< 1s` **fresh** Workspace creation.
2. **`rollouts` & `defaults.rules`** — cohort-targeted and percentage-based rules in `rc-manager-config` for multi-runtime routing and progressive feature rollouts.

---

## `WorkspaceWarmPool`

### What It Accelerates (and What It Does Not)

| Scenario | Accelerated by `WorkspaceWarmPool`? | Notes |
| --- | :---: | --- |
| **Fresh Workspace creation** (new `Workspace` claiming a warm slot) | Yes (`< 1s`) | Adopts a pre-booted Linux Pod (including Kata CLH microVMs) and pre-provisioned Home PVC. |
| **Waking an existing `WarmSuspended` or `Archived` Workspace** | No | Suspended Workspaces already own their Home PVC (or S3 archive) and must re-attach or restore it on wake. |
| **`Block` (`virtio-blk`) and `Filesystem` PVCs** | Yes | Supports both `volumeMode: Block` and `volumeMode: Filesystem`, optional `docker.enabled: true`, and `rc-manager-config` `rollouts`. |
| **Workspaces with `spec.dataPlane.enabled: true`** | No (falls back to cold start) | Per-Workspace SPIFFE IDs (`spiffe://<trust-domain>/ns/<ns>/ws/<name>`) cannot be pre-minted before claim; incompatible Workspaces fall back to cold creation automatically. |

### Key Tradeoffs & Constraints

- **Namespace-scoped**: A `WorkspaceWarmPool` only serves Workspaces in the **same namespace**. In multi-tenant clusters with one namespace per tenant, maintaining warm replicas in every tenant namespace multiplies idle resource cost — reserve warm pools for shared/high-churn namespaces or active tenants.
- **Exact Kata resource match**: On `runc`, a claiming Workspace with different CPU/memory within the same QoS class resizes the adopted Pod in place via `pods/resize`. Under **Kata CLH**, microVM vCPU and memory `limits` are fixed at VM boot, so `WorkspaceWarmPool.spec.resources` must match the target Workspace class exactly.

### Atomic Manifest: `WorkspaceWarmPool`

```yaml
apiVersion: workspaces.rc.ayaka.io/v1alpha1
kind: WorkspaceWarmPool
metadata:
  name: default-kata
  namespace: development
spec:
  replicas: 2
  image: ghcr.io/nekomeowww/rc/runner:<version>
  runtimeClassName: kata-clh-runtime-rs
  storage:
    storageClassName: topolvm-thin
    volumeMode: Block
    size: 20Gi
  resources:
    requests:
      cpu: "1"
      memory: 2Gi
    limits:
      cpu: "4"
      memory: 8Gi
  docker:
    enabled: true
```

### Auto-Claiming via `defaults.rules`

To make new Workspaces in `development` claim from `default-kata` automatically when `spec.warmPoolRef` is omitted, add a `defaults.rules` entry in `managerConfig.config`:

```yaml
managerConfig:
  config:
    defaults:
      rules:
        - name: dev-warm-pool
          matchNamespaces: ["development"]
          workspace:
            warmPoolRef:
              name: default-kata
```

---

## Progressive Rollouts (`rollouts`)

`rollouts` lets you vary runtime, storage, Docker, and archival settings by RuntimeClass, namespace, label, annotation, CEL expression, or deterministic percentage without redeploying the controller.

- Each flag has an optional `default` (falls back to the base `managerConfig.config` field when omitted) and an ordered `rules[]` list where the **first matching rule wins**.
- All matchers specified on a rule (`matchRuntimeClasses`, `matchNamespaces`, `matchLabels`, `matchAnnotations`, `when`, `percentage`) are **ANDed** together.
- Every evaluation is recorded in the `rc.manager.rollout.evaluations` metric (`flag`, `rule`, `variant`) and in Workspace annotations.

### Available Rollout Flags

| Category | Flags |
| --- | --- |
| **Runtime & images** | `runnerImage`, `rcKubeImage`, `lxcfsDir` (empty string `""` disables LXCFS) |
| **Storage & Docker** | `homeVolumeMode` (`Filesystem` \| `Block`), `dockerDinDImage`, `dockerStorageVolumeMode` (`filesystem` \| `block`), `features.dockerLazy` (`true` \| `false`) |
| **S3 Archival** | `archiveFormat` (`kopia` \| `ext4-block`), `archiveRestoreMode` (`pod` \| `job`), `archiveRestoreParallel` (positive int), `archiveAfterSuspended` (duration) |

### Rule Matcher Reference

- `name` (required): Stable rule identifier for metrics and annotations.
- `matchRuntimeClasses` / `matchNamespaces`: Glob patterns matched with `path.Match` (for example `["kata-*"]`, `["canary-*"]`).
- `matchLabels` / `matchAnnotations`: Exact key-value matches on the Workspace.
- `when`: Optional CEL boolean expression (cost-limited to `1000`) evaluated against `workspace` / `env` maps and top-level variables `name`, `uid`, `runtimeClass`, `labels`, and `annotations`.
- `percentage` (`0`–`100`) & `bucketBy`: Deterministic FNV hash bucketing by `workspace.uid` (default), `workspace.name`, `namespace`, `label:<key>`, or `annotation:<key>`.

### Atomic Config Fragment: Multi-Runtime Routing + Canary Percentage

```yaml
managerConfig:
  config:
    rollouts:
      homeVolumeMode:
        default: Filesystem
        rules:
          - name: kata-virtio-blk
            matchRuntimeClasses: ["kata-*"]
            value: Block
      archiveFormat:
        default: kopia
        rules:
          - name: kata-ext4-block
            matchRuntimeClasses: ["kata-*"]
            value: ext4-block
      archiveRestoreMode:
        default: pod
        rules:
          - name: gvisor-native-runc-restore
            matchRuntimeClasses: ["gvisor"]
            value: job
      lxcfsDir:
        rules:
          - name: opt-out-via-label
            when: '"rc.ayaka.io/disable-lxcfs" in labels && labels["rc.ayaka.io/disable-lxcfs"] == "true"'
            value: ""
      runnerImage:
        rules:
          - name: canary-runner-10pct
            matchNamespaces: ["canary-*"]
            matchLabels:
              tier: canary
            percentage: 10
            bucketBy: workspace.uid
            value: ghcr.io/nekomeowww/rc/runner:<canary-version>
      features:
        dockerLazy:
          default: true
```

---

**Next**: Configure [Registries & Upgrades](registries-and-upgrades.md).
