# Design Spec: `rc-controller-manager` ConfigMap Configuration & Hot Reload

- **Status:** Draft (Ready for Review)
- **Target Component:** `cmd/rc-manager`, `internal/controllers/workspaces`, `internal/controllers/needy`
- **Dependencies:** Zero new third-party dependencies (`sigs.k8s.io/yaml`, `k8s.io/apimachinery`, `sigs.k8s.io/controller-runtime`, `github.com/spf13/pflag`, Go 1.27 stdlib)

---

## 1. Context & Problem

`rc-controller-manager` currently exposes **43 CLI flags** across six `cmd/rc-manager/options_*.go` files plus **~16 `RC_ARCHIVE_*` environment variables** read directly inside `internal/controllers/workspaces/storage_archive.go`.

This creates four operational and architectural issues:

1. **JSON-in-flags escaping**: Complex Kubernetes structures (`--docker-tolerations`, `--needy-kvm-tolerations`, `--docker-node-selector`, `--needy-gateway-block-cidrs`) are serialized as strings inside CLI flags.
2. **Split configuration boundary**: `storage_archive.go` reads `os.Getenv("RC_ARCHIVE_*")` directly inside a controller package, bypassing `cmd/rc-manager` option parsing and validation.
3. **Hardcoded operational tunables**: Lifecycle constants such as `workspaceStartTimeout` (`1h`) require a code change and controller release to tune per cluster.
4. **Restart-heavy operations**: Tuning non-structural operational parameters (archive delay, start timeout, default images, restore parallelism) requires patching the Deployment and restarting the manager.

---

## 2. Goals & Non-Goals

### Goals

- Consolidate cluster-level operator configuration into a single structured YAML document stored in a Kubernetes `ConfigMap` (`config.yaml`), strictly decoded with `sigs.k8s.io/yaml.UnmarshalStrict`.
- Support **hot reload** via a `controller-runtime` `ConfigMap` Informer watch: sub-second propagation, zero extra background goroutines (`goleak`-clean), fail-fast on startup, and keep-last-known-good on runtime reload errors.
- Preserve **100% backward compatibility** for existing Deployments using `defaults < ConfigMap < explicit CLI flags / legacy env vars`.
- When hot-reloaded runtime/image defaults change, mark affected running `Workspace` objects as `Outdated=True` without disrupting or killing running Pods.
- Enforce least-privilege RBAC (namespace-scoped `Role` in the manager's own namespace only).

### Non-Goals

- Replacing secret credentials (`RC_ARCHIVE_STATIC_*`, `RC_ARCHIVE_REPO_PASSWORD_SECRET`, `OTEL_*_HEADERS`) or Downward API env vars (`POD_NAMESPACE`, `POD_NAME`) with ConfigMap fields.
- Adopting `viper`/`koanf` (their `mapstructure` decoder conflicts with Kubernetes types such as `metav1.Duration`, `resource.Quantity`, and `corev1.Toleration`) or `controller-runtime`'s deprecated `ComponentConfig` scheme machinery.
- Supporting multi-profile / per-tenant runtime overrides via a cluster-scoped CRD (deferred until a single cluster needs multiple concurrent runtime/archive profiles).
- Hot-reloading process-binding server options (`--leader-elect`, `--metrics-bind-address`, `--health-probe-bind-address`, webhook/metrics TLS paths).

---

## 3. Configuration Surface & Schema

### 3.1 Three-Layer Split

| Layer | Delivery | Reloadable? | Contents |
| --- | --- | --- | --- |
| **Operational Config** | `ConfigMap` (`config.yaml`) | **Yes (Hot Reload)** | `runtime`, `lifecycle`, `docker`, `needy`, `storageArchive` (non-secret), `gpu`, `dataPlane` |
| **Process Bootstrap** | CLI flags (`options_server.go` + `--configmap-name`) | No (Restart) | `--configmap-name`, `--configmap-key`, `--leader-elect`, `--metrics-bind-address`, `--health-probe-bind-address`, cert paths, `--enable-http2` |
| **Secrets & Identity** | `Secret` / Downward API env | No (Restart / existing secret watch) | `RC_ARCHIVE_STATIC_ACCESS_KEY_ID`, `RC_ARCHIVE_STATIC_SECRET_ACCESS_KEY`, `RC_ARCHIVE_REPO_PASSWORD_SECRET`, `OTEL_*_HEADERS`, `POD_NAMESPACE`, `POD_NAME` |

### 3.2 `ConfigMap` Format

The manager watches `ConfigMap/<configmap-name>` in `POD_NAMESPACE` (default name: `rc-manager-config`, key: `config.yaml`). Setting `--configmap-name=""` disables ConfigMap loading and runs purely on flags/env.

```yaml
apiVersion: v1
kind: ConfigMap
metadata:
  name: rc-manager-config
  namespace: rc-system
data:
  config.yaml: |
    apiVersion: config.rc.ayaka.io/v1alpha1
    runtime:
      runnerImage: registry.example.com/rc/runner:0.47.0
      rcKubeImage: registry.example.com/rc/rc-kube:0.47.0
      envToolsImage: registry.example.com/rc/env-tools:0.47.0
      windowsRunnerImage: ""
      darwinRunnerImage: ""
      darwinWorkspaceRoot: ""
      lxcfsDir: /var/lib/lxcfs
    lifecycle:
      workspaceStartTimeout: 1h
      temporaryWorkspaceStartTimeout: 15m
      temporaryWorkspaceCleanupDelay: 5m
    docker:
      runtimeClass: kata-runtime
      allowUnsafeDefaultRuntime: false
      dindImage: docker:28-dind
      storageClass: topolvm-thin
      storageVolumeMode: block
      defaultStorage: 20Gi
      registryMirror: ""
      lazy: true
      nodeSelector:
        example.com/node-pool: devices-kvm
        example.com/kvm: "true"
      tolerations:
        - key: example.com/kvm
          operator: Equal
          value: "true"
          effect: NoSchedule
    needy:
      image: registry.example.com/needy/needy-executor:v0.0.50
      kvmResource: example.com/kvm
      kvmGroup: 36
      daemonKvm: true
      daemonStorageClass: ""
      networkPolicies: true
      gatewayBlockCIDRs:
        - 10.0.0.0/8
        - 172.16.0.0/12
        - 192.168.0.0/16
      kvmNodeSelector:
        example.com/kvm: "true"
      kvmTolerations:
        - key: example.com/kvm
          operator: Equal
          value: "true"
          effect: NoSchedule
    storageArchive:
      clusterName: example-eks
      bucket: example-workspace-archives
      region: us-east-2
      endpoint: ""
      disableTLS: false
      accessRoleARN: arn:aws:iam::123456789012:role/WorkspaceArchiveAccess
      afterSuspended: 24h
      kopiaImage: kopia/kopia:0.22.3
      holdImage: registry.k8s.io/pause:3.10
      restoreParallel: 4
      kopiaResources:
        requests:
          cpu: 500m
          memory: 512Mi
        limits:
          cpu: "2"
          memory: 2Gi
    gpu:
      resource: nvidia.com/gpu
      memoryResource: nvidia.com/gpumem
      coresResource: nvidia.com/gpucores
    dataPlane:
      gatewaySPIFFEID: spiffe://example.internal/ns/rc-system/sa/data-plane-gateway
      spiffeSocketDir: ""
      podCertificateSigner: example.com/spire-svid
```

### 3.3 Go Types & Decoding

Define `internal/managerconfig` (or `cmd/rc-manager/config`) with pure Go structs using standard Kubernetes types and `json` tags:

- `metav1.Duration` for all durations (`workspaceStartTimeout`, `afterSuspended`, etc.)
- `corev1.Toleration` for `tolerations` / `kvmTolerations`
- `corev1.ResourceRequirements` (or `*resource.Quantity`) for `kopiaResources`
- `map[string]string` for `nodeSelector` / `kvmNodeSelector`
- `[]string` for `gatewayBlockCIDRs`

Decode exclusively with `sigs.k8s.io/yaml.UnmarshalStrict(raw, &cfg)`:

- Any typo or unknown field fails decoding immediately.
- `apiVersion` must be empty or `"config.rc.ayaka.io/v1alpha1"`; unknown versions fail validation.

---

## 4. Precedence & Backward Compatibility

Precedence is strictly:

```text
built-in defaults  <  ConfigMap (config.yaml)  <  explicit CLI flags / legacy RC_ARCHIVE_* env
```

### Mechanics

1. At startup, parse CLI flags with `pflag.FlagSet` and record the exact set of explicitly passed flags via `fs.Visit(func(f *pflag.Flag) { explicitFlags[f.Name] = true })`.
2. Record explicitly set `RC_ARCHIVE_*` env vars via `os.LookupEnv` (preserving secret env vars in a separate `SecretOverlay` struct that is never overwritten by ConfigMap reloads).
3. On every load (startup and hot reload), build a fresh `Snapshot`:
   - Start from `DefaultConfig()`.
   - Overlay `ConfigMap` YAML (`UnmarshalStrict`).
   - Overlay `explicitFlags` and `explicitEnv` (so existing clusters that still pass `--docker-*` or `RC_ARCHIVE_*` keep exact current behavior until those flags/envs are removed from the Deployment).
   - Run `Validate() field.ErrorList` using `k8s.io/apimachinery/pkg/util/validation/field`.

If `--configmap-name` is set and the `ConfigMap` does not exist at startup:
- If `--configmap-required=false` (default during migration), log an `INFO` message and proceed with `defaults + flags/env`, while still watching the `ConfigMap` so creating it later activates hot reload seamlessly.
- If `--configmap-required=true`, fail fast at startup.

---

## 5. Hot-Reload Architecture

### 5.1 `ConfigStore`

```go
type Snapshot struct {
    Generation     uint64
    ResourceVersion string
    Runtime        RuntimeConfig
    Lifecycle      LifecycleConfig
    Docker         DockerConfig
    Needy          NeedyConfig
    StorageArchive StorageArchiveConfig
    GPU            GPUConfig
    DataPlane      DataPlaneConfig
    // ArchiveClient is rebuilt only when StorageArchive connection fields change.
    ArchiveClient  StorageArchiveClient
    // RuntimeConfigHash hashes fields that affect newly created Workspace Pods.
    RuntimeConfigHash string
}

type Store struct {
    current atomic.Pointer[Snapshot]
    // callbacks notified synchronously after atomic swap (e.g. enqueue Outdated check)
    onUpdate func(prev, next *Snapshot)
}

func (s *Store) Current() *Snapshot { return s.current.Load() }
```

Reconcilers (`WorkspaceReconciler`, `WorkspaceRetentionReconciler`, `ActorReconciler`, `WorkspaceEnvironmentReconciler`) read `r.Config.Current()` once at the top of each `Reconcile()` call. Because `Snapshot` is immutable once stored in `atomic.Pointer`, all reconciler workers observe a consistent point-in-time view without mutex contention.

### 5.2 Startup vs. Runtime Reload Lifecycle

```mermaid
sequenceDiagram
    participant Main as rc-manager startup
    participant API as K8s API (APIReader)
    participant Store as ConfigStore (atomic.Pointer)
    participant Watch as ConfigMapReconciler
    participant Rec as WorkspaceReconciler

    Main->>API: Get ConfigMap (pre-cache)
    API-->>Main: ConfigMap data (or NotFound)
    Main->>Store: Decode + Overlay + Validate
    alt Invalid at startup
        Main-->>Main: Exit non-zero (fail-fast)
    else Valid
        Main->>Store: Store initial Snapshot
        Main->>Watch: Start manager & Informer watch
    end

    Note over Watch: Operator edits ConfigMap
    Watch->>Store: Decode + Overlay + Validate
    alt Invalid at runtime
        Watch->>Watch: Keep last-known-good Snapshot
        Watch->>API: Emit Warning Event on ConfigMap + inc error metric
    else Valid
        Watch->>Store: Rebuild ArchiveClient if needed, Swap Snapshot
        Watch->>API: Emit Normal Event on ConfigMap + update metrics
        opt Runtime/image fields changed
            Watch->>Rec: Enqueue running Workspaces for Outdated evaluation
        end
    end
```

### 5.3 Informer Scoping & `goleak` Safety

- Configure `controller-runtime` cache `ByObject` for `&corev1.ConfigMap{}` (or use a dedicated namespaced `cache.ByObject` filter on `metadata.name == configMapName` in `POD_NAMESPACE`) so the manager does **not** cache every `ConfigMap` across the cluster.
- `ConfigMapReconciler` runs inside `ctrl.Manager` with no standalone goroutines; shutting down the manager cleanly stops the watch and satisfies `goleak`.

### 5.4 Observability

- **Events** emitted on the `ConfigMap` object:
  - `Normal` / `ConfigReloaded`: `"Applied manager config (generation=%d, resourceVersion=%s)"`
  - `Warning` / `ConfigReloadFailed`: `"Rejected invalid manager config; keeping previous generation=%d: %v"`
- **Prometheus Metrics**:
  - `rc_manager_config_reload_total{result="success|error"}` (Counter)
  - `rc_manager_config_last_reload_success` (Gauge: `1` or `0`)
  - `rc_manager_config_last_reload_timestamp_seconds` (Gauge)
  - `rc_manager_config_generation` (Gauge)

---

## 6. Handling Running Workspaces on Reload (`Outdated` Propagation)

Per design decision: **hot reload never kills, evicts, or recreates running Workspace Pods automatically.**

Instead, changes propagate along two paths:

1. **Immediate (no Pod restart needed)**:
   - `lifecycle.workspaceStartTimeout`, `temporaryWorkspaceStartTimeout`, `temporaryWorkspaceCleanupDelay`: `WorkspaceRetentionReconciler` picks up the new deadlines on its next reconcile.
   - `storageArchive.afterSuspended`, `kopiaImage`, `restoreParallel`, `kopiaResources`: takes effect on the next archive/restore job.
> **Migration notice (reconcile redesign, ADR 0016):** the
> `workspaces.rc.ayaka.io/runtime-config-hash` annotation and the
> `ManagerConfigChanged` reason are removed. A manager default change applies
> to the next runtime Pod and no longer makes a running Workspace `Outdated`;
> only a Workspace Plan change does. The topology hash is now the plan
> fingerprint in the `workspaces.rc.ayaka.io/plan-fingerprint` Pod annotation,
> and a Pod without it adopts the current plan. `RuntimeConfigHash` remains
> only to decide which Workspaces a hot reload enqueues.

2. **Pod-affecting changes (`Outdated` condition)**:
   - When `runtime.rcKubeImage`, `runtime.runnerImage` (for Workspaces without explicit `spec.image`), `docker.*`, or `dataPlane.*` change, `WorkspaceReconciler` compares the running Pod's recorded `rc-kube` image / `workspaces.rc.ayaka.io/runtime-config-hash` annotation against the new `Snapshot.RuntimeConfigHash`.
   - If they differ, `WorkspaceReconciler` sets the existing `Outdated` condition (`WorkspaceConditionOutdated`) to `Status: "True"` with reason `ManagerConfigChanged` (or `RuntimeImageOutdated` when `rc-kube` image changed).
   - Running Pods continue uninterrupted; the new config applies on the next suspend/resume cycle or explicit user upgrade.
   - To avoid API server storms on large clusters, `onUpdate` only enqueues `Workspace` objects when `prev.RuntimeConfigHash != next.RuntimeConfigHash`, and `WorkspaceReconciler` only patches status when the `Outdated` condition actually transitions.

---

## 7. Security & RBAC

Add a **namespace-scoped** `Role` and `RoleBinding` in `config/rbac/` bound to `POD_NAMESPACE` (never cluster-wide):

```yaml
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata:
  name: rc-manager-config-reader
  namespace: rc-system
rules:
  - apiGroups: [""]
    resources: ["configmaps"]
    resourceNames: ["rc-manager-config"]
    verbs: ["get", "list", "watch"]
  - apiGroups: ["", "events.k8s.io"]
    resources: ["events"]
    verbs: ["create", "patch"]
```

- Secret credentials (`RC_ARCHIVE_STATIC_*`, `RC_ARCHIVE_REPO_PASSWORD_SECRET`) are **never** accepted in `config.yaml`; attempting to place them there is rejected by `UnmarshalStrict`.

---

## 8. Implementation & Verification Plan

### Phased Rollout

1. **Phase 1 — Consolidate env parsing**: Move `LoadStorageArchiveConfigFromEnv()` out of `internal/controllers/workspaces/storage_archive.go` into `cmd/rc-manager/options_archive.go`; inject `StorageArchiveConfig` through `ConfigStore`.
2. **Phase 2 — Implement `internal/managerconfig` + `ConfigMapReconciler`**: Add `ManagerConfig`, `Load`/`Overlay`/`Validate`, `Store`, metrics, Warning Events, and `Outdated` enqueue hook.
3. **Phase 3 — Wire reconcilers & Kustomize manifests**: Read `Config.Current()` in `WorkspaceReconciler`, `WorkspaceRetentionReconciler`, `ActorReconciler`, and `WorkspaceEnvironmentReconciler`; add `Role` + sample `ConfigMap` under `config/manager/`.
4. **Phase 4 — Cluster migration**: Create `rc-manager-config` in dev/staging clusters, verify hot reload, then gradually drop redundant CLI flags and `RC_ARCHIVE_*` envs from Deployment manifests.

### Verification Matrix

- **Unit tests (`-race` + `goleak`)**:
  - `UnmarshalStrict` rejects unknown/typo fields and unsupported `apiVersion`.
  - Precedence matrix: `defaults < ConfigMap < explicit CLI flags / env`.
  - Validation tests using `field.ErrorList` for invalid durations, negative quantities, invalid CIDRs, and mutually exclusive docker runtime flags.
  - Concurrent `Store.Current()` reads during rapid `Store.Reload()` swaps under `-race`.
- **Integration tests (`envtest`)**:
  - Startup fails fast on malformed `ConfigMap`.
  - Updating `ConfigMap` updates `WorkspaceRetentionReconciler`'s `workspaceStartTimeout` within 1s without restarting the manager.
  - Pushing malformed YAML to `ConfigMap` emits a `Warning/ConfigReloadFailed` Event, increments `rc_manager_config_reload_total{result="error"}`, and preserves the previous `Snapshot`.
  - Changing `rcKubeImage` in `ConfigMap` marks running Workspaces `Outdated=True` without deleting their Pods.
