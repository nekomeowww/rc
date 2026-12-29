# Storage Archive Cross-Package & Schema Follow-ups

- **Date:** 2026-12-29
- **Commit / Permalink:** `polish/auto-2026-12-29` (base `bdc03b91`)
- **Files / Lines:** `internal/objects/workspaces/archive/config.go#L95-L102`, `internal/objects/workspaces/archive/names.go#L115-L145`, `internal/objects/workspaces/archive/target.go#L45-L80`, `internal/objects/workspaces/archive/s3archive/s3archive.go#L82-L98`, `internal/controllers/workspaces/workspace/runtime_pod.go#L285-L290`
- **Friction Type:** `api-smell`

## Observation
After splitting `internal/objects/workspaces/archive` and tightening its local boundaries, five cross-package or schema-coupled items remain deferred to avoid breaking sibling packages or codegen contracts in one pass:
1. **Cross-package Karpenter keys**: `archive.KarpenterDoNotDisruptKey` is duplicated as raw literals in `internal/objects/workspaces/needy/specs.go`.
2. **Generic Batch Job predicates**: `archive.JobSucceeded`/`JobFailed` overlap with `internal/objects/repositories/oneshot_job.go` (`TerminalJobOutcome`/`JobFinished`) with slightly different `Status.Succeeded` semantics.
3. **S3 endpoint & per-call region handling**: `pkg/aws/s3_archive.go` still runs its own `strings.HasPrefix` endpoint normalization and `s3archive.Client.MintScopedCredentials` drops its `region` argument.
4. **Untyped format/restore-mode config strings**: `Config.Format` and `Config.RestoreMode` stay `string` because `cmd/rc-manager/generate.go` (`cfvalgen`) projects them from `internal/managerconfig`.
5. **Post-build Pod mutation**: `runtime_pod.go` still calls `archiveobj.InjectRestoreInitContainer` after `BuildRuntimePod` instead of passing `RestorePlan` into `BuildRuntimePod`.

## Trigger Condition
Next `polish-repo` or `house-keeping` pass touching `pkg/aws`, `pkg/k8s/*`, `internal/managerconfig`, or `internal/objects/workspaces/needy`.

## Candidate `alint` Rule / Refactor
- Lift Karpenter annotation/taint constants into a shared `pkg/k8s/` home and Job terminal-state predicates into `pkg/k8s/conditions` (or `pkg/k8s/job`).
- Share `net/url` endpoint normalization between `archive.Target` and `pkg/aws/s3_archive.go`, and propagate per-call `region` (or drop the unused parameter from `archive.Client`).
- Convert `ArchiveFormat` and `ArchiveRestoreMode` to typed enums in `internal/managerconfig` and regenerate `cfval`.
