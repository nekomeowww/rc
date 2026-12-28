<script setup>
import PhaseTableDemo from '../../../../.vitepress/components/developer/PhaseTableDemo.vue'
import Step from '../../../../.vitepress/components/steps/Step.vue'
import Steps from '../../../../.vitepress/components/steps/Steps.vue'

const demoLabels = {
  phase: '阶段',
  observation: 'Observe 返回',
  act: 'Act',
  condition: '写入的 condition',
  healthy: '健康',
  unhealthy: '不健康',
  runs: '运行',
  blocked: '被阻塞',
  noAct: '无 Act 步骤',
  needs: '依赖',
  notCounted: '不计入 Ready',
  ready: '推导出的 Ready',
  reset: '重置',
  caption: '点击观察结果即可切换，reason 仅为示例。',
}
</script>

# reconcilex

`pkg/k8s/reconcilex`（<RcReconcilex />）将 controller-runtime 调谐器组织为声明式阶段表，驱动所有 rc 控制器。完整 API 指南见 [`pkg/k8s/reconcilex/README.md`](../../../../../pkg/k8s/reconcilex/README.md)，设计背景见 [ADR 0017](../../../../adr/0017-reconcile-with-watches-cache-and-one-status-write.md)。

## 解决的问题 {#the-problem-it-solves}

ADR 0017 剖析过一类高开销反模式：每两秒轮询依赖、每次 pass 直连 API server 读对象、中途多次 patch status——每一项都在放大请求量并反复唤醒控制器。`reconcilex` 让低开销实现成为默认路径：

<Cards min="18rem">

<Card icon="i-lucide-radio" title="用 watch，不用定时器">

每次 pass 由 watch 事件唤醒。`RequeueAt` 仅用于真实截止时间，且必须附带 `NOTICE:`。

</Card>

<Card icon="i-lucide-database" title="默认读缓存">

`Get` 与 `List` 读 informer 缓存并叠加本控制器写入；`GetLive` 仅用于不可逆操作前的最终核验。

</Card>

<Card icon="i-lucide-save" title="单次写入 status">

各阶段仅在内存中修改 status；runner 在 pass 末尾至多 patch 一次，无变更则不写。

</Card>

<Card icon="i-lucide-table-properties" title="阶段独占 condition">

每个阶段至多负责一个 condition；`Ready` 始终由集合推导，不归任何阶段所有。

</Card>

</Cards>

## 试一试阶段表 {#try-the-phase-table}

以下对应包 README 中的 `Widget` 快速示例：`PodReady` 依赖 `ImageResolved`，`Outdated` 采用 `FalseIsHealthy` 极性。切换各项观察结果，可直观查看 `Act` 执行与 `Ready` 推导规则。

<PhaseTableDemo :labels="demoLabels" />

核心机制：

- **观察与执行分离：** `Observe` 始终运行且只读；`Act` 仅在 `Needs` 列出的全部 condition 均健康时执行。
- **阻塞传播：** 依赖不健康时，原本健康的观察保持不变，不健康的观察则转为 `Blocked`（消息为 `Waiting for <Need>: <message>`）。
- **Ready 推导：** 仅当所有 `CountsTowardReady: true` 的 condition 均健康时 `Ready` 为 `True`；否则按 `ConditionSet.Types` 顺序继承首个不健康 condition。
- **非阻塞状态：** `Outdated` 为 `True` 时视为不健康，但不会拖住 `Ready`。

## 核心 API {#core-api}

控制器声明 `ConditionSet` 与有序阶段列表（摘自包 README 快速开始）：

```go
conditions := &reconcilex.ConditionSet{
    Ready:       "Ready",
    ReadyReason: "Ready",
    Types: []*reconcilex.ConditionType{
        {Name: "ImageResolved", CountsTowardReady: true},
        {Name: "PodReady", CountsTowardReady: true},
        {Name: "Outdated", Polarity: reconcilex.FalseIsHealthy},
    },
}

widgets := reconcilex.NewController(
    conditions,
    func(w *Widget) *[]metav1.Condition { return &w.Status.Conditions },
    newPass, // builds the state that the phases of one pass share
    []*reconcilex.Phase[*pass]{
        {Owns: "ImageResolved", Handler: reconcilex.ObserveFunc[*pass](observeImage)},
        {Owns: "PodReady", Needs: []string{"ImageResolved"}, Handler: pods},
        {Owns: "Outdated", Handler: reconcilex.ObserveFunc[*pass](observeOutdated)},
    },
    reconcilex.WithObservedGeneration(func(w *Widget) *int64 { return &w.Status.ObservedGeneration }),
)

kube := reconcilex.NewKube(mgr.GetClient(),
    reconcilex.WithLiveReader(mgr.GetAPIReader()),
    reconcilex.WithScheme(mgr.GetScheme()),
)

// New checks the table, so a bad table fails when the manager starts.
r, err := reconcilex.New("widget", kube, widgets)
```

阶段 handler 按需实现接口（单步函数可用 `ObserveFunc[S]` 与 `ActFunc[S]` 包装）：

| 接口 | 方法 | 是否必需 |
| --- | --- | --- |
| `PhaseHandler[S]` | `Observe(S) (Observation, error)` | 阶段 `Owns` 某个 condition 时 |
| `Actor[S]` | `Act(S) (Observation, error)` | 维护类阶段必需；其余可选 |
| `Blocker[S]` | `Blocked(S, metav1.Condition) Observation` | 否 |

### 实际控制器示例 {#a-real-controller}

位于 `internal/controllers/configs/credential/controller.go` 的 <RcCredential /> 控制器结构最为精简，仅含一个计入 Ready 的 condition 与一个阶段：

```go
var conditions = &reconcilex.ConditionSet{
	Ready:       configsv1alpha1.CredentialConditionReady,
	ReadyReason: configsv1alpha1.CredentialReasonReady,
	Types: []*reconcilex.ConditionType{
		{
			Name:              configsv1alpha1.CredentialConditionSecretsReady,
			CountsTowardReady: true,
		},
	},
}

// ...
[]*reconcilex.Phase[*secretsready.State[*configsv1alpha1.Credential]]{
	// SecretsReady observes the referenced Secrets in the cache and
	// labels the ones without the rc cache label.
	{Owns: configsv1alpha1.CredentialConditionSecretsReady, Handler: secretsReady},
},
```

控制器在 `SetupWithManager` 中为引用的 <KubernetesSecret /> 名称注册 `FieldIndex`，Secret 变更事件只精准唤醒对应的 Credential，无需定时轮询。

## 一次 pass {#one-pass}

```mermaid
flowchart TB
  read["从缓存读取对象"] --> del{"正在删除？"}
  del -- 是 --> fin["运行 WithFinalizer 清理"]
  del -- 否 --> state["添加 finalizer，构建 pass 状态"]
  state --> phases["自上而下运行各阶段<br/>先 Observe，Needs 健康时再 Act"]
  phases --> ready["推导 Ready"]
  ready --> write["status 有变化时写一次"]
  write --> ret["返回最早的 RequeueAt 或错误"]
  class read,state,phases gateway
  class ready,write workspace
  class fin storage
```

错误与等待语义：

- **阶段报错立即终止 pass：** 后续阶段不再执行，status 仍会写回 `Ready=Unknown`（reason `ReconcileError`），错误交由 controller-runtime 工作队列退避重试。
- **依赖未就绪属于等待：** 依赖不健康不返回错误；对持续性问题（如 RBAC 拒绝），应上报不健康的观察结果而非陷入重试循环。

## 添加控制器 {#add-a-controller}

<Steps>

<Step title="生成 API 脚手架" icon="i-lucide-box">

新资源类型通过 `kubebuilder create api` 生成，补齐 `+kubebuilder:rbac` marker 后运行 `make manifests generate`。

</Step>

<Step title="规划包布局" icon="i-lucide-folder-code">

将控制器置于 `internal/controllers/<group>/<obj>/`，包名为 `package <obj>ctrl`：

- `controller.go`：condition 集合、阶段表与 `SetupWithManager`
- `pass.go`：单次 pass 共享状态
- `watches.go`：字段索引与 watch 映射函数
- `finalizer.go`：删除清理逻辑
- `${mechanism}_${part}.go`：其余机制文件

包名与导入别名遵循[包命名](../project-structure.md#package-naming)。

</Step>

<Step title="编写阶段逻辑" icon="i-lucide-list-ordered">

`Observe` 保持只读，`Act` 通过 `Pass`（`Create`、`Apply`、`Delete`、`PatchObject`）执行写入。`internal/objects` 与 `internal/models` 中的领域辅助函数只接收普通的 `client.Client` 与 `client.Reader`（绝不接收 `Pass`），并以 `conditions.BlockedError` 上报阻塞状态。

</Step>

<Step title="用 watch 驱动唤醒" icon="i-lucide-radio">

为控制器读取的每类资源配置 `Owns`、`Watches`、`FieldIndex` 与 `NewWatchHandler`。每处 `RequeueAt`、`GetLive` 与 `ListLive` 调用均须附带 `NOTICE:`，写清为何无法由 watch 或缓存覆盖。

</Step>

<Step title="校验归属关系" icon="i-lucide-shield-check">

按名称查找到子对象后，在读取其 status 或在其中执行命令前，务必先校验 `metav1.IsControlledBy`。

</Step>

</Steps>

[alint](alint.md) 的 `k8s/convergent-reconcile` 与 `k8s/watch-cache-exceptions` 规则负责审计上述约束；`RequeueAt` 缺少 `NOTICE:` 是最常见的告警。

## 测试控制器 {#test-a-controller}

| 测试维度 | 方法 |
| --- | --- |
| 单个 handler 步骤 | 用 `reconcilextest.NewPass(t, obj, objs...)`（自定义类型用 `NewPassFromClient`）在 fake client 上构造 pass，直接调用 `Observe`、`Act` 或 `Blocked` |
| `Ready` 推导 | `ConditionSet.DeriveReady` 为纯函数，可直接单测 |
| 完整 pass | 借助 controller-runtime fake client 与 `interceptor.Funcs` 模拟缓存滞后或 API 失败 |
| API server 行为 | 通过 `make test-integration-run` 运行 `envtest` |
| 可运行示例 | `go test -run Example ./pkg/k8s/reconcilex/`；通过 `go doc -ex ./pkg/k8s/reconcilex` 查看列表 |
