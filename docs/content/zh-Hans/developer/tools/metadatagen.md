<script setup>
import Step from '../../../../.vitepress/components/steps/Step.vue'
import Steps from '../../../../.vitepress/components/steps/Steps.vue'
</script>

# metadatagen

rc 拥有的每个 Kubernetes 标签和注解都只在 `apis/metadata/` 下的 YAML 中声明一次。`pkg/metadatagen` 校验这份注册表，并据此生成 Go 常量和[标签与注解](../../reference/labels-and-annotations.md)参考页。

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

## 它解决什么问题 {#the-problem-it-solves}

散落在各处的字符串字面量形式的标签 key 会逐渐走样：一个拼写错误就多出一个 key，也没人能列出 rc 到底写了哪些 key。有了统一的注册表，每个 key 都有唯一的 Go 常量、描述、阶段以及适用的资源。文档页由同一份数据生成，所以不会落后。

## 注册表 {#the-registry}

每个领域一个 YAML 文件：`configs.yaml`、`devices.yaml`、`needy.yaml`、`repositories.yaml`、`storagearchive.yaml` 和 `workspaces.yaml`。下面是 `apis/metadata/needy.yaml` 中的一个条目：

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
| `name` | 是 | key 本身。域名必须是 `rc.ayaka.io` 或其子域名，例如 `workspaces.rc.ayaka.io` |
| `const` | 是 | 导出的 Go 常量名 |
| `resources` | 是 | 携带该 key 的 Kubernetes 资源类型 |
| `values` | 否 | 取值集合封闭时，列出允许的值 |
| `internalOnly` | 否 | 该 key 仅供 rc 内部使用，不面向用户 |
| `stage` | 是 | `Alpha`、`Beta` 或 `Stable` |
| `deprecated` | 否 | 该 key 已弃用 |
| `prefix` | 否 | 该 key 是以 `-` 结尾的前缀 |
| `description` | 是 | 参考页上的一段说明 |

## 它检查什么 {#what-it-checks}

`metadatagen.LoadDir` 严格读取文件（未知字段会报错），并拒绝以下情况：

- 文件缺少 `group`、group 重复，或文件中既没有标签也没有注解。
- key 不在指定域名下，或不是合法的 Kubernetes qualified name。
- key 重复，或 `const` 重复。
- `const` 不是导出的 Go 标识符。
- `resources` 为空、某个值为空，或描述为空。
- 阶段不是 `Alpha`、`Beta` 或 `Stable`。

## 它生成什么 {#what-it-generates}

`apis/kubernetes/metadata/generate.go` 调用 `metadatagen.Write`，`metadata.go` 通过 `//go:generate go run generate.go` 运行它：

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

Go 输出为每个 key 生成一个常量，外加一份目录：

```go
const (
	// LabelNeedyActor: Identifies the owning Actor on a needy actor runner Pod,
	// bridge Pod, or actor proxy NetworkPolicy.
	LabelNeedyActor = "rc.ayaka.io/actor"
)

func AllLabels() []Instance
func AllAnnotations() []Instance
```

代码使用常量而不是字符串，例如 `apis/kubernetes/workspaces/v1alpha1/needy_labels.go`：

```go
NeedyActorLabel = metadata.LabelNeedyActor
```

## 添加标签或注解 {#add-a-label-or-annotation}

<Steps>

<Step title="添加条目" icon="i-lucide-file-plus-2">

在 `apis/metadata/` 中对应领域的文件里添加条目。如实选择阶段，列出所有会携带该 key 的资源，并写一段用户能据此行动的描述。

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

这两个文件都是生成的。不要手改 `zz_generated.metadata.go` 或 `labels-and-annotations.md`。

</Step>

<Step title="使用常量并测试" icon="i-lucide-flask-conical">

在代码中使用新的 `metadata.Label...` 或 `metadata.Annotation...` 常量，然后运行：

```sh
go test ./apis/kubernetes/metadata/ ./pkg/metadatagen/
```

任何一个生成文件与注册表不一致时，`TestGeneratedFilesUpToDate` 都会失败。

</Step>

</Steps>
