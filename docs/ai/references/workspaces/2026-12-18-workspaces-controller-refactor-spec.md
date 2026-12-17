# Spec: Refactor Workspace Controllers into Layered Models, Pluggable Features, and `reconcilex` Pipelines

## Problem Statement

Operators and contributors maintaining `rc`'s workspace control plane face a 40,000+ line monolithic package that blends five independent reconcilers (`Workspace`, `Workspace Environment`, `WorkspaceExec`, `WorkspaceWarmPool`, and `Workspace` / `Workspace Environment` retention), nine optional platform features (Docker DinD, GPU/DRA, Storage Archive, WarmPool, DataPlane, LXCFS, Hot Mount, Needy Executor, and Pod-level Resources), raw Kubernetes query boilerplate, and multi-layer configuration merging into one tightly coupled space.

Because unrelated concerns share a 58-field mutable state carrier, smuggle runtime configuration and generations through `context.Context`, duplicate defaulting and placement precedence rules across subsystems, and bypass the repository's `reconcilex` and `pkg/k8s` primitives, the codebase has accumulated six hidden circular-dependency axes and eleven verified correctness bugs—including duplicate runtime Pods mounting the same home PVC after WarmPool adoption, permanent `VolumeClaimSpecChanged` deadlocks when environment storage defaults use `Block`, lock thrashing during Storage Archive restore, leaked WarmPool Docker PVCs on suspend, and silent loss of captured system-change images during Environment Commit crash recovery.

Additionally, optional features are neither gated cleanly at manager startup nor evaluated uniformly before side effects: hot-reloaded manager configuration fails to wake WarmPools, is ignored by `Workspace Environment` and `WorkspaceExec` reconcilers, and is loaded after the Storage Archive client is already initialized from environment variables.

## Solution

Decompose the workspace control plane into a strict, acyclic four-layer architecture with clear ownership boundaries:

1. **Shared Kubernetes primitives (`pkg/k8s/*`)**: Extend `reconcilex` with a single non-short-circuiting earliest-wins `Scope.RequeueAfter` primitive and default clock helper; move pure PVC binding/failure/resize helpers into `volumeclaim` and terminal-Pod detection into `conditions`; delete one-line pass-through wrappers.
2. **Domain models and typed query stores**: Introduce cohesive, non-anemic domain models and `*reconcilex.Kube`-backed stores (`ExecStore`, `HotMountPodStore`, `WarmPoolStore`, `RuntimePod`, and `ConfigSnapshot`/`Resolver`) that own their label/annotation contracts, live-vs-cached read semantics, and ownership invariants. Replace the 58-field mutable workspace carrier with four lifecycle-scoped value objects (`RuntimePlan`, `HomeStorageState`, `EnvironmentBinding`, `MountAndSidecarPlan`).
3. **Unified pluggable feature gating and layered configuration**: Establish `managerconfig.Store` as the single source of truth across all five reconcilers, initialize and hot-swap the Storage Archive client from the merged store, fan out config reloads to both `Workspace` and `WorkspaceWarmPool` reconcilers, gate optional controllers/watches at manager bootstrap, and run pure fail-fast feature planning before creating any Kubernetes resources.
4. **Heavy subsystem extraction and `reconcilex` migration**: Extract Storage Archive (client, pure state machine, unified job/pod builders, embedded scripts) and runtime planning (`RuntimeDefinition` planner, GPU/DRA planning, activation, terminal recovery) out of the controller package, and migrate all five reconcilers incrementally onto `reconcilex.Runner` and `reconcilex.Scope`—fixing all eleven identified correctness bugs along the way.

## User Stories

1. As a cluster operator, I want a `Workspace` that adopts a WarmPool Pod to preserve its adopted runtime Pod identity across `Starting` transitions, so that the controller never spawns a duplicate runtime Pod competing for the same home PVC.
2. As a cluster operator, I want a `Workspace Environment` whose storage volume mode is defaulted to `Block` by manager configuration to reconcile cleanly, so that it never permanently deadlocks in `VolumeClaimSpecChanged`.
3. As a cluster operator, I want Storage Archive restore completion to persist `Active` state and wait for the restore Job Pod to terminate before creating the runtime Pod, so that a crash or suspend cannot trigger a redundant restore, delete a restored home PVC, or cause block-volume contention.
4. As a cluster operator, I want `Workspace` archive hold cleanup and restore steps to complete before `Worktree` and `Repository` locks are acquired, so that waking an archived `Workspace` does not thrash lock acquisition and release every two seconds.
5. As a cluster operator, I want `Environment Commit` crash recovery to preserve any captured Runner Image reference, so that a transient API conflict during status update never strands system-level changes without an image.
6. As a cluster operator, I want ephemeral Docker PVCs adopted from a WarmPool to be tracked independently of `Status.RuntimePodName`, so that suspending or archiving a `Workspace` cleans them up instead of leaking PVCs and warm wakes reuse them reliably.
7. As a cluster operator, I want Storage Archive hold Pods, push Jobs, and restore Jobs to inherit scheduling placement from the resolved `RuntimeDefinition` (without forcing a sandboxed RuntimeClass), so that archive workloads schedule onto tainted or selected node pools that hold local home PVCs.
8. As a cluster operator, I want `Workspace` deletion to confirm that archive push/restore Jobs and hold Pods have terminated before deleting the S3 archive prefix, so that in-flight uploads never leak orphaned objects in S3.
9. As a cluster operator, I want a `Workspace Environment` waiting on its editor idle timeout to continue reconciling Environment Spec builds, storage expansion, and Environment Revision garbage collection, so that an idle editor never starves environment operations.
10. As a cluster operator, I want hot-mount helper Pod admission rejections to honor recorded exponential backoff before retrying Pod creation, so that policy or quota rejections never cause tight API retry loops.
11. As a cluster operator, I want existing ephemeral or adopted Docker PVCs to be mounted using their actual `VolumeMode`, so that hot-reloaded Docker storage defaults never create unschedulable `VolumeDevices`/`VolumeMounts` mismatches.
12. As a cluster operator, I want failed archive push jobs or invalid archive configuration to preserve the last known good `SnapshotID` and `ArchivedAt` metadata in status, so that previous durable snapshots remain recoverable.
13. As a cluster operator, I want Storage Archive credentials and endpoints configured via the manager ConfigMap to take effect at startup and reload cleanly on ConfigMap updates, so that I am not forced to duplicate archive settings in environment variables.
14. As a cluster operator, I want ConfigMap hot reloads to enqueue `WorkspaceWarmPool` reconciliations alongside running `Workspace` reconciliations, so that warm capacity recycles promptly when defaults or rollouts change.
15. As a cluster operator, I want `Workspace Environment` and `WorkspaceExec` controllers to read Runner Image, rc-kube image, and environment tools image from the live manager config store, so that image rollouts apply consistently across all workspace controllers without restarting the manager.
16. As a cluster operator, I want rollout rules and defaults rules to evaluate in deterministic order (base defaults + defaults rules first, then rollouts against the resulting effective RuntimeClass and feature flags), so that rollout evaluations never observe stale pre-rule values.
17. As a cluster operator, I want a single canonical default Docker DinD image and canonical archive defaults across CLI flags and manager configuration, so that cluster behavior does not silently drift depending on how a setting is supplied.
18. As a cluster operator, I want `POD_NAMESPACE` to act only as a base default for the needy controller namespace rather than overriding an explicit ConfigMap setting, so that ConfigMap configuration behaves predictably.
19. As a cluster operator, I want optional controllers (such as needy) and optional watches (such as DRA `ResourceClaimTemplate`) to be registered only when enabled by manager configuration or supported by the cluster API, so that minimal clusters avoid unnecessary watches and log noise.
20. As a cluster operator, I want disabled or misconfigured optional features (including DataPlane missing a gateway SPIFFE ID and Storage Archive missing a configured client) to fail fast during planning with a clear permanent condition before creating PVCs or Pods, so that invalid requests do not create partial infrastructure or loop indefinitely.
21. As a cluster operator, I want `RuntimeDefinition` capabilities to express hot-mount compatibility and Pod-level resource parity to be checked during WarmPool matching, so that incompatible runtimes reject cleanly and WarmPool claims never adopt mismatched Pods.
22. As a cluster operator, I want Linux `Workspace` reconciliations without hot mounts or active helper Pods to skip listing helper Pods on every pass, so that steady-state API server load is reduced.
23. As a maintainer, I want all five workspace-domain reconcilers to run on `reconcilex.Runner` and `reconcilex.Scope` with diff-based deferred status flushing, so that redundant `Status().Update` calls (including four sequential status writes per `Workspace Environment` bind) collapse into a single patch per reconcile.
24. As a maintainer, I want `reconcilex.Scope` to support non-short-circuiting earliest-wins `RequeueAfter` hints, so that multi-step reconcilers can schedule future wakeups (retention deadlines, idle timeouts, build retries) without aborting subsequent steps or writing custom `defer` merging logic.
25. As a maintainer, I want all repeated Kubernetes queries (`WorkspaceExec` by target/pod, hot-mount helper/cleanup Pods, available/claimed WarmPool Pods) centralized in typed stores backed by `*reconcilex.Kube`, so that selector keys, ownership checks, and live-vs-cached consistency are defined once.
26. As a maintainer, I want all runtime Pod labels, annotations, topology stamps, write-worktree claims, and user metadata synchronization owned by a cohesive `RuntimePod` domain model, so that annotation keys and fallback parsing are never scattered across ten files.
27. As a maintainer, I want the 58-field mutable workspace state struct replaced with four lifecycle-scoped value objects (`RuntimePlan`, `HomeStorageState`, `EnvironmentBinding`, `MountAndSidecarPlan`) and explicit `ConfigSnapshot` passing, so that each reconcile phase has clear inputs, outputs, and invariants with zero `context.Context` smuggling.
28. As a maintainer, I want pure PVC binding/failure checks in `pkg/k8s/volumeclaim` and terminal-Pod detection in `pkg/k8s/conditions`, so that controllers never instantiate throwaway fake `WorkspaceReconciler` structs or maintain one-line pass-through wrappers.
29. As a maintainer, I want Storage Archive (client, pure state machine, unified job/pod builders, embedded scripts) and runtime planning (`RuntimeDefinition`, GPU/DRA, activation, terminal recovery) extracted into dedicated non-controller packages with a strict acyclic dependency graph, so that controller packages stay focused on reconciliation orchestration.
30. As a maintainer, I want all touched code to adhere to the repository's idiomatic Go taste (guard `if err != nil` before classifying errors, return `nil, err` for fallible multi-field structs, eliminate positional booleans and ad-hoc parameter bags, avoid `runtimeDefPlanned` dual fallback paths), so that `golangci-lint` and `alint` stay green with zero new suppressions.

## Implementation Decisions

- **Acyclic 4-layer architecture**:
  - **Layer 0 (Pure K8s & Shared Config)**: Existing `pkg/k8s/*` packages plus shared workspace config types/constants (Docker, GPU resource names, Storage Archive config, shared labels/reasons/index keys/timeouts) and admission-rejection/backoff types. Zero imports from any controller package.
  - **Layer 1 (Domain Models, Typed Stores & Heavy Subsystems)**:
    - Typed query stores constructed over `*reconcilex.Kube`: `ExecStore`, `HotMountPodStore`, and `WarmPoolStore` (owning label/field selectors, live-vs-cached read intent, deletion-timestamp filtering, `IsControlledBy` checks, and WarmPool Pod/PVC atomic ownership transfer).
    - `RuntimePod` domain view owning runtime-Pod identity (`Key`), topology stamping/adoption, write-worktree parsing (with legacy fallback), user metadata sync, home/docker claim extraction, and init-failure diagnosis. Readiness checks call `pkg/k8s/conditions` directly rather than wrapping it.
    - `ConfigSnapshot` + `Resolver` producing an immutable per-target effective configuration snapshot from `managerconfig.Store`, eliminating `context.Context` smuggling of manager config and reconciled generation.
    - Four lifecycle-scoped workspace plan value objects (`RuntimePlan`, `HomeStorageState`, `EnvironmentBinding`, `MountAndSidecarPlan`) replacing the 58-field mutable `resolvedWorkspace`.
    - Extracted non-controller packages for Storage Archive (client, reactive `atomic.Pointer` hot-swap wrapper, pure state machine, unified 4-in-1 archive Job/Pod builder, embedded shell scripts) and workspace runtime planning (`RuntimeDefinition` planner reusing `managerconfig` glob matching, GPU/DRA planning, activation builder, terminal recovery planner).
  - **Layer 2 (Pluggable Feature Modules & `reconcilex` Reconcilers)**:
    - Narrow pluggable feature contract (`Enabled`, pure fail-fast `Plan`, `Reconcile`, `ApplyToPod`, `Cleanup`) for Docker, GPU/DRA, Storage Archive, DataPlane, Hot Mount, and Needy.
    - All five reconcilers (`WorkspaceWarmPool`, `WorkspaceExec`, `WorkspaceEnvironment`, `WorkspaceRetention` + `WorkspaceEnvironmentRetention`, `Workspace`) migrated onto `reconcilex.Runner` + `reconcilex.Scope` with lazy initialization so existing struct-literal test wiring remains compatible during incremental rollout.
  - **Layer 3 (Bootstrap Wiring)**: Manager bootstrap initializes `managerconfig.Store` first, constructs the reactive Storage Archive client from the merged store, fans out `SetOnUpdate` to both `Workspace` and `WorkspaceWarmPool` reconcilers, and conditionally registers optional controllers/watches based on effective manager configuration and cluster API availability.
- **Minimal `pkg/k8s/*` extensions & dependency hygiene**:
  - Add `Scope.RequeueAfter(d time.Duration)` (earliest non-zero duration wins, non-short-circuiting) and `ClockOrReal(clk)` to `reconcilex`.
  - Keep `admissionRetries` and `WorkspaceRetentionReconciler`'s `defer gate.Reopen` local rather than over-generalizing `reconcilex`.
  - Move pure StorageClass WFFC (`BindsOnFirstConsumer`) and PVC warning-event inspection (`FindProvisioningFailure`) to `pkg/k8s/volumeclaim`, and `IsPodTerminal` to `pkg/k8s/conditions`.
  - Standardize on Go 1.27 stdlib (`new(expr)`, `cmp.Or`, `errors.AsType[T]`, `slices`/`maps`, `testing/synctest` for pure timer tests) and explicit typed config merging; remove reflection-based `dario.cat/mergo` and single-site `github.com/sourcegraph/conc` from `go.mod`.
- **Single source of truth for defaults and precedence**:
  - Canonical default constants (DinD image, archive defaults) live solely in `managerconfig`.
  - `ConfigSnapshot` resolves base defaults and defaults rules before building the rollout `EvalContext`, then evaluates rollouts and `RuntimeDefinition` once.
  - Eliminate legacy `mergeDockerPlacement` and `runtimeDefPlanned` fallback branches; Storage Archive helper workloads consume the resolved `RuntimeDefinition` placement with `RuntimeClassName` cleared.
- **Incremental delivery in 7 independent slices (Slice 0 through Slice 6)**:
  - **Slice 0**: Standalone P0/P1 correctness hotfixes with regression tests before structural refactoring.
  - **Slice 1**: `pkg/k8s/*` extensions + `WorkspaceWarmPool` `reconcilex` migration + WarmPool reload fan-out.
  - **Slice 2**: Domain stores, `RuntimePod`, `ConfigSnapshot`, single-source `Store` wiring, and taste/dependency cleanup.
  - **Slice 3**: Extract Storage Archive and workspace runtime planning packages, breaking all six intra-package cycles.
  - **Slice 4**: Migrate `WorkspaceExec` and `WorkspaceRetention` reconcilers to `reconcilex`.
  - **Slice 5**: Migrate `WorkspaceEnvironment` reconciler to `reconcilex` (collapsing 12 manual status-update paths and 4 sequential status writes).
  - **Slice 6**: Two-step `WorkspaceReconciler` migration (6a: phase decomposition + 4-object plan + feature modules; 6b: `reconcilex.Runner` + `Scope` wiring).

## Testing Decisions

- **Primary testing seams (highest possible seams, reusing existing seams)**:
  1. **Reconciler boundary (`Reconciler.Reconcile(ctx, ctrl.Request)` with `k8stest` fake client + `managerconfig.NewStaticStore`)** — primary integration seam for all five reconcilers, asserting persisted Kubernetes API state (created/deleted Pods, PVCs, Jobs, Secrets, ResourceClaimTemplates, status conditions, `ObservedGeneration`, `RuntimePodName`, requeue durations, and zero side effects on planning rejection).
  2. **Pure planning & config resolution seam (`ConfigSnapshot.Resolve*`, `PlanRuntimeDefinition`, feature `Plan`, archive state transitions)** — unit-testable without fake clients to verify 4-layer config precedence, rollout ordering, capability matrices, and failure reasons.
  3. **Library primitive seam (`pkg/k8s/reconcilex`, `pkg/k8s/volumeclaim`, `pkg/k8s/conditions`)** — self-contained `-race` unit tests verifying `Scope.RequeueAfter` folding, `BindsOnFirstConsumer`, `FindProvisioningFailure`, and `IsPodTerminal`.
- **What makes a good test**:
  - Assert external behavior (persisted Kubernetes objects, status conditions, returned `ctrl.Result`, and emitted events/metrics), never private helper call counts or internal struct fields.
  - Every bug in Slice 0–5 must have a failing reproducing regression test written first with a `ROOT CAUSE:` header comment before the fix lands.
  - Follow `AGENTS.md` naming (`Test<UnitOrBehavior>` with sentence `t.Run` subtests) and run `make lint-fix` plus `go test -count=1 -race` across every touched package.
- **Prior art in the codebase**:
  - `internal/controllers/needy/` for `reconcilex.Runner`/`Scope` controller tests and `common.go` layout.
  - `pkg/k8s/reconcilex/` for `Runner`/`Scope`/`Kube` unit tests.
  - Existing `k8stest.NewFakeClientBuilder` suites in `internal/controllers/workspaces/`.

## Out of Scope

- Changing CRD schemas, API versions, or wire formats for `Workspace`, `Workspace Environment`, `WorkspaceExec`, `WorkspaceWarmPool`, or `RuntimeDefinition`.
- Implementing a dedicated `RuntimeDefinition` status-validation reconciler (tracked separately under `configs.rc.ayaka.io`).
- Refactoring `internal/controllers/repositories/`, `internal/controllers/configs/`, `internal/datad/`, or `envbuild/`.
- Replacing `controller-runtime` or introducing third-party DI or patch frameworks (`go.uber.org/fx`, `fluxcd/pkg/runtime/patch`, `cluster-api/util/patch`).
- Modifying `Workspace` lifecycle initializer container mount-isolation security policy (track as a separate security slice).

## Further Notes

- Detailed architectural diagrams, line-level bug reproductions, and post-refactor package/call graphs live in [2026-12-18-workspaces-controller-refactor-design.md](2026-12-18-workspaces-controller-refactor-design.md).
- Go dependency and stdlib verdicts live in [2026-12-18-workspaces-ecosystem-scouting-review.md](2026-12-18-workspaces-ecosystem-scouting-review.md).
