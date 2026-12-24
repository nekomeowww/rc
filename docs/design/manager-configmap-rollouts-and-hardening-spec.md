# Design Spec: `rc-controller-manager` Progressive Rollouts & Hot-Reload Hardening

- **Status:** Draft (Stacked on `docs/design/manager-configmap-hot-reload.md`)
- **Base Spec:** `docs/design/manager-configmap-hot-reload.md` (`config.rc.ayaka.io/v1alpha1`)
- **Target Component:** `internal/managerconfig`, `cmd/rc-manager`, `internal/controllers/workspaces`, `config/rbac`
- **Dependencies:** Zero new third-party dependencies (`hash/fnv`, `path`, `sync/atomic`, `sigs.k8s.io/controller-runtime/pkg/cache`, `sigs.k8s.io/yaml`, `k8s.io/apimachinery`)

---

## 1. Context & Motivation

`manager-configmap-hot-reload.md` introduces a hot-reloadable `ConfigMap` (`rc-manager-config`) for cluster-wide operational tunables. In practice, rolling out infrastructure changes (such as `Block`-mode `virtio-blk` home PVCs, new `rc-kube` / `runner` images, Docker lazy activation, or archive restore tuning) all-at-once across every tenant in a cluster has a high blast radius.

This additive spec extends the base design in two ways:

1. **Hardening amendments** to three Kubernetes / `controller-runtime` integration pitfalls discovered while prototyping the base spec (isolated cache scoping, RBAC `resourceNames` compatibility, and topology-hash separation).
2. **Native progressive rollouts & feature gates (`rollouts`)** built directly on top of the same hot-reloaded `ConfigMap` pipeline, enabling label/namespace/annotation targeting, deterministic monotonic percentage bucketing, and A/B cohort attribution without deploying a separate flag service.

---

## 2. Goals & Non-Goals

### Goals

- Fix the base spec's cache scoping so watching `rc-manager-config` never interferes with controllers that watch `ConfigMap` objects across user namespaces.
- Ensure the manager's namespace-scoped RBAC `Role` works reliably with `controller-runtime` Informer `List`/`Watch` without `403 Forbidden`.
- Define clear boundaries between `Outdated` signaling and `workspaceTopologyHash` so hot-reloading defaults never causes idle Pod churn storms.
- Support deterministic, monotonic percentage rollouts (`0% -> 10% -> 30% -> 100% -> 0%`) and label/namespace/annotation targeting inside `config.yaml` with sub-second hot reload.
- Record winning rollout decisions on `Workspace` / `Pod` annotations and Prometheus metrics for A/B comparison.
- Keep evaluation behind a thin interface so an external OpenFeature provider (`flagd`, `Flipt`, `GO Feature Flag`) can be swapped in later without touching reconciler code.

### Non-Goals

- Running a separate feature-flag control plane, database, or Web UI in Phase 1.
- Per-request random sampling that can flip a running `Workspace` back and forth between incompatible storage or runtime shapes.
- Replacing `Workspace.Spec` explicit caller overrides: when an upstream API caller explicitly sets a field on `Workspace.Spec`, explicit spec values continue to win unless a rollout explicitly governs controller-side defaults.

---

## 3. Hardening Amendments to the Base Spec

### 3.1 Dedicated Namespaced ConfigMap Cache (Amends Base Section 5.3)

**Problem:** `WorkspaceEnvironmentReconciler` owns and watches `ConfigMap` objects across user namespaces via the primary `ctrl.Manager` cache (`Owns(&corev1.ConfigMap{})`). Restricting `&corev1.ConfigMap{}` via `cache.Options.ByObject` on the primary manager cache would filter out user-namespace `ConfigMap` objects and break environment build reconciliation.

**Amendment:** Create a dedicated, single-namespace `cache.Cache` filtered to `POD_NAMESPACE` and `metadata.name == <configmap-name>`, register it with `mgr.Add(configCache)` so its lifecycle is tied to manager shutdown (`goleak`-clean), and bind `ConfigMapWatcher` via `source.Kind(configCache, &corev1.ConfigMap{}, ...)`:

```go
configCache, err := cache.New(restCfg, cache.Options{
    Scheme: mgr.GetScheme(),
    DefaultNamespaces: map[string]cache.Config{
        w.Namespace: {
            FieldSelector: fields.OneTermEqualSelector("metadata.name", w.Name),
        },
    },
})
```

This keeps the primary `mgr.GetCache()` untouched while ensuring the manager never caches unrelated `ConfigMap` objects in `POD_NAMESPACE`.

### 3.2 Namespace-Scoped RBAC without `resourceNames` on `list`/`watch` (Amends Base Section 7)

**Problem:** Kubernetes RBAC does not evaluate `resourceNames` against collection `list` requests; a `Role` with `resourceNames: ["rc-manager-config"]` and `verbs: ["get", "list", "watch"]` fails Informer startup with `403 Forbidden` on `List`.

**Amendment:** Scope the `Role` strictly to the manager's own `POD_NAMESPACE` (`rc-system`) without `resourceNames` on `list`/`watch`:

```yaml
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata:
  name: rc-manager-config-reader
  namespace: rc-system
rules:
  - apiGroups: [""]
    resources: ["configmaps"]
    verbs: ["get", "list", "watch"]
  - apiGroups: [""]
    resources: ["events"]
    verbs: ["create", "patch"]
```

### 3.3 `RuntimeConfigHash` vs. `workspaceTopologyHash` Boundary (Amends Base Section 6)

> **Migration notice (reconcile redesign, ADR 0016):** the
> `workspaces.rc.ayaka.io/runtime-config-hash` annotation and the
> `ManagerConfigChanged` reason are removed. A manager default change applies
> to the next runtime Pod and no longer makes a running Workspace `Outdated`;
> only a Workspace Plan change does. The topology hash is now the plan
> fingerprint in the `workspaces.rc.ayaka.io/plan-fingerprint` Pod annotation,
> and a Pod without it adopts the current plan. `RuntimeConfigHash` remains
> only to decide which Workspaces a hot reload enqueues.

**Problem:** Including hot-reloadable manager defaults directly inside `workspaceTopologyHash` causes idle running Pods to be recreated en masse whenever the ConfigMap is edited.

**Amendment:** Separate the two hashes cleanly:

| Field Category | Included in `workspaceTopologyHash`? | On Hot Reload |
| --- | --- | --- |
| Explicit `Workspace.Spec.*` fields (user/API mutations) | **Yes** | Existing idle-replacement behavior unchanged |
| Manager defaults (`runtime.rcKubeImage`, `runtime.runnerImage`, `docker.*`, `dataPlane.*`) | **No** (tracked via `workspaces.rc.ayaka.io/runtime-config-hash`) | Marks running `Workspace` `Outdated=True` only; takes effect on next suspend/wake or explicit recreate |
| Non-Pod operational tunables (`lifecycle.*`, `storageArchive.*`, `rollouts.*`) | **No** | Applied immediately on next reconcile, archive/restore job, or PVC/Pod creation |

---

## 4. Progressive Feature Gates & Cohort Rollouts

### 4.1 Schema Extension (`config.rc.ayaka.io/v1alpha1`)

Add an optional top-level `rollouts` section to `config.yaml`, decoded under the same `yaml.UnmarshalStrict` and `field.ErrorList` validation pipeline:

```yaml
apiVersion: config.rc.ayaka.io/v1alpha1
lifecycle:
  workspaceStartTimeout: 1h
rollouts:
  # String-variant rollout example: home PVC volumeMode default
  homeVolumeMode:
    default: Filesystem
    rules:
      # 1. Dogfood / explicit allowlist by Workspace label or annotation
      - name: internal-dogfood
        matchLabels:
          example.com/principal-type: internal
        value: Block
      # 2. Monotonic percentage canary scoped by namespace glob
      - name: canary-10pct
        matchNamespaces:
          - "tenant-*"
        percentage: 10
        bucketBy: annotation:example.com/principal-id
        value: Block

  # String-variant rollout example: canary runner image for Workspaces without explicit spec.image
  runnerImage:
    default: registry.example.com/rc/runner:0.47.0
    rules:
      - name: canary-v048
        matchLabels:
          example.com/device-class: linux-large
        percentage: 5
        bucketBy: workspace.uid
        value: registry.example.com/rc/runner:0.48.0-rc1

  # Boolean feature gates
  features:
    dockerLazy:
      default: true
      rules:
        - name: disable-for-debug
          matchLabels:
            example.com/docker-lazy: "false"
          value: false
```

### 4.2 Rule Evaluation & Deterministic Bucketing

Rules are evaluated **in order** (first match wins), falling back to `default`:

1. **Attribute matching**: A rule matches an `EvalContext{Namespace, Name, UID, Labels, Annotations}` iff:
   - `matchNamespaces` is empty OR `Namespace` matches at least one `path.Match` glob pattern.
   - Every `k: v` in `matchLabels` equals `Labels[k]`.
   - Every `k: v` in `matchAnnotations` equals `Annotations[k]`.
2. **Percentage sampling**:
   - If `percentage` is omitted (`nil`), 100% of attribute-matched targets match the rule.
   - If `percentage <= 0`, the rule is skipped (fast kill-switch without deleting the rule).
   - Otherwise, compute a deterministic bucket in `[0, 99]`:
     ```text
     bucket = fnv64a(flagKey + "\x00" + resolveBucketKey(bucketBy, ctx)) % 100
     matched = bucket < percentage
     ```
   - Supported `bucketBy` selectors:
     - `""` or `"workspace.uid"` (default; falls back to `namespace/name` if UID is empty)
     - `"workspace.name"` (`namespace/name`)
     - `"namespace"`
     - `"label:<key>"`
     - `"annotation:<key>"`
3. **Monotonicity invariant**: Raising `percentage` from `10` to `30` enrolls buckets `[10, 29]` while preserving every target already in `[0, 9]`. Lowering `percentage` to `0` immediately unenrolls the rule on the next reload (~tens of milliseconds).

### 4.3 Immutability & Anti-Flapping Contract

To prevent live infrastructure flapping when percentages change:

| Rollout Class | Examples | Evaluation Point | Behavior on Existing Resources |
| --- | --- | --- | --- |
| **Creation / PVC-bound** | `homeVolumeMode` | Only when creating a new home PVC (initial create or wake from `Archived` after PVC deletion) | Existing Bound PVCs always use their actual `pvc.Spec.VolumeMode`; never retroactively mutated |
| **Pod-bound** | `runnerImage`, `rcKubeImage`, `features.dockerLazy` | When building a new runtime Pod (create or wake) | Running Pods stay uninterrupted; optionally marked `Outdated=True` |
| **Reconcile-bound** | `lifecycle.workspaceStartTimeout`, `storageArchive.restoreParallel` | Read from `Store.Current()` on each reconcile or Job creation | Takes effect immediately |

### 4.4 Observability & A/B Attribution

1. **Evaluation return type**: `Evaluate(flagKey, ctx)` returns `Decision[T]{Value, MatchedRule, Bucket}`.
2. **Resource annotation**: Record non-default rollout decisions on newly created Pods / Workspaces under `workspaces.rc.ayaka.io/rollouts` (sorted comma-separated `flag=rule:variant`, e.g. `homeVolumeMode=canary-10pct:Block`).
3. **Prometheus metrics**:
   - `rc_manager_rollout_evaluations_total{flag,rule,variant}` (Counter)
   - Joinable in Grafana with `rc_workspace_start_duration_seconds` and readiness/restore failure metrics to compare canary vs. control cohorts directly.

### 4.5 OpenFeature Compatibility Seam

Reconcilers depend only on a narrow evaluation interface (`Bool(flagKey, ctx) Decision[bool]`, `String(flagKey, ctx) Decision[string]`). If a future phase adopts an external OpenFeature provider (`flagd`, `Flipt`, or `GO Feature Flag`) for a web UI or cross-service flag sharing, only the `Store` backing implementation changes.

---

## 5. Verification & PoC Evidence

A standalone PoC (`internal/managerconfig/{rollout,store,watcher}.go`) was implemented and verified against a live Kubernetes API server:

- **Unit & race tests (`go test -race`)**:
  - Strict YAML decode rejects unknown fields and unsupported `apiVersion`; invalid reloads preserve the previous `Snapshot` generation.
  - 1,000-principal simulation verified `10% -> 30%` ramp is strictly monotonic (`100%` of the 10% cohort remains enrolled at 30%) and matches expected proportions.
  - Concurrent lock-free `Store.Current()` readers under rapid `Store.ApplyYAML()` swaps pass `-race`.
- **Live cluster hot-reload test (`TestLiveConfigMapHotReload` + `goleak.VerifyNone`)**:
  - Dedicated namespaced `cache.Cache` registered via `mgr.Add` cleanly stops on manager shutdown with zero leaked watcher goroutines.
  - Measured end-to-end ConfigMap edit -> atomic `Store` swap + rollout flip (`0% -> 100%`) latency: **~21–43 ms**.
  - Pushing malformed YAML (`bogusField: true`) preserved the last-known-good `Snapshot` and emitted `Warning/ConfigReloadFailed`.

### Implementation Phases

1. **Phase 1**: Merge base `internal/managerconfig` (`Store`, `ConfigMapWatcher` with isolated cache, `RolloutSpec[T]`, metrics, RBAC `Role` without `resourceNames` on `list`/`watch`).
2. **Phase 2**: Wire `Config.Current()` into `WorkspaceReconciler`, `WorkspaceRetentionReconciler`, and `StorageArchive` (moving `RC_ARCHIVE_*` env parsing into `cmd/rc-manager`).
3. **Phase 3**: Enable first production canary rollout (`homeVolumeMode: Block` at `0%` + internal dogfood label -> `10%` -> `50%` -> `100%`) and monitor start duration / readiness metrics by cohort.
