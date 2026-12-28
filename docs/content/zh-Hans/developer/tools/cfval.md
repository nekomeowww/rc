<script setup>
import Step from '../../../../.vitepress/components/steps/Step.vue'
import Steps from '../../../../.vitepress/components/steps/Steps.vue'
</script>

# cfval

`pkg/cfval` 负责按优先级分层解析类型化配置，并记录每个字段的生效来源。<RcManager>Manager</RcManager> 用其合并内置默认值、[`rc-manager-config`](../../configuration/manager-config.md)、环境变量与命令行参数，也用于合并 <RcDeviceDefinition /> 默认值与 <RcDevice /> 请求。完整包文档见 [`pkg/cfval/README.md`](../../../../../pkg/cfval/README.md)。

## 解决的问题 {#the-problem-it-solves}

Manager 配置来自四个层级：高优先级层须覆盖低优先级层，显式设置的 `false` 或零值必须生效，运维还需能追溯生效来源。逐字段手写合并逻辑繁琐且易错，而 rc 明确禁止基于反射的结构体合并库（见 [`AGENTS.md`](../../../../../AGENTS.md) 中的 "Kubernetes Struct Merging"）。

`cfval` 在调用处显式排列优先级，并由 `cfvalgen` 静态生成逐字段的选择器与复制代码，运行时完全无反射：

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

在 `cfval.Cascade` 中按优先级从低到高列出各层；source 仅标识层级名称，本身不隐含排序：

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

通过 `cfvalgen` 生成的选择器读取单个字段：

```go
runtime := layers.Section(fieldsManagerConfig.Runtime)
image := runtime.Resolve(fieldsRuntimeConfig.RunnerImage)
value := image.ToValue()
winner := image.Source()
history := image.Sources()
```

来自 `internal/managerconfig/device.go` 的实际调用，从三层中解析 <RcDevice /> 配置（`deviceFields` 与 `projectDeviceRequest` 均为生成代码）：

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

### 字段存在性 {#presence}

选择器将字段解析为 `mo.Option[T]`：

- **nil 与显式零值：** nil 指针返回 `None`；指向 `false`、`0` 或 `""` 的指针返回 `Some`，确保显式零值仍可覆盖下层。
- **显式清空：** `IsClear()` 用于区分“显式清空”与“未提供”。

```go
enabled := runtime.Resolve(fieldsRuntimeConfig.PodLevelResources)
value, supplied := enabled.ToOption().Get()
```

## 包的划分 {#the-packages}

| 包 | 职责 |
| --- | --- |
| `pkg/cfval` | 排列来源、解析类型化字段与记录来源历史 |
| `pkg/cfval/cfv` | 运行时与生成代码共享的类型化字段描述符 |
| `pkg/cfval/cfvalutils` | 将 <TechGo /> 字段形态适配为选择器；提供类型化复制辅助 |
| `pkg/cfval/cfvalgen` | 解析 <TechGo /> 类型并生成包私有选择器、解析器与复制函数 |

生成代码仅依赖运行时包，只有 `cfvalgen` 依赖 <TechGo /> 包加载器。

## 添加 Manager 配置字段 {#add-a-manager-configuration-field}

<Steps>

<Step title="声明字段" icon="i-lucide-file-pen">

在 `internal/managerconfig/types.go` 中添加字段。Manager schema 默认允许空字符串继承下层值；若显式的零值、`false` 或 `""` 需覆盖下层，请使用指针。默认规则不满足时添加 `cfval` tag：

| 声明 | 行为 |
| --- | --- |
| `*bool` | 非 nil 指针胜出，包括显式 `false` |
| 带 `cfval:"atomic"` 的 `map[string]string` | 整体替换并深拷贝 map；空 map 视为清空 |
| 带 `cfval:"atomic"` 的 `*resource.Quantity` | 通过类型化 `DeepCopy` 复制胜出值 |
| 带 `cfval:"clone=cloneRules"` 的 `[]DefaultRule` | 整体替换列表，并调用领域辅助函数复制 |
| 带 `cfval:"resolve=resolveResources"` 的 `*corev1.ResourceRequirements` | 将全部层级交给领域解析器处理 |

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

生成器位于 `internal/managerconfig/generate.go` 与 `cmd/rc-manager/generate.go`，输出 `zz_generated.cfval.go`。提交变更时须一并提交生成文件。

</Step>

<Step title="测试" icon="i-lucide-flask-conical">

```sh
go test ./pkg/cfval/... ./internal/managerconfig ./cmd/rc-manager
```

补充领域测试，同时断言生效值与记录的来源层。

</Step>

</Steps>

> [!NOTE]
> CI 的 **Tests** 工作流会重跑 `go generate ./internal/managerconfig ./cmd/rc-manager`，若 `zz_generated.cfval.go` 产生差异则直接失败，防止过期生成代码合入。

## 生成模式 {#generation-modes}

`cfvalgen.Config` 提供四个独立的生成配置项：

| 设置 | 输出 |
| --- | --- |
| `Type` | 为本地 schema 生成类型化选择器、解析器与独立复制函数（`CloneOnly` 仅生成复制函数） |
| `Fields` | 仅生成指定字段的选择器，支持直接导入类型的字段 |
| `Projects` | 生成跨类型字段投影函数，如 `{From: "Storage.Size", To: "StorageSize"}` |
| `Registries` | 按 JSON key 将带 tag 的字段绑定至领域工厂 |

修改生成器本身时，从决定字段读写与复制策略的 `cfvalgen/policy.go` 入手；<TechGo /> 语法由 `cfvalgen/render.go` 借助 Jennifer 输出。
