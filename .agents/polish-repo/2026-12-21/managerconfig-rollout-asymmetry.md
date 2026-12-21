# ManagerConfig Rollout God-File & HomeVolumeMode Effective-Config Asymmetry

- **Date:** 2026-12-21
- **Commit / Permalink:** `58fe5ba6`
- **Files / Lines:** `internal/managerconfig/rollout.go#L193-L232`, `internal/managerconfig/rollout.go#L470-L513`, `internal/managerconfig/rollout.go#L628-L657`
- **Friction Type:** `hurried-impl`

## Observation
`rollout.go` (657 lines) mixes 6+ concerns (constants, bucket hashing, schema, OTel metrics, evaluation, reflection/tag validation, merging, and an unrelated exported `MatchesAnyGlob` helper). In `ResolveForWorkspaceWithDefaults`, 11 flags mutate `effective` so per-Workspace `RuntimeConfigHash` reflects rollout outputs, whereas `HomeVolumeMode` writes to a throwaway local `mode` without updating `effective` or documenting why.

## Trigger Condition
Next `polish-repo` pass on `internal/managerconfig` or before adding another rollout flag.

## Candidate `alint` Rule / Refactor
Verify whether `HomeVolumeMode` should write back to `effective` (or document why excluded from `RuntimeConfigHash`), split `rollout.go` into `rollout_spec.go` / `rollout_eval.go` / `rollout_validate.go`, and move `MatchesAnyGlob` to a shared matcher helper.
