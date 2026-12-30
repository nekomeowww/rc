# Manager-Side Hot-Mount Planning Questions

- **Date:** 2026-12-30
- **Commit / Permalink:** `polish/hot-mount` (base `61c3ef8f`)
- **Files / Lines:** `internal/objects/workspaces/workspace/hot_mount.go` (`dedicatedClaims`, `Sync`, `syncCarriers`, `createCarrier`), `internal/objects/workspaces/workspace/mounts.go` (`SyncLinuxHotMounts`, `ReleaseOldWorktreeMounts`)
- **Friction Type:** `api-smell`

## Observation
The cold audit found no clear bug, but four sequences need an owner decision:
1. `dedicatedClaims` reads the PVC from the cache and treats a claim it cannot see as shared. If a ReadWriteOncePod claim first lands in a shared carrier and the next pass plans a dedicated carrier for it, the dedicated carrier stays Pending (the claim is in use) and `syncCarriers` never deletes the old carrier, because it waits for every planned carrier to run.
2. Any `syncCarriers` error (an admission retry, a missing image) returns before `applyDesiredMounts`, so a removed mount is not marked `Detach` until an unrelated new carrier is admitted.
3. `Sync` returns nil without reading the annotation or carriers when the runtime Pod is nil, terminating, or unscheduled; only the `runtimeReady` phase gate keeps `ReleaseOldWorktreeMounts` from releasing holders then.
4. One admission retry key covers every carrier of a Workspace generation, so one rejected carrier delays the others.

## Trigger Condition
When ReadWriteOncePod Worktree claims are supported, or when the Mounts phase loses its `runtimeReady` need.

## Candidate `alint` Rule / Refactor
Item 1: a claim whose access modes are unknown waits instead of being planned as shared. Item 2: apply detaches before carrier creation errors return. Item 3: give `Sync` an explicit "nothing observed" result that the release step must check. Item 4: key admission retries by carrier name.

## Resolution
Item 2 is fixed on `feat/hot-mount-node-plugin`: `Sync` writes the desired annotation before it returns a carrier error, so a removed mount detaches while a new carrier cannot be created. Test: "detaches a removed mount while a new carrier cannot be created" in `internal/objects/workspaces/workspace/hot_mount_test.go`. Items 1, 3, and 4 stay open.
