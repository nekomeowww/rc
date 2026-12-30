# Hot-Mount Code: Reading Friction from the Cold Audit

- **Date:** 2026-12-30
- **Commit / Permalink:** `polish/hot-mount`, refactor `f41574ae`
- **Files / Lines:** `internal/objects/workspaces/hot_mount.go`, `internal/objects/workspaces/workspace/hot_mount.go`, `internal/objects/workspaces/workspace/mounts.go`, `internal/rcnode/attach.go`, `internal/rcnode/csi.go`
- **Friction Type:** `jump-around`

## Observation
`f41574ae` named the kubelet volume paths once and tidied the wire constants. Left for a later pass, because each one moves code across files:
1. The manager path goes phase, then `workspace.SyncLinuxHotMounts` in `mounts.go`, then `HotMounter.Sync`, then `workspaceobj.PlanHotMounts`; two files are named `hot_mount.go`. `objects/workspaces/hot_mount.go` also holds `ReasonWorktreeInUse` and `WorktreeModes`, which are not about hot mounts, and the path overlap check exists three times.
2. `PlanHotMounts` is a 90-line body mixing detach state, collisions, carrier assignment, and severity ranking.
3. In rc-node, `pass` embeds `*controller`, so per-pass and shared locked state look the same; `attach.go` mixes the pass state machine with pure helpers; `isMountPoint`, `isSafeName`, `parseID`, and `isBusRole` live in `csi.go` but serve every file; `busVolume`, `publishBus`, and `publishedVolume` all describe a bus.
4. Outside this slice: `pkg/x86sim/client.go` `WaitHome` sends its timeout only on the child command line, with the caller's context (found by the incubating `design/client-side-deadline` rule).

## Trigger Condition
Next change that adds a hot-mount mode or a second carrier kind.

## Candidate `alint` Rule / Refactor
Move the hot-mount parts of `mounts.go` next to `HotMounter`, split `PlanHotMounts` into a carrier step and a condition step, and give `pass` a named `shared *controller` field instead of an embedding.

> NOTICE: `internal/rcnode` was later split into `hotmount` (package `hotmountctrl`), `csiserver`, `nodestate`, and `hostmount`; the file names above refer to the layout before that split. See `internal/rcnode/hotmount/doc.go` for the current file map.
