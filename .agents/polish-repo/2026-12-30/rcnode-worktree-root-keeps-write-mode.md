# A Writable Worktree Root Stays Writable After Its Mounts Turn Read-Only

- **Date:** 2026-12-30
- **Commit / Permalink:** `polish/hot-mount` (base `61c3ef8f`)
- **Files / Lines:** `internal/rcnode/attach.go` (`wantedAttachments`, the NOTICE on the shared root mode; `sameIdentity`)
- **Friction Type:** `api-smell`

## Observation
`sameIdentity` ignores `ReadOnly` for a `RoleRoots` attachment, and the NOTICE says an attached root keeps its mode until it is detached. When every mount that uses a Worktree root changes from read-write to read-only, the visible mount is remounted read-only, but the root at `/mnt/rc/worktrees/<worktree>` stays writable. The manager admits Worktree writers by the spec mode, so a second Workspace can be admitted as the writer while this one can still write through the root. The reverse direction (a read-only root kept for a new writable user) only loses function and is safe.

Not fixed in this pass: the NOTICE records a deliberate choice, and remounting the root disrupts the processes that use it. It needs an owner decision.

## Trigger Condition
Before the hot-mount feature is enabled by default, or when Worktree write admission starts trusting rc-node's mount conditions.

## Candidate `alint` Rule / Refactor
Treat "attached read-write, wanted read-only" as a different identity for roots (detach, report Busy while held, then attach read-only), and keep "attached read-only, wanted read-write" as the same identity. Add a test in `attach_test.go` for both directions.

## Resolution
Fixed on `feat/hot-mount-node-plugin`: `sameIdentity` no longer lets a writable root serve a read-only want, so the root is detached (Busy while held) and attached again read-only. A read-only root kept for a writable want is unchanged. Tests: the two Worktree root subtests of `TestPassSync` in `internal/rcnode/attach_test.go`.

> NOTICE: `internal/rcnode` was later split into `hotmount` (package `hotmountctrl`), `csiserver`, `nodestate`, and `hostmount`; the file names above refer to the layout before that split. See `internal/rcnode/hotmount/doc.go` for the current file map.
