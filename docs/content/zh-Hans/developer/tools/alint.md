<script setup>
import Step from '../../../../.vitepress/components/steps/Step.vue'
import Steps from '../../../../.vitepress/components/steps/Steps.vue'
</script>

# alint

模型驱动的逐文件代码审查工具，用于捕捉 AST linter 难以表达的结构性判断——例如“map 仅用作集合”或“定时 requeue 缺少原因说明”。

各检查工具的职责边界声明在 [`alint.config.toml`](../../../../../alint.config.toml) 顶部：

| 关注点 | 工具 |
| --- | --- |
| 机械性风格 | `golangci-lint`，配置见 `.golangci.yml`（`make lint`） |
| 导入边界 | `test/arch/boundaries_test.go`（`make lint-arch`） |
| 结构性判断 | `.alint/` 下的 `alint` 规则 |
| 写作约定 | `AGENTS.md` 与 `CONTRIBUTING.md` |

> [!NOTE]
> `alint` 为独立 CLI，Makefile 与 CI 均不安装或自动执行，请在本地对改动文件手动运行。

## 规则放在哪里 {#where-the-rules-live}

规则以本地插件目录形式存放在 `.alint/` 下（每条规则一个目录）。`alint.config.toml` 将文件分组绑定到插件并指定 `warn` 或 `error` 级别，`.alint/plugins/lock.json` 锁定已安装插件：

| 插件 | 适用范围 | 规则 |
| --- | --- | --- |
| `design` | <TechGo /> 源码，排除测试、`zz_generated.*.go` 与 `apis/sdk/` | `responsibility-boundaries`、`reuse-existing-implementations`、`interchangeable-providers`、`typed-enums`、`api-shape`、`idiomatic-go-taste`、`go-sets`、`go-lo-collections`、`go-strconv-over-fmt`、`go-no-constructor-nil-checks`、`external-knowledge-provenance` |
| `k8s` | `internal/controllers`、`internal/objects`、`internal/models` 及 `pkg/k8s/reconcilex`（仅 `convergent-reconcile`） | `convergent-reconcile`、`watch-cache-exceptions` |
| `testing` | `*_test.go` | `tests-can-fail` |
| `safety` | <TechGo /> 源码、测试、Markdown、`config/**/*.yaml`、`testdata/` | `no-private-data`（error）、`secret-handling`（error，仅 Go 源码） |
| `docs` | `README.md` 与 `docs/**/*.md`，排除 ADR、设计说明与 `docs/ai/` | `docs-site-structure`、`attention-management`、`scannable-matrices`、`rigorous-benchmarks`、`composable-navigation` |

新规则默认设为 `warn`，目前仅两条 `safety` 规则为 `error`。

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

- **排查规则命中：** `alint config inspect <file>` 列出指定路径匹配到的分组与规则。
- **提供方与缓存：** 通过 `alint setup` 配置模型提供方；缓存文件 `.alintcache` 已在 `.gitignore` 中忽略。

## 规则的构成 {#anatomy-of-a-rule}

每条规则包含一个 `rule.alint.toml` 文件，大多数 <TechGo /> 规则同级还附带 `fixtures/` 目录：

```text
.alint/design/go-sets/
├── rule.alint.toml
└── fixtures/
    ├── bad-membership-maps.go
    └── good-data-maps.go
```

TOML 文件声明规则名、执行 agent 与评审指令：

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

Agent 选型与指令结构：

- **`builtInAgent`：** 仅依据当前文件即可判断的规则选用 `basic-structured`；需跨文件检视仓库上下文的规则（如 `responsibility-boundaries`、`convergent-reconcile`）选用 `basic-coding-agent`。
- **三段式指令：** 每条规则固定拆分为原则、触发信号与排除项三部分：

<Cards min="14rem">

<Card icon="i-lucide-lightbulb" title="Principle">

用两三句话概括设计原则，不绑定具体 rc 包名。

</Card>

<Card icon="i-lucide-crosshair" title="Report">

列出单文件内可见的具体信号、锚定行位置及修改建议。

</Card>

<Card icon="i-lucide-shield-off" title="Do not report">

写明排除场景，避免模型对合理代码误报。

</Card>

</Cards>

## Fixture {#fixtures}

Fixture 是规则校准的基准真值：`bad-*` 文件以 `// alint-expect:` 标注每一处预期发现，`good-*` 文件则必须零告警。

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

`alint.config.toml` 在常规运行时忽略 `.alint/**/fixtures/**`，`hack/check-test-layout.sh` 同样跳过 `.alint/`。

## 添加或校准规则 {#add-or-calibrate-a-rule}

`.agents/skills/` 中的 `alint-style-miner` 技能记录了将评审反馈或重构提交提炼为校准规则的完整流程：

<Steps>

<Step title="编写原子规则" icon="i-lucide-file-plus-2">

每条规则聚焦单文件内可见的一种坏味道。描述通用模式而非单次提交修法，并预先列明排除项（测试、辅助包自身、签名固定的回调等）。

</Step>

<Step title="补充 bad 与 good fixture" icon="i-lucide-files">

为每种违规形态准备 `bad-*` fixture，在每行预期告警处标注 `// alint-expect:`；为每条排除场景准备 `good-*` fixture。

</Step>

<Step title="对 fixture 执行校验" icon="i-lucide-play">

因配置默认忽略 `fixtures/` 且分组按路径匹配，需将 fixture 临时复制到目标分组匹配的路径下（如 `k8s` 规则置于 `internal/controllers/` 下），至少执行两次 `alint --no-cache --format json <files>`，完成后删除临时目录。

</Step>

<Step title="迭代收紧直至收敛" icon="i-lucide-target">

漏报 `alint-expect` 说明触发信号偏泛，需进一步具化；`good-*` 误报说明排除项不全，需补充。重复校准直至召回率与精确率在多次运行中均稳定收敛。

</Step>

<Step title="以 warn 级别接入" icon="i-lucide-toggle-left">

将规则以 `"warn"` 加入 `alint.config.toml` 对应分组。通过分组级 `files` 与 `ignores` 控制作用域，避免逐规则配置路径；仅当在真实 Pull Request 上持续低噪后再升级为 `"error"`。

</Step>

</Steps>

> [!TIP]
> 同时抽样检查一部分未改动文件，确保每条输出都是实质改进而非噪音。
