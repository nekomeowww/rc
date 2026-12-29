# StorageArchive Builder Construct-Then-Override & God-File Split

- **Date:** 2026-12-21
- **Commit / Permalink:** `58fe5ba6`
- **Files / Lines:** `internal/storagearchive/pod.go#L412-L919`, `internal/storagearchive/config.go#L43-L737`
- **Friction Type:** `jump-around`

## Observation
`pod.go` (919 lines) uses a construct-then-override pattern: `baseArchivePod` sets `RestartPolicyOnFailure` and `archiveTolerations` that `BuildHoldPod`/`BuildRestoreJob` immediately undo, and `kopiaArchiveJob`/`blockArchiveJob` hardcode push container names that restore builders rename via `OverrideContainer`. `archiveOverride` extraction is copy-pasted 5 times, and `homeBlockVolume` sidecar wiring is duplicated across push and restore builders. `config.go` (737 lines) bundles 5 unrelated concerns (pod constants, env loading, target URLs, restore plan, 18 K8s namers/predicates).

## Trigger Condition
Next `polish-repo` pass touching `internal/storagearchive` or before adding a third archive format/restore mode.

## Candidate `alint` Rule / Refactor
Split `config.go` by responsibility (`config.go`, `target.go`, `names.go`); pass role/container-name/tolerations explicitly into a shared job builder instead of mutating push specs into restore specs.
