# ManagerConfig Rollout Decomposition & WarmPool Block Home Support

- **Date:** 2026-12-15
- **Commit / Permalink:** `feat/workspace-defaults-and-rcctl-flags` (PR #436)
- **Files / Lines:** `internal/managerconfig/rollout.go#L659-L867`, `internal/controllers/workspaces/warmpool_controller.go#L308-L430`, `internal/rcctl/commands/workspaces/cmd.go#L118-L295`
- **Friction Type:** `repeated-pattern` | `jump-around`

## Observation
1. `internal/managerconfig/rollout.go` still packs bucketing, OTel metrics, per-flag validation, cloning, and merging into ~800 lines with 4 nearly identical enum validators (`validateDockerVolumeModeValue`, `validateArchiveRestoreModeValue`, `validateArchiveFormatValue`, `validateVolumeModeValue`).
2. `WorkspaceWarmPoolReconciler` provisions a `Block` Home PVC when `spec.storage.volumeMode: Block` is set, but does not yet wire the in-guest `block-mount` sidecar onto warm Pods (leaving `/home/agent` on `virtiofs` under Kata until wired).
3. `internal/rcctl/commands/workspaces/cmd.go` keeps a 170-line inline `RunE` closure behind `//nolint:gocyclo` instead of extracting option validation and Workspace construction helpers like sibling subcommands.

## Trigger Condition
Next post-sprint `/house-keeping` pass or when adding another `WorkspaceWarmPool` storage feature or `ManagerConfig` rollout flag.

## Candidate `alint` Rule / Refactor
- Collapse the 4 enum validators in `internal/managerconfig/rollout.go` into a single `validateEnumValue(allowed ...string)` helper and split `rollout.go` into `rollout_eval.go` + `rollout_validate.go`.
- Wire `block-mount` onto `WorkspaceWarmPoolReconciler` warm Pods when `storage.volumeMode == Block`.
- Existing `.alint/design/reuse-existing-implementations`, `.alint/design/typed-enums`, and `.alint/design/readable-flow` already cover these patterns within the 11-rule repo budget (no new permanent rule needed).
