<script setup>
import Step from '../../../../.vitepress/components/steps/Step.vue'
import Steps from '../../../../.vitepress/components/steps/Steps.vue'
</script>

# cfval

`pkg/cfval` 从多个层级解析配置，并记住每个值来自哪一层。Manager 用它合并内置默认值、[`rc-manager-config`](../../configuration/manager-config.md) 文档、环境变量和命令行参数，也用它把 Device 默认值与 Device 请求合并。包的 README 是 [`pkg/cfval/README.md`](../../../../../pkg/cfval/README.md)。

## 它解决什么问题 {#the-problem-it-solves}

一个 Manager 配置项可能来自四个地方。两个地方设置了同一字段时，更高的层级必须胜出；显式的 `false` 也必须算数；运维人员还要能看到是哪一层胜出。为每个字段手写这些逻辑既重复又容易出错。rc 不允许使用基于反射的合并库（见 [`AGENTS.md`](../../../../../AGENTS.md) 中的 "Kubernetes Struct Merging"）。

cfval 在调用处显式声明优先级，并用 `cfvalgen` 生成逐字段的代码，因此运行时没有反射。

```mermaid
flowchart LR
  b["Builtin<br/>默认值"] --> c["cfval.Cascade"]
  d["Document<br/>rc-manager-config"] --> c
  e["Environment<br/>环境变量"] --> c
  x["Explicit<br/>命令行参数"] --> c
  c --> r["Resolution<br/>值 + Source() + Sources()"]
  class b,d,e,x env
  class c gateway
  class r workspace
```

## 核心 API {#core-api}

层级按优先级从低到高排列。source 只是层级的名字，本身没有排名。

```go
layers := cfval.Cascade(
    cfval.From(Builtin, defaults),
    cfval.From(Document, document),
    cfval.From(Environment, environment),
    cfval.From(Explicit, flags),
)
sources := make(map[string][]Origin)
cfg := resolveManagerConfig(layers.WithSources(sources))
```

读取单个字段时，使用 `cfvalgen` 生成的选择器：

```go
runtime := layers.Section(fieldsManagerConfig.Runtime)
image := runtime.Resolve(fieldsRuntimeConfig.RunnerImage)
value := image.ToValue()
winner := image.Source()
history := image.Sources()
```

一个真实的调用点来自 `internal/managerconfig/device.go`，它从三层中解析 Device 配置：

```go
layers := cfval.Cascade(
	cfval.From(DeviceBuiltin, new(DeviceDefaults())),
	cfval.From(DeviceDefinition, base),
	cfval.From(DeviceRequest, new(projectDeviceRequest(spec))),
)
fields := &deviceFields
cfg := &ResolvedDeviceConfig{
	// ...
	StorageSize:      layers.Resolve(fields.StorageSize),
	StorageClassName: layers.Resolve(fields.StorageClassName),
	VolumeMode:       layers.Resolve(fields.VolumeMode),
	RuntimeClassName: layers.Resolve(fields.RuntimeClassName),
	GPU:              layers.Resolve(fields.GPU),
}
```

`deviceFields` 和 `projectDeviceRequest` 都是生成的。

### 是否提供 {#presence}

选择器把字段读成 `mo.Option[T]`。nil 指针是 `None`；指向 `false`、零值或空字符串的指针是 `Some`，所以显式零值依然会胜出。`IsClear()` 用来区分显式清除和未提供。

```go
enabled := runtime.Resolve(fieldsRuntimeConfig.PodLevelResources)
value, supplied := enabled.ToOption().Get()
```

## 包的划分 {#the-packages}

| 包 | 职责 |
| --- | --- |
| `pkg/cfval` | 排列来源、解析类型化字段、记录赋值 |
| `pkg/cfval/cfv` | 运行时与生成代码共享的类型化字段描述符 |
| `pkg/cfval/cfvalutils` | 把 Go 字段形态适配为选择器；类型化复制辅助 |
| `pkg/cfval/cfvalgen` | 读取 Go 类型，生成包私有的选择器、解析器和复制函数 |

生成的代码只依赖运行时包。只有生成器需要 Go 包加载器。

## 添加 Manager 配置字段 {#add-a-manager-configuration-field}

<Steps>

<Step title="声明字段" icon="i-lucide-file-pen">

在 `internal/managerconfig/types.go` 的 schema 中添加字段。Manager schema 允许空字符串继承下层的值。当显式的零值、`false` 或空字符串必须与“未设置”区分时，使用指针。默认行为不合适时，选择一个 `cfval` tag：

| 声明 | 行为 |
| --- | --- |
| `*bool` | 非 nil 指针胜出，包括显式的 `false` |
| 带 `cfval:"atomic"` 的 `map[string]string` | 整体替换并复制 map；空 map 会清空它 |
| 带 `cfval:"atomic"` 的 `*resource.Quantity` | 用类型化的 `DeepCopy` 复制胜出的值 |
| 带 `cfval:"clone=cloneRules"` 的 `[]DefaultRule` | 替换列表，并用领域函数复制 |
| 带 `cfval:"resolve=resolveResources"` 的 `*corev1.ResourceRequirements` | 把所有层级交给领域解析器 |

</Step>

<Step title="生成代码" icon="i-lucide-wand-sparkles">

::: code-group

```sh [make]
make generate
```

```sh [go generate]
go generate ./internal/managerconfig ./cmd/rc-manager
```

:::

生成器是 `internal/managerconfig/generate.go` 和 `cmd/rc-manager/generate.go`，输出 `zz_generated.cfval.go`。请提交生成的文件。

</Step>

<Step title="测试" icon="i-lucide-flask-conical">

```sh
go test ./pkg/cfval/... ./internal/managerconfig ./cmd/rc-manager
```

添加一个领域测试，检查胜出的值及其来源。

</Step>

</Steps>

> [!NOTE]
> **Tests** 工作流会重新运行 `go generate ./internal/managerconfig ./cmd/rc-manager`，`zz_generated.cfval.go` 有变化就会失败，所以过期的生成代码无法合入。

## 生成模式 {#generation-modes}

`cfvalgen.Config` 有四个相互独立的设置：

| 设置 | 输出 |
| --- | --- |
| `Type` | 本地 schema 的类型化选择器、解析和独立复制。`CloneOnly` 只生成复制函数。 |
| `Fields` | 只生成指定的选择器，包括直接导入类型的字段 |
| `Projects` | 一个把字段列表从一种类型复制到另一种类型的函数，例如 `{From: "Storage.Size", To: "StorageSize"}` |
| `Registries` | 按 JSON key 把带 tag 的字段绑定到领域工厂 |

要修改生成器本身，从 `cfvalgen/policy.go` 开始，它决定每个字段如何读取、解析和复制。Go 语法由 `cfvalgen/render.go` 用 Jennifer 生成。
