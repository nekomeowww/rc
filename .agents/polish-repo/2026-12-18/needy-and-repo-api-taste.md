# Repo-Wide Go API Taste, Error-Return & CLI Wrapper Debt

- **Date:** 2026-12-18
- **Commit / Permalink:** `refactor/reconcilex-primitives` (base `a376d481`)
- **Files / Lines:** `pkg/needy/client.go#L69-L84`, `pkg/telemetry/telemetry.go#L70`, `internal/datad/gateway/middlewares/{cors,ratelimit,bandwidth}.go`, `internal/execution/kube_runtime.go#L110`, `internal/controllers/workspaces/workspace_controller.go`, `internal/runtime/rckube/supervisor.go`
- **Friction Type:** `api-smell` | `repeated-pattern`

## Observation
During the `/polish-repo-auto` pass on `pkg/k8s/reconcilex`, `pkg/needy`, `internal/needy`, and `internal/controllers/needy`, a repo-wide AST & source audit uncovered four systemic Go API/ergonomics patterns beyond `needy`:
1. **Value-struct-plus-error returns (`return Struct{}, err`):** 277 occurrences across 26 packages (`internal/controllers/workspaces`: 53, `internal/runtime/rckube`: 52, `internal/rcctl/workspaces`: 33, `internal/datad/gateway`: 20, `internal/rcctl/credentials`: 20). Also `pkg/needy.Daemon` (`CreateRun`/`GetRun`) still returns `(Run, error)` for mock compatibility (while `pkg/needy.Client` now returns `(*Run, error)`).
2. **Error classification before `if err != nil` guard:** 90 occurrences across 19 packages (`internal/controllers/workspaces`: 36, `internal/runtime/rckube`: 17, `internal/controllers/repositories`: 9).
3. **Positional option structs & overwriting variadic pointer options:** `pkg/telemetry.Init(ctx, cfg Config)`, `internal/datad/gateway/middlewares/{cors,ratelimit,bandwidth}.go` (`opts ...*CORSOptions` silently overwriting earlier structs), `internal/datad/sandbox/` positional strings, `internal/runtime/{blockdev,osprocess}`.
4. **Raw `[]string` / inline shell-script command builders & trapped utilities:** `internal/execution/kube_runtime.go` (`bridgeCommand`), `internal/runtime/platform/pods.go`, `internal/controllers/workspaces/storage_archive_pod.go`, `internal/worktrees/bootstrap.go`, plus `pkg/needy/profile` `unmarshalEnum`, `internal/managerconfig` `mergeStruct`/`clonePtr`, `posixQuote`/`powerShellQuote`, and 3 copies of `boolPointer`.
5. **Hand-rolled `Now func() time.Time` test clocks:** 3 sites (`internal/controllers/needy/{actor,needy_namespace}_controller.go`, `internal/controllers/workspaces/admission_rejection.go`).

## Trigger Condition
Next `/house-keeping` or package-focused `/polish-repo` sprint touching `internal/datad/gateway/middlewares`, `internal/controllers/workspaces`, `internal/runtime/rckube`, or `pkg/telemetry`, or before cutting a breaking `pkg/needy.Daemon` interface revision.

## Candidate `alint` Rule / Refactor
- Upgrade `pkg/needy.Daemon` `CreateRun`/`GetRun` to `(*Run, error)` when updating mocks.
- Migrate `internal/datad/gateway/middlewares` from `opts ...*XOptions` to functional `opts ...XOption` (`With*`).
- Generalize the `needy.CLI` / `*needy.Command` (`fmt.Stringer`, `Args()`, `ToExecCommand(ctx)`) pattern to `internal/execution/kube_runtime.go` and `internal/worktrees/bootstrap.go`.
- Replace hand-rolled `Now func() time.Time` fields with clock-independent assertions or a shared clock interface where time advancement is genuinely required.
