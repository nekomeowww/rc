# Workspace controller refactor with layered domain models, optional features and a `reconcilex` pipeline

> **Historical proposal.** The [Workspace reconciliation specification](2026-12-19-workspace-reconcile-spec.md) revises the main Workspace path's value objects, feature orchestration and status checkpoints. [ADR 0015](../../../adr/0015-controller-responsibilities.md) records the accepted controller boundaries. The original rationale and proposed work follow.

## Problem

At the time of this proposal, the Workspace control plane occupied a single package of more than 40,000 lines. It grouped five reconciliation responsibilities together, counting Workspace and Workspace Environment retention as one group. The other four were Workspace, Workspace Environment, WorkspaceExec and WorkspaceWarmPool. They shared a namespace with Kubernetes query code, layered configuration merging and nine optional capabilities across Docker DinD, GPU/DRA, Storage Archive, WarmPool, DataPlane, LXCFS, Hot Mount, Needy Executor and Pod-level Resources.

Unrelated operations shared a mutable 58-field object. Runtime configuration and the observed generation traveled implicitly through `context.Context`. Several subsystems implemented their own defaulting and scheduling precedence rules and bypassed existing `reconcilex` and `pkg/k8s` primitives. The original audit identified six implicit dependency cycles and 11 correctness defects. Examples included duplicate runtime Pods competing for an adopted Home PVC, Environments stuck at `VolumeClaimSpecChanged` with a default of `Block`, repeated lock acquisition during archive restore, leaked WarmPool Docker PVCs on suspension and a captured system image lost during Environment Commit recovery.

Optional features lacked consistent startup gates and validation before writes. Reloading manager configuration did not wake WarmPool reconciliation. Workspace Environment and WorkspaceExec ignored the updated configuration. The Storage Archive client read environment variables before the ConfigMap had loaded.

## Proposed solution

Use four layers with acyclic dependencies and explicit ownership.

1. **Shared Kubernetes primitives.** Extend `reconcilex` with a nonblocking `Scope.RequeueAfter` that keeps the earliest deadline and a default clock helper. Put pure PVC binding, failure and expansion helpers in `volumeclaim` and terminal Pod checks in `conditions`. Remove one-line forwarding wrappers.
2. **Domain models and typed stores.** Use `*reconcilex.Kube` for typed queries. Centralize metadata conventions, live versus cached reads and ownership rules in stores and models. Replace the 58-field object with four lifecycle values covering runtime, Home storage, Environment bindings, and mounts and sidecars.
3. **Feature selection and configuration.** Make `managerconfig.Store` the configuration source for all five groups. Build and replace the Storage Archive client from merged configuration. Notify Workspace and WorkspaceWarmPool on reload. Register optional controllers and watches at startup. Run pure feature planning before creating Kubernetes resources.
4. **Subsystem extraction and migration.** Move Storage Archive and runtime planning out of the controller package. Migrate the five groups incrementally to `reconcilex.Runner` and `reconcilex.Scope` and address the 11 identified defects.

## User stories

### Cluster operators

1. A Workspace that claims a WarmPool Pod keeps that runtime's identity through `Starting` so a second Pod cannot compete for the same Home PVC.
2. A Workspace Environment reconciles with a manager default volume mode of `Block` without getting stuck at `VolumeClaimSpecChanged`.
3. Restore persists `Active` and waits for the restore Job's Pods to terminate before starting a runtime. A crash or suspension cannot repeat the restore, delete the restored Home or cause block volume contention.
4. Archive hold cleanup and restore finish before acquiring Worktree and Repository locks so waking an archived Workspace avoids acquiring and releasing locks every two seconds.
5. Environment Commit recovery retains the captured Runner Image reference across transient status conflicts so system changes remain available.
6. Track a temporary Docker PVC adopted from a WarmPool independently of `Status.RuntimePodName`. Reuse it on warm resume and clean it up when the suspension or archive policy requires deletion.
7. Archive hold Pods, push Jobs and restore Jobs inherit the resolved `RuntimeDefinition` placement without forcing a sandbox RuntimeClass. This lets them reach local Home volumes on tainted or designated nodes.
8. Workspace deletion waits for archive Jobs and hold Pods to terminate before removing the S3 prefix, preventing in-flight uploads from leaving orphaned objects.
9. An Environment waiting for the editor idle deadline continues EnvSpec builds, storage expansion and revision collection.
10. Hot mount helpers honor the recorded exponential backoff after admission refusal so policy or quota failures cannot cause a tight retry loop.
11. Reused ephemeral or adopted Docker PVCs use their actual `VolumeMode`. Reloaded defaults cannot introduce a `VolumeDevices` versus `VolumeMounts` mismatch.
12. A failed archive push or invalid configuration preserves the last valid `SnapshotID` and `ArchivedAt` so the previous snapshot remains recoverable.
13. Archive credentials and endpoints from the manager ConfigMap take effect at startup and on reload without duplicate environment variables.
14. ConfigMap reload queues both Workspace and WorkspaceWarmPool so pool capacity follows changes to defaults and rollout rules.
15. Workspace Environment and WorkspaceExec read Runner Image, `rc-kube` and environment tool images from the live manager configuration store. Image rollouts reach all Workspace controllers without restarting the manager.
16. Merge base defaults and default rules first. Evaluate rollout rules using the resulting RuntimeClass and feature settings so rollouts see effective values.
17. CLI flags and manager configuration share authoritative defaults for the Docker DinD image and archive settings so configuration sources produce consistent behavior.
18. Use `POD_NAMESPACE` as the base default for the needy controller namespace. An explicit ConfigMap value takes precedence.
19. Register optional controllers such as needy and optional watches such as DRA `ResourceClaimTemplate` only when the relevant configuration and cluster APIs permit them. Minimal clusters avoid unnecessary watches and log noise.
20. Reject disabled or misconfigured optional features during planning with a clear permanent failure condition and no PVC or Pod creation. Examples include DataPlane without a gateway SPIFFE ID and Storage Archive without a configured client.
21. Express hot mount compatibility through `RuntimeDefinition` capabilities and compare Pod-level resources during WarmPool matching so incompatible runtimes and candidates are rejected.
22. Skip the steady-state helper Pod list for Linux Workspaces with no configured hot mounts and no active helpers to reduce API server load.

### Maintainers

23. Run all five groups on `reconcilex.Runner` and `reconcilex.Scope`. Use deferred status diffs to reduce redundant `Status().Update` calls, including four consecutive writes during Environment binding, to at most one patch per pass.
24. Let `Scope.RequeueAfter` schedule retention deadlines, idle timeouts and build retries without stopping later work. Keep the earliest requested delay without hand-written deferred merging.
25. Centralize repeated queries for WorkspaceExec by target or Pod, hot mount helpers and cleanup Pods, and available or claimed WarmPool Pods in typed stores backed by `*reconcilex.Kube`. Define selectors, ownership checks and read consistency once.
26. Give `RuntimePod` responsibility for runtime labels, annotations, topology markers, writable Worktree declarations and user metadata synchronization. Keep legacy parsing and annotation keys together.
27. Replace the mutable 58-field object with `RuntimePlan`, `HomeStorageState`, `EnvironmentBinding` and `MountAndSidecarPlan`. Pass `ConfigSnapshot` explicitly so each stage exposes its inputs, outputs and invariants without hidden context values.
28. Put PVC binding and failure checks in `pkg/k8s/volumeclaim` and terminal Pod checks in `pkg/k8s/conditions` so callers need neither temporary Workspace reconcilers nor forwarding wrappers.
29. Extract Storage Archive and runtime planning into independent packages with acyclic dependencies so the controller package can focus on coordination.
30. Follow repository Go conventions. Check `if err != nil` before classifying an error, return `nil, err` when constructing a multi-field value fails, remove positional booleans and temporary parameter bags, and eliminate the `runtimeDefPlanned` fallback. Keep `golangci-lint` and `alint` clean without new exemptions.

## Implementation decisions

### Dependency layers

**Layer 0 — Kubernetes primitives and shared configuration.** Keep the existing `pkg/k8s/*` packages, shared Workspace settings and constants for Docker, GPU resource names, Storage Archive, labels, reasons, index keys and timeouts, plus admission rejection and backoff types. This layer imports no controller packages.

**Layer 1 — Domain models, typed stores and subsystems.**

- Build `ExecStore`, `HotMountPodStore` and `WarmPoolStore` on `*reconcilex.Kube`. Centralize label and field selectors, live and cached reads, deletion timestamp filtering, `IsControlledBy` checks and the proposed atomic ownership transfer for WarmPool Pods and PVCs.
- Use a `RuntimePod` view for identity (`Key`), topology markers and claims, writable Worktree parsing with legacy fallback, user metadata synchronization, Home and Docker PVC extraction, and initialization failure diagnostics. Call `pkg/k8s/conditions` directly for readiness.
- Use `ConfigSnapshot` and `Resolver` with `managerconfig.Store` to produce immutable effective configuration per target. Keep manager configuration and the observed generation out of `context.Context`.
- Use the four planning values in story 27 in place of the mutable `resolvedWorkspace`.
- Extract Storage Archive into a package containing the client, an `atomic.Pointer` wrapper for live replacement, a pure state machine, one builder for four Job and Pod variants, and embedded shell scripts. Extract Workspace runtime planning into a package containing a `RuntimeDefinition` planner that reuses `managerconfig` glob matching, GPU/DRA planning, activation construction and terminal recovery planning.

**Layer 2 — Optional features and reconcilers.** Define a small feature contract with `Enabled`, pure fail-fast `Plan`, `Reconcile`, `ApplyToPod` and `Cleanup` for Docker, GPU/DRA, Storage Archive, DataPlane, Hot Mount and Needy. Migrate WorkspaceWarmPool, WorkspaceExec, WorkspaceEnvironment, both retention controllers and Workspace to `reconcilex.Runner` and `reconcilex.Scope`. Allow lazy initialization so tests can still construct reconcilers with struct literals during migration.

**Layer 3 — Manager startup.** Initialize `managerconfig.Store` first. Build the reloadable Storage Archive client from merged settings. Send `SetOnUpdate` notifications to Workspace and WorkspaceWarmPool. Register optional controllers and watches according to effective manager settings and available cluster APIs.

### Shared packages and dependencies

- Add `Scope.RequeueAfter(d time.Duration)` and `ClockOrReal(clk)` to `reconcilex`. Keep the earliest nonzero delay and continue processing.
- Keep `admissionRetries` and `WorkspaceRetentionReconciler`'s `defer gate.Reopen` in the domain that owns them.
- Move the StorageClass check `BindsOnFirstConsumer` and PVC warning event lookup `FindProvisioningFailure` to `pkg/k8s/volumeclaim`. Move `IsPodTerminal` to `pkg/k8s/conditions`.
- Prefer Go 1.27 facilities including `new(expr)`, `cmp.Or`, `errors.AsType[T]`, `slices`, `maps` and `testing/synctest` for timer-only tests. Merge typed configuration explicitly. Remove reflection-based `dario.cat/mergo` and the single-use dependency `github.com/sourcegraph/conc` from `go.mod`.

### Defaults and precedence

- Define the authoritative DinD image and archive defaults only in `managerconfig`.
- Resolve base defaults and default rules in `ConfigSnapshot`, construct the rollout `EvalContext`, then evaluate rollouts and `RuntimeDefinition` once.
- Remove `mergeDockerPlacement` and the `runtimeDefPlanned` fallback. Reuse resolved placement for archive helpers and clear `RuntimeClassName`.

### Delivery sequence

| Slice | Independently reviewable change |
| --- | --- |
| 0 | Fix P0 and P1 correctness defects with regression tests before structural changes. |
| 1 | Extend `pkg/k8s/*`, migrate WorkspaceWarmPool to `reconcilex` and send it configuration reload events. |
| 2 | Introduce domain stores, `RuntimePod`, `ConfigSnapshot` and a single configured store. Clean up style and dependencies. |
| 3 | Extract Storage Archive and runtime planning packages to break all six internal dependency cycles. |
| 4 | Migrate WorkspaceExec and WorkspaceRetention to `reconcilex`. |
| 5 | Migrate WorkspaceEnvironment to `reconcilex`. Consolidate 12 manual status paths and a sequence of four writes into one flush. |
| 6 | First separate the Workspace stages, four planning values and feature modules. Then connect the reconciler to `reconcilex.Runner` and `Scope`. |

## Testing decisions

### Test boundaries

1. Drive `Reconciler.Reconcile(ctx, ctrl.Request)` with a `k8stest` fake client and `managerconfig.NewStaticStore` for all five groups. Verify persisted Pods, PVCs, Jobs, Secrets, ResourceClaimTemplates, conditions, `ObservedGeneration`, `RuntimePodName`, requeue delays and the absence of side effects on planning rejection.
2. Test `ConfigSnapshot.Resolve*`, `PlanRuntimeDefinition`, feature `Plan` and archive transitions without a fake client. Cover four-layer configuration precedence, rollout evaluation order, capabilities and failure reasons.
3. Run self-contained tests with `-race` in `pkg/k8s/reconcilex`, `pkg/k8s/volumeclaim` and `pkg/k8s/conditions`. Check delay selection, `BindsOnFirstConsumer`, `FindProvisioningFailure` and `IsPodTerminal`.

### Test quality

- Assert observable behavior through persisted Kubernetes objects, conditions, returned `ctrl.Result`, events and metrics. Avoid assertions on private function call counts or internal struct fields.
- For every defect in slices 0–5, first reproduce the failure with a regression test and a `ROOT CAUSE:` comment.
- Follow the `AGENTS.md` convention of `Test<UnitOrBehavior>` with short `t.Run` cases. Run `make lint-fix` and `go test -count=1 -race` for affected packages.

### Existing examples

- `internal/controllers/needy/` shows controller tests using `reconcilex.Runner` and `Scope` and the `common.go` layout.
- `pkg/k8s/reconcilex/` contains unit tests for `Runner`, `Scope` and `Kube`.
- `internal/controllers/workspaces/` contains suites built with `k8stest.NewFakeClientBuilder`.

## Out of scope

- Changes to CRD schemas, API versions or wire formats for Workspace, Workspace Environment, WorkspaceExec, WorkspaceWarmPool or RuntimeDefinition.
- A separate RuntimeDefinition status validation reconciler, tracked under `configs.rc.ayaka.io`.
- Refactors of `internal/controllers/repositories/`, `internal/controllers/configs/`, `internal/datad/` or `envbuild/`.
- Replacing `controller-runtime` or introducing third-party dependency injection or patch frameworks such as `go.uber.org/fx`, `fluxcd/pkg/runtime/patch` or `cluster-api/util/patch`.
- Changes to mount isolation for Workspace lifecycle init containers, tracked separately as security work.

## Further reading

- [Controller architecture and migration](2026-12-18-workspaces-controller-refactor-design.md) includes architecture diagrams, defect locations and the proposed package and call graphs.
- [Go ecosystem review](2026-12-18-workspaces-ecosystem-scouting-review.md) covers dependency and standard library choices.
