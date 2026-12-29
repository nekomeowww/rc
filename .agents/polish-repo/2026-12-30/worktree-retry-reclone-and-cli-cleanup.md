# Worktree Retry Reclone & Pre-Existing CLI Duplication

- **Date:** 2026-12-30
- **Commit / Permalink:** `fix/worktree-retry-suspended-unmount-exec-flags` (PR #737)
- **Files / Lines:** `internal/controllers/repositories/worktree/checkout_job.go#L105-L235`, `internal/rcctl/client/repositories/worktree.go#L106-L200`, `internal/rcctl/commands/environments/cmd.go#L370-L446`
- **Friction Type:** `api-smell`

## Observation
1. **Controller-driven PVC `--reclone` split one state machine across `VolumePhase` and `CheckoutPhase`:** Reaching into `batchv1.Job` from `storage_volume.go` added ~150 LoC, introduced deadlock/cache-lag hazards, and overlapped with `reconcileStorageDeletion`'s irreversible admission fence. Dropping `--reclone` kept checkout retry single-phase and cut production diff size by 37%.
2. **`WorktreeClient.Wait` vs `waitForJobExecution`:** `internal/rcctl/client/repositories/worktree.go` duplicates the polling/log-streaming skeleton of `job_execution.go` because `WorktreeClient` must keep polling on non-terminal `Ready=False` reasons and pending retries.
3. **Pre-existing CLI flag tokenizer duplication:** `internal/rcctl/commands/environments/cmd.go` still uses a manual 75-line `DisableFlagParsing = true` arg loop instead of the two-stage `SetInterspersed(false)` pattern now used in `internal/rcctl/commands/executions/cmd.go`.

## Trigger Condition
- Revisit `--reclone` only if CSI clones still produce unrecoverable corrupt volumes in production after VolumeAttachment gating (#726) and `BackoffLimit: 3` retries (#737); if added later, keep Job teardown in `CheckoutPhase` and drive PVC replacement via a dedicated storage-phase state.
- Unify `environments/cmd.go` flag parsing into a shared `internal/rcctl/cli` helper the next time `rcctl env exec`/`edit` flags are modified.
- Unify `WorktreeClient.Wait` onto `waitForJobExecution` when extending `job_execution.go` with a custom `isTerminal` / `shouldWait` hook.

## Candidate `alint` Rule / Refactor
Existing permanent rules (`design/responsibility-boundaries`, `design/reuse-existing-implementations`, `k8s/convergent-reconcile`, `testing/tests-can-fail`) already detected every defect found in this pass; keep `.alint/` within its current rule budget without adding a new permanent rule.
