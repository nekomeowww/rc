# alint rules for the phase-table reconcile model

- **Date:** 2026-12-24
- **Commit / Permalink:** base `1f9653d6` (`refactor/reconcile-redesign`); rules in `a790938f`, `b8a2ac64`, AGENTS.md in `d9ea6102` (`polish/alint-rules`)
- **Files / Lines:** `.alint/k8s/**`, `.alint/safety/**`, `.alint/design/{idiomatic-go-taste,reuse-existing-implementations}`, `.alint/_ephemeral/k8s-phase-contract`, `alint.config.toml`, `AGENTS.md`
- **Friction Type:** `repeated-pattern`

## Observation
`k8s/convergent-reconcile` still described the old model, with mid-pass status checkpoints. On reconcilex code it reported in-memory status as "lost" and a return right after a delete as "not confirmed". The scan agent's run (853 findings, 3 real) also showed that `no-private-data` flagged the module's own import path but caught internal task IDs only by chance. `secret-handling` reported speculation ("an error may contain a secret"), and `idiomatic-go-taste` flagged nil-safe `errors.Is` calls.

LLM-driven calibration (`gpt-6-luna`, the only provider with credit) showed three things:
- Single-file `NOTICE:` checks (timed requeue, uncached read, write-ahead) are precise. Per-call NOTICE gaps are real: `phase_runtime.go` admission retries, `phase_suspended.go` blocker retry, Device `pollGuest`.
- `phase-contract` (Observe must not write, a step sets only its own condition) cannot be judged reliably. The model keeps tracing act helpers back to observe steps and calling in-memory status writes "writes". Precision on 10 real files was about 0 over three prompt rounds.
- No rule caught the real Device `hasGlob` divergence in `watches.go` at `1f9653d6`. The new reuse signal catches the fixture about half the time.

## Trigger Condition
The next change to `pkg/k8s/reconcilex` Observe or Act plumbing, or the next house-keeping pass.

## Candidate `alint` Rule / Refactor
- Graduate `phase-contract` down: have reconcilex give `Observe` a pass whose `Create`/`Apply`/`Delete`/`Adopt`/`PatchObject`/`WriteAhead`/`*Live` calls fail with an error. Delete `.alint/_ephemeral/k8s-phase-contract` once that guard exists.
- Graduate "no package or import alias named `runtime`/`pod`" (ADR 0017) down to `TestPackageImportBoundaries` (`make lint-arch`) or to an `importas` alias for `internal/runtime/rckube`. `cmd/rc-kube/enva.go` still imports it as `runtime`, so the gate can land only together with that rename.
- `k8s/watch-cache-exceptions` is a promotion candidate once the open NOTICE gaps above are fixed and a sweep shows 0 FP.
- Controller files now run 11 rules, close to the 12-rule budget. Merge before adding more.
