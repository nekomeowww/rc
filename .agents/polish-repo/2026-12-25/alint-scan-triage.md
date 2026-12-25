# alint scan of the reconcile redesign, triaged

- **Date:** 2026-12-25
- **Commit / Permalink:** `refactor/reconcile-redesign`, the commits after `685fe744`
- **Files / Lines:** see "Fixed" below; rule changes are in `.alint/safety/*`, `.alint/design/*`, and `.alint/k8s/*` `rule.alint.toml`
- **Friction Type:** `rule-precision`

## Observation
A full scan of the branch diff against `origin/main` gave 1247 findings, 805 of them on changed lines. Each rule group was checked by hand against the code:

| Group | Findings | Confirmed |
| --- | --- | --- |
| Safety (private data, secrets) | 126 | 0 code findings. The scan journal of 2026-12-24 still named internal task IDs; that text is fixed. |
| API shape, naming | 237 | 6 renames |
| Idioms, provenance, fmt | 307 | 1 provenance gap, 3 `fmt` calls with no formatting |
| Kubernetes reconcile | about 130 | 1 bug, 5 smaller fixes |

Most false findings were the same few mistakes repeated: generated or test files, identifiers that only look like task IDs, noun names on cheap getters, `fmt.Errorf` with `%w`, watches that already have a justified `NOTICE:`, and requeues that are a documented backoff.

## Fixed
- **Bug:** the Environment history prune ran on editor Pods that have no `rc-kube` container, so it called the history pruner for a container that does not exist. `workspaceobj.PruneSupervisorHistory` now skips those Pods. A regression test failed before the fix.
- **Renames:** `agentcredential.Table` and `credential.Table` to `NewController`; `oneshot.CheckoutResult`, `Credential`, `Held` to `ReadCheckoutResult`, `ReadCredential`, `CheckHeld`; `deviceobj.RandomHex` to `GenerateRandomHex`.
- **Duplicates:** three private glob checks became `managerconfig.HasGlob`; the bench pod watch uses the `metadata` label constants; `RuntimeContainerName` aliases `podmanifest.RuntimeContainerName`.
- **Provenance:** pinned git source lines above the branch-name `NOTICE:` in `internal/objects/repositories/worktree.go`.
- **Comments:** a measured Kata start time became "several seconds"; two admission backoff requeues have a `NOTICE:`.

## Rule changes
Ten rules got "Do not report" bullets for the repeated false findings above. The fixtures of the six rules that have them were rerun with `alint --no-cache`: 25 of 26 expected findings fired, with 2 extra findings, both in `design/idiomatic-go-taste` (one merged pair of adjacent expectations, one functional-option type). No rule was removed: none was bound to the old Runner and Scope model after the 2026-12-24 pass.

## Trigger Condition
Rescan when a rule's precision on a real diff drops below about 10 percent, or when a "Do not report" bullet starts hiding a real finding.

## Candidate `alint` Rule / Refactor
- `design/go-strconv-over-fmt` is still model-based. A small `go/analysis` pass would be exact.
- About ten loops could use `lo.Map` or `lo.Filter`; left as taste.
- Pre-existing items found by the scan are in `docs/ai/references/architecture/2026-12-25-follow-up-slices-note.md`.
