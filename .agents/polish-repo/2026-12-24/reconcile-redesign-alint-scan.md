# alint scan of the reconcile redesign

- **Date:** 2026-12-24
- **Commit / Permalink:** scanned at `1f9653d6` (`refactor/reconcile-redesign`); fixes on `polish/reconcile-redesign`
- **Files / Lines:** 291 changed non-test `*.go` and `*.md` files since `origin/main`; 2573 rule runs, 853 findings (477 on or near changed lines)
- **Friction Type:** `repeated-pattern`

## Observation
Only three findings held up: the Device RuntimeDefinition mapper kept a copy of `hasGlob` that was missing the backslash fix its sibling in `runtimedefinitionctrl` already had (`6960dd9d`). A moved comment was lost in Environment history pruning (`338e23d1`). Internal task IDs were left in comments and fixtures (`ca0a3bda`).
Most `k8s/convergent-reconcile` findings misread the reconcilex model. They report "status only set in memory", but the runner writes status once at the end of the pass. They report "delete then continue", but `Pass.Get` returns a deleted child as terminating. They also flag write-ahead records whose `NOTICE:` they ignore.

## Deferred (pre-existing on `origin/main`, needs an owner slice)
- `internal/controllers/devices/devicewarmpool/replicas_ready.go`: if the controller crashes between the Secret, PVC, and Pod creates, the pool still owns the orphan companions, and nothing sweeps them until the pool is deleted.
- `internal/controllers/repositories/repository/storage.go` `resize`: returns a permanent PVC expansion rejection as an error and retries it. `volumeclaim.EnsureSize` maps it to `Rejected`. `workspaceobj.SyncPVCSize` is a third copy.
- `runtimeDefinitionMapper` in the Device controller duplicates `runtimedefinitionctrl.NamespaceMapper` beyond `hasGlob`. Fold it in when the Device index lookup can be layered on the shared mapper.

## Trigger Condition
Next house-keeping pass, or the next change to warm-pool replica creation or Repository storage.

## Candidate `alint` Rule / Refactor
- `k8s/convergent-reconcile`: teach it the reconcilex contract (one status write at pass end, `Pass.Get` expectations, `WriteAhead` with `NOTICE:`). It then stops flagging in-memory status and post-delete returns.
- `safety/no-private-data`: exempt the repository's own module path and copyright headers. About 60 findings were `github.com/nekomeowww/rc` imports. Add a positive check for task-ID patterns (`US-\d+`, `ticket T\d+`), because the rule found them only by chance.
- `design/idiomatic-go-taste`: `errors.Is` / `errors.AsType` / `status.Code` on a nil error is safe. Drop the "unguarded classification" check.
- New candidate: a cross-file rule that flags a private helper copied between sibling controller packages (same name, different body) when one copy has a `ROOT CAUSE:` test and the other does not.
