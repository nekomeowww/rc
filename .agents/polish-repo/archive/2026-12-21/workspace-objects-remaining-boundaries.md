# Workspace Objects Remaining Responsibility Boundaries (Creds Secret & Prefix Replay)

- **Date:** 2026-12-21
- **Commit / Permalink:** `58fe5ba6`
- **Files / Lines:** `internal/objects/workspaces/workspace/archive.go#L638`, `internal/objects/workspaces/workspace/environments.go#L163`, `internal/objects/workspaces/workspace/environments.go#L306`
- **Friction Type:** `api-smell`

## Observation
Before/after `alint` benchmarking on `v0.59.0` vs post-refactor `workspaces` confirmed `workspacectrl/{controller,suspend}.go` dropped from 13 to 0 warnings, while two pre-existing responsibility splits remain in `internal/objects/workspaces/workspace/`:
1. `archive.go:ensureCredsSecret` and `applyCredsExpiryAnnotation` own the write side of the archive credentials Secret wire format while `internal/storagearchive` owns the read side (`CredsExpiresAt`, `SecretHasSessionToken`, `SecretKey*`).
2. `environments.go` decides Prefix materialization (`Clone`/`Image`/`Replay`) inline in `resolvePrefixEnvironment` and builds replay `builder.Config` inline in `SyncEnvironmentConfigMap`, whereas the sibling pure planners (`ResolveHomeEnvironment`, `NewEnvironmentBuildConfigs`) live in `internal/objects/workspaces/v1alpha1`.

## Trigger Condition
Next `polish-repo` slice on `internal/objects/workspaces/` or `internal/storagearchive/`.

## Candidate `alint` Rule / Refactor
Move archive credentials Secret encoding onto `storagearchive.Credentials` (e.g. `ApplyToSecret`), and move Prefix materialization selection + replay `builder.Config` rendering into pure helpers under `internal/objects/workspaces/v1alpha1`.

## Resolution
- **Resolved:** 2026-12-21 on branch `refactor/objects-layout-drop-v1alpha1`.
  - Moved archive credentials Secret write-side encoding onto `storagearchive.Credentials.ApplyToSecret` in `internal/storagearchive/config.go` with unit tests in `internal/storagearchive/storagearchive_test.go`, simplifying `internal/objects/workspaces/workspace/archive.go` and removing `applyCredsExpiryAnnotation`.
  - Moved Prefix materialization selection (`ResolvePrefixMaterialization`) and replay `builder.Config` rendering (`NewEnvironmentReplayConfig`) into `internal/objects/workspaces/` with unit tests in `internal/objects/workspaces/environment_build_test.go`, simplifying `internal/objects/workspaces/workspace/environments.go`.
