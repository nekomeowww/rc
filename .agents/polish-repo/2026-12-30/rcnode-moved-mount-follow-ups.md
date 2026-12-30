# Moved Hot Mounts: What the Post-Attach Check Does Not Cover

- **Date:** 2026-12-30
- **Commit / Permalink:** `polish/hot-mount`, fix `a37b8fcc`
- **Files / Lines:** `internal/rcnode/attach.go` (`verifyAttached`, `detachMount`), `pkg/safemount/tree_linux.go` (`Tree.Detach`)
- **Friction Type:** `hurried-impl`

## Observation
`a37b8fcc` closes the window between `MkdirAllBeneath` and `AttachTo`: a mount that followed a tenant rename is detached through its tree handle. Two gaps remain:
1. After the attach, rc-node finds its mounts only by path. A rename of an attached mount point fails with EBUSY in the namespaces where the mount is local, but under Kata the rename goes through virtiofsd, whose mount namespace may not see the mount as local. `detachMount` then finds nothing at the recorded path, and the carrier is released under a moved mount.
2. When `Tree.Detach` itself fails, the record is dropped (the `REVIEW:` in `verifyAttached`), because no record state can name a mount by anything but its path.

## Trigger Condition
When Kata Workspaces use hot mounts in production, or when a runtime evidence note shows a rename of an attached mount point succeeding.

## Candidate `alint` Rule / Refactor
Record the mount ID (`statx` `STATX_MNT_ID`, Linux 5.8) of each attachment and find it in mountinfo by ID instead of by path, both to detach and before a record is dropped. Then a failed handle detach can keep the record in a `Detached` state that still blocks carrier release.

> NOTICE: `internal/rcnode` was later split into `hotmount` (package `hotmountctrl`), `csiserver`, `nodestate`, and `hostmount`; the file names above refer to the layout before that split. See `internal/rcnode/hotmount/doc.go` for the current file map.
