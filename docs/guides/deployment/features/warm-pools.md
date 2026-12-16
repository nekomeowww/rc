# Warm Pools (`WorkspaceWarmPool`)

`WorkspaceWarmPool` maintains pre-booted Linux Pods and pre-formatted PVCs for `< 1s` **fresh** Workspace creation.

For cohort-targeted and percentage-based progressive rollouts (`rollouts.*`), see [Progressive Rollouts](../../operations/rollout.md).

## What It Accelerates (and What It Does Not)

- ✅: accelerated by `WorkspaceWarmPool`.
- ❌: skipped (falls back to normal creation or wake).

| Scenario | Warm Pool | Notes |
| --- | :---: | --- |
| **Fresh Workspace creation** | ✅ | `< 1s`; claims a pre-booted Linux Pod (including Kata CLH microVMs) and pre-provisioned Home PVC. |
| **`Block` (`virtio-blk`) and `Filesystem` PVCs** | ✅ | Supports both `volumeMode` values, optional `docker.enabled: true`, and `rc-manager-config` `rollouts`. |
| **Waking `WarmSuspended` or `Archived` Workspaces** | ❌ | Suspended Workspaces already own their Home PVC (or S3 archive) and must re-attach or restore it on wake. |
| **Workspaces with `spec.dataPlane.enabled: true`** | ❌ | Falls back to cold creation automatically (see below). |

## Key Tradeoffs & Constraints

> [!IMPORTANT]
> - **Data Plane cold fallback**: Per-Workspace SPIFFE IDs (`spiffe://<trust-domain>/ns/<ns>/ws/<name>`) cannot be pre-minted before claim, so Workspaces with `spec.dataPlane.enabled: true` fall back to cold creation automatically.
> - **Exact Kata `spec.resources` match**: On `runc`, a claiming Workspace with different CPU/memory within the same QoS class resizes the adopted Pod in place via `pods/resize`. Under **Kata CLH**, microVM vCPU and memory `limits` are fixed at VM boot, so `WorkspaceWarmPool.spec.resources` must match the target Workspace class exactly.

- **Namespace-scoped**: A `WorkspaceWarmPool` only serves Workspaces in the **same namespace**. In multi-tenant clusters with one namespace per tenant, maintaining warm replicas in every tenant namespace multiplies idle resource cost. Reserve warm pools for shared/high-churn namespaces or active tenants.

## Atomic Manifest: `WorkspaceWarmPool`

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

## Auto-Claiming via `defaults.rules`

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

## Progressive Rollouts & Warm Pools

`WorkspaceWarmPool` evaluates `rc-manager-config` `rollouts.*` at pre-warm time and replaces idle warm Pods automatically when a rollout changes the resolved template (without disrupting already-claimed Workspaces). See [Progressive Rollouts](../../operations/rollout.md#interaction-with-workspacewarmpool) for details.

**Next**: Configure [Registries & Upgrades](registries-and-upgrades.md) or [Progressive Rollouts](../../operations/rollout.md).
