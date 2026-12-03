---
name: create-pr
description: Prepare or update Go pull requests with source-backed disclosures of changed Go APIs, Kubernetes CRD fields, CLI commands, and wire formats, with before-and-after usage, caller examples, migration notes, and verification. Also use for retrospective API audits of specified PRs or revisions.
---

# Create PR

<!--
Source: https://github.com/moeru-ai/auv/blob/a5ef6130b19082a3d8d511415a5c1b4bb37832b3/.agents/skills/create-pr/SKILL.md#L1-L140
Source: https://github.com/needy-dev/needy/blob/d4b657d0dadee200f4a80dbe330d557bccf5965d/.agents/skills/create-pr/SKILL.md
Reference: https://github.com/uber-go/guide/blob/37c45b52bf9adf36ccff5db54187cdf4d45e0cc9/style.md
Reference: https://go.dev/doc/effective_go and https://go.dev/blog/module-compatibility
Adapted from Rust crates, Cargo, and traits to Go modules, packages, interfaces,
and Kubernetes APIs. The source is Apache-2.0 licensed; see LICENSE in this
directory, copied from
https://github.com/moeru-ai/auv/blob/a5ef6130b19082a3d8d511415a5c1b4bb37832b3/LICENSE#L1-L201.
-->

Make the PR useful to reviewers and callers. Explain the final behavior, show
exactly what each caller writes before and after, and link the source that
supports each claim. Follow `AGENTS.md`, the pull request rules in
`CONTRIBUTING.md`, the shared vocabulary in `docs/TERMS_AND_CONCEPTS.md`, and
any PR template the repository has.

## Establish the comparison

- Identify the repository, PR or branch, base, and head. Record resolved commit
  SHAs in the disclosure. Use the actual PR diff
  (`git diff $(git merge-base origin/main HEAD)...HEAD`), not every change
  since `main`.
- For a merged or historical change, identify the reviewed or landed revision
  range and say which one you used. Read old behavior at the old revision with
  `git show <rev>:<path>`, not from today's tree. A commit alone proves neither
  merge nor release; say "head revision" until that status is verified.
- For stacked PRs, separate changes introduced here from changes inherited from
  the base. State dependencies and merge order.
- Start with changed files, then read definitions and real callers at both
  revisions (`git grep`, `rg`, `go doc <pkg>.<Name>`). PR prose and commit
  messages are context, not proof of an API contract.

## Inventory caller-visible changes

Trace each changed contract through the layers that expose it, and inspect only
the relevant ones. Resolve each surface below explicitly; when one is
unchanged, say so in one line (for example **No CRD changes**).

- **Go API:** exported identifiers in importable packages: types, functions,
  methods, constants, variables, struct fields, interface methods, type aliases,
  and the package path itself. Each module (`go.mod`) is its own unit; a nested
  module in a `go.work` workspace has its own importers. Packages under
  `internal/` and unexported identifiers are not public API.
- **Kubernetes API (CRDs):** `*_types.go` fields, JSON names, `+kubebuilder`
  validation and default markers, enums, status fields and condition types,
  printer columns, finalizers, labels and annotations other components read,
  and the RBAC the controller needs. Generated CRD YAML is evidence; never edit
  it by hand.
- **CLI:** command definitions and dispatch. Show the exact command lines
  before and after, with subcommands, flags, defaults, output formats
  (table/JSON/YAML), exit codes, stdin, and platform restrictions. A feature
  name is not a CLI disclosure.
- **Wire formats and runtime contracts:** Protobuf/ConnectRPC services,
  messages, and field numbers; HTTP routes and JSON payloads; environment
  variables, file paths, container image contents, and termination logs other
  processes read. Generated bindings are evidence, not files to edit.

Classify findings as added, removed, changed, or internal-only. For Go code,
cover parameter and result types, `context.Context` parameters, constructors
(`NewX`) and their options (functional options or an options struct), zero-value
behavior, returned errors (sentinel values matched with `errors.Is`, error types
matched with `errors.As`, and whether `%w` wrapping changed), JSON/YAML struct
tags, goroutine and `Close` ownership, and concurrency safety. Report removals
explicitly, including when none were found.

Check these distinctions before describing migration:

- A new package path or a type alias (`type A = b.A`) does not remove the old
  path while it still exists.
- Renaming an unexported identifier or anything under `internal/` is not a
  public API break.
- Adding a method to an exported interface breaks every implementation outside
  the package. Adding a field to an exported struct breaks unkeyed composite
  literals and can change comparability. Changing a function signature breaks
  callers that store it as a function value, even when a parameter is variadic.
- Embedding a type in an exported struct exports the embedded type's methods
  and fields; changing the embedded type changes the API.
- A new exported type does not prove a function accepts it. Read parameter
  types and real callers; do not describe a planned API as implemented.
- Source, wire, and runtime compatibility differ. A new optional CRD field is
  served to old clients, but an old controller ignores it. A new required field
  or a tighter validation marker can reject objects already stored. A changed
  `+kubebuilder:default` changes new objects only.
- An unchanged signature can still need migration when defaults, errors,
  lifecycle, ordering, or supported platforms (`GOOS` files, build tags such
  as `integration` or `e2e`) change.
- Compilation is not behavior, and a live probe is not a support claim.

## Write the disclosure

Lead with the concrete problem and the resulting behavior. Use an English
Conventional Commit title with the relevant scope (`feat(rcctl): ...`,
`fix(controller): ...`, `docs(agents): ...`). Write clear, simple English unless
the user asks for another language.

For every changed surface, show the change in a table:

| Surface | Change | Before | After | Caller action |
|---|---|---|---|---|
| Go `pkg/<name>` | changed | `old call` | `new call` | Required edit |
| CRD `<Kind>.spec.<field>` | added | Not available | `field: value` | Optional |
| CLI `<tool> <command>` | removed | `old command` | Replacement, or none | Required edit |

Replace the example rows with findings and omit surfaces with no rows. Use
`Not available` for new entry points and name the replacement for removals.
Escape `|` inside cells. Keep fenced blocks out of table cells.

Below the table, add **Use cases**: short examples of how a caller uses each
added or changed API, labeled as partial when they are:

- Go: a few lines with the import path, the constructor, and the call, plus
  error handling a caller needs (`if errors.Is(err, pkg.ErrX)`).
- CRDs: the minimal YAML manifest that uses the new or changed field.
- CLI: copyable commands with realistic placeholder arguments and, when it
  matters, a trimmed sample of the output.

Do not imply an example was executed when only its signature was inspected.

Add only the migration notes that matter: required edits versus optional
adoption, version skew between client, controller, and in-Pod components when
the code supports a claim, and platform-specific setup. Link each group of
claims to commit-pinned definitions, callers, or tests; offline drafts may use
`<rev>:<path>` references. Keep private data out of prose and examples.

End with **Verification**: commands run at the tested revision and their
outcome, for example `make lint`, `make test`, `make test-integration`,
`make test-e2e`, or `go test ./...` inside each module. Separate source
inspection, compilation, unit tests, envtest, e2e, live probes, and pending CI.
Name what was not run and why. Then add any footer lines the repository or the
harness requires for PR bodies, such as a generated-by line; commit trailers
such as `Co-Authored-By` belong in commits, not in the PR body.

Keep the body proportional. For a docs-only or internal-only change, write a
short impact statement, one line per unchanged surface, and the verification.
Do not add empty tables or lists of untouched identifiers. For a retrospective
audit, use the historical range without creating or editing a PR, and save a
requested durable audit under `docs/ai/references/<responsibility>/`.

## Deliver within the requested scope

Compare the final diff with the disclosure; replace obsolete rows instead of
appending contradictory follow-ups. Pass the body with `gh pr create
--body-file` or `gh pr edit --body-file` to preserve code and newlines, and read
a published body back to confirm it.

Follow the user's existing authorization. A draft or audit request does not
authorize publishing, merging, or changing other PRs. When publication is
already requested, publish without asking again. Keep unrelated working-tree
changes out of the PR. Concise results and source links are enough; do not
commit raw logs, screenshots, or probe scripts unless the task asks for them.
