<script setup>
import Step from '../../../../.vitepress/components/steps/Step.vue'
import Steps from '../../../../.vitepress/components/steps/Steps.vue'
</script>

# metadatagen

rc 维护的每个 <Kubernetes /> 标签与注解均只在 `apis/metadata/` 的 YAML 中声明一次。`pkg/metadatagen` 校验该注册表，并统一生成 <TechGo /> 常量与[标签与注解](../../reference/labels-and-annotations.md)参考页。

```mermaid
flowchart LR
  y["apis/metadata/*.yaml<br/>每个领域一个文件"] --> g["metadatagen<br/>go generate"]
  g --> go["apis/kubernetes/metadata/<br/>zz_generated.metadata.go"]
  g --> md["docs/content/en/reference/<br/>labels-and-annotations.md"]
  go --> code["控制器、rc-kube、rcctl"]
  class y repo
  class g gateway
  class go,md storage
  class code workspace
```

## 解决的问题 {#the-problem-it-solves}

以字符串字面量散落在各包中的标签 key 极易漂移——一处拼写错误就会静默产生新 key，也难以盘点 rc 写入的全部元数据。统一注册表为每个 key 绑定唯一的 <TechGo /> 常量、说明、成熟度阶段与适用资源，并由同一数据源渲染参考页，杜绝文档与代码脱节。

## 注册表 {#the-registry}

每个领域对应一份 YAML：`configs.yaml`、`devices.yaml`、`needy.yaml`、`repositories.yaml`、`storagearchive.yaml` 与 `workspaces.yaml`。以下是 `apis/metadata/needy.yaml` 中的条目示例：

```yaml
group: needy
labels:
  - name: rc.ayaka.io/actor
    const: LabelNeedyActor
    resources:
      - Pod
      - NetworkPolicy
    internalOnly: false
    stage: Alpha
    description: >-
      Identifies the owning Actor on a needy actor runner Pod, bridge Pod, or
      actor proxy NetworkPolicy.
```

| 字段 | 必填 | 含义 |
| --- | --- | --- |
| `name` | 是 | 元数据 key；域名须为 `rc.ayaka.io` 或其子域名（如 `workspaces.rc.ayaka.io`） |
| `const` | 是 | 导出的 <TechGo /> 常量名 |
| `resources` | 是 | 携带该 key 的 <Kubernetes /> 资源类型 |
| `values` | 否 | 取值封闭时允许的枚举值列表 |
| `internalOnly` | 否 | 仅供 rc 内部使用，不面向终端用户 |
| `stage` | 是 | `Alpha`、`Beta` 或 `Stable` |
| `deprecated` | 否 | 标记该 key 已弃用 |
| `prefix` | 否 | 标记该 key 为以 `-` 结尾的前缀 |
| `description` | 是 | 渲染至参考页的一段说明 |

## 校验规则 {#what-it-checks}

`metadatagen.LoadDir` 以严格模式解码文件（未知字段直接报错），并拒绝下列情况：

- 缺少 `group`、存在重复 group，或文件既无标签也无注解。
- key 超出指定域名，或不符合 <Kubernetes /> qualified name 规范。
- key 重复或 `const` 重复。
- `const` 不是合法的导出 <TechGo /> 标识符。
- `resources` 为空、`values` 中存在空值，或 `description` 为空。
- `stage` 不在 `Alpha`、`Beta`、`Stable` 之列。

## 生成产物 {#what-it-generates}

`apis/kubernetes/metadata/generate.go` 调用 `metadatagen.Write`，并由 `metadata.go` 中的 `//go:generate go run generate.go` 触发：

```go
err := metadatagen.Write(metadatagen.Config{
	InputDir:       "../../metadata",
	Domain:         metadatagen.DefaultDomain,
	PackagePath:    "github.com/nekomeowww/rc/apis/kubernetes/metadata",
	PackageName:    "metadata",
	GoOutput:       "zz_generated.metadata.go",
	MarkdownOutput: "../../../docs/content/en/reference/labels-and-annotations.md",
})
```

生成的 <TechGo /> 文件为每个 key 导出独立常量，并附带运行时目录：

```go
const (
	// LabelNeedyActor: Identifies the owning Actor on a needy actor runner Pod,
	// bridge Pod, or actor proxy NetworkPolicy.
	LabelNeedyActor = "rc.ayaka.io/actor"
)

func AllLabels() []Instance
func AllAnnotations() []Instance
```

业务代码直接引用常量而非手写字符串，例如 `apis/kubernetes/workspaces/v1alpha1/needy_labels.go`：

```go
NeedyActorLabel = metadata.LabelNeedyActor
```

## 添加标签或注解 {#add-a-label-or-annotation}

<Steps>

<Step title="添加条目" icon="i-lucide-file-plus-2">

在 `apis/metadata/` 对应的领域文件中新增条目，如实填写 `stage`、列出所有携带该 key 的 <Kubernetes /> 资源，并写清可供用户参考的说明。

</Step>

<Step title="生成代码" icon="i-lucide-wand-sparkles">

::: code-group

```sh [make]
make generate
```

```sh [go generate]
go generate ./apis/kubernetes/metadata
```

:::

两份输出均为生成文件，切勿手改 `zz_generated.metadata.go` 或 `labels-and-annotations.md`。

</Step>

<Step title="使用常量并测试" icon="i-lucide-flask-conical">

在代码中引用新的 `metadata.Label...` 或 `metadata.Annotation...` 常量，随后运行校验：

```sh
go test ./apis/kubernetes/metadata/ ./pkg/metadatagen/
```

任一生成文件与 YAML 注册表不一致时，`TestGeneratedFilesUpToDate` 即会失败。

</Step>

</Steps>
