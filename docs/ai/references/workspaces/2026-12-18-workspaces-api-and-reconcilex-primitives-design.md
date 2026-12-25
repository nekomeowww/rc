# Workspaces 导出 API、控制流与 `pkg/k8s/reconcilex` Operator 框架演进

> **Migration notice (2026-12-25):** the `internal/` package paths below predate the
> process-zone restructure. `internal/runtime/platform` is now `internal/k8s/podspec`,
> `internal/runtime/rckube` is `internal/rckube/supervisor` (with `shell`, `editsession`,
> and `install` split out), `internal/execution` is `internal/common/process` and
> `internal/k8s/podexec`, `internal/lifecycle` is `internal/common/lifecycle` and
> `internal/rckube/actions`, `internal/storagearchive` is `internal/objects/workspaces/archive`,
> `internal/repositoryaccess` and `internal/worktrees` are under `internal/objects/repositories/`,
> and the Pod-side protocol servers are `internal/datad/{envdserver,execdserver,sshserver,deviceserver}`.
> See the AGENTS.md project structure for the current layout.

> **范围**：重构后 Workspace 相关包的精确 Go API 契约与单错误控制流蓝图，并配套面向跨控制器（`workspaces/`、`repositories/`、`configs/`、`needy/`、`devices/`）的 `pkg/k8s/reconcilex` 及兄弟 `pkg/k8s/*` 包演进方案。
> **配套文档**：[正式 Spec](2026-12-18-workspaces-controller-refactor-spec.md) | [架构设计](2026-12-18-workspaces-controller-refactor-design.md) | [Go 生态选型评审](2026-12-18-workspaces-ecosystem-scouting-review.md)

---

## 第一部分：`pkg/k8s/*` Operator 框架演进（跨控制器原语）

> **晋升门槛**：只有当某个模式在 **2 个及以上控制器包**（`workspaces`、`repositories`、`configs`、`needy`、`devices`）中具体重复出现，且能做到 **零 CRD 耦合** 时，才允许进入 `pkg/k8s/*`。

### 1.1 `pkg/k8s/reconcilex` 新增能力（6 个高杠杆原语）

| 原语 | 跨控制器实证（≥2 个包） | 具体 API 形态 |
| --- | --- | --- |
| **`Scope.RequeueAfter(d)` 与 `Scope.RequeueUntil(deadline)`** | `workspaces/`（retention `earlierResult`、environment `defer retryAfter`、workspace 重入队合并）、`needy/`（`needy_namespace_controller`）、`devices/`（`device_controller`） | `Scope[T]` 上的非短路、最早正时长优先的重入队提示；当 `retErr == nil` 时在 `Runner.reconcile` 中与 `ResultFromError(runErr)` 折叠合并。 |
| **`ClockOrReal(clk)` + `WithClock[T]` + `Scope.Now()`** | `workspaces/`（5 处重复）、`needy/`（2 处重复）、`devices/`（1 处重复） | 统一采用 `k8s.io/utils/clock.PassiveClock`：`ClockOrReal(clk)`、`Runner` 选项 `WithClock[T](clk)`、`Scope` 选项 `WithScopeClock[T](clk)`，对外暴露 `Scope.Clock()` / `Scope.Now()`。 |
| **强类型 `ConditionError` + `WithOnConditionError[T]`** | `workspaces/`（`planRejection` 迫使 8+ 个函数返回双错误 `(plan, *planRejection)`）、`devices/`（`planError{Reason, Err}`）、`needy/`（`wait`/`fail`） | `ConditionError{Reason, Message, RequeueAfter, Err}`，提供 `PermanentRejection(reason, msg)` 与 `RetryableRejection(reason, msg, after)`（由 `IsControlError` 识别）。`Runner` 选项 `WithOnConditionError[T](func(*Scope[T], *ConditionError))` 无反射地将其映射为 CRD `Ready=False`，刷新 `Scope` 并返回 `ctrl.Result{RequeueAfter}`。 |
| **`Kube.Adopt` / `Scope.Adopt`** | `workspaces/warmpool_controller.go` 与 `devices/device_controller.go`（`tryAdoptWarmPod`）中存在完全一致的 WarmPool Pod + PVC 所有权转移 | `(k *Kube) Adopt(ctx, newOwner, target client.Object, mutate func() error) error`：清空 `OwnerReferences`，通过 `k.scheme` 设置新控制者引用，执行 `mutate`，并保留 `ResourceVersion` 发起 CAS `Update`，确保并发认领收到 `Conflict`。 |
| **强类型 `FieldIndex[T]` + `EnqueueMapper`** | `repositories/`（`worktree_controller`、`worktree_watch`）与 `workspaces/`（4 个 Reconciler / 8 处调用） | 泛型 `FieldIndex[T client.Object]`（`Field`、`NewObj`、`Extract func(T) []string`），提供 `Register(ctx, mgr)`、`Matching(val) client.MatchingFields` 与 `EnqueueMapper(reader, listFactory, keyFn)`，消除无类型 `client.Object` 类型断言。 |
| **`RegisterIf` 与 `HasGVK`** | `cmd/rc-manager/main.go`（条件注册 ConfigMap watcher、可选 `needy` 控制器）、`workspaces/` 与 `devices/`（可选 DRA `ResourceClaimTemplate` watch） | `RegisterIf(enabled bool, name string, setup func(ctrl.Manager) error) Registration`（禁用时 `RegisterAll` 跳过）；`HasGVK(mgr ctrl.Manager, gvk schema.GroupVersionKind) bool` 基于 RESTMapper + `!meta.IsNoMatchError(err)` 探测。调用点显式可见，零隐式魔法。 |

> **已存在原语**：`Kube.AwaitDeleted`（`pkg/k8s/reconcilex/wait.go`）—— 后续若 `repositories/` 与 `workspaces/` 的删除阻塞循环迁移至 `Runner`，可按需扩展 `AwaitOption`（`WithLiveCheck()`、`WithOwnerCheck(owner)`）。

### 1.1.1 Go 1.27 泛型方法与 `Kube`/`Scope[T]` 统一命名语法

在 `reconcilex.Kube`、`reconcilex.Scope[T]` 与各领域 Store 之间统一采用一套动词语法：
- **无修饰读取** = 实时 `APIReader`（默认强一致）；**`Cached`** = 显式 Informer 缓存读取（在调用点明确标识最终一致性）。
- **`One` / `Many` / `All`** = 显式基数（`GetOne`、`ListMany`、`DeleteOne`、`DeleteAll`）。
- **自然介词**（`For`、`Of`、`In`、`Into`、`With`、`Over`）仅在有助于澄清目标关系时使用，避免机械地到处追加 `For` 后缀。

得益于 Go 1.27 在具体接收者类型上支持**泛型方法**（`golang/go#77273`，已在 `go1.27.5` 验证），`reconcilex.Kube` 与 `reconcilex.Scope[T]` 可直接在接收者上暴露类型安全的泛型方法（既有的 `GetLive`/`GetCached` 可平滑废弃迁移）：

```go
// 定义在 *reconcilex.Kube 上（具体接收者 —— 泛型方法无需满足接口）：
func (k *Kube) GetOne[T client.Object](ctx context.Context, key client.ObjectKey) (T, error)
func (k *Kube) GetCachedOne[T client.Object](ctx context.Context, key client.ObjectKey) (T, error)
func (k *Kube) ListMany[L client.ObjectList](ctx context.Context, opts ...client.ListOption) (L, error)
func (k *Kube) ListCachedMany[L client.ObjectList](ctx context.Context, opts ...client.ListOption) (L, error)
func (k *Kube) DeleteOne[T client.Object](ctx context.Context, obj T, opts ...client.DeleteOption) (bool, error)
func (k *Kube) AwaitDeleted[T client.Object](ctx context.Context, key client.ObjectKey, after time.Duration, opts ...AwaitOption) error
func (k *Kube) Ensure[T client.Object](ctx context.Context, desired T, mutate func(T) error) (bool, error)
func (k *Kube) EnsureOwnedBy[T client.Object](ctx context.Context, owner client.Object, desired T, mutate func(T) error) (bool, error)
func (k *Kube) AdoptInto[T client.Object](ctx context.Context, newOwner client.Object, target T, mutate func(T) error) error

// 定义在 *reconcilex.Scope[Owner] 上：
func (s *Scope[Owner]) EnsureOwned[Child client.Object](ctx context.Context, desired Child, mutate func(Child) error) (bool, error)
func (s *Scope[Owner]) Adopt[Child client.Object](ctx context.Context, target Child, mutate func(Child) error) error
```

调用点收益：
- `pod, err := kube.GetOne[*corev1.Pod](ctx, key)` 直接执行实时 `APIReader` 读取，无需在每个调用点预先声明零值 `corev1.Pod` 变量；`cm, err := kube.GetCachedOne[*corev1.ConfigMap](ctx, key)` 显式标明 Informer 缓存读取语义。
- `err := scope.Adopt(ctx, warmPod, func(p *corev1.Pod) error { ... })` 自动推导 `Child = *corev1.Pod`，并保持修改回调强类型安全。
- 单次读写/删除直接下沉到 `Kube`，使领域 Store（`ExecStore`、`HotMountPodStore`、`WarmPoolStore`）严格聚焦于多步领域不变量与标签/索引契约。

### 1.2 兄弟 `pkg/k8s/*` 包新增能力

- **`pkg/k8s/volumeclaim`**：
  - **新增 `EnsureSize` + `ObserveResize` + `AllowsExpansion`**，返回强类型 `ResizeResult{State, Capacity, Message}`（`Ready`、`ShrinkUnsupported`、`Rejected`、`Expanding`、`FileSystemResizePending`、`ResizeError`）—— 统一 `workspaces/pvc_resize.go` 与 `repositories/{repository,worktree}_controller.go`，同时允许各领域按自身策略映射 `FileSystemResizePending`。
  - *顺手清理*：用已有的 `volumeclaim.PodUsesClaim` 和 `volumeclaim.ActivePodsUsingClaim` 替换 `repositories/worktree_controller.go:785` 与 `repositories/holders.go:79`。
  - *暂缓下沉*：`BindsOnFirstConsumer` 与 `FindProvisioningFailure` 目前仅在 `workspaces/` 中有调用方（先将 `persistentVolumeClaimFailure` 改为接收 `client.Reader` 的纯函数；待 `repositories/` 或 `devices/` 也需要时再晋升到 `pkg/k8s/volumeclaim`）。
- **`pkg/k8s/conditions`**：
  - **新增 `IsPodTerminal(pod *corev1.Pod) bool`** —— 在 **3 个** 控制器包（`needy/`、`repositories/`、`workspaces/`）及 `pkg/k8s/volumeclaim` 中重复出现。
  - **新增 `SetOrRemove`** —— 统一 `repositories/` 与 `workspaces/` 中的 `DeletionBlocked` Condition 管理。
  - *顺手清理*：在 `repositories/{repository,worktree}_controller.go` 中采用已有的 `conditions.ReadyAtGeneration`。

### 1.3 明确“禁止放入 `pkg/k8s/`”的护栏

以下内容保持领域本地化，确保 `pkg/k8s/reconcilex` 小巧、锋利且零魔法：
1. `oneShotJobRunner`（`repositories/oneshot_job.go` —— 单包使用，与 `holdset` 及保留期 TTL 耦合）。
2. `admissionRetries` 与 `hotMountBackoff`（当前仅 `workspaces/` 使用）。
3. WarmPool 容量伸缩、摘要滚动更新、QoS 兼容性及暂停/恢复 RPC（仅共享 `Kube.Adopt`）。
4. 基于反射的 CRD 状态改写（如 `Runner` 上的 `HasConditions`、`HasPhase` 接口）。
5. 泛型 `Store[T]` CRUD 包装或 `Runner` 级 OTel `WithMeter`（`controller-runtime` 已自动导出调谐指标；领域指标留在 `WithOnStatusCommitted`）。
6. Manager 配置热更新通道管道与空闲/保留期截止策略。

---

## 第二部分：`internal/controllers/workspaces/` 导出符号审计

### 保留在 `internal/controllers/workspaces` 导出（供 `cmd/rc-manager/` 消费）
- Reconciler（新增与 `needy.NewActorReconciler` 风格一致的 `New*Reconciler(c, scheme, opts ...Option)` 构造函数，同时在渐进迁移期间保留结构体字段）：
  `WorkspaceReconciler`、`WorkspaceWarmPoolReconciler`、`WorkspaceEnvironmentReconciler`、`WorkspaceEnvironmentRetentionReconciler`、`WorkspaceRetentionReconciler`、`WorkspaceExecReconciler`。
- `RegisterWorkspaceMetricsObserver`（或 `RegisterMetricsObserver`）、`PodLogReader`、`NewPodLogReader`、`HistoryPruner`、`ActivityReader`。

### 迁出 `internal/controllers/workspaces`（外泄的领域/配置类型）
- `DockerConfig` 及常量 → `internal/workspacemodel`（或 `internal/workspaceconfig`）。
- `GPUResourceNames`、`DefaultGPUResourceNames()` → `internal/workspaceruntime`。
- `StorageArchiveConfig`、`LoadStorageArchiveConfigFromEnv()`、`StorageArchiveClient`、`ArchiveCredentials`、`AWSStorageArchiveClient` → `internal/storagearchive`（重命名为 `Config`、`LoadConfigFromEnv`、`Client`、`Credentials`、`NewReactiveClient`，消除 `StorageArchive` 包名口吃）。

---

## 第三部分：导出 Go API 面（无环依赖方向）

依赖方向：
`pkg/k8s/*` ← `internal/workspacemodel` ← `internal/workspaceruntime`、`internal/storagearchive` ← `internal/controllers/workspaces/features` ← `internal/controllers/workspaces`。

### 3.1 `internal/workspacemodel`

```go
package workspacemodel

// --- 不可变配置快照与解析器（消除 context.Context 隐式偷运）---

type ConfigResolverOption func(*ConfigResolver)

func WithConfigStore(store *managerconfig.Store) ConfigResolverOption
func WithRolloutMetrics(m *managerconfig.RolloutMetrics) ConfigResolverOption
func WithStaticFallback(snap ConfigSnapshot) ConfigResolverOption

type ConfigResolver struct{ /* unexported */ }

func NewConfigResolver(opts ...ConfigResolverOption) *ConfigResolver
func (r *ConfigResolver) ResolveForWorkspace(ctx context.Context, ws *workspacesv1alpha1.Workspace) ConfigSnapshot
func (r *ConfigResolver) ResolveForWarmPool(ctx context.Context, pool *workspacesv1alpha1.WorkspaceWarmPool) ConfigSnapshot
func (r *ConfigResolver) Current() ConfigSnapshot

// --- 强类型 K8s 边界 Store（基于 *reconcilex.Kube；自然介词 + One/Many/All + Cached）---

type RuntimePodStore struct{ /* kube *reconcilex.Kube */ }

func NewRuntimePodStore(kube *reconcilex.Kube) *RuntimePodStore
func (s *RuntimePodStore) GetOneOf(ctx context.Context, ws *workspacesv1alpha1.Workspace) (*corev1.Pod, error)
func (s *RuntimePodStore) GetCachedOneOf(ctx context.Context, ws *workspacesv1alpha1.Workspace) (*corev1.Pod, error)
func (s *RuntimePodStore) DeleteOneWithUID(ctx context.Context, pod *corev1.Pod) error

type ExecStore struct{ /* kube *reconcilex.Kube */ }

func NewExecStore(kube *reconcilex.Kube) *ExecStore
func (s *ExecStore) ListManyInWorkspace(ctx context.Context, ws *workspacesv1alpha1.Workspace) ([]workspacesv1alpha1.WorkspaceExec, error)
func (s *ExecStore) ListCachedManyInWorkspace(ctx context.Context, ws *workspacesv1alpha1.Workspace) ([]workspacesv1alpha1.WorkspaceExec, error)
func (s *ExecStore) ListCachedManyInEnvironment(ctx context.Context, ns, name string) ([]workspacesv1alpha1.WorkspaceExec, error)
func (s *ExecStore) HasActiveOnPod(ctx context.Context, ws *workspacesv1alpha1.Workspace, pod *corev1.Pod) (bool, error)
func (s *ExecStore) HasActiveInEnvironment(ctx context.Context, ns, name string) (bool, error)
func (s *ExecStore) SummarizeActivityOf(ctx context.Context, ws *workspacesv1alpha1.Workspace) (ExecActivity, error)

type HotMountPodStore struct{ /* kube *reconcilex.Kube */ }

func NewHotMountPodStore(kube *reconcilex.Kube) *HotMountPodStore
func (s *HotMountPodStore) ListManyHelpersOf(ctx context.Context, ws *workspacesv1alpha1.Workspace) ([]corev1.Pod, error)
func (s *HotMountPodStore) ListManyCleanupsOf(ctx context.Context, ws *workspacesv1alpha1.Workspace) ([]corev1.Pod, error)
func (s *HotMountPodStore) EnsureHelperFor(ctx context.Context, ws *workspacesv1alpha1.Workspace, desired *corev1.Pod) (*corev1.Pod, error)
func (s *HotMountPodStore) DeleteAllOf(ctx context.Context, ws *workspacesv1alpha1.Workspace) (allGone bool, err error)

type WarmPoolStore struct{ /* kube *reconcilex.Kube */ }

func NewWarmPoolStore(kube *reconcilex.Kube) *WarmPoolStore
func (s *WarmPoolStore) ListManyAvailableIn(ctx context.Context, pool *workspacesv1alpha1.WorkspaceWarmPool) ([]corev1.Pod, error)
func (s *WarmPoolStore) GetClaimedOneOf(ctx context.Context, ws *workspacesv1alpha1.Workspace) (*corev1.Pod, error)
func (s *WarmPoolStore) ClaimOneInto(ctx context.Context, ws *workspacesv1alpha1.Workspace, poolName, templateHash string) (*corev1.Pod, bool, error)
func (s *WarmPoolStore) DeleteOneWithPVCs(ctx context.Context, pool *workspacesv1alpha1.WorkspaceWarmPool, pod *corev1.Pod) error

// --- 4 个按生命周期划分的规划结构体（替代 58 字段 resolvedWorkspace）---
// RuntimePlan, HomeStorageState, EnvironmentBinding, MountAndSidecarPlan
```

### 3.2 `internal/storagearchive`

```go
package storagearchive

type Client interface {
	MintScopedCredentials(ctx context.Context, target PrefixTarget, sessionDuration time.Duration) (*Credentials, error)
	DeletePrefix(ctx context.Context, target PrefixTarget) error
}

type ReactiveClient struct{ /* 按传输配置指纹缓存的 atomic/mutex 保护客户端 */ }

func NewReactiveClient(opts ...ReactiveClientOption) *ReactiveClient
func (r *ReactiveClient) ResolveClient(ctx context.Context, cfg Config) (Client, error)

// 纯状态机规划函数（配置非法时返回 *reconcilex.ConditionError）
func PlanSuspend(in SuspendInput) (SuspendDecision, error)
func PlanRestore(in RestoreInput) (RestoreDecision, error)

// 统一构建器（替代 5 个分散构建器；零位置布尔参数）
func BuildJob(ws *workspacesv1alpha1.Workspace, spec JobSpec) (*batchv1.Job, error)
func BuildHoldPod(ws *workspacesv1alpha1.Workspace, spec HoldPodSpec) (*corev1.Pod, error)
func InjectRestoreInitContainer(pod *corev1.Pod, plan *workspacemodel.ArchiveRestorePlan)
```

### 3.3 `internal/workspaceruntime`

```go
package workspaceruntime

// 不兼容时返回 (*workspacemodel.RuntimePlan, *reconcilex.ConditionError)
func Plan(in PlanInput, cfg workspacemodel.ConfigSnapshot) (*workspacemodel.RuntimePlan, error)
func PlanForWorkspace(ws *workspacesv1alpha1.Workspace, home workspacemodel.HomeStorageState, cfg workspacemodel.ConfigSnapshot, defs []configsv1alpha1.RuntimeDefinition) (*workspacemodel.RuntimePlan, error)
func PlanForWarmPool(pool *workspacesv1alpha1.WorkspaceWarmPool, cfg workspacemodel.ConfigSnapshot, defs []configsv1alpha1.RuntimeDefinition) (*workspacemodel.RuntimePlan, error)
func ListDefinitions(ctx context.Context, reader client.Reader) ([]configsv1alpha1.RuntimeDefinition, error)
func WatchHandler(enqueue func(ctx context.Context, defs ...*configsv1alpha1.RuntimeDefinition) []reconcile.Request) handler.EventHandler

func DefaultGPUResourceNames() GPUResourceNames
func PlanGPU(ws *workspacesv1alpha1.Workspace, cfg workspacemodel.ConfigSnapshot) (GPUPlan, error)
func ReconcileDRA(ctx context.Context, kube *reconcilex.Kube, ws *workspacesv1alpha1.Workspace, plan GPUPlan) error
```

### 3.4 `internal/controllers/workspaces/features`

```go
package features

type State struct {
	Config       workspacemodel.ConfigSnapshot
	Runtime      workspacemodel.RuntimePlan
	Home         workspacemodel.HomeStorageState
	Environments workspacemodel.EnvironmentBinding
	Mounts       workspacemodel.MountAndSidecarPlan
	ExecActivity workspacemodel.ExecActivity
}

type Feature interface {
	Name() string
	Reconcile(ctx context.Context, scope *reconcilex.Scope[*workspacesv1alpha1.Workspace], state *State) error
}

type Finalizer interface {
	Finalize(ctx context.Context, scope *reconcilex.Scope[*workspacesv1alpha1.Workspace], state *State) error
}

type WatchRegistrar interface {
	RegisterWatches(b *ctrl.Builder) *ctrl.Builder
}
```

---

## 第四部分：单错误控制流（`reconcilex.Runner` + `ConditionError`）

每个阶段与特性模块均只返回**单个 `error`** —— 彻底消除 `(ctrl.Result, bool, error)` 三元组与 `(*Plan, *planRejection)` 双错误返回：

- `nil` → 继续执行下一阶段/特性（软性的 `scope.RequeueAfter(d)` 提示在不短路的情况下累积折叠）。
- `*reconcilex.ConditionError`（`PermanentRejection` / `RetryableRejection`）→ `Runner` 调用 `WithOnConditionError`，刷新 `scope`，并返回 `ctrl.Result{RequeueAfter: ce.RequeueAfter}, nil`。
- `reconcilex.RequeueAfter(d)` / `reconcilex.NextLoop()` / `reconcilex.Done()` → 立即中止管道并刷新 `scope`。
- `scope.Checkpoint(ctx)` → 仅在不可逆副作用前显式调用（删除终态 Pod、删除归档恢复 Job、清理 Environment Commit `pending` 标记）。
- 真实 `error` → `Runner` 刷新已产生的部分状态 diff，并将错误交回 `controller-runtime` 执行退避重试。
- `WithOnStatusCommitted` → 在每次已提交的状态跃迁后自动驱动生命周期 OTel 指标。
