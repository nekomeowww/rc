<script setup>
import Step from '../../../../.vitepress/components/steps/Step.vue'
import Steps from '../../../../.vitepress/components/steps/Steps.vue'
</script>

# alint

alint 是一个 AI 辅助的 linter。每条规则是一段简短的指令，由模型逐个文件地应用。rc 用它做普通 linter 无法表达的结构性判断，例如“这个 map 只被当作集合使用”或“这个定时 requeue 没有写明原因”。

各工具的分工写在 [`alint.config.toml`](../../../../../alint.config.toml) 的开头：

| 关注点 | 工具 |
| --- | --- |
| 机械性风格 | golangci-lint，配置在 `.golangci.yml`（`make lint`） |
| 导入边界 | `test/arch/boundaries_test.go`（`make lint-arch`） |
| 结构性判断 | `.alint/` 中的 alint 规则 |
| 写作约定 | `AGENTS.md` 和 `CONTRIBUTING.md` |

> [!NOTE]
> alint 是一个独立的 CLI。Makefile 不会安装它，`make lint` 和 CI 也都不运行它。请自己对改动的文件运行。

## 规则放在哪里 {#where-the-rules-live}

规则是 `.alint/` 下的本地插件目录，每条规则一个目录。`alint.config.toml` 把文件分组映射到插件，并把每条规则设为 `warn` 或 `error`。`.alint/plugins/lock.json` 记录已安装的插件。

| 插件 | 适用范围 | 规则 |
| --- | --- | --- |
| `design` | Go 源码，不含测试、`zz_generated.*.go` 和 `apis/sdk/` | `responsibility-boundaries`、`reuse-existing-implementations`、`interchangeable-providers`、`typed-enums`、`api-shape`、`idiomatic-go-taste`、`go-sets`、`go-lo-collections`、`go-strconv-over-fmt`、`go-no-constructor-nil-checks`、`external-knowledge-provenance` |
| `k8s` | `internal/controllers`、`internal/objects`、`internal/models`，以及 `pkg/k8s/reconcilex`（仅 `convergent-reconcile`） | `convergent-reconcile`、`watch-cache-exceptions` |
| `testing` | `*_test.go` | `tests-can-fail` |
| `safety` | Go 源码、测试、Markdown、`config/**/*.yaml`、`testdata/` | `no-private-data`（error）、`secret-handling`（error，仅 Go 源码） |
| `docs` | `README.md` 文件和 `docs/**/*.md`，不含 ADR、设计说明和 `docs/ai/` | `docs-site-structure`、`attention-management`、`scannable-matrices`、`rigorous-benchmarks`、`composable-navigation` |

所有规则都从 `warn` 开始，只有两条 `safety` 规则是 `error`。

## 运行 {#run-it}

::: code-group

```sh [安装插件]
alint plugin install --config alint.config.toml
```

```sh [改动过的文件]
alint --dirty
```

```sh [指定文件]
alint internal/controllers/workspaces/workspace/
```

```sh [单条规则]
alint --rule design/go-sets pkg/syncx/
```

```sh [JSON 输出]
alint --format json internal/objects/ > alint-output.json
alint output inspect alint-output.json
```

:::

`alint config inspect <file>` 会显示某个文件适用哪些分组和规则。`alint setup` 用于配置模型提供方。缓存文件 `.alintcache` 已加入 `.gitignore`。

## 规则的构成 {#anatomy-of-a-rule}

一条规则是一个 `rule.alint.toml` 文件；大多数 Go 规则旁边还有一个 `fixtures/` 目录：

```text
.alint/design/go-sets/
├── rule.alint.toml
└── fixtures/
    ├── bad-membership-maps.go
    └── good-data-maps.go
```

TOML 文件包含名称、运行它的 agent 和指令：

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

只根据文件本身做判断的规则使用 `basic-structured`；可能需要查看仓库其他部分的规则使用 `basic-coding-agent`，例如 `responsibility-boundaries` 或 `convergent-reconcile`。指令总是由三部分组成：

<Cards min="14rem">

<Card icon="i-lucide-lightbulb" title="Principle">

用两三句话描述模式，不点名 rc 的具体包。

</Card>

<Card icon="i-lucide-crosshair" title="Report">

单个文件中可见的具体信号、发现应锚定的位置，以及给出的建议。

</Card>

<Card icon="i-lucide-shield-off" title="Do not report">

明确的排除项，让模型对没问题的代码保持安静。

</Card>

</Cards>

## Fixture {#fixtures}

Fixture 是规则的基准事实。`bad-*` 文件用 `// alint-expect:` 注释标出每个预期的发现；`good-*` 文件不应产生任何发现。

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

`alint.config.toml` 忽略 `.alint/**/fixtures/**`，所以 fixture 不会出现在普通运行中；`hack/check-test-layout.sh` 也会跳过 `.alint/`。

## 添加或校准规则 {#add-or-calibrate-a-rule}

`.agents/skills/` 中的 `alint-style-miner` 技能描述了把评审意见或重构提交整理成规则的完整流程。

<Steps>

<Step title="编写一条原子规则" icon="i-lucide-file-plus-2">

一条规则只判断单个文件中可见的一种坏味道。描述模式，而不是某次提交的具体修法，并列出排除项：测试、辅助包自身、签名固定的回调。

</Step>

<Step title="添加 bad 和 good fixture" icon="i-lucide-files">

为每种发现形态添加一个 `bad-*` 文件，在每一行必须被报告的代码上写 `// alint-expect:`；为每个排除项添加一个 `good-*` 文件。

</Step>

<Step title="对 fixture 运行规则" icon="i-lucide-play">

由于配置忽略了 fixture，而且每个分组只匹配特定路径，需要把 fixture 文件复制到规则所在分组能匹配的临时目录中（`k8s` 规则放在 `internal/controllers/` 下）。至少运行两次 `alint --no-cache --format json <files>`，然后删除该目录。

</Step>

<Step title="反复收紧直到收敛" icon="i-lucide-target">

漏报了某个 `alint-expect` 行，说明信号太模糊，需要写得更具体；`good-*` 文件中出现发现，说明缺少排除项，需要补上。重复直到所有预期行都被报告、good 文件保持安静。

</Step>

<Step title="以 warn 接入" icon="i-lucide-toggle-left">

把规则以 `"warn"` 加入 `alint.config.toml` 中对应的分组。使用分组的 `files` 和 `ignores`，不要在规则内单独指定包含范围。只有在真实 Pull Request 上持续保持安静之后，才提升为 `"error"`。

</Step>

</Steps>

> [!TIP]
> 也在一部分未改动的文件上运行新规则。每个发现都应该是真正的改进点，而不是噪音。
