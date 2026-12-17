# Workspaces Controller Refactor & `reconcilex` Go 1.27 Polish — RSI Journal

- **Date**: 2026-12-18
- **Branch**: `refactor/workspaces-reconcilex` (based on `origin/main` `ab7af9f9`)
- **Docs**: `docs/ai/references/workspaces/` (`spec`, `design`, `ecosystem-scouting-review`, `api-and-reconcilex-primitives-design`)

## What Changed

1. **Bug Hardening (Slice 0 + Codex Review)**:
   - Fixed 11 verified P0/P1/P2 audit bugs (WarmPool `RuntimePodName` clobber on `reasonStarting`, `EnvDefaults` Block deadlock, `completeArchiveRestoreJob` checkpoint ordering, archive wake Worktree/Repository lock thrashing, `WorkspaceEnvironment` commit `capturedImage` recovery, WarmPool ephemeral Docker PVC leak, `effectiveArchivePlacement` honoring `RuntimeDefinition.Placement`, `cleanupWorkspaceArchive` S3 prefix race, `EditorIdleTimeout` starving builds/GC, hot-mount admission backoff, Docker PVC `VolumeMode` reuse + archive failure metadata preservation).
   - Fixed 3 >63-char K8s Job-naming bugs (`repositoryBootstrapJobName`, `storagearchive.PushJobName`, `storagearchive.RestoreJobName`) with collision-resistant `k8sutils.FormatDNS1123LabelWithHash` (hashing whenever normalization changes the input or exceeds 63 chars).
   - Addressed all 4 `codex review` catches (kept persistent `spec.docker.volume` PVCs off the ephemeral-docker label, hashed sanitized short Job names, enabled `WithRunnerOptimisticLock` on `WorkspaceExecReconciler`, aligned `workspacemodel` Docker volume name with `rcplatform.DockerDataVolumeName`).
2. **`pkg/k8s/*` Operator Framework Evolution (Go 1.27)**:
   - `pkg/k8s/reconcilex`: Go 1.27 generic methods on `*Kube` (`GetOne`, `GetCachedOne`, `ListMany`, `ListCachedMany`, `DeleteOne`, `EnsureOne`, `EnsureOwnedBy`, `AdoptInto`, `AwaitDeletedOne`) and `*Scope[T]` (`EnsureOwnedOne`, `Adopt`, `RequeueAfter`, `RequeueUntil`, `Clock`, `Now`), plus `ClockOrReal`, `WithClock`, `ConditionError` + `WithOnConditionError`, `FieldIndex[T]` + `EnqueueMapper`, `RegisterIf`, `HasGVK`.
   - `pkg/k8s/podspec`: Hierarchical scoped-callback + immutable template-inheritance (`NewPod`/`Extend`/`OverrideContainer`, `NewJob`/`Extend`/`PodFrom`/`MustBuild`) declarative Mount/Pod builder with `Audit`, proven live on `internal/storagearchive/pod.go`.
   - `pkg/k8s/conditions`: `IsPodTerminal`, `Remove`, `Sync`.
   - `pkg/k8s/volumeclaim`: `EnsureSize`, `ObserveResize`, `AllowsExpansion`, Go 1.26 `errors.AsType`.
3. **Ecosystem & Architecture Cleanup**:
   - Removed `dario.cat/mergo` (replaced with explicit typed merge + `cmp.Or`) and `github.com/sourcegraph/conc` from `go.mod`, enforced permanently via `.golangci.yml` `depguard`.
   - Extracted `internal/storagearchive/` (~1,500 LOC) and `internal/workspacemodel/` (`RuntimePodStore`, `ExecStore`, `HotMountPodStore`, `WarmPoolStore`).
   - Migrated all 5 reconcilers in `internal/controllers/workspaces/` onto `reconcilex.Runner`, decomposed `(*WorkspaceReconciler).Reconcile` from 694 lines / 130 branches to a 3-line wrapper + 53-line phase orchestrator, removed both `context.Context` smuggling keys, dropped redundant `workspace_` filename prefixes on 17 files, and fixed `Makefile` `arch-metrics`.
4. **Calibrated `.alint/` Rules (100% Precision / 100% Recall on Fixtures)**:
   - Added `k8s/checkpoint-before-destructive-cleanup`, `design/no-context-business-smuggling`, `k8s/respect-existing-resource-immutability`, and tightened `design/idiomatic-go-taste` (throwaway sibling reconciler instantiation + premature micro-helper fragmentation).

## Deferred Follow-Up Candidates

- **Adopt `pkg/k8s/podspec` across remaining builders**: `internal/runtime/platform/pods.go` (fixes pre-existing initializer secret-mount exposure), `internal/runtime/platform/build_pod.go`, `internal/controllers/workspaces/hot_mount.go`, `internal/controllers/repositories/`, and `internal/needypod/`.
- **Extract `internal/workspaceruntime/`** (RuntimeDefinition planner + GPU/DRA planner) and **pure StorageArchive FSM** (`(ArchiveState, Observation) -> (NextStatus, []Effect)`).
- **Replace `github.com/google/uuid` with Go 1.27 stdlib `import "uuid"`** across the repository in a dedicated cleanup PR.
- **Horizontally extensible driver/provider registries**: Credential drivers (currently switched in 3 controllers), Prefix environment materializers, and `WorkspaceExec` target adapters.
- **Split `resolvedWorkspace` (58 fields)** into 4 lifecycle-scoped structs (`RuntimePlan`, `HomeStorageState`, `EnvironmentBinding`, `MountAndSidecarPlan`) and pluggable `features.Feature` modules once `WorkspaceReconciler` phase decomposition has soaked.
