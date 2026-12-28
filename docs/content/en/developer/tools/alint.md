<script setup>
import Step from '../../../../.vitepress/components/steps/Step.vue'
import Steps from '../../../../.vitepress/components/steps/Steps.vue'
</script>

# alint

Model-driven linter applying short per-file instructions for structural judgments that AST linters cannot express—such as a map used strictly as a set, or a timed requeue missing a rationale.

Tool ownership is documented at the top of [`alint.config.toml`](../../../../../alint.config.toml):

| Concern | Tool |
| --- | --- |
| Mechanical style | `golangci-lint` via `.golangci.yml` (`make lint`) |
| Import boundaries | `test/arch/boundaries_test.go` (`make lint-arch`) |
| Structural judgments | `alint` rules under `.alint/` |
| Writing conventions | `AGENTS.md` and `CONTRIBUTING.md` |

> [!NOTE]
> `alint` is a standalone CLI—neither the Makefile nor CI installs or runs it. Run it locally against the files you touch.

## Where the rules live {#where-the-rules-live}

Rules live as local plugin directories under `.alint/` (one directory per rule). `alint.config.toml` binds file groups to plugins and sets each rule to `warn` or `error`, while `.alint/plugins/lock.json` pins installed plugins:

| Plugin | Applies to | Rules |
| --- | --- | --- |
| `design` | <TechGo /> source excluding tests, `zz_generated.*.go`, and `apis/sdk/` | `responsibility-boundaries`, `reuse-existing-implementations`, `interchangeable-providers`, `typed-enums`, `api-shape`, `idiomatic-go-taste`, `go-sets`, `go-lo-collections`, `go-strconv-over-fmt`, `go-no-constructor-nil-checks`, `external-knowledge-provenance` |
| `k8s` | `internal/controllers`, `internal/objects`, `internal/models`, and `pkg/k8s/reconcilex` (`convergent-reconcile` only) | `convergent-reconcile`, `watch-cache-exceptions` |
| `testing` | `*_test.go` | `tests-can-fail` |
| `safety` | <TechGo /> source, tests, Markdown, `config/**/*.yaml`, `testdata/` | `no-private-data` (error), `secret-handling` (error, Go source) |
| `docs` | `README.md` files and `docs/**/*.md`, excluding ADRs, design notes, and `docs/ai/` | `docs-site-structure`, `attention-management`, `scannable-matrices`, `rigorous-benchmarks`, `composable-navigation` |

New rules default to `warn`; only the two `safety` rules run at `error`.

## Run it {#run-it}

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

- **Inspect rule matching:** `alint config inspect <file>` shows which groups and rules apply to a given path.
- **Provider & cache:** Configure model providers with `alint setup`; `.alintcache` is listed in `.gitignore`.

## Anatomy of a rule {#anatomy-of-a-rule}

Each rule consists of a `rule.alint.toml` file and, for most <TechGo /> rules, an adjacent `fixtures/` directory:

```text
.alint/design/go-sets/
├── rule.alint.toml
└── fixtures/
    ├── bad-membership-maps.go
    └── good-data-maps.go
```

The TOML file declares a name, execution agent, and instruction:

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

Agent selection and instruction sections:

- **`builtInAgent`:** Use `basic-structured` for single-file checks, or `basic-coding-agent` when the rule must inspect neighboring repository files (such as `responsibility-boundaries` or `convergent-reconcile`).
- **Three-part instruction:** Every rule separates its principle, detection signals, and explicit exclusions:

<Cards min="14rem">

<Card icon="i-lucide-lightbulb" title="Principle">

The pattern in two or three sentences, without naming rc-specific packages.

</Card>

<Card icon="i-lucide-crosshair" title="Report">

Concrete single-file signals, where to anchor the finding, and the suggested fix.

</Card>

<Card icon="i-lucide-shield-off" title="Do not report">

Explicit exclusions that keep the model quiet on acceptable code.

</Card>

</Cards>

## Fixtures {#fixtures}

Fixtures are the calibration ground truth for a rule: `bad-*` files annotate every expected finding with `// alint-expect:`, while `good-*` files must produce zero findings.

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

`alint.config.toml` ignores `.alint/**/fixtures/**` during normal runs, and `hack/check-test-layout.sh` skips `.alint/`.

## Add or calibrate a rule {#add-or-calibrate-a-rule}

The `alint-style-miner` skill in `.agents/skills/` documents the full workflow for turning code-review feedback or refactors into calibrated rules:

<Steps>

<Step title="Write one atomic rule" icon="i-lucide-file-plus-2">

Scope each rule to one smell visible in a single file. Describe the general pattern rather than one commit's fix, and list exclusions up front (tests, the helper package itself, fixed-signature callbacks).

</Step>

<Step title="Add bad and good fixtures" icon="i-lucide-files">

Add a `bad-*` fixture per finding shape with `// alint-expect:` on every required line, plus a `good-*` fixture covering each exclusion.

</Step>

<Step title="Run against the fixtures" icon="i-lucide-play">

Because normal config ignores `fixtures/` and groups match specific paths, copy the fixtures into a temporary directory matched by the target group (e.g., under `internal/controllers/` for a `k8s` rule), run `alint --no-cache --format json <files>` at least twice, then delete the temporary directory.

</Step>

<Step title="Tighten until it converges" icon="i-lucide-target">

Missed `alint-expect` lines indicate vague signals—sharpen them. Findings in `good-*` files indicate missing exclusions—add them. Iterate until recall and precision converge across runs.

</Step>

<Step title="Wire it in at warn" icon="i-lucide-toggle-left">

Register the rule under its group in `alint.config.toml` at `"warn"`. Scope files via group-level `files` and `ignores` rather than per-rule includes, and promote to `"error"` only after it stays clean on real pull requests.

</Step>

</Steps>

> [!TIP]
> Validate new rules against a sample of untouched repository files too—every finding should surface a real improvement, not noise.
