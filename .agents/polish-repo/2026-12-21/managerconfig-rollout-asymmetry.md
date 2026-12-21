# ManagerConfig Rollout God-File & HomeVolumeMode Effective-Config Asymmetry

- **Date:** 2026-12-21
- **Commit / Permalink:** `58fe5ba6`
- **Files / Lines:** `internal/managerconfig/rollout.go#L193-L232`, `internal/managerconfig/rollout.go#L470-L525`, `internal/managerconfig/rollout.go#L628-L668`
- **Friction Type:** `hurried-impl`

## Observation
`rollout.go` (668 lines) mixes 6+ concerns (constants, bucket hashing, schema, OTel metrics, evaluation, reflection/tag validation, merging, and an unrelated exported `MatchesAnyGlob` helper).

### Verified Resolution: `HomeVolumeMode` Effective-Config Exclusion (Intentional)
Investigated `ResolveForWorkspaceWithDefaults`: evaluating `HomeVolumeMode` into a local `mode` variable without writing back to `effective.Defaults.Workspace.Storage.VolumeMode` is **intentional** per `docs/design/manager-configmap-rollouts-and-hardening-spec.md` (Section 4.3):
- `effective.Defaults` is hashed into `RuntimeConfigHash()` (`internal/managerconfig/types.go`), which drives `PodRuntimeConfigOutdated` / `Outdated=True` on running Workspaces.
- Home PVC `VolumeMode` is creation-bound and immutable on existing Bound PVCs (`planHomeVolume` honors `Existing`/`CloneFrom` constraints first), so mutating `effective` on `rollouts.homeVolumeMode` ramps would trigger false-positive `Outdated=True` churn on running Workspaces that recreating the Pod cannot resolve.
- The rolled-out decision is consumed via `ResolvedRollouts.HomeVolumeMode` -> `ResolvedHomeConfig.HomeVolumeMode()` (`internal/managerconfig/resolved.go`), applied to new Workspace PVCs (`ResolveRuntime`) and hashed directly into `WarmRuntimeHash` (`internal/objects/workspaces/v1alpha1/warmpool.go`) so idle WarmPool Pods still recycle.
- Documented with a `NOTICE:` comment in `internal/managerconfig/rollout.go` and locked in with contract tests in `internal/managerconfig/rollout_test.go` and `internal/controllers/workspaces/workspace/manager_config_test.go`.

## Trigger Condition
Next `polish-repo` pass on `internal/managerconfig` or before adding another rollout flag.

## Candidate `alint` Rule / Refactor
Split `rollout.go` into `rollout_spec.go` / `rollout_eval.go` / `rollout_validate.go`, and move `MatchesAnyGlob` to a shared matcher helper.
