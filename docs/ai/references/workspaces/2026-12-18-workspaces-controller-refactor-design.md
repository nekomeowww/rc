# `internal/controllers/workspaces/` 架构重构与质量治理设计

> **Migration notice (2026-12-25):** the `internal/` package paths below predate the
> process-zone restructure. `internal/runtime/platform` is now `internal/k8s/podspec`,
> `internal/runtime/rckube` is `internal/rckube/supervisor` (with `shell`, `editsession`,
> and `install` split out), `internal/execution` is `internal/common/process` and
> `internal/k8s/podexec`, `internal/lifecycle` is `internal/common/lifecycle` and
> `internal/rckube/actions`, `internal/storagearchive` is `internal/objects/workspaces/archive`,
> `internal/repositoryaccess` and `internal/worktrees` are under `internal/objects/repositories/`,
> and the Pod-side protocol servers are `internal/datad/{envdserver,execdserver,sshserver,deviceserver}`.
> See the AGENTS.md project structure for the current layout.

> **基线**：基于 `internal/controllers/workspaces/`（41 个生产文件 / 18,457 行 + 58 个测试文件，共 **40,354 行**）、`internal/managerconfig/` 与 `cmd/rc-manager/` 的全量摸底、业界对标、冷启动缺陷审计与目标架构设计。
> 配套文档：[正式 Spec](2026-12-18-workspaces-controller-refactor-spec.md) | [Go 生态选型评审](2026-12-18-workspaces-ecosystem-scouting-review.md)

---

## 1. 背景与核心问题

`internal/controllers/workspaces/` 当前同时承载了 **5 个 Reconciler**（`Workspace`、`WorkspaceEnvironment`、`WorkspaceExec`、`WorkspaceWarmPool`、`WorkspaceRetention` + `WorkspaceEnvironmentRetention`）和 **9 个可插拔业务子系统**（Docker DinD、GPU/DRA、StorageArchive、WarmPool、DataPlane、LXCFS、HotMount、Needy、PodLevelResources）。

单包堆积已引发四类系统性问题：

1. **结构崩坏直接引发真实 Bug**：冷启动审计核实出 **11 个正确性/可靠性 Bug（3 P0、5 P1、3 P2）**，根因几乎全部指向共享可变巨对象、按 `reason` 集中改写状态、重复默认化/调度合并路径、以及缺失标准化的 `reconcilex` 控制流。
2. **6 条隐性循环依赖**：`Workspace ↔ WarmPool`、`Workspace ↔ Environment`、`Workspace ↔ Exec`、`Workspace ↔ Retention`、`Config ↔ Subsystems`、`Archive ↔ HotMount/Docker`，甚至催生出 `(&WorkspaceReconciler{Client: r.Client}).persistentVolumeClaimFailure(...)` 这种临时造假 Reconciler 调方法的反模式。
3. **可插拔特性门控与多源配置合并失序**：同一特性在 CLI Flag、环境变量、ConfigMap、Rollout、CRD、RuntimeDefinition 多层之间存在默认镜像漂移、初始化先后倒挂（`StorageArchiveClient` 在加载 ConfigMap 之前构建）、热更新漏通知（WarmPool 收不到 ConfigMap 变更）、以及静态字段与 `managerconfig.Store` 双轨并存。
4. **重复代码与既有原语采用率低**：`pkg/k8s/reconcilex`、`pkg/k8s/conditions`、`pkg/k8s/volumeclaim`、`pkg/k8s/podresize` 已经存在，但 `workspaces` 中仍有 29 处手写 re-fetch + `Status().Update`、30 处手写 `!IsNotFound`、26 处未先判 `err != nil`、25 处错返值结构体、10 处 1 行直通包装、以及 58 字段的 `resolvedWorkspace` 可变巨结构体。

---

## 2. 同类大型 Go K8s Operator 实践对标

| 维度 | 业界成熟模式 | 代表项目 | 对 `rc` 的直接映射 |
| --- | --- | --- | --- |
| **可插拔特性门控** | 启动期探测集群能力/CRD 存在性；未启用特性注册 **No-Op / 跳过 Watch**，不在业务循环里到处散落 `if client != nil` | KubeVirt (`ClusterConfig` + `Dummy*Informer`), Envoy Gateway (RESTMapper probe), OpenKruise (`Add(mgr)` + FeatureGate) | `cmd/rc-manager` 仅在特性开启或 API 存在时注册 `needy` 控制器与 `ResourceClaimTemplate` Watch；每个特性封装为独立模块（`Enabled` → `Plan` → `Reconcile` → `ApplyToPod` → `Cleanup`） |
| **多源配置分层合并** | 单一中央 Resolver 在每次 Reconcile 入口**一次性**合并所有层级，产出**不可变强类型 Snapshot / IR**，下游禁止二次解析、禁止 `context.Context` 偷运、禁止全局可变单例 | KubeVirt (`ClusterConfig.GetConfig()` + last-valid fallback), Envoy Gateway (`GatewayClass < Gateway < Route` → 统一翻译成 IR), CNPG (显式优先级) | 废弃所有 Reconciler 上的静态配置字段和 `reconciledManagerConfig` context 偷运；统一由 `Store` + `ResolveTarget()` 一次性产出不可变 `EffectiveConfig` + `CapabilityMatrix` |
| **庞大状态与查询管理** | Reconcile 拆为 `Observe → Resolve → Plan → Actuate` 四阶段；入口统一拉取关联资源快照；用 4–5 个按生命周期归属的小结构体取代 50 字段扁平大结构体；通用 K8s 变更原语抽离到 `pkg/` | CAPI (`Scope{Blueprint, Current, Desired, UpgradeTracker}`), CNPG (`getManagedResources`), Envoy Gateway (`Resources → IR → Infra`), OpenKruise (`pkg/control/`) | 用 `reconcilex.Scope[T]` + `Runner[T]` 承接编排；抽领域 Store（`ExecStore`、`HotMountPodStore`、`WarmPoolStore`）和 `RuntimePod` 视图；将 58 字段 `resolvedWorkspace` 拆为 4 个阶段对象 |

---

## 3. 冷启动审计发现的 11 个真实 Bug（结构崩坏直接产物）

### P0（严重正确性 / 数据丢失 / 双 Pod 冲突）

1. **`setWorkspaceStatus` 无条件覆写 WarmPool 认领的 `Status.RuntimePodName`，导致同一 Home PVC 启双 Pod**
   - **位置**：`internal/controllers/workspaces/workspace_controller.go:2236-2247`（触发点 `:756, :764, :962`、`storage_archive.go:1280`）
   - **修复**：`case reason == reasonStarting:` 仅在 `current.Status.RuntimePodName == ""` 时写入（或由 observed/created Pod 写入），Pod 未创建前使用独立 reason（如 `Preparing`/`Waking`）。
2. **`EnvDefaults.Storage.VolumeMode=Block` 时 `WorkspaceEnvironment` 永久死锁在 `VolumeClaimSpecChanged`**
   - **位置**：`internal/controllers/workspaces/workspaceenvironment_controller.go:239-242, 879-898, 933-940`
   - **修复**：仅当 `storage.VolumeMode != nil && *claim.Spec.VolumeMode != *storage.VolumeMode` 时判定变更。
3. **`completeArchiveRestoreJob` 先删 Job 后落盘 `State=Active` 且忽略 `removed`**
   - **位置**：`internal/controllers/workspaces/storage_archive.go:1395-1419`（调用点 `workspace_controller.go:768-812`）
   - **修复**：先将 `State=Active` 持久化到 Status，再删除 Job 并等待 `removed == true` 后才创建 runtime Pod。

### P1（高影响可靠性 / 资源泄漏 / 竞态）

4. **归档唤醒期间每 2 秒反复抢占并释放 Worktree / Repository 锁**：`workspace_controller.go:355-358, 705-777`（且 `:743` Repository 申请失败漏调 `releaseWorktreeMounts`）。
5. **`WorkspaceEnvironment` Commit 崩溃恢复丢失 `capturedImage`**：`workspaceenvironment_controller.go:589-632, 664-673`。
6. **WarmPool 认领的 `-docker` PVC 在 Suspend / Archive 后永久泄漏且无法热唤醒复用**：`workspace_docker.go:434-477`、`workspace_controller.go:2237-2238`。
7. **`effectiveArchivePlacement` 忽略 `RuntimeDefinition.Placement`**：`storage_archive_pod.go:395-405`（导致带污点节点池上归档 Pod/Job 永久 Pending）。
8. **`cleanupWorkspaceArchive` 未等待 push Job 退出即调用 `DeletePrefix`**：`storage_archive.go:1502-1540`。

### P2（状态机饥饿 / 退避失效 / 元数据丢失）

9. **`reconcileEditorLifecycle` 等待 `EditorIdleTimeout` 时返回 `handled=true` 饿死构建与 GC**：`workspaceenvironment_controller.go:172-175, 439-442`。
10. **`admissionObjectHotMount` 退避只记不查导致高频重试循环**：`workspace_controller.go:991-1003`、`hot_mount.go:536-570`。
11. **复用已有临时/认领 Docker PVC 忽略其实际 `VolumeMode`，且 `failArchiveJob`/`setArchiveConfigInvalid` 清空 `SnapshotID`/`ArchivedAt`**：`workspace_docker.go:121-147`、`storage_archive.go:691-703, 895-898`。

---

## 4. 定量代码异味、复用率与库级封装缺口

对 40 个生产文件（483 个函数/方法）的量化统计：

| 类别 | 数量 | 治理方向 |
| --- | ---: | --- |
| 未先判 `if err != nil` 即做 `IsNotFound`/`IsConflict` 分类 | **26 处**（13 文件） | 统一先判 `if err != nil` |
| 失败路径返回多字段零值结构体而非 `nil, err` | **25 处**（5 文件 / 6 结构体） | 改为指针返回 `(*T, error)` |
| 1 行直通包装函数（`podReady`/`boolPointer`/`nonResizableResources` 等） | **10 个** | 删除，直调 `pkg/k8s/*` 与 Go 1.26+ `new(expr)` |
| 无方法/无 tag 参数袋结构体（≥2 字段） | **20 个** | 合并到领域值对象或拆为清晰参数 |
| 位置布尔参数函数 | **9 个** | 改为显式结构体/选项或独立动词函数 |
| 每次调用临时造假 Reconciler（`(&WorkspaceReconciler{Client: r.Client})...`） | **4 处** | 下沉为 `pkg/k8s/volumeclaim` / 纯 `client.Reader` 函数 |
| `clock()` / `now()` nil-fallback 样板 | **5 处** | 统一 `reconcilex.ClockOrReal(clk)` |
| `context.Context` 隐式偷运业务状态 | **2 个私有 key** | `ConfigSnapshot` 显式传参 + `reconcilex.Scope.Generation()` |
| 手写 `if err != nil && !apierrors.IsNotFound(err)` | **30 处**（15 文件） | 统一 `client.IgnoreNotFound` / `Kube.DeleteIfExists` |
| 手写 `r.Get -> mutate -> Status().Update/Patch` | **29 处**（11 文件） | 统一 `reconcilex.Scope[T].Flush` / `Checkpoint` |
| 手写 `meta.SetStatusCondition`（同期 `conditions.Set` 仅用 1 处） | **24 处**（6 文件） | 统一 `pkg/k8s/conditions.Set` |
| 单调用点函数占比 | **244 / 483 (50.5%)** | 清理 1 个仅测试包装（`lifecycleDeadlines`）与过早拆分的小胶水 |

---

## 5. 可插拔特性门控 & 配置分层合并统一设计

```mermaid
flowchart TD
    L0["Layer 0：集群启动装配 (cmd/rc-manager)<br/>默认值 &lt; ConfigMap &lt; 显式 CLI Flags / Secrets<br/>-> managerconfig.Store + 特性激活注册表"]
    L1["Layer 1：对象级不可变 ResolvedSnapshot<br/>1. Defaults（基础默认值 + 规则）<br/>2. 默认化后的 EvalContext -> Rollouts + Metrics<br/>3. RuntimeDefinition -> 统一 CapabilityMatrix<br/>4. ResolvedFeatureSet（Active / Inactive / Unavailable）"]
    L2["Layer 2：可插拔特性模块<br/>Docker | GPU/DRA | Archive | WarmPool | DataPlane | LXCFS | HotMount | Needy<br/>Enabled(snap) -> Plan(in, snap) -> Reconcile -> ApplyToPod -> Cleanup"]

    L0 -->|"单一配置真相源<br/>（Reconciler 无静态配置字段；<br/>响应式 StorageArchiveClient；<br/>热更新扇出至 Workspace + WarmPool）"| L1
    L1 -->|"显式不可变值传递<br/>（零 context.Context 偷运；<br/>由 Workspace / WarmPool / Archive 共享）"| L2
```

关键修正项：
- `StorageArchiveClient` 改在 `initManagerConfig` **之后**基于合并后的 `Store.Current()` 构建，并通过 `atomic.Pointer` 随 `SetOnUpdate` 热替换。
- `SetOnUpdate` 同时唤醒 `Workspace` 与 `WorkspaceWarmPool`；`WorkspaceEnvironment` 与 `WorkspaceExec` 接入 `Store` 读取镜像配置。
- 统一 `DefaultDockerDinDImage`（消除 `docker:28-dind` vs `docker:27-dind` 漂移）及归档默认值到 `internal/managerconfig`。
- 修正 `EvalContext` 构造顺序（先跑 `Defaults`，再基于最终 `RuntimeClass`/`DockerEnabled` 跑 `Rollouts`）以及 `applyExplicitNeedy` 对 `POD_NAMESPACE` 的误覆盖。
- DataPlane 缺 `GatewaySPIFFEID`、Archive 缺 `StorageArchiveClient` 均在纯 `Plan()` 阶段 fail-fast 返回 `planRejection`。

---

## 6. 目标 Package 结构与端到端调用结构

### 6.1 重构后的目标 Package 目录结构

```text
pkg/k8s/
├── reconcilex/                        # 通用 Reconciler 框架（新增 Scope.RequeueAfter + ClockOrReal）
├── volumeclaim/                       # 通用 PVC 原语（吸纳 BindsOnFirstConsumer, FindProvisioningFailure, Resize）
├── conditions/                        # 通用 Condition/Pod 状态原语（新增 IsPodTerminal）
├── podresize/                         # 通用 Pod In-Place Resize 原语
├── resourceclaim/                     # 通用 DRA ResourceClaimTemplate 原语
├── runtimedef/                        # 通用 RuntimeDefinition 能力定义与合并
└── holdset/                           # 通用 CAS Holder Set

internal/
├── managerconfig/                     # 热更新 Store（唯一配置源 + NewStaticStore 测试辅助 + 统一默认常量 + 显式合并移除 mergo）
├── workspaceconfig/                   # Layer 0：跨控制器共享配置结构、标签/注解/Reason/Index 常量、默认超时
│   ├── docker.go                      #   DockerConfig
│   ├── gpu.go                         #   GPUResourceNames
│   ├── archive.go                     #   StorageArchiveConfig（与 managerconfig 共享默认常量）
│   └── keys.go                        #   labels, annotations, reasons, executionTargetIndex, timeouts
├── workspaceadmission/                # Layer 0：准入拒绝分类、admissionRetries 退避、planRejection
├── workspacemodel/                    # Layer 1：领域模型与统一查询层（基于 *reconcilex.Kube）
│   ├── config_snapshot.go             #   Resolver + 不可变 Snapshot（取代 context 偷运）
│   ├── runtime_pod.go                 #   RuntimePod 视图（收口 11 个 Pod 注解/标签协议 + Key/Topology/Metadata）
│   ├── exec_store.go                  #   ExecStore（Workspace/Environment/Pod 统一查询，含 live/cached 语义）
│   ├── hotmount_store.go              #   HotMountPodStore（helper/cleanup Pod 查询 + IsControlledBy 过滤）
│   ├── warmpool_store.go              #   WarmPoolStore（available/claimed 查询 + Pod/PVC 原子 ownership 转移）
│   └── workspace_plan.go              #   4 个阶段内聚对象（取代 58 字段 resolvedWorkspace）:
│                                      #     RuntimePlan / HomeStorageState / EnvironmentBinding / MountAndSidecarPlan
├── workspaceruntime/                  # Layer 1：运行时规划、RuntimeDefinition 4 层解析、GPU/DRA 规划
│   ├── runtime_definition.go          #   planRuntimeDefinition + Watch Mapper（复用 managerconfig glob）
│   ├── gpu_plan.go                    #   planWorkspaceGPU + DRA ResourceClaimTemplate 规划
│   ├── activation.go                  #   buildRuntimeActivation
│   └── recovery_plan.go               #   planTerminalRuntime
├── storagearchive/                    # Layer 1：S3/Kopia/Block 归档子系统（~1,500 LOC 从 controller 剥离）
│   ├── client.go                      #   StorageArchiveClient + ReactiveClient（atomic.Pointer 热替换）
│   ├── aws_client.go                  #   AWS S3/STS 实现
│   ├── state.go                       #   纯归档状态机与校验
│   ├── pod_builder.go                 #   统一 Hold Pod / Push Job / Restore Job 构建器（4 合 1 骨架）
│   └── scripts/*.sh                   #   //go:embed 归档脚本
├── metrics/                           # Layer 1：WorkspaceMetricsObserver & 状态跃迁追踪器
└── controllers/
    └── workspaces/                    # Layer 2：纯编排层（每个 Reconciler 只含 Runner + Step）
        ├── common.go                  #   包内极简共享胶水
        ├── features/                  #   可插拔特性模块（Enabled -> Plan -> Reconcile -> ApplyToPod -> Cleanup）
        │   ├── feature.go             #     Feature 接口与注册表
        │   ├── docker.go              #     DinD 特性模块
        │   ├── gpu_dra.go             #     GPU / DRA 特性模块
        │   ├── archive.go             #     StorageArchive 特性模块（薄编排，调用 internal/storagearchive）
        │   ├── dataplane.go           #     DataPlane mTLS / SPIFFE 特性模块
        │   ├── hotmount.go            #     HotMount 特性模块
        │   └── needy.go               #     Needy Executor 特性模块
        ├── workspace_controller.go    #   WorkspaceReconciler（Runner + 6 个清晰 Step）
        ├── warmpool_controller.go     #   WorkspaceWarmPoolReconciler（Runner + 4 个 Step）
        ├── warmpool_claim.go          #   Workspace 认领 WarmPool Pod 编排（调用 WarmPoolStore）
        ├── workspaceenvironment_controller.go  # WorkspaceEnvironmentReconciler（Runner + 单次 Flush）
        ├── environment_build.go       #   EnvSpec Build Job 编排（薄层）
        ├── environment_revision.go    #   Environment Revision 管理
        ├── workspaceexec_controller.go         # WorkspaceExecReconciler（Runner + Finalizer + Checkpoint）
        ├── workspace_retention_controller.go   # WorkspaceRetentionReconciler（WithLiveFetch + OptimisticLock）
        └── workspaceenvironment_retention_controller.go
```

### 6.2 重构后的端到端调用结构

#### A. Manager 启动期装配与特性门控（`cmd/rc-manager`）

```mermaid
flowchart LR
    Flags["CLI Flags + 环境变量凭据"] --> Store["managerconfig.Store<br/>（默认值 &lt; ConfigMap &lt; 显式 Flags）"]
    CM["ConfigMap Watcher"] --> Store
    Store -->|"SetOnUpdate"| Fanout["热更新扇出：<br/>1. WorkspaceReconciler<br/>2. WorkspaceWarmPoolReconciler<br/>3. ReactiveArchiveClient.Swap()"]
    Store --> Probe["特性激活注册表<br/>（Manager Config + CRD/API 探测）"]
    Probe -->|"始终启用"| Core["注册：<br/>Workspace / Environment / Exec / Retention / WarmPool"]
    Probe -->|"当 Needy.Image != ''"| Needy["注册：<br/>workspaces-needy + workspaces-actor"]
    Probe -->|"当集群存在 DRA API"| DRAW["启用 Owns(ResourceClaimTemplate) Watch"]
```

#### B. `WorkspaceReconciler.Reconcile` 单次调用链（`reconcilex.Runner` 管道）

```mermaid
sequenceDiagram
    autonumber
    participant M as controller-runtime
    participant R as reconcilex.Runner[*Workspace]
    participant CS as workspacemodel.ConfigSnapshot
    participant S as Stores (Exec / HotMount / WarmPool / volumeclaim)
    participant F as Pluggable Features (Docker / GPU / Archive / DataPlane / HotMount / Needy)
    participant P as internal/runtime/platform

    M->>R: Reconcile(ctx, req)
    Note over R: 自动完成 Get + WithFinalizer + Scope[T] 创建
    R->>CS: Step 1 [Resolve]: Resolver.ResolveForWorkspace(store.Current(), ws, runtimeDefs)
    CS-->>R: 不可变 EffectiveSnapshot + CapabilityMatrix（含 Post-Defaults Rollouts）
    R->>S: Step 2 [Observe]: volumeclaim.Resolve(home) + ExecStore + RuntimePod.GetLive
    Note over R: 存量 Home PVC 按实际 VolumeMode 校验，新建按默认/请求值校验
    R->>F: Step 3 [Plan (Pure, Fail-Fast)]: 各 Active Feature 执行 Plan(in, snap)
    Note over R,F: 任何不兼容/未配置特性在此立即返回 planRejection，零 PVC/Pod 副作用
    R->>R: Step 4 [Storage & Archive Gate]:<br/>确保 Home PVC / 处理 Suspend & Archive 恢复<br/>（恢复完成后才进入锁申请，杜绝 2s 锁抖动）
    R->>S: Step 5 [WarmPool Claim or Pod Actuate]:<br/>尝试 WarmPoolStore.Claim -> 否则 Acquire Worktree/Repo 锁<br/>-> 各 Active Feature 执行 Reconcile + ApplyToPod -> P.WorkspacePod -> EnsureOwned
    R->>F: Step 6 [Running Steady-State]:<br/>Pod In-Place Resize / HotMount（仅 len>0 或有遗留 helper 时 List）/ Metadata Sync
    R->>R: Scope.Flush()（单次 Diff Status Patch + WithOnStatusCommitted 指标 + 最早 RequeueAfter）
```

#### C. 其余 4 个 Reconciler 的统一调用链

- **`WorkspaceWarmPoolReconciler`**：`Resolve(ConfigSnapshot + RuntimeDefinition)` → `Observe(WarmPoolStore.ListAvailable)` → `Recycle(IsPodTerminal || staleHash)` → `Scale(Create / Evict non-ready first)` → `Scope.Flush()`。
- **`WorkspaceExecReconciler`**：`TerminalRetention` → `VerifyRuntimePod(RuntimePod.IsTerminal)` → `Stop` → `Checkpoint + RefreshLive + InspectRunning` → `Start(Kube.ReadSecretKey/ReadConfigMapKey)` → `Scope.Flush()`。
- **`WorkspaceEnvironmentReconciler`**：`RuntimeCheck` → `Commit(先落盘 Status 再清 pending)` → `EditorLifecycle(空闲等待用 Scope.RequeueAfter 不短路)` → `EnvSpecBuild` → `Activation` → `CurrentVolume(仅校验显式变更)` → `Scope.Flush()`。
- **`WorkspaceRetentionReconciler`**：外层 6 行 `defer gate.Reopen` → `LeaseWake` → `RecordActivity(ExecStore)` → `EnforceDeadlines(Scope.RequeueAfter)` → `HistoryRetention(Scope.RequeueAfter)` → `Scope.Flush()`。

---

## 7. 分阶段落地路线图（Slice 0 ~ Slice 6）

| 切片 | 主题 | 核心内容 |
| --- | --- | --- |
| **Slice 0** | **P0/P1 安全热修** | 修复 3 个 P0 Bug（#1 WarmPool `RuntimePodName` 覆写、#2 `EnvDefaults` Block 死锁、#3 `completeArchiveRestoreJob` 顺序）+ 关键 P1（#4 归档恢复期锁抖动、#7 `effectiveArchivePlacement`、#8 删除期 S3 竞态），配回归测试 |
| **Slice 1** | **基础设施 + `WarmPool` 试点** | `reconcilex` 新增 `Scope.RequeueAfter(d)`；`pvc_binding`/`pvc_failure` 下沉到 `pkg/k8s/volumeclaim`；`IsPodTerminal` 下沉到 `pkg/k8s/conditions`；拆 `warmpool_claim.go` 并迁 `WorkspaceWarmPoolReconciler` 到 `reconcilex.Runner`；补齐 `SetOnUpdate` 通知 WarmPool |
| **Slice 2** | **领域模型、查询封装与配置统一** | 建 `ExecStore` / `HotMountPodStore` / `WarmPoolStore` / `RuntimePod` / `ConfigSnapshot`；清 10 个直通包装与 26 处未先判 `err != nil`；修 `StorageArchiveClient` 初始化顺序、DinD 默认镜像漂移、`EvalContext` 顺序、`applyExplicitNeedy`；移除 `dario.cat/mergo` 与 `sourcegraph/conc` |
| **Slice 3** | **重型子系统剥离** | 抽 `internal/storagearchive/`（~1,500 行，含 `scripts/` 与 4 合 1 Job builder）和 `internal/workspaceruntime/`（RuntimeDef + GPU + DockerConfig），解除 6 条隐性循环依赖 |
| **Slice 4** | **`WorkspaceExec` + `WorkspaceRetention` 迁 `reconcilex`** | 落地 `WithFinalizer`、`Checkpoint`/`RefreshLive`、`WithLiveFetch`、`WithRunnerOptimisticLock` |
| **Slice 5** | **`WorkspaceEnvironment` 迁 `reconcilex`** | 12 处手写 `Status().Update`（含单次 4 连写）收口为单次 `Scope.Flush`；修复 #5 Commit 丢 `capturedImage` 和 #9 `EditorIdleTimeout` 饿死构建 |
| **Slice 6** | **`WorkspaceReconciler` 两步重构** | **6a**：拆 685 行 `Reconcile` + 58 字段 `resolvedWorkspace` 为 4 阶段对象 + Feature 模块；**6b**：接入 `reconcilex.Runner` + `Scope` + `WithOnStatusCommitted` |

---

## 8. 深化治理：AST 复杂度热点、横向扩展点、FSM、声明式 Pod 构建与防回退护栏

### 8.1 AST 复杂度热点

全量 AST 扫描定位出高圈复杂度与深层嵌套集中于 5 个编排热点：
- `WorkspaceReconciler.Reconcile`（主循环 685 行、单函数横跨配置解析、归档恢复、WarmPool 认领、锁申请、Pod 创建与稳态维护）；
- `storage_archive.go`（push/restore/hold/cleanup 分支交织，状态跃迁与清理顺序耦合）；
- `workspaceenvironment_controller.go` 与 `environment_build.go`（Commit、Editor 生命周期、EnvSpec 构建与 PVC 校验混排）；
- `workspace_docker.go`（DinD sidecar、PVC 复用与 Block/Filesystem 挂载模式分叉）；
- `WorkspaceWarmPoolReconciler.Reconcile`（配置快照、容量伸缩与 Pod 回收）。

重构通过 `reconcilex.Runner` 阶段管道 + 纯 `Plan()` + 独立子系统包将主路径压平为短小、单责的线性步骤。

### 8.2 6 条横向可扩展 Provider / Driver 接缝

将与具体基础设施实现绑定的分支抽离为可替换的 Provider / Driver 接缝，避免新后端侵入控制循环：
1. **Archive Storage Driver**（`internal/storagearchive.Client`）：隔离对象存储与临时凭据签发（默认 S3/STS，后续可扩展 GCS/OSS/本地存储）；
2. **Archive Snapshot Engine**（Kopia / Block 归档引擎）：隔离快照推送、恢复与脚本注入策略；
3. **Container Runtime / Sandbox Driver**（`pkg/k8s/runtimedef` + `internal/workspaceruntime`）：隔离 `RuntimeClass` 能力矩阵、Placement 与 Pod 重建/热扩容策略；
4. **GPU / Accelerator & DRA Provider**（`features/gpu_dra.go` + `pkg/k8s/resourceclaim`）：隔离 DevicePlugin 与 DRA `ResourceClaimTemplate` 分配；
5. **Sidecar / Container-in-Container Provider**（`features/docker.go`）：隔离 DinD/rootless 容器运行时 sidecar 与隔离存储卷；
6. **DataPlane / Identity Provider**（`features/dataplane.go`）：隔离 SPIFFE/mTLS 凭据注入与网关路由协议。

### 8.3 4 个显式 FSM 候选（`StorageArchive` 优先）

按状态转换风险与崩溃恢复复杂度排序，4 个生命周期收敛为显式有限状态机（FSM）：
1. **`StorageArchive`（#1 优先）**：`Active ↔ Archiving → Archived → Restoring → Active`（及 `Failed`/删除清理），强制状态检查点先于 Job/Prefix 销毁，杜绝恢复期丢状态与竞态；
2. **`Workspace` 运行时生命周期**：`Pending/Preparing → Starting → Running → Suspending/Suspended → Terminating`，收口按 `reason` 隐式覆写 `RuntimePodName` 的分支；
3. **`WorkspaceEnvironment` 构建与提交生命周期**：`Idle → Building/Capturing → Committing → Active/Failed`，明确 Commit 落盘与 `EditorIdleTimeout` 并行推进边界；
4. **`WorkspaceExec` 执行生命周期**：`Pending → Running → Stopping → Succeeded/Failed`，统一 Finalizer 与终态保留回收。

### 8.4 `pkg/k8s/podspec` 声明式 Mount / Pod 构建器

`internal/controllers/workspaces/` 与 `internal/storagearchive/` 中大量手写 `corev1.Volume`、`corev1.VolumeMount`、`corev1.VolumeDevice` 及容器切片拼接（容易遗漏 `Block` 模式与 `Filesystem` 模式的双轨差异或重复挂载路径）。通过 `pkg/k8s/podspec` 提供声明式 Mount / Container / Pod 构建器：
- 统一按 `VolumeMode`（`Filesystem` → `VolumeMounts` / `Block` → `VolumeDevices`）声明挂载，消除手写分支漂移；
- 集中处理 Volume 去重、Env/Label/Annotation 合并、SecurityContext 与 Placement 注入，供 `Workspace`、WarmPool、Build Pod 与 Archive Hold/Push/Restore Job 复用。

### 8.5 >63 字符 Job/Pod 命名修复与自动化质量护栏

- **3 处 >63 字符 DNS-1123 命名风险修复**：`HoldPodName`、`PushJobName`、`RestoreJobName`（`internal/storagearchive/config.go`）直接拼接 `workspace.Name + suffix`，当 Workspace 名称较长时会超过 Kubernetes 63 字符 DNS-1123 标签上限（尤其 `batch/v1` Job 自动注入 `job-name` 标签导致创建失败）。统一改用 `pkg/k8s/k8sutils.FormatDNS1123WithSuffix` 截断并附带确定性短哈希。
- **3 条新增 `.alint/` 原子规则 + 既有规则加固**（均以 `warn` 注册于 `alint.config.toml`，附 `bad`/`good` 校准样本）：
  - `k8s/checkpoint-before-destructive-cleanup`（`internal/controllers/**/*.go`）：要求先将完成态持久化到 Status，再删除 Job/触发器或执行远端破坏性清理，并确认删除完成；
  - `k8s/respect-existing-resource-immutability`（`internal/controllers/**/*.go`）：禁止用集群默认值反向否定存量资源不可变字段，或复用存量 PVC 时忽略其实际 `VolumeMode`；
  - `design/no-context-business-smuggling`（`**/*.go`，排除测试与生成代码）：禁止用 `context.WithValue` 偷运业务配置或领域快照；
  - `design/idiomatic-go-taste` 加固：新增拦截临时构造部分兄弟 Reconciler（如 `&OtherReconciler{Client: r.Client}`）的反模式。
- **`.golangci.yml` `depguard` 依赖护栏**：新增 `forbid-legacy-deps` 规则，禁止重新引入 `dario.cat/mergo`、`github.com/sourcegraph/conc`、`gopkg.in/yaml.v2`、`gopkg.in/yaml.v3`、`go.yaml.in/yaml/v2`、`go.yaml.in/yaml/v3` 与 `github.com/pkg/errors`。
