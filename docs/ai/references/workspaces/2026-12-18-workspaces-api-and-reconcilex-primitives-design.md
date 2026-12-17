# Workspaces Exported API, Control Flow & `pkg/k8s/reconcilex` Operator Framework Evolution

> **Scope**: Exact Go API contracts and single-error control-flow blueprint for the refactored workspace packages, paired with a cross-controller (`workspaces/`, `repositories/`, `configs/`, `needy/`, `devices/`) evolution plan for `pkg/k8s/reconcilex` and sibling `pkg/k8s/*` packages.
> **Companion docs**: [Formal Spec](2026-12-18-workspaces-controller-refactor-spec.md) | [Architecture Design](2026-12-18-workspaces-controller-refactor-design.md) | [Ecosystem Scouting Review](2026-12-18-workspaces-ecosystem-scouting-review.md)

---

## Part 1: `pkg/k8s/*` Operator Framework Evolution (Cross-Controller Primitives)

> **Promotion bar**: A primitive enters `pkg/k8s/*` **only** when the pattern is concretely repeated across **2+ controller packages** (`workspaces`, `repositories`, `configs`, `needy`, `devices`) and can be expressed with **zero CRD coupling**.

### 1.1 `pkg/k8s/reconcilex` Additions (6 High-Leverage Primitives)

| Primitive | Cross-Controller Evidence (2+ Packages) | Concrete API Shape |
| --- | --- | --- |
| **`Scope.RequeueAfter(d)` & `Scope.RequeueUntil(deadline)`** | `workspaces/` (retention `earlierResult`, environment `defer retryAfter`, workspace requeue merge), `needy/` (`needy_namespace_controller`), `devices/` (`device_controller`) | Non-short-circuiting, earliest-positive-wins requeue hint on `Scope[T]`; folded with `ResultFromError(runErr)` in `Runner.reconcile` when `retErr == nil`. |
| **`ClockOrReal(clk)` + `WithClock[T]` + `Scope.Now()`** | `workspaces/` (5 copies), `needy/` (2 copies), `devices/` (1 copy) | Standardize on `k8s.io/utils/clock.PassiveClock`: `ClockOrReal(clk)`, `WithClock[T](clk)` on `Runner`, `WithScopeClock[T](clk)` on `Scope`, exposing `Scope.Clock()` / `Scope.Now()`. |
| **Typed `ConditionError` + `WithOnConditionError[T]`** | `workspaces/` (`planRejection` forcing dual-return `(plan, *planRejection)` across 8+ funcs), `devices/` (`planError{Reason, Err}`), `needy/` (`wait`/`fail`) | `ConditionError{Reason, Message, RequeueAfter, Err}` with `PermanentRejection(reason, msg)` and `RetryableRejection(reason, msg, after)` (recognized by `IsControlError`). `Runner` option `WithOnConditionError[T](func(*Scope[T], *ConditionError))` maps it to CRD `Ready=False` without reflection, flushes `Scope`, and returns `ctrl.Result{RequeueAfter}`. |
| **`Kube.Adopt` / `Scope.Adopt`** | Identical WarmPool Pod + PVC ownership transfer in **both** `workspaces/warmpool_controller.go` and `devices/device_controller.go` (`tryAdoptWarmPod`) | `(k *Kube) Adopt(ctx, newOwner, target client.Object, mutate func() error) error`: clears `OwnerReferences`, sets controller ref via `k.scheme`, runs `mutate`, issues `Update` preserving `ResourceVersion` CAS so concurrent claims receive `Conflict`. |
| **Typed `FieldIndex[T]` + `EnqueueMapper`** | `repositories/` (`worktree_controller`, `worktree_watch`) and `workspaces/` (4 reconcilers / 8 sites) | Generic `FieldIndex[T client.Object]` (`Field`, `NewObj`, `Extract func(T) []string`) with `Register(ctx, mgr)`, `Matching(val) client.MatchingFields`, and `EnqueueMapper(reader, listFactory, keyFn)` eliminating untyped `client.Object` casts. |
| **`RegisterIf` & `HasGVK`** | `cmd/rc-manager/main.go` (conditional ConfigMap watcher, optional `needy` controllers), `workspaces/` & `devices/` (optional DRA `ResourceClaimTemplate` watch) | `RegisterIf(enabled bool, name string, setup func(ctrl.Manager) error) Registration` (skipped by `RegisterAll` when disabled); `HasGVK(mgr ctrl.Manager, gvk schema.GroupVersionKind) bool` via RESTMapper + `!meta.IsNoMatchError(err)`. Explicit at call site—zero hidden magic. |

> **Already exists**: `Kube.AwaitDeleted` (`pkg/k8s/reconcilex/wait.go`) — optionally extend with `AwaitOption` (`WithLiveCheck()`, `WithOwnerCheck(owner)`) if `repositories/` and `workspaces/` deletion-blocked loops migrate to `Runner`.

### 1.1.1 Go 1.27 Generic Methods & Unified Naming Grammar on `Kube` and `Scope[T]`

Adopt one consistent verb grammar across `reconcilex.Kube`, `reconcilex.Scope[T]`, and domain stores:
- **Unmarked read** = live `APIReader` (strong consistency by default); **`Cached`** = explicit informer-cache read (flags eventual consistency at the call site).
- **`One` / `Many` / `All`** = explicit cardinality (`GetOne`, `ListMany`, `DeleteOne`, `DeleteAll`).
- **Natural prepositions** (`For`, `Of`, `In`, `Into`, `With`, `Over`) only when they clarify the target relationship—never force a mechanical `For` suffix everywhere.

Because Go 1.27 ships **generic methods** on concrete receiver types (`golang/go#77273`, verified on `go1.27.5`), `reconcilex.Kube` and `reconcilex.Scope[T]` expose type-safe generic methods directly on the receiver (existing `GetLive`/`GetCached` can be deprecated/migrated cleanly):

```go
// On *reconcilex.Kube (concrete receiver — generic methods do not need to satisfy interfaces):
func (k *Kube) GetOne[T client.Object](ctx context.Context, key client.ObjectKey) (T, error)
func (k *Kube) GetCachedOne[T client.Object](ctx context.Context, key client.ObjectKey) (T, error)
func (k *Kube) ListMany[L client.ObjectList](ctx context.Context, opts ...client.ListOption) (L, error)
func (k *Kube) ListCachedMany[L client.ObjectList](ctx context.Context, opts ...client.ListOption) (L, error)
func (k *Kube) DeleteOne[T client.Object](ctx context.Context, obj T, opts ...client.DeleteOption) (bool, error)
func (k *Kube) AwaitDeleted[T client.Object](ctx context.Context, key client.ObjectKey, after time.Duration, opts ...AwaitOption) error
func (k *Kube) Ensure[T client.Object](ctx context.Context, desired T, mutate func(T) error) (bool, error)
func (k *Kube) EnsureOwnedBy[T client.Object](ctx context.Context, owner client.Object, desired T, mutate func(T) error) (bool, error)
func (k *Kube) AdoptInto[T client.Object](ctx context.Context, newOwner client.Object, target T, mutate func(T) error) error

// On *reconcilex.Scope[Owner]:
func (s *Scope[Owner]) EnsureOwned[Child client.Object](ctx context.Context, desired Child, mutate func(Child) error) (bool, error)
func (s *Scope[Owner]) Adopt[Child client.Object](ctx context.Context, target Child, mutate func(Child) error) error
```

Call-site impact:
- `pod, err := kube.GetOne[*corev1.Pod](ctx, key)` performs a live `APIReader` read without pre-allocating a zero `corev1.Pod` variable at every call site; `cm, err := kube.GetCachedOne[*corev1.ConfigMap](ctx, key)` explicitly signals informer-cache semantics.
- `err := scope.Adopt(ctx, warmPod, func(p *corev1.Pod) error { ... })` infers `Child = *corev1.Pod` automatically and keeps the mutation callback strongly typed.
- Single-call read/delete queries collapse onto `Kube` directly, keeping domain stores (`ExecStore`, `HotMountPodStore`, `WarmPoolStore`) strictly focused on multi-step domain invariants and label/index contracts.

### 1.2 Sibling `pkg/k8s/*` Additions

- **`pkg/k8s/volumeclaim`**:
  - **Add `EnsureSize` + `ObserveResize` + `AllowsExpansion`** returning a typed `ResizeResult{State, Capacity, Message}` (`Ready`, `ShrinkUnsupported`, `Rejected`, `Expanding`, `FileSystemResizePending`, `ResizeError`) — unifies `workspaces/pvc_resize.go` and `repositories/{repository,worktree}_controller.go` while letting each domain map `FileSystemResizePending` per its own policy.
  - *Cleanup*: Replace `repositories/worktree_controller.go:785` and `repositories/holders.go:79` with existing `volumeclaim.PodUsesClaim` and `volumeclaim.ActivePodsUsingClaim`.
  - *Defer*: `BindsOnFirstConsumer` and `FindProvisioningFailure` currently only have callers in `workspaces/` (turn `persistentVolumeClaimFailure` into a free function taking `client.Reader` first; promote to `pkg/k8s/volumeclaim` once `repositories/` or `devices/` also adopts them).
- **`pkg/k8s/conditions`**:
  - **Add `IsPodTerminal(pod *corev1.Pod) bool`** — repeated across **3** controller packages (`needy/`, `repositories/`, `workspaces/`) + `pkg/k8s/volumeclaim`.
  - **Add `SetOrRemove`** — unifies `DeletionBlocked` condition management across `repositories/` and `workspaces/`.
  - *Cleanup*: Adopt existing `conditions.ReadyAtGeneration` in `repositories/{repository,worktree}_controller.go`.

### 1.3 Explicit "Do NOT Put in `pkg/k8s/`" Guardrails

Keep these domain-local so `pkg/k8s/reconcilex` stays small, sharp, and zero-magic:
1. `oneShotJobRunner` (`repositories/oneshot_job.go` — single package, coupled to `holdset` + retention TTLs).
2. `admissionRetries` & `hotMountBackoff` (`workspaces/` only today).
3. WarmPool sizing, digest rollover, QoS compatibility, and pause/resume RPCs (share only `Kube.Adopt`).
4. Reflection-based CRD status mutation (`HasConditions`, `HasPhase` interfaces on `Runner`).
5. Generic `Store[T]` CRUD wrappers or `Runner` OTel `WithMeter` (`controller-runtime` already exports reconcile metrics; domain metrics stay in `WithOnStatusCommitted`).
6. Manager config hot-reload channel plumbing and idle/retention deadline policies.

---

## Part 2: Exported Symbol Audit of `internal/controllers/workspaces/`

### Keep Exported in `internal/controllers/workspaces` (consumed by `cmd/rc-manager/`)
- Reconcilers (add `New*Reconciler(c, scheme, opts ...Option)` constructors matching `needy.NewActorReconciler` while preserving struct fields during incremental migration):
  `WorkspaceReconciler`, `WorkspaceWarmPoolReconciler`, `WorkspaceEnvironmentReconciler`, `WorkspaceEnvironmentRetentionReconciler`, `WorkspaceRetentionReconciler`, `WorkspaceExecReconciler`.
- `RegisterWorkspaceMetricsObserver` (or `RegisterMetricsObserver`), `PodLogReader`, `NewPodLogReader`, `HistoryPruner`, `ActivityReader`.

### Move Out of `internal/controllers/workspaces` (leaked domain/config types)
- `DockerConfig` + constants → `internal/workspacemodel` (or `internal/workspaceconfig`).
- `GPUResourceNames`, `DefaultGPUResourceNames()` → `internal/workspaceruntime`.
- `StorageArchiveConfig`, `LoadStorageArchiveConfigFromEnv()`, `StorageArchiveClient`, `ArchiveCredentials`, `AWSStorageArchiveClient` → `internal/storagearchive` (`Config`, `LoadConfigFromEnv`, `Client`, `Credentials`, `NewReactiveClient` — drops `StorageArchive` stutter).

---

## Part 3: Exported Go API Surface (Acyclic Dependency Direction)

Dependency direction:
`pkg/k8s/*` ← `internal/workspacemodel` ← `internal/workspaceruntime`, `internal/storagearchive` ← `internal/controllers/workspaces/features` ← `internal/controllers/workspaces`.

### 3.1 `internal/workspacemodel`

```go
package workspacemodel

// --- Immutable Config Snapshot & Resolver (eliminates context.Context smuggling) ---

type ConfigResolverOption func(*ConfigResolver)

func WithConfigStore(store *managerconfig.Store) ConfigResolverOption
func WithRolloutMetrics(m *managerconfig.RolloutMetrics) ConfigResolverOption
func WithStaticFallback(snap ConfigSnapshot) ConfigResolverOption

type ConfigResolver struct{ /* unexported */ }

func NewConfigResolver(opts ...ConfigResolverOption) *ConfigResolver
func (r *ConfigResolver) ResolveForWorkspace(ctx context.Context, ws *workspacesv1alpha1.Workspace) ConfigSnapshot
func (r *ConfigResolver) ResolveForWarmPool(ctx context.Context, pool *workspacesv1alpha1.WorkspaceWarmPool) ConfigSnapshot
func (r *ConfigResolver) Current() ConfigSnapshot

// --- Typed K8s Boundary Stores (backed by *reconcilex.Kube; natural prepositions + One/Many/All + Cached) ---

type RuntimePodStore struct{ /* kube *reconcilex.Kube */ }

func NewRuntimePodStore(kube *reconcilex.Kube) *RuntimePodStore
func (s *RuntimePodStore) GetOneOf(ctx context.Context, ws *workspacesv1alpha1.Workspace) (*corev1.Pod, error)
func (s *RuntimePodStore) GetCachedOneOf(ctx context.Context, ws *workspacesv1alpha1.Workspace) (*corev1.Pod, error)
func (s *RuntimePodStore) DeleteOneWithUID(ctx context.Context, pod *corev1.Pod) error

type ExecStore struct{ /* kube *reconcilex.Kube */ }

func NewExecStore(kube *reconcilex.Kube) *ExecStore
func (s *ExecStore) ListManyInWorkspace(ctx context.Context, ws *workspacesv1alpha1.Workspace) ([]workspacesv1alpha1.WorkspaceExec, error)
func (s *ExecStore) ListCachedManyInWorkspace(ctx context.Context, ws *workspacesv1alpha1.Workspace) ([]workspacesv1alpha1.WorkspaceExec, error)
func (s *ExecStore) ListCachedManyInEnvironment(ctx context.Context, ns, name string) ([]workspacesv1alpha1.WorkspaceExec, error)
func (s *ExecStore) HasActiveOnPod(ctx context.Context, ws *workspacesv1alpha1.Workspace, pod *corev1.Pod) (bool, error)
func (s *ExecStore) HasActiveInEnvironment(ctx context.Context, ns, name string) (bool, error)
func (s *ExecStore) SummarizeActivityOf(ctx context.Context, ws *workspacesv1alpha1.Workspace) (ExecActivity, error)

type HotMountPodStore struct{ /* kube *reconcilex.Kube */ }

func NewHotMountPodStore(kube *reconcilex.Kube) *HotMountPodStore
func (s *HotMountPodStore) ListManyHelpersOf(ctx context.Context, ws *workspacesv1alpha1.Workspace) ([]corev1.Pod, error)
func (s *HotMountPodStore) ListManyCleanupsOf(ctx context.Context, ws *workspacesv1alpha1.Workspace) ([]corev1.Pod, error)
func (s *HotMountPodStore) EnsureHelperFor(ctx context.Context, ws *workspacesv1alpha1.Workspace, desired *corev1.Pod) (*corev1.Pod, error)
func (s *HotMountPodStore) DeleteAllOf(ctx context.Context, ws *workspacesv1alpha1.Workspace) (allGone bool, err error)

type WarmPoolStore struct{ /* kube *reconcilex.Kube */ }

func NewWarmPoolStore(kube *reconcilex.Kube) *WarmPoolStore
func (s *WarmPoolStore) ListManyAvailableIn(ctx context.Context, pool *workspacesv1alpha1.WorkspaceWarmPool) ([]corev1.Pod, error)
func (s *WarmPoolStore) GetClaimedOneOf(ctx context.Context, ws *workspacesv1alpha1.Workspace) (*corev1.Pod, error)
func (s *WarmPoolStore) ClaimOneInto(ctx context.Context, ws *workspacesv1alpha1.Workspace, poolName, templateHash string) (*corev1.Pod, bool, error)
func (s *WarmPoolStore) DeleteOneWithPVCs(ctx context.Context, pool *workspacesv1alpha1.WorkspaceWarmPool, pod *corev1.Pod) error

// --- 4 Lifecycle-Scoped Plan Structs (replaces 58-field resolvedWorkspace) ---
// RuntimePlan, HomeStorageState, EnvironmentBinding, MountAndSidecarPlan
```

### 3.2 `internal/storagearchive`

```go
package storagearchive

type Client interface {
	MintScopedCredentials(ctx context.Context, target PrefixTarget, sessionDuration time.Duration) (*Credentials, error)
	DeletePrefix(ctx context.Context, target PrefixTarget) error
}

type ReactiveClient struct{ /* atomic/mutex-guarded client keyed by transport fingerprint */ }

func NewReactiveClient(opts ...ReactiveClientOption) *ReactiveClient
func (r *ReactiveClient) ResolveClient(ctx context.Context, cfg Config) (Client, error)

// Pure state-machine planners (return *reconcilex.ConditionError on invalid config)
func PlanSuspend(in SuspendInput) (SuspendDecision, error)
func PlanRestore(in RestoreInput) (RestoreDecision, error)

// Unified builders (replaces 5 separate builders; zero positional bools)
func BuildJob(ws *workspacesv1alpha1.Workspace, spec JobSpec) (*batchv1.Job, error)
func BuildHoldPod(ws *workspacesv1alpha1.Workspace, spec HoldPodSpec) (*corev1.Pod, error)
func InjectRestoreInitContainer(pod *corev1.Pod, plan *workspacemodel.ArchiveRestorePlan)
```

### 3.3 `internal/workspaceruntime`

```go
package workspaceruntime

// Returns (*workspacemodel.RuntimePlan, *reconcilex.ConditionError) on incompatibility.
func Plan(in PlanInput, cfg workspacemodel.ConfigSnapshot) (*workspacemodel.RuntimePlan, error)
func PlanForWorkspace(ws *workspacesv1alpha1.Workspace, home workspacemodel.HomeStorageState, cfg workspacemodel.ConfigSnapshot, defs []configsv1alpha1.RuntimeDefinition) (*workspacemodel.RuntimePlan, error)
func PlanForWarmPool(pool *workspacesv1alpha1.WorkspaceWarmPool, cfg workspacemodel.ConfigSnapshot, defs []configsv1alpha1.RuntimeDefinition) (*workspacemodel.RuntimePlan, error)
func ListDefinitions(ctx context.Context, reader client.Reader) ([]configsv1alpha1.RuntimeDefinition, error)
func WatchHandler(enqueue func(ctx context.Context, defs ...*configsv1alpha1.RuntimeDefinition) []reconcile.Request) handler.EventHandler

func DefaultGPUResourceNames() GPUResourceNames
func PlanGPU(ws *workspacesv1alpha1.Workspace, cfg workspacemodel.ConfigSnapshot) (GPUPlan, error)
func ReconcileDRA(ctx context.Context, kube *reconcilex.Kube, ws *workspacesv1alpha1.Workspace, plan GPUPlan) error
```

### 3.4 `internal/controllers/workspaces/features`

```go
package features

type State struct {
	Config       workspacemodel.ConfigSnapshot
	Runtime      workspacemodel.RuntimePlan
	Home         workspacemodel.HomeStorageState
	Environments workspacemodel.EnvironmentBinding
	Mounts       workspacemodel.MountAndSidecarPlan
	ExecActivity workspacemodel.ExecActivity
}

type Feature interface {
	Name() string
	Reconcile(ctx context.Context, scope *reconcilex.Scope[*workspacesv1alpha1.Workspace], state *State) error
}

type Finalizer interface {
	Finalize(ctx context.Context, scope *reconcilex.Scope[*workspacesv1alpha1.Workspace], state *State) error
}

type WatchRegistrar interface {
	RegisterWatches(b *ctrl.Builder) *ctrl.Builder
}
```

---

## Part 4: Single-Error Control Flow (`reconcilex.Runner` + `ConditionError`)

Every phase and feature returns a **single `error`** — zero `(ctrl.Result, bool, error)` tuples and zero `(*Plan, *planRejection)` dual-error returns:

- `nil` → proceed to next phase/feature (soft `scope.RequeueAfter(d)` hints accumulate without short-circuiting).
- `*reconcilex.ConditionError` (`PermanentRejection` / `RetryableRejection`) → `Runner` invokes `WithOnConditionError`, flushes `scope`, and returns `ctrl.Result{RequeueAfter: ce.RequeueAfter}, nil`.
- `reconcilex.RequeueAfter(d)` / `reconcilex.NextLoop()` / `reconcilex.Done()` → stops pipeline immediately and flushes `scope`.
- `scope.Checkpoint(ctx)` → used explicitly only before irreversible side effects (terminal Pod deletion, archive restore Job deletion, Environment Commit `pending` cleanup).
- Real `error` → `Runner` flushes any partial status diff and returns error for controller-runtime backoff.
- `WithOnStatusCommitted` → drives lifecycle OTel metrics automatically after every committed status transition.
