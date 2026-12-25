# Workspace 控制平面 —— Go 生态选型与依赖裁决评审

> **Migration notice (2026-12-25):** the `internal/` package paths below predate the
> process-zone restructure. `internal/runtime/platform` is now `internal/k8s/podspec`,
> `internal/runtime/rckube` is `internal/rckube/supervisor` (with `shell`, `editsession`,
> and `install` split out), `internal/execution` is `internal/common/process` and
> `internal/k8s/podexec`, `internal/lifecycle` is `internal/common/lifecycle` and
> `internal/rckube/actions`, `internal/storagearchive` is `internal/objects/workspaces/archive`,
> `internal/repositoryaccess` and `internal/worktrees` are under `internal/objects/repositories/`,
> and the Pod-side protocol servers are `internal/datad/{envdserver,execdserver,sshserver,deviceserver}`.
> See the AGENTS.md project structure for the current layout.

> **范围**：面向 `internal/controllers/workspaces/` 重构，基于实证对 Go 1.27.4 标准库、现有 `go.mod` 直接/间接依赖以及同类 Go Kubernetes Operator（`cloudnative-pg`、`cluster-api`、`envoyproxy/gateway`、`kubevirt`、`openkruise`、`fluxcd`、`kubernetes-sigs/agent-sandbox`）进行生态摸底与裁决。
> **配套文档**：[正式 Spec](2026-12-18-workspaces-controller-refactor-spec.md) | [架构设计](2026-12-18-workspaces-controller-refactor-design.md)

---

## 1. 核心结论：无需新增任何外部运行时依赖（且可移除 2–3 个旧依赖）

`rc` 当前已运行在 **Go 1.27.4** 上，并已具备 `sigs.k8s.io/controller-runtime v0.25.3`、`k8s.io/* v0.37.4`、`pkg/k8s/reconcilex`、`cel-go`、`otter/v2`、`failsafe-go`、`doublestar/v4`、`goleak` 与 `k8s.io/component-helpers`。

对标同类项目依赖清单与本地调用点的结论如下：
- **控制器 Patch、多层配置合并与特性编排均无需引入新的第三方运行时框架**——事实上，成熟的 K8s Operator 在各自生态之外都会主动避开第三方 Patch/DI/配置框架。
- **`go.mod` 中有 3 个现有直接依赖可以移除**，因为标准库或显式代码能够更干净地替代它们：
  1. `dario.cat/mergo v1.0.2`（全仓仅 1 处调用：`internal/managerconfig/defaults.go:392` —— 强迫做一次 JSON 往返 + 自定义反射转换器，且静默吞掉错误）。
  2. `github.com/sourcegraph/conc v0.3.0`（全仓仅 1 处调用：`internal/datad/sandbox/protocol/ssh/server.go:139` —— 一个 5 行的 `panics.Catcher`，直接用 `defer recover()` 即可替代）。
  3. `github.com/google/uuid v1.6.0` —— 已被 Go 1.27 新增标准库 `import "uuid"`（RFC 9562 `New`、`NewV4`、`NewV7`、`Parse`）取代。
- **最高杠杆来自用好仓库已有资产**：`pkg/k8s/reconcilex`（升级至 Go 1.27 泛型方法）、`pkg/k8s/conditions`、`pkg/k8s/volumeclaim`、`controller-runtime`（`client.IgnoreNotFound`、`client.IgnoreAlreadyExists`），以及 **Go 1.27 标准库**（泛型方法、结构体字面量字段选择器、`new(expr)`、`cmp.Or`、`errors.AsType[T]`、`uuid`、`encoding/json/v2`、`testing/synctest` + `httptest.NewTestServer`、`runtime/pprof` `goroutineleak`）。

---

## 2. 三档裁决矩阵（按问题域划分）

### 域 1：K8s 控制器 Patch、Condition、SSA 与 Reconcile 编排

| 候选方案 | 同类项目共识 | 裁决 | 关键细节（接入接缝 / 触发条件 / 踩坑点） |
| --- | --- | --- | --- |
| **`pkg/k8s/reconcilex` + `sigs.k8s.io/controller-runtime`（`v0.25.3`）** | CNPG、Envoy Gateway、OpenKruise、agent-sandbox 通用基线 | **立即采用** | **接缝**：将 `internal/controllers/workspaces/` 中全部 5 个 Reconciler 统一迁至 `reconcilex.Runner[T]` + `Scope[T]`（`Flush`/`Checkpoint`）+ `Kube`（`GetLive`/`EnsureOwned`/`DeleteIfExists`）。用 `client.IgnoreNotFound`/`client.IgnoreAlreadyExists` 替换 30 处手写 `!IsNotFound` 与 3 处 `!IsAlreadyExists`。新增 `Scope.RequeueAfter(d)`（约 25 行）。仅当多个控制器或用户共同维护同一对象上的互不相交字段时才使用 `client.Apply`（SSA）。 |
| **`k8s.io/component-helpers`（`v0.37.4`，直接依赖）** | 选择性采用（仅资源计算：OpenKruise、KubeVirt） | **立即采用（限定范围）** | **接缝**：严格限定于 `pod_resize.go` / `pkg/k8s/podresize` 中的 Pod 资源计算（`k8s.io/component-helpers/resource`），不作为 Patch 或编排库使用。 |
| **`github.com/fluxcd/pkg/runtime/patch`** | 仅 Flux 生态；CNPG、Envoy、OpenKruise、KubeVirt、CAPI 均未采用 | **避坑 / 不采用** | **踩坑点**：与 `pkg/k8s/reconcilex.Scope[T]` 重叠约 90%，引入 Flux 专属 `kstatus`/meta 约定，并带来与 `controller-runtime v0.25.3` 的版本锁定冲突。 |
| **`sigs.k8s.io/cluster-api/util/patch`** | 仅 CAPI 生态；非 CAPI Operator 均未采用 | **避坑 / 不采用** | **踩坑点**：位于单体模块 `sigs.k8s.io/cluster-api` 内，会连带拉入 CAPI Condition Schema 与锁定版 K8s 依赖，且与 `reconcilex.Scope[T]` 功能重复。 |

### 域 2：分层配置合并、特性门控与控制器装配

| 候选方案 | 同类项目共识 | 裁决 | 关键细节（接入接缝 / 触发条件 / 踩坑点） |
| --- | --- | --- | --- |
| **显式强类型 Go 合并（`cmp.Or`）+ `internal/managerconfig.Store`** | CNPG、Envoy Gateway、OpenKruise、KubeVirt、CAPI、agent-sandbox 主流做法 | **立即采用** | **接缝**：将已在 `internal/managerconfig/load.go` 中使用的显式强类型 `merge*` 辅助函数推广到 `internal/managerconfig/defaults.go` 中的 `DefaultsConfig`。在 `internal/workspacemodel.ConfigSnapshot` + `Resolver` 后封装 `Store.Current()`，使全部 5 个 Reconciler 每次调谐消费同一份不可变快照。 |
| **`k8s.io/component-base/featuregate`（`v0.37.4`，间接依赖）** | K8s 原生 CLI Alpha/Beta/GA 门控强共识（CAPI、OpenKruise、Kubebuilder） | **待触发再采用** | **触发条件**：当 `cmd/rc-manager` 需要引入 K8s 标准 `--feature-gates=Foo=true` CLI 参数并执行 Alpha→Beta→GA 废弃生命周期约束时，再将其提升为直接依赖。动态对象级 CEL/百分比灰度仍由 `internal/managerconfig/rollout.go` 负责。 |
| **`github.com/knadh/koanf/v2`** | K8s Operator 中无采用 | **待触发再采用** | **触发条件**：仅当 `rcctl` 或非 K8s 守护进程需要对接超过 3 种异构配置源（TOML/Vault/Consul/env）且不涉及 K8s `apimachinery` 类型（`metav1.Duration`、`resource.Quantity`）时再考虑。 |
| **`dario.cat/mergo`（`v1.0.2`，直接依赖）** | 现代 K8s Operator 普遍规避 | **避坑 / 移除** | **踩坑点**：全仓仅 1 处调用（`internal/managerconfig/defaults.go:392`）；错误对待指向 `false` 的 `*bool`，被迫做 JSON 往返以避免指针别名共享，静默忽略合并错误且依赖反射。用显式强类型合并替换并从 `go.mod` 删除。 |
| **`github.com/spf13/viper`** | 7 个同类 Operator 全部规避 | **避坑 / 不采用** | **踩坑点**：传递依赖庞大、全局单例反模式、大小写不敏感键扁平化会破坏 K8s 标签/注解键，且与 `sigs.k8s.io/yaml` 契合度差。 |
| **`github.com/open-feature/go-sdk`** | K8s 控制平面 Operator 中无采用 | **避坑 / 不采用** | **踩坑点**：面向外部 SaaS/网络开关提供方；在 Reconcile 循环内发起网络请求会破坏确定性并增加延迟。`managerconfig.Rollouts` 已基于 ConfigMap 提供确定性的 CEL/分桶评估。 |
| **`go.uber.org/fx`** | 7 个同类 Operator 全部规避 | **避坑 / 不采用** | **踩坑点**：与 `controller-runtime` 的 `ctrl.Manager` 生命周期（选主、缓存同步、优雅退出顺序）冲突，破坏 `+kubebuilder:scaffold` 体验，且将编译期装配错误延迟为运行期 `dig` panic。保持 `cmd/rc-manager` 中显式的 `reconcilex.RegisterAll`。 |

### 域 3：有界缓存、退避与弹性机制

| 候选方案 | 同类项目共识 / `rc` 基线 | 裁决 | 关键细节（接入接缝 / 触发条件 / 踩坑点） |
| --- | --- | --- | --- |
| **标准库 `sync.RWMutex` + 有界 `map`** | 已用于 `internal/managerconfig/cel.go`（`celProgramCache`，上限 512） | **立即采用** | **接缝**：继续用于低基数、读多写少的控制器缓存（`celProgramCache`）。零后台 goroutine、命中零分配、天然兼容 `goleak` 与 `synctest`。 |
| **`github.com/maypok86/otter/v2`（`v2.4.0`，直接依赖）** | 已用于 `internal/datad/gateway/{auth,ratelimit}.go` | **立即采用（仅网关/热缓存）/ 小型全局缓存避坑** | **接缝**：继续留在 `internal/datad/gateway/`，搭配 `funcClock`（`Tick() == nil`）或显式 `StopAllGoroutines()`。**踩坑点**：没有 `Close()`；默认时钟会启动后台 ticker goroutine，导致 `goleak` 报错并卡住 `testing/synctest` 气泡。切勿用于包级全局 `celProgramCache`。 |
| **`github.com/hashicorp/golang-lru/v2`** | 需要无 goroutine 真 LRU 时的主流选择 | **待触发再采用** | **触发条件**：仅当 `celProgramCache`（或新控制器缓存）在超过 512 个不同键时因整表 `clear()` 出现抖动、确实需要零后台 goroutine 的 O(1) 真 LRU 时再引入。 |
| **`k8s.io/client-go/util/flowcontrol`（`Backoff`）** | 已包含在 `client-go v0.37.4` 中 | **待触发再采用** | **触发条件**：保留 `internal/workspaceadmission.admissionRetries`（75 行清晰代码，精确返回剩余 `RequeueAfter`）。仅当第 3 个控制器包也需要按 key 指数退避 + GC 时再切换至 `flowcontrol.Backoff`。 |
| **`github.com/failsafe-go/failsafe-go`（`v0.9.8`，直接依赖）** | 已用于 `gateway/auth.go` 与 `rckube/services.go` | **立即采用（阻塞式 RPC/服务）/ 控制器与 S3 避坑** | **踩坑点**：退避期间会阻塞调用 goroutine——切勿用于 K8s Reconciler（必须返回 `ctrl.Result{RequeueAfter}`）。同时也**绝不要**套在 `internal/storagearchive/` 的 `aws-sdk-go-v2` S3/STS 调用外层，后者已内置自适应重试中间件（叠加会引发乘法级重试风暴）。 |
| **`github.com/cenkalti/backoff/v7`（间接依赖）** | 与 `failsafe-go` 重叠 | **避坑 / 不采用** | **踩坑点**：不要提升为直接依赖；与 `failsafe-go/retrypolicy`（阻塞式）和 `flowcontrol.Backoff`（有状态）100% 冗余。 |

### 域 4：Go 1.27 标准库现代化、Glob 匹配、并发与测试

| 候选方案 | 同类项目共识 / `rc` 基线 | 裁决 | 关键细节（接入接缝 / 触发条件 / 踩坑点） |
| --- | --- | --- | --- |
| **Go 1.27 标准库（`new(expr)`、`cmp.Or`、`errors.AsType[T]`、`slices`/`maps`、`errors.Join`、`sync.WaitGroup.Go`）** | 现代 Go 通用基线 | **立即采用** | **接缝**：删除 3 处重复的 `boolPointer` 辅助函数（`workspace_controller.go:2183`、`rcctl/...`），用 `new(expr)` 替代 `lo.ToPtr` 和新增 `ptr.To`（保留 `k8s.io/utils/ptr.Deref` 做 nil 安全解引用）。将 `pkg/k8s/volumeclaim/claim.go` 中残留的 `errors.As` 替换为 `errors.AsType[T]`。触及代码优先用 `cmp.Or`、`slices.ContainsFunc`、`maps.*`；`samber/lo` 仅保留给 `lo.Map`/`lo.Filter`/`lo.Uniq`。 |
| **`testing/synctest` + `httptest.NewTestServer`（Go 1.25–1.27 标准库）** | 确定性计时器/并发/HTTP 测试的新标准 | **立即采用（纯 Go 与内存 HTTP 单元测试）** | **接缝**：在纯 Go 退避/计时器/并发/HTTP 单元测试中采用 `synctest.Test`、`synctest.Sleep` 与 `httptest.NewTestServer`（`internal/workspaceadmission`、`pkg/syncx`、`internal/runtime/rckube/services_test.go`、`internal/datad/gateway`）。对 envtest、真实 TCP socket 或子进程测试**避坑/不采用**（非持久阻塞）。 |
| **Go 1.27 泛型方法（`golang/go#77273`）与结构体字面量字段选择器（`golang/go#9859`）** | Go 1.27 默认发布（已在 `go1.27.5` 验证） | **立即采用** | **接缝**：直接在具体类型 `reconcilex.Kube` 和 `reconcilex.Scope[T]` 上定义类型安全的泛型方法（`kube.GetLive[*corev1.Pod](ctx, key)`、`scope.Adopt(ctx, pod, mutate)`、`kube.AwaitDeleted[*batchv1.Job](ctx, key)`）。注意：泛型方法无法满足接口方法，接收者保持具体类型。借助 `go fix`（`embedlit`、`atomictypes`）现代化 K8s 对象字面量。 |
| **标准库 `import "uuid"`（Go 1.27）对比 `github.com/google/uuid`** | RFC 9562 新标准库包（`New`、`NewV4`、`NewV7`、`Parse`） | **立即采用（移除 `google/uuid`）** | **接缝**：将标准 UUID 生成/解析迁移至标准库 `uuid`（执行/构建/快照 ID 使用按时间可排序的 `uuid.NewV7()`），随后从 `go.mod` 删除 `github.com/google/uuid`。 |
| **`encoding/json/v2` 与 `encoding/json/jsontext`（Go 1.27）** | Go 1.27 转正为稳定 API | **立即采用（渐进式）** | **接缝**：在 `pkg/utils/digest`、`envspec` 和 `managerconfig` 等需要拒绝重复键、严格 UTF-8 或函数式选项的严格 JSON 编解码场景采用 v2。 |
| **`runtime/pprof` `goroutineleak` profile（Go 1.27 GA）与 `net/http` `ConnectionState()` ALPN** | Go 1.27 GA | **立即采用（后续切片）** | **接缝**：在 `rc-manager` 与 `rc-kube` 暴露 `/debug/pprof/goroutineleak` 以支持基于 GC 的泄漏检测；利用 `net/http` 新增的 `ConnectionState() tls.ConnectionState` ALPN 支持简化 `pkg/tlsmux` 中 `PeekedConn` 的 HTTP/2 变通方案。 |
| **`github.com/goccy/go-yaml` 与 `github.com/danielgtaylor/huma/v2`** | 2025–2026 高信号 Go 生态项目 | **待触发再采用** | **触发条件**：仅当 CLI/`envspec` 需要行列号诊断或 AST/YAMLPath 编辑时引入 `goccy/go-yaml`（K8s CRD 保持 `sigs.k8s.io/yaml`）；仅当 OpenAPI 3.1 REST 面超出 `pkg/echox` + `connectrpc` 承载能力时再引入 `huma/v2`。 |
| **标准库 `path.Match` 对比 `github.com/bmatcuk/doublestar/v4`（`v4.10.7`，直接依赖）** | 两者均已在 `rc` 中使用 | **立即采用（按域分工）** | **接缝**：扁平 K8s 名称继续使用 `path.Match`（`RuntimeDefinition`、`managerconfig/rollout.go` —— 符合 CRD 文档契约）；递归文件系统 glob 严格使用 `doublestar/v4`（`rckube/session_ignore.go`、`pkg/execd`）。在 CRD 显式声明支持 `{a,b}` 花括号分支前，**暂缓**将命名空间 glob 切到 `doublestar`。 |
| **`go.uber.org/goleak`（`v1.3.0`，直接依赖）** | 已用于 5 个测试文件 | **立即采用（限定范围）** | **接缝**：网络/守护进程包保留 `goleak.VerifyTestMain(m)`（`pkg/tlsmux`、`pkg/syncx`、`internal/datad/gateway`、`rckube`）。新建纯 Go 并发单元测试优先使用 `testing/synctest`，从而保留 `t.Parallel()` 且无需维护全局 HTTP/2 忽略列表。 |
| **`github.com/google/go-cmp/cmp`（`v0.7.0`，间接依赖）** | 大型 K8s 结构体 Diff 常用 | **待触发再采用** | **触发条件**：仅当 `PodSpec`/规划器 golden-diff 测试用 `testify/assert.Equal` 输出难以阅读时，才将其提升为测试专用的直接依赖。 |
| **`github.com/sourcegraph/conc`（`v0.3.0`，直接依赖）** | 已被 Go 1.25+ `sync.WaitGroup.Go` + `x/sync/errgroup` 取代 | **避坑 / 移除** | **踩坑点**：全仓仅 1 个文件使用（`internal/datad/sandbox/protocol/ssh/server.go:139`）用于 5 行 `panics.Catcher`。替换为 4 行 `defer recover()` 并从 `go.mod` 删除。 |

---

## 3. 精确映射：各库/包如何改造 `workspaces`

| 目标区域 / 文件簇 | 采用的库 / 包 | 精确改造内容 |
| --- | --- | --- |
| `internal/controllers/workspaces/` 全部 5 个 Reconciler | `pkg/k8s/reconcilex`（`Runner`、`Scope`、`Kube`、新增 `Scope.RequeueAfter`、`ClockOrReal`）+ `controller-runtime`（`client.IgnoreNotFound`、`client.IgnoreAlreadyExists`） | 替换 29 处手写 `Status().Update`/`Patch`、30 处手写 `!IsNotFound`、28 处 `SetControllerReference`、7 处手写 Finalizer、5 处 `clock()` 辅助函数，以及 `reconciledGeneration` context 偷运。 |
| `pvc_binding.go`、`pvc_failure.go`、`pvc_resize.go` | `pkg/k8s/volumeclaim` + Go 1.26 `errors.AsType[T]` | 将 `BindsOnFirstConsumer` 与 `FindProvisioningFailure(ctx, reader, pvc)` 迁入 `pkg/k8s/volumeclaim`；删除全部 `(&WorkspaceReconciler{Client: r.Client})` 临时造假调用。 |
| `podReady`、`podUnschedulable`、`runtimePodTerminal`、24 处 `meta.SetStatusCondition` | `pkg/k8s/conditions`（新增 `IsPodTerminal`） | 删除单行直通包装函数；统一采用 `conditions.IsPodReady`、`conditions.PodUnschedulable`、`conditions.IsPodTerminal`、`conditions.Set`。 |
| `internal/managerconfig/defaults.go` 与 `load.go` | Go 1.27 `cmp.Or` + 显式强类型 `merge*` 辅助函数 | 用无反射的强类型合并 + 克隆辅助函数替换 `dario.cat/mergo`（`mergeStruct`）；从 `go.mod` 移除 `dario.cat/mergo`。 |
| `storage_archive_pod.go`、`workspace_controller.go`、`workspace_docker.go` | Go 1.26 `new(expr)` + `k8s.io/utils/ptr.Deref` | 删除 `boolPointer` 辅助函数，将 `lo.ToPtr` 与新增 `ptr.To` 替换为 `new(expr)`。 |
| `internal/controllers/workspaces/runtime_definition.go` | `internal/managerconfig`（共享 `path.Match` 辅助函数）+ `slices.ContainsFunc` | 将命名空间 glob 匹配去重收敛到 `managerconfig` 同时保持 `path.Match` CRD 语义；用 `slices.ContainsFunc` 替换 `lo.ContainsBy`。 |
| `internal/storagearchive/`（抽离后） | `aws-sdk-go-v2`（内置自适应重试）+ `sync/atomic.Pointer` | 基于合并后的 `managerconfig.Store` 构建可热替换的响应式 `StorageArchiveClient`；切勿在 AWS SDK 重试外再叠加 `failsafe-go`。 |
| `internal/workspaceadmission/` 与纯计时器单元测试 | `testing/synctest`（Go 1.25+ 标准库） | 在纯 Go 退避与并发单元测试中用确定性的 `synctest.Test` 气泡替代 `time.Sleep` / 假时钟样板。 |
| `internal/datad/sandbox/protocol/ssh/server.go`（清理） | Go 标准库 `defer recover()` | 移除全仓唯一一处 `panics.Catcher` 并从 `go.mod` 删除 `github.com/sourcegraph/conc`。 |

---

## 4. 有序落地批次与交接

1. **批次 A（Slice 0–1）**：新增 `reconcilex.Scope.RequeueAfter` + `ClockOrReal`，将 `BindsOnFirstConsumer`/`FindProvisioningFailure` 迁入 `pkg/k8s/volumeclaim`、将 `IsPodTerminal` 迁入 `pkg/k8s/conditions`，将 `WorkspaceWarmPoolReconciler` 迁入 `reconcilex`，并在触及文件中用 `new(expr)` 替代 `boolPointer`。
2. **批次 B（Slice 2）**：在 `internal/managerconfig/defaults.go` 中用显式强类型 `cmp.Or` 合并替代 `dario.cat/mergo`（从 `go.mod` 删除 `mergo`），引入 `ConfigSnapshot`/`ExecStore`/`HotMountPodStore`/`WarmPoolStore`/`RuntimePod`，并在一次精简清理提交中删除 `sourcegraph/conc`。
3. **批次 C（Slice 3–6）**：抽离 `internal/storagearchive` 与 `internal/workspaceruntime`，为新增纯 Go 退避/状态机测试采用 `testing/synctest`，并完成 `WorkspaceExec`、`WorkspaceRetention`、`WorkspaceEnvironment` 与 `Workspace` 向 `reconcilex` 的迁移。

**下一步交接**：进入 `imitate-code-taste`（设计 `ConfigSnapshot`、`RuntimePod`、`ExecStore`/`HotMountPodStore`/`WarmPoolStore` 与 `features.Feature` 的精确 Go 签名与门面），或在 `polish-repo` 独立 worktree 中直接执行 **Slice 0**。

---

## 5. 2025–2026 同类 Go 项目 `go.mod` 雷达（11 仓样本）

审计了 11 个活跃的 2025–2026 Go 仓库（`envoyproxy/gateway`、`coder/coder/v2`、`tailscale/tailscale`、`caddyserver/caddy/v2`、`kubernetes-sigs/agent-sandbox`、`ollama/ollama`、`charmbracelet/crush`、`modelcontextprotocol/go-sdk`、`pocketbase/pocketbase`、`cli/cli/v2`、`VictoriaMetrics`、`prometheus`）。

**宏观趋势**：头部 Go 项目都在积极瘦身 `go.mod`（`modelcontextprotocol/go-sdk` 约 7 个直接依赖；`kubernetes-sigs/agent-sandbox` 约 30 个精简依赖；`pocketbase` 弃用 Echo 转回标准库 `net/http` + `log/slog`），同时充分依赖 Go 1.25–1.27 标准库。`rc` 在 `go.yaml.in/yaml/v4`、`cel.dev/cel-go`、`connectrpc/v2`、`coder/websocket`、`otter/v2`、`failsafe-go`、`automemlimit` 与 `otel v1.48` 上已领先多数同行。

### 值得在 `rc` 全仓后续关注的高信号库

| 依赖库 | 同类项目佐证（`go.mod`） | `rc` 目标接入接缝 |
| --- | --- | --- |
| **`github.com/felixge/fgprof`** | `kubernetes-sigs/agent-sandbox`、`prometheus/prometheus` | 在 `cmd/rc-manager` 与 `cmd/rc-kube` 中与 `/debug/pprof/goroutineleak` 并列挂载，用于慢调谐与阻塞 I/O 的 on-CPU + off-CPU 全墙钟采样。 |
| **`github.com/charlievieth/fastwalk`** | `charmbracelet/crush` | 在 `envbuild/pkg/fslayer` rootfs 快照/diff 热路径作为 `filepath.WalkDir` 的并行直接替代。 |
| **`charm.land/fang/v2`**（+ `lipgloss/v2` / `bubbletea/v2`） | `charmbracelet/crush` | 直接包装 `cmd/rcctl` 现有的 `cobra` 命令，获得更佳的帮助排版、错误渲染与 manpage（亦可现代化替换 `briandowns/spinner` + `go-pretty`）。 |
| **`github.com/google/jsonschema-go`** | `modelcontextprotocol/go-sdk` | 由 Google 维护的精简 JSON Schema 生成/校验库，可用于 `envspec` 或 `rcctl` Schema（优于间接依赖 `invopop/jsonschema`）。 |
| **`github.com/ncruces/go-sqlite3`** / **`modernc.org/sqlite`** | `charmbracelet/crush` / `pocketbase` | 无 CGo 嵌入式 SQLite 标准方案，若 `rc-kube` 或 `rcctl` 未来需要本地持久化状态/历史，可在不破坏 `CGO_ENABLED=0` 的前提下采用。 |
