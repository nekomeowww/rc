<script setup>
import Step from '../../../../.vitepress/components/steps/Step.vue'
import Steps from '../../../../.vitepress/components/steps/Steps.vue'
</script>

# alint

alint is an AI-assisted linter. Each rule is a short instruction that a model
applies to one file at a time. rc uses it for structural judgments that a
normal linter cannot express, such as "this map is only used as a set" or
"this timed requeue has no reason".

The split between tools is written at the top of
[`alint.config.toml`](../../../../../alint.config.toml):

| Concern | Tool |
| --- | --- |
| Mechanical style | golangci-lint, configured in `.golangci.yml` (`make lint`) |
| Import boundaries | `test/arch/boundaries_test.go` (`make lint-arch`) |
| Structural judgments | alint rules in `.alint/` |
| Writing conventions | `AGENTS.md` and `CONTRIBUTING.md` |

> [!NOTE]
> alint is a separate CLI. The Makefile does not install it, and neither
> `make lint` nor CI runs it. Run it yourself on the files you change.

## Where the rules live

Rules are local plugin directories under `.alint/`, one directory per rule.
`alint.config.toml` maps groups of files to plugins and sets each rule to
`warn` or `error`. `.alint/plugins/lock.json` records the installed plugins.

| Plugin | Applies to | Rules |
| --- | --- | --- |
| `design` | Go source, without tests, `zz_generated.*.go`, and `apis/sdk/` | `responsibility-boundaries`, `reuse-existing-implementations`, `interchangeable-providers`, `typed-enums`, `api-shape`, `idiomatic-go-taste`, `go-sets`, `go-lo-collections`, `go-strconv-over-fmt`, `go-no-constructor-nil-checks`, `external-knowledge-provenance` |
| `k8s` | `internal/controllers`, `internal/objects`, `internal/models`, and `pkg/k8s/reconcilex` (`convergent-reconcile` only) | `convergent-reconcile`, `watch-cache-exceptions` |
| `testing` | `*_test.go` | `tests-can-fail` |
| `safety` | Go source, tests, Markdown, `config/**/*.yaml`, `testdata/` | `no-private-data` (error), `secret-handling` (error, Go source) |
| `docs` | `README.md` files and `docs/**/*.md`, without ADRs, design notes, and `docs/ai/` | `docs-site-structure`, `attention-management`, `scannable-matrices`, `rigorous-benchmarks`, `composable-navigation` |

Every rule starts at `warn`. Only the two `safety` rules are `error`.

## Run it

::: code-group

```sh [install plugins]
alint plugin install --config alint.config.toml
```

```sh [files you changed]
alint --dirty
```

```sh [some files]
alint internal/controllers/workspaces/workspace/
```

```sh [one rule]
alint --rule design/go-sets pkg/syncx/
```

```sh [JSON output]
alint --format json internal/objects/ > alint-output.json
alint output inspect alint-output.json
```

:::

`alint config inspect <file>` shows which groups and rules apply to a file.
`alint setup` configures the model provider. The cache file `.alintcache` is
in `.gitignore`.

## Anatomy of a rule

A rule is a `rule.alint.toml` file and, for most Go rules, a `fixtures/`
directory next to it:

```text
.alint/design/go-sets/
├── rule.alint.toml
└── fixtures/
    ├── bad-membership-maps.go
    └── good-data-maps.go
```

The TOML file has a name, the agent that runs it, and the instruction:

```toml
name = "go-sets"
builtInAgent = "basic-structured"
instruction = """
Principle:
A collection that only answers "is this key present?" is a set. ...

Report a finding when the reviewed file declares a `map[K]struct{}` or
`map[K]bool` ... and every use visible in the file is membership or
deduplication: ...

Do not report:
- A `map[K]bool` that stores `false` or a computed boolean ...
- An exported struct field, an exported function's parameter or result ...
"""
```

`builtInAgent` is `basic-structured` for rules that judge what the file shows,
or `basic-coding-agent` for rules that may need to look around the
repository, such as `responsibility-boundaries` or `convergent-reconcile`.
The instruction always has the same three parts:

<Cards min="14rem">

<Card icon="i-lucide-lightbulb" title="Principle">

The pattern in two or three sentences, without naming rc packages.

</Card>

<Card icon="i-lucide-crosshair" title="Report">

Concrete signals visible in one file, where to anchor the finding, and what to suggest.

</Card>

<Card icon="i-lucide-shield-off" title="Do not report">

Explicit exclusions, so the model stays quiet on code that is fine.

</Card>

</Cards>

## Fixtures

Fixtures are the ground truth of a rule. A `bad-*` file marks each expected
finding with an `// alint-expect:` comment. A `good-*` file must produce no
finding.

::: code-group

```go [bad-membership-maps.go]
// uniqueNames drops repeated volume names and keeps the first occurrence.
func uniqueNames(volumes []Volume) []string {
	seen := map[string]bool{} // alint-expect: map[string]bool only stores true and tests membership; use set.Set[string]
	names := make([]string, 0, len(volumes))
	for _, v := range volumes {
		if seen[v.Name] {
			continue
		}
		seen[v.Name] = true
		names = append(names, v.Name)
	}

	return names
}
```

```go [good-data-maps.go]
// A set already expresses membership.
func hasDuplicates(names []string) bool {
	seen := set.Of[string]()
	for _, n := range names {
		if !seen.Insert(n) {
			return true
		}
	}

	return false
}

// The value carries data: false means "explicitly disabled", missing means "default".
func featureEnabled(overrides map[string]bool, name string, def bool) bool {
	if v, ok := overrides[name]; ok {
		return v
	}

	return def
}
```

:::

`alint.config.toml` ignores `.alint/**/fixtures/**`, so fixtures never show up
in a normal run, and `hack/check-test-layout.sh` skips `.alint/`.

## Add or calibrate a rule

The `alint-style-miner` skill in `.agents/skills/` describes the full process
for turning review feedback or refactoring commits into rules.

<Steps>

<Step title="Write one atomic rule" icon="i-lucide-file-plus-2">

One rule judges one smell that is visible in a single file. Describe the
pattern, not one commit's fix, and list the exclusions: tests, the helper
package itself, callbacks with fixed signatures.

</Step>

<Step title="Add bad and good fixtures" icon="i-lucide-files">

Add a `bad-*` file for each finding shape, with `// alint-expect:` on each
line that must be reported, and a `good-*` file for each exclusion.

</Step>

<Step title="Run it against the fixtures" icon="i-lucide-play">

Because the config ignores fixtures and each group matches certain paths,
copy the fixture files into a temporary directory that the rule's group
matches (for a `k8s` rule, under `internal/controllers/`). Run
`alint --no-cache --format json <files>` at least twice, then delete the
directory.

</Step>

<Step title="Tighten until it converges" icon="i-lucide-target">

A missed `alint-expect` line means the signal is too vague; sharpen it. A
finding in a `good-*` file means an exclusion is missing; add it. Repeat until
every expected line is reported and the good files are quiet.

</Step>

<Step title="Wire it in at warn" icon="i-lucide-toggle-left">

Add the rule to its group in `alint.config.toml` at `"warn"`. Use group
`files` and `ignores`, not per-rule includes. Promote it to `"error"` only
after it stays quiet on real pull requests.

</Step>

</Steps>

> [!TIP]
> Run the new rule on a sample of untouched files too. Every finding should be
> a real improvement, not noise.
