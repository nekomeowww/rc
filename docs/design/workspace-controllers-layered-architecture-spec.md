# Workspace Controllers Layered Architecture, Mental Model, and Flow Refactor Spec

> Status: Implemented

> **Migration notice:** [ADR 0017](../adr/0017-reconcile-with-watches-cache-and-one-status-write.md)
> supersedes the control-flow parts of this spec. The `controllers -> objects -> models`
> layering and the naming contracts still hold. These parts no longer describe the code:
>
> - `reconcilex.Runner`, `Scope`, and `Session` were deleted. Controllers run as
>   `reconcilex` phase tables (see the [reconcilex README](../../pkg/k8s/reconcilex/README.md)),
>   and domain helpers take a controller-runtime `client.Client` and, for reads that must
>   bypass the cache, a `client.Reader` instead of a `Session`. A helper that takes no
>   client is pure; a helper that takes one may do I/O.
> - `*reconcilex.ConditionError`, `PermanentRejection`, `RetryableRejection`, `Stop()`, and
>   `NextLoop()` were removed. A blocking condition is a `conditions.BlockedError`; the
>   reconciler writes status once at the end of the pass.
> - Bounded `RequeueAfter` retries at asynchronous barriers were replaced by watches;
>   `RequeueAt` remains only for real deadlines, each with a `NOTICE:`.
> - The steady-state call budget is the one in ADR 0017, not "1 live Workspace GET".

## Problem Statement

As `Workspace`, `Workspace Environment`, `Workspace Exec`, `WorkspaceWarmPool`, and retention features evolved, the workspace controllers package accumulated heavy cognitive and maintenance debt:

1. **Deep call chains without clear leaf boundaries**: A single `Reconcile` entry point descended 9–10 layers of private helpers. Single-caller pass-through wrappers (`reconcileRunning*`, `settle*`, `materialize*`, `ensure*`) split straightforward checks and actions across files, forcing readers to jump repeatedly and track deep stacks.
2. **Side effects contradicted function names**: Functions named as read-only checks or resolvers (`check*`, `verify*`, `resolve*`) executed cluster writes underneath (creating PVCs, patching `Worktree` lock annotations, updating objects, or mutating conditions). Many functions mixed cluster reads, cluster writes, and Status mutations in one body, obscuring which lines caused side effects.
3. **Fragmented return values and control flow**: One controller mixed single `error` returns, `(reason, message, error)` 3-tuples, 4/5-tuples, and ad-hoc `*Result` transfer structs. That mix produced glue helpers whose only role was unpacking tuples and translating them into `setNotReady` calls.
4. **Multiple CRDs crowded into one package**: Six reconcilers for five CRDs shared a single Go package. Private helpers, constants, and utilities were mutually visible without clear boundaries, even though static dependency analysis showed minimal true cross-reconciler sharing.
5. **Parameter noise and repeated boilerplate**: Internal steps repeatedly passed the same context tuple (`ctx`, `workspace`, `resolved`, `pod`). Dependency lookups, watch mappers, storage archiving, and hot-mounting also duplicated boilerplate that modern Go features (generic methods, iterators, slice/map utilities) can remove.

## Solution

Restructure workspace controllers around three goals—**shallow decision trees, leaf-level calls, and net code reduction**—using a unidirectional three-layer architecture (`controllers -> objects -> models`), cohesive CR domain wrappers, explicit side-effect naming contracts, single-`error` guard-clause control flow, and watch-driven convergence invariants. Offline static call-chain and side-effect analysis tooling is tracked as a separate follow-up outside the core workspaces refactor.

1. **A scannable top-level `Reconcile` mental model**: Opening the top-level controller file reads like a shallow flowchart of leaf calls. Read direct values inline, reject invalid or blocked states in place, and filter unexpected or waiting states with explicit `err = ...` followed by `if err != nil { return err }`. Each domain action behaves as a closed leaf instead of another multi-layer relay.
2. **Per-CRD packages with unidirectional three-layer boundaries**:
   - **`controllers` layer (thin orchestration)**: Split by CRD into subpackages that own only top-level `Reconcile` orchestration, Status synthesis and flush, watch/predicate registration, finalizers, and metrics.
   - **`objects` layer (domain wrappers and multi-model orchestration)**: Provide cohesive domain wrappers (such as `Workspace`) and stateful or external collaborators (`HotMounter`, `Archiver`) in `internal/objects/workspaces/workspace` for the multi-subsystem `Workspace` aggregate, alongside shared pure builders and resize/retention primitives in `internal/objects/workspaces`. Single-concern CRDs (`warmpool`, `exec`, `environment`) remain self-contained without shallow transport DTO layers.
   - **`models` layer (atomic data access)**: Keep stateless, single-resource CRUD, query, and CAS packages with zero upward dependencies.
3. **Explicit side-effect contracts and modern Go idioms**: Distinguish pure computation, read-only queries, idempotent writes, and lock/eviction operations by verb prefix and whether a method takes `reconcilex.Session` (`ctx`). Use Go 1.27 generic methods in `pkg/k8s/reconcilex` to collapse repeated `Get`/`Require`/`Delete`/watch boilerplate. Use `samber/lo`, stdlib `slices`/`maps`, and `iter.Seq` for pure in-memory data shaping, while keeping straight-line error returns for orchestration.
4. **Uncompromised performance and convergence**: Never trade clean layering for `Requeue` cascades or polling loops. Verify zero writes and one live Workspace read per pass in steady-state `Running`, plus minimal-pass watch convergence, using call-budget tests and real `ctrl.Manager` `envtest` suites.
5. **Offline static call-chain and side-effect diagnostics (follow-up)**: Track an offline `go/packages` + `go/types` analysis tool separately from the core refactor to measure call depth, single-caller pass-through wrappers, hidden side effects, non-standard tuple returns, cross-controller symbol sharing, and net LOC delta against the pre-refactor baseline.

The diagram below illustrates the target mental model. Decisions stay in the top-level flow, while external actions collapse into leaf calls:

```mermaid
flowchart TD
    Start["Reconcile(Workspace)"] --> Load["Load runtime Pod & terminal recovery / cleanup"]
    Load --> Plan["Plan platform / Home PVC / Environments / RuntimeDefinition"]
    Plan -->|"Validation failed or dependency not ready"| Reject["return *ConditionError (flush Status on exit)"]
    Plan -->|"WarmPool Pod claimable"| Claim["Claim WarmPool Pod -> NextLoop"]
    Plan --> Home{"Home PVC state"}
    Home -->|"Create / Pending / Lost"| HomeLeaf["Create PVC + Checkpoint, or return blocked"]
    Home -->|"Bound / Archived / Darwin"| Deps["Resolve Workspace Mounts / ConfigMap / Secret / Credentials / Workspace Exec"]
    Deps -->|"DesiredState == Suspended"| Suspend["Converge Suspend & Archive (leaf)"]
    Deps -->|"DesiredState == Running"| Infra["Sync RBAC / DataPlane / Docker / GPU DRA in one pass (leaf)"]
    Infra -->|"No runtime Pod"| Create["Clean stale state -> Env -> Wake/Restore -> Acquire locks -> Create Pod (leaf)"]
    Infra -->|"Has runtime Pod"| Guard{"Owner / Terminal / Deleting / Write locks / Rebuild checks"}
    Guard -->|"Reject or rebuild"| GuardLeaf["Return rejection, or stop hot-mounts & delete Pod"]
    Guard -->|"Runnable"| Sync["Sync Env ConfigMap / In-place Resize / STS renewal (leaf)"]
    Sync --> Ready{"Pod Ready?"}
    Ready -->|"Not ready"| NotReady["Check Prefix Environment volume state -> Starting / NotReady"]
    Ready -->|"Ready"| Finish["Archive Active -> Linux HotMount -> Release old locks -> Ready=True"]
```

## User Stories

1. As a `Workspace` controller maintainer, I want to read the full lifecycle in one or two screens of the top-level `Reconcile` file instead of jumping across a dozen files to build a mental model.
2. As a controller reader, I want every guard and early exit to use explicit `err = ...` + `if err != nil { return err }` so the happy path and rejection paths stand apart at a glance.
3. As a reviewer, I want most methods called by a controller to act as conceptual leaf nodes (single responsibility, no 5-layer call stack beneath them) to keep review overhead low.
4. As a maintainer, I want a function's name and presence of a `ctx`/`Session` parameter to tell me reliably whether it does pure computation, read-only queries, idempotent writes, or destructive lock/eviction work.
5. As a maintainer, I want all blocked and rejected paths to return a single semantic `error` (`*reconcilex.ConditionError`) flushed once by `reconcilex.Runner`, removing `(reason, message, error)` tuples and `*Result` glue structs.
6. As a maintainer, I want request-scoped domain wrappers (such as `Workspace`) to bundle the CR, current pass plan, and observed child objects so helpers stop repeating `(ctx, workspace, resolved, pod)` parameter lists.
7. As a maintainer, I want stateful or external-client subsystems such as `StorageArchive` and `HotMount` isolated as dedicated collaborators with a small, explicit surface so they do not clutter the `Workspace` top-level flow.
8. As a maintainer of the `WorkspaceEnvironment`, `WorkspaceExec`, `WorkspaceWarmPool`, and retention controllers, I want each CRD in its own `controllers` subpackage so private helpers and constants stay isolated.
9. As a maintainer, I want `HotMount` split into two distinct operations—running incremental sync (cached reads) and teardown full removal (live reads)—to eliminate error-prone boolean mode switches.
10. As a maintainer, I want read-named helpers (`check*`, `verify*`, `resolve*`) stripped of hidden cluster writes so read-only validation and mutating actions stay honest.
11. As a Go developer, I want Go 1.27 generic methods in `pkg/k8s/reconcilex` to fold repeated `Get + IsNotFound -> RetryableRejection`, ownership delete, and watch-mapper boilerplate with compile-time type safety.
12. As a developer writing planning and collection logic, I want to use `samber/lo`, stdlib `slices`/`maps`, and `iter.Seq` for concise, low-allocation in-memory transformations while keeping straight-line error returns inside loops.
13. As an engineer responsible for cluster load, I want steady-state `Running` `Workspace` reconciles to remain at 0 API writes, 1 live Workspace read, and 0 unnecessary requeues after refactoring.
14. As an engineer responsible for startup latency, I want independent idempotent child resources (RBAC, DataPlane, Docker, GPU DRA) aligned in a single pass and converged via watches rather than polling requeues.
15. As an engineer responsible for data safety, I want every irreversible safety barrier—Home PVC creation `Checkpoint`, acquiring `Worktree` write locks before Pod creation and releasing them only after live absence confirmation, and waiting for archive restore before Pod creation—kept explicit in the top-level flow.
16. As a developer auditing code structure, I want an offline static call-chain and side-effect analyzer (tracked as a follow-up) to compare call depth, pass-through shells, hidden side effects, tuple returns, and net LOC objectively.
17. As a test maintainer, I want tests anchored at the `Reconcile` boundary, API call budgets, and real watch convergence—not private helpers or brittle source-AST assertions—so refactoring stays safe without fighting implementation-detail tests.
18. As a project owner, I want the refactor delivered in independent, low-risk slices where each slice yields real structural cleanup, net LOC reduction, and green unit plus `envtest` suites.

## Implementation Decisions

### 1. Three-Layer Architecture and Unidirectional Dependency Boundaries (`controllers -> objects -> models`)

All workspace packages enforce strict top-down dependencies with no upward imports and no lateral imports between sibling controller packages:

- **`models` layer (`internal/models/*`, atomic per-resource data access)**:
  - Organized by plural single-resource role (`runtimepods`, `homeclaims`, `environmentclaims`, `dockerclaims`, `dataplanesecrets`, `gpuclaimtemplates`, `workspaceaccess`, `hotmountpods`, `warmpods`, `archiveartifacts`, `workspaceexecs`, `runtimedefinitions`).
  - Exposes stateless package-level functions only: cached reads (`Find*Of`), live reads (`Find*Live*`), owner-referenced writes (`Create`, `Upsert`, `Patch`, `PatchWithOptimisticLock`), UID-preconditioned deletes (`Delete`), and lightweight read-only attribute accessors (`IsBound`, `Revision`, `Image`).
  - Must not import `objects` or `controllers`, and must not orchestrate multi-object workflows.
- **`objects` layer (`internal/objects/workspaces/*`, domain objects and multi-model orchestration)**:
  - Only aggregates with complex multi-subsystem coordination get a dedicated domain subpackage—currently `internal/objects/workspaces/workspace`. Single-concern CRDs (`warmpool`, `exec`, `environment`) stay self-contained inside their controller subpackages without shallow transport DTO layers.
  - Cross-CRD pure builders, resize helpers, and execution-retention primitives live in `internal/objects/workspaces` (and `internal/objects/workspaces/executionretention`).
  - `internal/objects/workspaces/workspace` owns both pure planning/building logic and cross-model leaf actions for `Workspace`: `Workspace Environment` resolution and `Environment Materialization`, `HotMount` sync and teardown, `Worktree` lock admission and lost-lock eviction, storage archive push/restore, `WorkspaceWarmPool` Pod claiming, and infrastructure syncing.
  - Must not write top-level CR `Status` directly (only update in-memory plan/observation state or return `*reconcilex.ConditionError`). Must not import `controllers`, `ctrl.Manager`, watch/predicate builders, or controller metrics.
- **`controllers` layer (`internal/controllers/workspaces/*`, thin orchestration and lifecycle entry points)**:
  - Split by CRD into isolated subpackages: `workspace` (`Workspace` and `WorkspaceRetention`), `environment` (`WorkspaceEnvironment` and `WorkspaceEnvironmentRetention`), `exec` (`WorkspaceExec`), and `warmpool` (`WorkspaceWarmPool`).
  - Each subpackage holds only surface concerns: top-level `Reconcile` orchestration, finalizer cleanup, pure Status/Condition synthesis, watch/predicate registration, and lifecycle metrics.
  - Small helpers previously shared across reconcilers (`WorkspaceExec` summary queries, PVC/Pod resize observation, `RuntimeDefinition` lookups, retention pruning, and admission backoff) move down into `internal/models/*`, `pkg/k8s/*`, `internal/objects/workspaces`, or `pkg/k8s/reconcilex`, leaving zero cross-imports between CRD controller subpackages.

### 2. Shallow-Tree Leaf Orchestration and Control-Flow Conventions

- **Straight-line guard-clause control flow**: Top-level `Reconcile` and major branches (Suspend, Create, Running) use explicit `err = ...` followed by `if err != nil { return err }`. Avoid inline `if err := ...; err != nil` and pass-through translation wrappers.
- **Single-`error` exit protocol**: Express blocked states, missing dependencies, conflicts, configuration errors, and delayed retries through `*reconcilex.ConditionError` (`PermanentRejection` / `RetryableRejection`), `reconcilex.Stop()`, or `reconcilex.NextLoop()`. The outer `reconcilex.Runner` performs one `DeepEqual` + optimistic-lock Status flush on exit. Do not keep or introduce `(reason, message, error)` tuples or ad-hoc `*Result` transfer structs.
- **Separate same-pass idempotent writes from irreversible barriers**:
  - Align independent idempotent child resources (RBAC, DataPlane Secret, Docker PVC, GPU DRA, Env ConfigMap, mutable Pod metadata, in-place resize) sequentially in one pass without artificial requeues.
  - Keep ordering and data-safety barriers explicit in the top-level flow rather than buried in private helpers: `Checkpoint()` immediately after Home PVC creation to record the claim name, archive hold/push exit and restore completion, `Worktree`/`Repository` write-lock acquisition before Pod creation and release only after live absence confirmation, and waiting for active `Workspace Exec` processes and hot-mount teardown before replacing a Pod.
- **Explicit phase order**: Keep `Workspace` top-level orchestration ordered into clear phases—(1) terminal recovery and missing-Pod lock release, (2) platform, `Workspace Environment`, and `Runner Image` planning, (3) `WorkspaceWarmPool` fast-path claim, (4) Home storage reconciliation, and (5) `Workspace Mount` and credential resolution followed by `Suspended` vs. `Running` dispatch—with concise phase comments documenting ordering constraints.

### 3. Cohesive CR Domain Wrapper and Independent Collaborators

- **Request-scoped CR Domain Wrapper (no stored `context.Context`)**:
  - `internal/objects/workspaces/workspace.Workspace` bundles the raw `*v1alpha1.Workspace`, the resolved `Plan`, and observed Home PVC / runtime Pod references, eliminating repeated 4–6 argument signatures across helpers.
  - Follows `containedctx` strictly: the wrapper never stores `context.Context` or `reconcilex.Session`. Every I/O method receives `reconcilex.Session` (which embeds `context.Context`) as its first parameter. This creates a clear visual contract: **methods without `Session`/`ctx` are 100% pure in-memory logic; only methods taking `Session`/`ctx` may touch the cluster**.
- **Independent collaborators for stateful or external dependencies**:
  - Subsystems holding in-process state (backoff maps + `clock.PassiveClock`) or external clients (S3/STS storage archive client) live as dedicated collaborator structs (`HotMounter`, `Archiver`) instead of spreading lock fields and private methods across the reconciler or CR wrapper.
  - `HotMount` remains in the `Workspace` domain because it propagates Git `Worktree` directories into a running Linux Pod rather than managing general PV/PVC lifecycles. It exposes two semantically distinct methods: `Sync` (running path, reads informer cache, manages crash-loop backoff and incremental sync) and `RemoveAll` (teardown path, reads live `APIReader` so `Worktree` write locks are never released on stale cache misses).

Minimal type sketch showing the wrapper and `Session`-based side-effect contract:

```go
// No Session/ctx -> pure in-memory query or planning.
// Takes reconcilex.Session -> verb prefix distinguishes read-only, idempotent write, or lock/eviction.
type Workspace struct {
    Raw      *workspacesv1alpha1.Workspace
    Plan     *workspaceobj.ResolvedWorkspace
    Home     *corev1.PersistentVolumeClaim
    HomeName string
    Pod      *corev1.Pod
}

// Top-level orchestration pattern: explicit err = ... + if err != nil, shallow leaf calls.
err = ws.SyncAccess(session)
if err != nil {
    return err
}
err = ws.SyncDataPlane(session)
if err != nil {
    return err
}
```

### 4. Function Naming and Side-Effect Contracts

All workspace controllers and domain objects follow a strict "name equals side-effect contract" to eliminate hidden writes:

| Verb Prefix | Allowed Effects | Forbidden Behavior |
| :--- | :--- | :--- |
| `Plan*` / `Build*` / `Render*` / `Validate*` / `Compute*` / predicates `Is*` / `Wants*` / `Has*` | Pure in-memory computation; no I/O; no `ctx`/`Session` parameter | No API reads or writes; no shared mutable state changes |
| `Find*` / `Load*` / `Observe*` / `List*` / `Resolve*` | Read-only queries (distinguish cached vs. `*Live`) | **No cluster writes; no Status mutations** |
| `Sync*` / `Upsert*` / `Ensure*` / `Create*` / `Patch*` / `Stamp*` | Explicit idempotent create, upsert, or patch of child resources | No hidden destructive cross-resource deletes; no direct `Status().Patch` |
| `Admit*` / `Release*` / `Delete*` / `RemoveAll*` / `Evict*` / `Cleanup*` | Lock mutations, deletions, or evictions | Must appear explicitly in top-level or teardown flows; never hidden inside `check*` or `verify*` |

Existing hidden side effects resolved under this contract:
- Checking and creating missing `Workspace Environment` volumes no longer uses `check*`; it uses `Ensure*` (or splits read-only validation from explicit creation).
- Running write-lock enforcement (renewing locks via `Admit`, then stopping hot-mounts and deleting the Pod on lost locks) uses explicit write/eviction naming (`EnforceRunningWriteClaims` or `EvictOnLostWriteClaims`).
- `WorkspaceEnvironment` `Environment Commit` content resolution separates read-only resolution from ConfigMap writes and Condition updates instead of mutating inside `resolve*`.

### 5. Modern Go (1.27) Boilerplate Reduction and Collection Idioms

- **Go 1.27 generic methods for infrastructure boilerplate (not generic business flows)**:
  - Add typed generic methods on `*reconcilex.Kube` and watch/index helpers in `pkg/k8s/reconcilex`:
    - `RequireCached[U client.Object](...)` collapses repeated `Get + IsNotFound -> RetryableRejection` blocks into one line.
    - `GetOne`, `GetCachedOne`, `ListMany`, `ListCachedMany`, `DeleteOne`, `EnsureOne`, `EnsureOwnedBy`, and `AdoptInto` eliminate placeholder object prototypes and boilerplate casts.
    - Generic watch-mapping helpers (`FieldIndex[T].EnqueueMapper`, `EnqueueMatching`, `NewWatchHandler`) replace repeated `List + for + append` mappers.
    - Shared retention primitives unify history pruning across `WorkspaceRetention` and `WorkspaceEnvironmentRetention`.
- **Pure in-memory collection shaping (`samber/lo`, `slices`/`maps`, `iter.Seq`)**:
  - Prefer `samber/lo` and stdlib `slices`/`maps` for pure filtering, mapping, deduplication, indexing, and watch request construction (keeping nesting shallow to avoid throwaway temporaries).
  - Where multiple sites filter the same slice (such as iterating over PVC-materialized `Prefix Environment` entries), expose domain iterators returning `iter.Seq[T]` for standard `for item := range ...` loops with zero extra slice allocations and straight-line `if err != nil { return err }` returns. Never wrap fallible Kubernetes I/O in `lo.ForEach` or custom monadic chains.

### 6. Performance and Convergence Invariants

The refactor preserves and verifies three runtime invariants:

- **Steady-state call budget**: A steady-state `Running` `Workspace` reconcile must perform **0 cluster writes**, **1 live Workspace GET**, and **0 unnecessary requeues** (state changes arrive via `Owns`/`Watches`). The live GET prevents a Pod event from replaying an older Workspace version before the informer observes a successful status patch.
- **No requeue cascades**: Reconcile independent idempotent child resources in one pass rather than returning a requeue after each creation. Return `Stop()` (waiting for watch wakeup) or a bounded `RequeueAfter` only at real asynchronous barriers (PVC creation/binding, Pod startup, Job execution, unmount wait, or admission/hot-mount exponential backoff).
- **Uncompromised live-read safety boundaries**: Deletions, lock releases, absent runtime Pod or hot-mount verification, and terminal recovery paths always use live `APIReader` reads so cache staleness never causes RWO double-mounts or premature `Worktree` write-lock release.

### 7. Offline Static Call-Chain and Side-Effect Diagnostics (Follow-Up)

Offline call-chain and side-effect analysis tooling is tracked as a **separate follow-up** outside the core workspaces refactor. When implemented (either as an extension to an existing static-analysis command or as a standalone CLI subcommand), it will use `go/packages` and `go/types` across the workspace layers (`controllers`, `objects`, `models`) to report comparable metrics:

1. **Call-graph topology**: reachable function count per reconciler, maximum controller-layer depth, maximum cross-layer depth, longest call chains, and highest fan-out nodes.
2. **Pass-through wrapper inventory**: single-caller, short helpers that delegate immediately to other private helpers.
3. **Side-effect propagation and naming audit**: direct and transitive spread of `K8S_WRITE`, `K8S_LIVE_READ`, `K8S_CACHED_READ`, `STATUS_WRITE`, and `INMEM_STATE`, automatically flagging read-named functions with write side effects.
4. **Signature and control-flow complexity**: non-standard multi-tuple returns (3+ return values or ad-hoc `*Result` structs), cyclomatic complexity, and maximum nesting depth.
5. **Cross-controller coupling and net LOC**: exclusive line counts per reconciler, shared symbol lists, and net LOC change relative to the pre-refactor baseline.

Target directional metrics tracked against the baseline:
- Much shallower controller-layer call depth in `WorkspaceReconciler` (target `<= 4–5`).
- Sharp reduction in single-caller pass-through wrappers and clear net LOC reduction.
- Zero read-named functions with hidden write side effects.
- Zero non-standard `(reason, message, error)` or ad-hoc `*Result` return patterns.
- Zero private helpers shared across CRD reconciler subpackages.

### 8. Phased Rollout Strategy

Deliver the refactor in incremental, independently verifiable slices to avoid a big-bang rewrite:

1. **Slice 1 — Flatten core orchestration and unify single-`error` exits**: In place, flatten `Workspace` environment handling, `Worktree` admission, `HotMount` (split into `Sync` and `RemoveAll`), and Running/Create orchestration into shallow leaf calls with explicit `err = ...; if err != nil`. Add `pkg/k8s/reconcilex` generic helpers and remove hidden side effects and tuple returns.
2. **Slice 2 — Sink shared helpers and split single-concern CRD controllers**: Move small cross-reconciler helpers into `internal/models/*`, `pkg/k8s/*`, `internal/objects/workspaces`, and `pkg/k8s/reconcilex`. Move `warmpool`, `exec`, and `environment` into self-contained `internal/controllers/workspaces/<crd>` subpackages without shallow per-CRD DTO layers, and fix hidden writes in `WorkspaceEnvironment`.
3. **Slice 3 — Consolidate `Workspace` domain objects and collaborators**: Move the `Workspace` wrapper and stateful collaborators (`HotMounter`, `Archiver`) into `internal/objects/workspaces/workspace`. Slim `internal/controllers/workspaces/workspace` down to thin orchestration, Status synthesis, watches, finalizers, and metrics, then delete legacy transition code.
4. **Follow-up — Offline static diagnostics**: Land the static call-chain and side-effect analyzer separately from the core workspaces refactor to track long-term structural metrics against the baseline.

## Testing Decisions

Tests assert **externally observable behavior and performance/convergence invariants**, not private implementation details. Do not add brittle `go/packages` source-AST unit tests; structural metrics belong in the offline diagnostic tool and code review.

1. **Primary behavior and performance seam: each controller's `Reconcile(ctx, req)`**
   - **Fake-client + status-subresource unit tests**: Drive tests through `Reconcile()` and assert observable Kubernetes state (CR Status/Conditions, Pod/PVC/ConfigMap/Secret/Job/RBAC changes, `Worktree` and `Repository` holder annotations, admission backoff, terminal recovery, suspend/archive, `Executor Workspace` and `Executor-use lease` handling, and `Temporary Workspace` / retention behavior). Lift legacy tests that called private helpers directly onto `Reconcile()` or exported domain methods.
   - **API call-budget and anti-requeue regression tests (`k8stest.CallCounter`)**:
     - Assert steady-state `Running` `Workspace` achieves `Writes == 0`, `LiveReads == 1`, `RequeueAfter == 0`, and `Requeue == false`.
     - Assert startup, wake, topology update, and config reload paths converge in minimal passes without redundant requeues or duplicate writes.
     - Assert cache-miss and teardown lock-release paths fall back to live `APIReader` reads, preventing RWO double-mounts and premature lock release.
   - **`envtest` real `ctrl.Manager` integration tests**: Verify watch-driven zero-polling convergence, real API server validation, and end-to-end lifecycle behavior under an isolated namespace cache.
2. **Exported domain and model API seams**:
   - Test pure planning and builders in `internal/objects/workspaces` and `internal/objects/workspaces/workspace` directly via exported APIs with zero fake-client overhead.
   - Test stateful or external collaborators (`HotMounter` crash-loop backoff, `Archiver` STS refresh) primarily via `Reconcile()` with an injected `FakeClock`, exercising exported collaborator methods directly only for complex state-combination edges.
   - Keep `-race` unit tests in `internal/models/*` covering cached reads, live reads, OwnerReferences, UID preconditions, and CAS updates.

## Out of Scope

- Changing any external CRD schema (`apis/kubernetes/*`), field semantics, `rcctl` CLI command, or data-plane protocol.
- Splitting `Workspace` itself into multiple Kubernetes controllers competing over `Workspace.Status` (keep a single `WorkspaceReconciler` paired with an independent `WorkspaceRetentionReconciler`).
- Forcing full Server-Side Apply (`ForceOwnership`) onto immutable `Pod`/`PVC` specs or CAS-protected `Worktree` `holdset` annotations.
- Rewriting controllers outside the workspaces API group (`configs`, `devices`, `repositories`, `needy`), beyond making shared sunken utilities reusable by them.
- Running the offline static call-chain analyzer as a blocking `go test` check (it remains an on-demand diagnostic tool).

## Further Notes

- Terminology follows [`docs/TERMS_AND_CONCEPTS.md`](../TERMS_AND_CONCEPTS.md): `Workspace`, `Workspace Environment`, `Home Environment`, `Prefix Environment`, `Environment Revision`, `Environment Materialization`, `Environment Spec`, `Environment Draft`, `Environment Commit`, `Workspace Mount`, `Worktree`, `Repository`, `Workspace Exec`, `Temporary Workspace`, `Runner Image`, `Executor Workspace`, `Executor-use lease`, and their owning ADRs.
- Coordinate merge ordering with concurrent `WorkspaceRetention` work to minimize rebases. Once the follow-up offline static analyzer lands, run it periodically to track call depth, pass-through wrappers, hidden side effects, API call budgets, and net LOC across future workspace changes.
