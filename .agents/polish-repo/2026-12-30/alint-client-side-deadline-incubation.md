# Incubating `design/client-side-deadline` Over the Rule Budget

- **Date:** 2026-12-30
- **Commit / Permalink:** `polish/hot-mount`, fix `35c1e9a3`
- **Files / Lines:** `.alint/design/client-side-deadline/rule.alint.toml`, `alint.config.toml` (Go source group)
- **Friction Type:** `repeated-pattern`

## Observation
`criClient.ExecSync` sent its timeout only in the CRI request, so a hung runtime blocked rc-node under its bus lock. The new `basic-structured` rule reports a function that builds a request with a call timeout and sends it with a context it does not bound. Calibration:
- Ephemeral probe over 34 non-test files with timeouts and contexts: the first draft had 1 true positive in 6 (it flagged wrappers, session lifetimes, and lifecycle durations). The refined draft had 2 findings, both of the class: the base `cri.go` and `pkg/x86sim/client.go` `WaitHome` (out of this slice).
- Fixtures: 2 of 2 `alint-expect` lines hit on `bad-*`, 0 findings on `good-*`, over two `--no-cache` runs.
- Blind Treatment arm at base `61c3ef8f`: 1 finding, fixed in one iteration with the same shape as Control (`timeout + 5s` grace with a `NOTICE:`); 0 findings after; `go test ./internal/rcnode/` passed. Control also bounds `ContainerPID` and the API calls, which pass no server timeout and are out of the rule's scope.

The repository has 21 active rules, above the 8 to 12 budget, so this is a 22nd. It stays at `warn`.

## Trigger Condition
Next `house-keeping` pass: promote to `error` after a repository-wide run shows 0 false positives, or merge it into a broader rule while retiring a stale one to get back under budget.

## Candidate `alint` Rule / Refactor
Consolidate the `design/go-*` rules (sets, lo, strconv, nil checks) into one Go idiom rule to free budget, then keep `client-side-deadline` as its own rule.
