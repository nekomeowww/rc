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
  caption: '点击观察结果即可切换。reason 仅为示例。',
}
</script>

# reconcilex

`pkg/k8s/reconcilex` 把 controller-runtime 调谐器作为一张阶段表来运行。所有 rc 控制器都基于它。包的 README [`pkg/k8s/reconcilex/README.md`](../../../../../pkg/k8s/reconcilex/README.md) 是完整指南；设计原因见 [ADR 0017](../../../../adr/0017-reconcile-with-watches-cache-and-one-status-write.md)。

## 它解决什么问题 {#the-problem-it-solves}

ADR 0017 的出发点是一个这样的控制器：每两秒轮询一次依赖，每次 pass 都从 API server 读取部分对象，还在 pass 中途写 status。每一项都会消耗 API 请求，并再次唤醒控制器。reconcilex 让低开销的做法成为最顺手的做法：

<Cards min="18rem">

<Card icon="i-lucide-radio" title="用 watch，不用定时器">

pass 由 watch 事件触发。`RequeueAt` 只用于真实的截止时间，并附带 `NOTICE:`。

</Card>

<Card icon="i-lucide-database" title="读缓存">

`Get` 和 `List` 读取缓存，并叠加控制器自己的写入。`GetLive` 只用于不可逆操作之前。

</Card>

<Card icon="i-lucide-save" title="只写一次 status">

阶段在内存中修改 status。runner 在最后统一 patch 一次，且只在有变化时写。

</Card>

<Card icon="i-lucide-table-properties" title="阶段拥有 condition">

每个阶段最多拥有一个 condition。`Ready` 是推导出来的，不归任何阶段所有。

</Card>

</Cards>

## 试一试阶段表 {#try-the-phase-table}

这是 README 快速开始中的 Widget。`PodReady` 依赖 `ImageResolved`，`Outdated` 使用 `FalseIsHealthy` 极性。切换某个观察结果，看看哪些 `Act` 步骤会运行，以及 `Ready` 如何推导。

<PhaseTableDemo :labels="demoLabels" />

演示说明了：

- `Observe` 总会运行，并且只读。`Act` 只在 `Needs` 中的每个 condition 都健康时运行。
- 依赖不健康时，健康的观察结果保持健康；不健康的观察结果变为 reason `Blocked`，消息为 `Waiting for <Need>: <message>`。
- 只有当所有计入 Ready 的 condition 都健康时，`Ready` 才为 True。否则它按 `ConditionSet.Types` 的顺序复制第一个不健康的计入 condition。
- `Outdated` 为 True 时不健康，但它不会拖住 `Ready`。

## 核心 API {#core-api}

控制器声明自己的 condition 集合和阶段表。下面是 README 的快速开始：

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

阶段 handler 实现它所需的步骤：

| 接口 | 方法 | 是否必需 |
| --- | --- | --- |
| `PhaseHandler[S]` | `Observe(S) (Observation, error)` | 阶段 `Owns` 某个 condition 时 |
| `Actor[S]` | `Act(S) (Observation, error)` | 维护类阶段必需；其他情况可选 |
| `Blocker[S]` | `Blocked(S, metav1.Condition) Observation` | 否 |

`ObserveFunc[S]` 和 `ActFunc[S]` 把普通函数包装成单步 handler。

### 一个真实的控制器 {#a-real-controller}

Credential 控制器 `internal/controllers/configs/credential/controller.go` 是最小的控制器之一，只有一个计入 Ready 的 condition 和一个阶段：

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

它的 `SetupWithManager` 为 Credential 引用的 Secret 名称注册了一个 `FieldIndex`，于是 Secret 事件只会唤醒使用它的 Credential，而不是依赖定时器。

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

一个阶段出错就会结束本次 pass：后续阶段不再运行，status 仍会写入，`Ready` 为 Unknown、reason 为 `ReconcileError`，错误进入工作队列退避重试。依赖不健康只是等待，不是错误。对持续存在的问题（例如 RBAC 请求被拒绝），应报告为不健康的观察结果。

## 添加控制器 {#add-a-controller}

<Steps>

<Step title="生成 API 脚手架" icon="i-lucide-box">

新类型用 `kubebuilder create api` 生成，添加 `+kubebuilder:rbac` marker，然后运行 `make manifests generate`。

</Step>

<Step title="规划包的布局" icon="i-lucide-folder-code">

放在 `internal/controllers/<group>/<obj>/`，包名为 `package <obj>ctrl`。`controller.go` 包含 condition 集合、阶段表和 `SetupWithManager`；`pass.go` 是 pass 状态；`watches.go` 放字段索引和映射函数；`finalizer.go` 放清理逻辑。其他文件命名为 `${mechanism}_${part}.go`。包名与别名遵循[包命名](../project-structure.md#package-naming)。

</Step>

<Step title="编写阶段" icon="i-lucide-list-ordered">

`Observe` 只读；`Act` 通过 `Pass`（`Create`、`Apply`、`Delete`、`PatchObject`）写入。`internal/objects` 和 `internal/models` 中的领域辅助函数接收普通的 `client.Client` 和 `client.Reader`，从不接收 `Pass`，并用 `conditions.BlockedError` 报告阻塞条件。

</Step>

<Step title="用 watch 唤醒" icon="i-lucide-radio">

对控制器读取的所有内容使用 `Owns`、`Watches`、`FieldIndex` 和 `NewWatchHandler`。每个 `RequeueAt` 调用以及每个 `GetLive` 或 `ListLive` 调用处都要写 `NOTICE:`，说明为什么 watch 或缓存无法覆盖。

</Step>

<Step title="检查归属" icon="i-lucide-shield-check">

阶段在使用按名称找到的子对象的 status、或在其中执行命令之前，先检查 `metav1.IsControlledBy`。

</Step>

</Steps>

`k8s/convergent-reconcile` 和 `k8s/watch-cache-exceptions` 这两条 [alint](alint.md) 规则会按这些规则审查控制器。`RequeueAt` 调用处缺少 `NOTICE:` 是最常见的发现。

## 测试控制器 {#test-a-controller}

| 测试对象 | 方法 |
| --- | --- |
| handler 的单个步骤 | `reconcilextest.NewPass(t, obj, objs...)`（自定义类型用 `NewPassFromClient`）在 fake client 上构造一次 pass，然后直接调用 `Observe`、`Act` 或 `Blocked` |
| Ready 推导 | `ConditionSet.DeriveReady` 是纯函数，直接测试 |
| 完整 pass | 使用 controller-runtime 的 fake client 和 `interceptor.Funcs` 模拟滞后的缓存或失败的调用 |
| API server 行为 | envtest，`make test-integration-run` |
| 示例 | `go test -run Example ./pkg/k8s/reconcilex/`；`go doc -ex ./pkg/k8s/reconcilex` 可列出它们 |
