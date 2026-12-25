# Phase contract moved from alint into reconcilex

- **Date:** 2026-12-25
- **Commit / Permalink:** `refactor/reconcile-redesign`, the commit that removes `.alint/_ephemeral/k8s-phase-contract`
- **Files / Lines:** `pkg/k8s/reconcilex/pass.go` (`checkWritable`, `ErrWriteInObserve`), `pkg/k8s/reconcilex/reconciler.go` (`otherOwnedConditions`, `sameCondition`, `ErrConditionNotOwned`), `pkg/k8s/reconcilex/hook.go` (`observeStep`)
- **Friction Type:** `repeated-pattern`

## Observation
The incubating `phase-contract` alint rule asked a model two questions: does an Observe step write, and does a step set a condition another phase owns. On real controllers its precision was about 0 (see `../2026-12-24/reconcile-redesign-alint-rules.md`). Both questions have exact answers at run time, so the runner now answers them:

- The Pass write methods fail with `ErrWriteInObserve` while an Observe or Blocked step runs.
- A phase that changes a declared condition owned by another phase fails with `ErrConditionNotOwned`. Ready and retained conditions are exempt.

All unit and integration tests pass with both checks, so no controller breaks either rule today. The first version of the ownership check compared condition times exactly. It failed the WorkspaceExec ProcessRunning and Workspace Retention phases, because a status write inside a phase brings back the server copy with times rounded to seconds. It now compares times at second precision; a regression test covers it.

## Trigger Condition
A controller that writes through `Kube()` from an Observe step, or a phase that has to set a condition it does not own.

## Candidate `alint` Rule / Refactor
- None for the phase contract: the runtime checks replace the rule.
- If writes through `Kube()` from Observe ever appear, give Observe a client that fails writes instead of adding a model rule.
