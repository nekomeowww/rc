# rc-node Hardening Candidates Found in the Cold Audit

- **Date:** 2026-12-30
- **Commit / Permalink:** `polish/hot-mount` (base `61c3ef8f`)
- **Files / Lines:** `pkg/safemount/holders_linux.go` (`linkOnDevice`, `ignoreGone`), `internal/rcnode/attach.go` (`openUserNamespace`), `internal/rcnode/source.go` (`boundVolume`), `internal/rcnode/csi.go` (`NodeUnpublishVolume`, `loadVolume`), `internal/rcnode/attach.go` (`sync`, the Worktree root loop)
- **Friction Type:** `hurried-impl`

## Observation
None of these is a confirmed bug; each needs evidence or an owner decision:
1. `FindHolders` calls `stat` on every `/proc/<pid>/fd/*` under the bus lock. An fd on a hung FUSE or NFS mount blocks the scan and with it every pass and CSI call. `ignoreGone` also treats EACCES and EPERM as "no holder", so an LSM denial reports a busy device as free.
2. `openUserNamespace` opens `/proc/<pid>/ns/user` by a PID from CRI. If the container exits and the PID is reused, the idmap uses another process's user namespace. A pidfd (`pidfd_open`, then `/proc/self/fdinfo` or `setns` checks) would pin the process.
3. `boundVolume` trusts `claim.Spec.VolumeName` without checking that the PersistentVolume's `claimRef` names the claim by UID. Today a running carrier implies the claim was bound, so this is defense in depth only.
4. `NodeUnpublishVolume` returns Internal forever when the volume record is invalid, and leaves `buses/<pod-uid>/<role>` behind when the record is missing.
5. A Worktree root stays attached, with stale `Users`, when the visible mount that uses it fails after a SubPath change.

## Trigger Condition
Next `house-keeping` pass over `internal/rcnode`, or before hot mounts leave their opt-in state.

## Candidate `alint` Rule / Refactor
Item 1: run the holder scan outside the bus lock with a per-process time budget. Item 3: check `pv.Spec.ClaimRef.UID == claim.UID` and `claim.Status.Phase == Bound` in `boundVolume`. Items 2, 4, 5 need tests in `attach_test.go` and `csi_test.go` first.

> NOTICE: `internal/rcnode` was later split into `hotmount` (package `hotmountctrl`), `csiserver`, `nodestate`, and `hostmount`; the file names above refer to the layout before that split. See `internal/rcnode/hotmount/doc.go` for the current file map.
