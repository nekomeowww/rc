# 规范：将 Workspace 控制器重构为分层领域模型、可插拔特性与 `reconcilex` 管道

> **局部修订**　Workspace 主流程的值对象划分、特性编排和 Status 提交时机以 [Workspace Reconcile 重构规范](2026-12-19-workspace-reconcile-spec.md) 为准。下文保留原设计背景。

## 问题陈述

维护 `rc` Workspace 控制平面的运维人员与开发者，当前面对的是一个超过 40,000 行的单体包。该包将 5 个独立 Reconciler（`Workspace`、`Workspace Environment`、`WorkspaceExec`、`WorkspaceWarmPool`，以及 `Workspace` / `Workspace Environment` 保留期清理）、9 个可选平台特性（Docker DinD、GPU/DRA、Storage Archive、WarmPool、DataPlane、LXCFS、Hot Mount、Needy Executor、Pod-level Resources）、原始 Kubernetes 查询样板代码以及多层配置合并全部混杂在同一紧密耦合的命名空间中。

由于互不相关的关注点共享一个 58 字段的可变状态载体，通过 `context.Context` 隐式偷运运行时配置和代次（generation），在多个子系统间重复实现默认化与调度合并优先级规则，并且绕过了仓库已有的 `reconcilex` 与 `pkg/k8s` 原语，代码库已累积了 6 条隐性循环依赖轴线和 11 个已核实的正确性 Bug——包括认领 WarmPool Pod 后启动重复的运行时 Pod 竞争同一 Home PVC、当环境存储默认使用 `Block` 模式时永久死锁在 `VolumeClaimSpecChanged`、Storage Archive 恢复期间锁反复抖动、挂起时泄漏 WarmPool Docker PVC，以及 `Environment Commit` 崩溃恢复期间静默丢失已捕获的系统变更镜像。

此外，可选特性既未在 Manager 启动阶段进行清晰门控，也未在产生副作用前做统一校验：热重载的 Manager 配置无法唤醒 WarmPool，被 `Workspace Environment` 和 `WorkspaceExec` Reconciler 忽略，而且在 ConfigMap 加载完成之前就已从环境变量初始化了 Storage Archive 客户端。

## 解决方案

将 Workspace 控制平面拆解为严格无环的四层架构，明确各层所有权边界：

1. **共享 Kubernetes 原语（`pkg/k8s/*`）**：为 `reconcilex` 扩展非短路、最早时间优先（earliest-wins）的 `Scope.RequeueAfter` 原语与默认时钟辅助函数；将纯 PVC 绑定/失败/扩容辅助函数下沉至 `volumeclaim`，将终态 Pod 判定下沉至 `conditions`；删除单行直通包装函数。
2. **领域模型与强类型查询 Store**：引入高内聚、非贫血的领域模型及基于 `*reconcilex.Kube` 的 Store（`ExecStore`、`HotMountPodStore`、`WarmPoolStore`、`RuntimePod` 与 `ConfigSnapshot`/`Resolver`），统一收口标签/注解协议、实时读（live）与缓存读（cached）语义以及所有权不变量。用 4 个按生命周期划分的值对象（`RuntimePlan`、`HomeStorageState`、`EnvironmentBinding`、`MountAndSidecarPlan`）替代 58 字段的可变状态载体。
3. **统一可插拔特性门控与分层配置**：确立 `managerconfig.Store` 作为全部 5 个 Reconciler 的唯一配置真相源；基于合并后的 Store 初始化并热替换 Storage Archive 客户端；将配置热重载扇出通知到 `Workspace` 与 `WorkspaceWarmPool` 两个 Reconciler；在 Manager 启动装配期门控可选控制器与 Watch；并在创建任何 Kubernetes 资源前运行纯函数式的 fail-fast 特性规划。
4. **重型子系统抽离与 `reconcilex` 迁移**：将 Storage Archive（客户端、纯状态机、统一 Job/Pod 构建器、内嵌脚本）和运行时规划（`RuntimeDefinition` 规划器、GPU/DRA 规划、激活构建、终态恢复）从控制器包中抽离，并渐进式将全部 5 个 Reconciler 迁移到 `reconcilex.Runner` 与 `reconcilex.Scope` 上——同步修复全部 11 个已识别的正确性 Bug。

## 用户故事

1. 作为集群运维人员，我希望认领了 WarmPool Pod 的 `Workspace` 在 `Starting` 状态转换期间保留已认领的运行时 Pod 身份，从而使控制器绝不会重复创建运行时 Pod 来竞争同一个 Home PVC。
2. 作为集群运维人员，我希望由 Manager 配置默认指定 `Block` 存储卷模式的 `Workspace Environment` 能够正常调谐，从而不会永久死锁在 `VolumeClaimSpecChanged`。
3. 作为集群运维人员，我希望 Storage Archive 恢复完成时先将 `Active` 状态持久化，并等待恢复 Job Pod 彻底终止后再创建运行时 Pod，从而避免崩溃或挂起触发重复恢复、误删已恢复的 Home PVC 或引发块存储卷争用。
4. 作为集群运维人员，我希望 `Workspace` 归档占位清理与恢复步骤在申请 `Worktree` 和 `Repository` 锁之前完成，从而避免唤醒已归档的 `Workspace` 时每两秒反复抢占和释放锁。
5. 作为集群运维人员，我希望 `Environment Commit` 崩溃恢复保留已捕获的 Runner Image 引用，从而避免状态更新时的瞬时 API 冲突导致系统级变更失去对应镜像。
6. 作为集群运维人员，我希望从 WarmPool 认领的临时 Docker PVC 能够独立于 `Status.RuntimePodName` 进行追踪，从而在挂起或归档 `Workspace` 时彻底清理而不泄漏 PVC，并在热唤醒时可靠复用。
7. 作为集群运维人员，我希望 Storage Archive 占位 Pod、推送 Job 与恢复 Job 继承已解析的 `RuntimeDefinition` 调度配置（且不强制指定沙箱 RuntimeClass），从而使归档工作负载能调度到存放本地 Home PVC 的带污点或指定节点池。
8. 作为集群运维人员，我希望 `Workspace` 删除流程在删除 S3 归档前缀之前确认归档推送/恢复 Job 与占位 Pod 均已终止，从而避免在途上传在 S3 中残留孤儿对象。
9. 作为集群运维人员，我希望等待编辑器空闲超时的 `Workspace Environment` 继续调谐 EnvSpec 构建、存储扩容与 Environment Revision 垃圾回收，从而避免空闲编辑器饿死其他环境操作。
10. 作为集群运维人员，我希望热挂载辅助 Pod 遭遇准入拒绝时遵守已记录的指数退避后再重试创建，从而避免策略或配额拒绝引发高频 API 重试死循环。
11. 作为集群运维人员，我希望复用已有的临时或已认领 Docker PVC 时按其真实 `VolumeMode` 挂载，从而避免热重载 Docker 存储默认配置后出现无法调度的 `VolumeDevices`/`VolumeMounts` 不匹配。
12. 作为集群运维人员，我希望归档推送 Job 失败或归档配置无效时在 Status 中保留最近一次有效的 `SnapshotID` 与 `ArchivedAt` 元数据，从而确保历史持久化快照依然可恢复。
13. 作为集群运维人员，我希望通过 Manager ConfigMap 配置的 Storage Archive 凭据与端点在启动时生效并在 ConfigMap 更新时平滑热重载，从而无需在环境变量中重复配置归档参数。
14. 作为集群运维人员，我希望 ConfigMap 热重载在唤醒运行中 `Workspace` 调谐的同时也入队 `WorkspaceWarmPool` 调谐，从而在默认配置或灰度规则变更时及时回收更新温池容量。
15. 作为集群运维人员，我希望 `Workspace Environment` 和 `WorkspaceExec` 控制器从实时 Manager 配置 Store 中读取 Runner Image、`rc-kube` 镜像与环境工具镜像，从而无需重启 Manager 即可在全部 Workspace 控制器间一致生效镜像滚动更新。
16. 作为集群运维人员，我希望灰度规则（Rollout）与默认规则（Defaults）按确定顺序求值（先合并基础默认值 + 默认规则，再基于最终生效的 RuntimeClass 与特性开关评估灰度规则），从而避免灰度评估读取到规则生效前的陈旧值。
17. 作为集群运维人员，我希望 CLI 参数与 Manager 配置共享单一权威的默认 Docker DinD 镜像及归档默认值，从而避免因配置供给方式不同而导致集群行为静默漂移。
18. 作为集群运维人员，我希望 `POD_NAMESPACE` 仅作为 needy 控制器命名空间的基础默认值，而不是覆盖显式的 ConfigMap 配置，从而确保 ConfigMap 行为可预期。
19. 作为集群运维人员，我希望可选控制器（如 needy）与可选 Watch（如 DRA `ResourceClaimTemplate`）仅在 Manager 配置启用或集群 API 支持时才注册，从而让精简集群避免不必要的 Watch 与日志噪音。
20. 作为集群运维人员，我希望已禁用或配置错误的可选特性（包括 DataPlane 缺少网关 SPIFFE ID、Storage Archive 缺少已配置客户端）在规划阶段即 fail-fast 并写入清晰的永久失败 Condition，且不创建任何 PVC 或 Pod，从而避免无效请求产生残余基础设施或无限重试。
21. 作为集群运维人员，我希望 `RuntimeDefinition` 能力定义能表达热挂载兼容性，并在 WarmPool 匹配时校验 Pod 级资源一致性，从而让不兼容运行时被清晰拒绝、WarmPool 认领绝不接收不匹配的 Pod。
22. 作为集群运维人员，我希望未配置热挂载且无活跃辅助 Pod 的 Linux `Workspace` 调谐跳过每次循环都 List 辅助 Pod，从而降低稳态下的 API Server 负载。
23. 作为维护者，我希望全部 5 个 Workspace 领域 Reconciler 运行在 `reconcilex.Runner` 与 `reconcilex.Scope` 之上并采用基于 diff 的延迟状态刷新，从而将冗余的 `Status().Update` 调用（包括单次 `Workspace Environment` 绑定中的 4 次连续状态写入）收敛为每次调谐至多一次 Patch。
24. 作为维护者，我希望 `reconcilex.Scope` 支持非短路、最早时间优先的 `RequeueAfter` 提示，从而使多步骤 Reconciler 能够预约未来唤醒时间（保留期截止时间、空闲超时、构建重试）而无需中止后续步骤或手写 `defer` 合并逻辑。
25. 作为维护者，我希望所有重复的 Kubernetes 查询（按目标/Pod 查询 `WorkspaceExec`、热挂载辅助/清理 Pod、可用/已认领的 WarmPool Pod）集中封装到基于 `*reconcilex.Kube` 的强类型 Store 中，从而只在一处定义选择器键、所有权检查及 live/cached 一致性语义。
26. 作为维护者，我希望所有运行时 Pod 的标签、注解、拓扑标记、可写 Worktree 声明与用户元数据同步均由高内聚的 `RuntimePod` 领域模型统一管理，从而杜绝注解键与兼容解析散落在十几个文件中。
27. 作为维护者，我希望用 4 个按生命周期划分的值对象（`RuntimePlan`、`HomeStorageState`、`EnvironmentBinding`、`MountAndSidecarPlan`）和显式传递的 `ConfigSnapshot` 替代 58 字段的可变状态结构体，从而使每个调谐阶段输入、输出和不变量清晰可见，且彻底消除 `context.Context` 隐式偷运。
28. 作为维护者，我希望将纯 PVC 绑定/失败检测放进 `pkg/k8s/volumeclaim`、终态 Pod 检测放进 `pkg/k8s/conditions`，从而使控制器无需构造临时假 `WorkspaceReconciler` 结构体或维护单行直通包装函数。
29. 作为维护者，我希望将 Storage Archive（客户端、纯状态机、统一 Job/Pod 构建器、内嵌脚本）与运行时规划（`RuntimeDefinition`、GPU/DRA、激活、终态恢复）抽离到独立的非控制器包中并维持严格无环依赖图，从而让控制器包聚焦于调谐编排。
30. 作为维护者，我希望所有触及的代码符合仓库的惯用 Go 代码品味（在分类错误前先判 `if err != nil`、可失败的多字段结构体返回 `nil, err`、消除位置布尔参数与临时参数袋、消除 `runtimeDefPlanned` 双轨回退路径），从而让 `golangci-lint` 与 `alint` 保持全绿且零新增豁免。

## 实现决策

- **严格无环的四层架构**：
  - **Layer 0（纯 K8s 原语与共享配置）**：既有 `pkg/k8s/*` 包以及共享 Workspace 配置类型/常量（Docker、GPU 资源名、Storage Archive 配置、共享标签/Reason/索引键/超时）和准入拒绝/退避类型。零导入任何控制器包。
  - **Layer 1（领域模型、强类型 Store 与重型子系统）**：
    - 基于 `*reconcilex.Kube` 构建的强类型查询 Store：`ExecStore`、`HotMountPodStore` 与 `WarmPoolStore`（统一收口标签/字段选择器、live/cached 读取意图、删除时间戳过滤、`IsControlledBy` 校验以及 WarmPool Pod/PVC 原子所有权转移）。
    - `RuntimePod` 领域视图：统一管理运行时 Pod 身份（`Key`）、拓扑标记/认领、可写 Worktree 解析（含旧版兼容回退）、用户元数据同步、Home/Docker PVC 声明提取及初始化失败诊断。就绪检查直接调用 `pkg/k8s/conditions` 而不再做一层包装。
    - `ConfigSnapshot` + `Resolver`：基于 `managerconfig.Store` 为每个目标对象生成不可变的有效配置快照，彻底消除通过 `context.Context` 偷运 Manager 配置与调谐代次。
    - 4 个按生命周期划分的 Workspace 规划值对象（`RuntimePlan`、`HomeStorageState`、`EnvironmentBinding`、`MountAndSidecarPlan`），替代 58 字段的可变 `resolvedWorkspace`。
    - 抽离独立的非控制器包：Storage Archive（客户端、基于 `atomic.Pointer` 的响应式热替换包装、纯状态机、统一 4 合 1 归档 Job/Pod 构建器、内嵌 Shell 脚本）与 Workspace 运行时规划（复用 `managerconfig` glob 匹配的 `RuntimeDefinition` 规划器、GPU/DRA 规划、激活构建器、终态恢复规划器）。
  - **Layer 2（可插拔特性模块与 `reconcilex` Reconciler）**：
    - 精简的可插拔特性契约（`Enabled`、纯函数 fail-fast `Plan`、`Reconcile`、`ApplyToPod`、`Cleanup`），覆盖 Docker、GPU/DRA、Storage Archive、DataPlane、Hot Mount 与 Needy。
    - 全部 5 个 Reconciler（`WorkspaceWarmPool`、`WorkspaceExec`、`WorkspaceEnvironment`、`WorkspaceRetention` + `WorkspaceEnvironmentRetention`、`Workspace`）迁移至 `reconcilex.Runner` + `reconcilex.Scope`，并支持惰性初始化，以便在渐进式落地期间兼容既有的结构体字面量测试装配方式。
  - **Layer 3（启动装配）**：Manager 启动期优先初始化 `managerconfig.Store`，基于合并后的 Store 构建响应式 Storage Archive 客户端，将 `SetOnUpdate` 扇出通知至 `Workspace` 与 `WorkspaceWarmPool` Reconciler，并依据有效 Manager 配置与集群 API 可用性条件注册可选控制器与 Watch。
- **克制的 `pkg/k8s/*` 扩展与依赖治理**：
  - 在 `reconcilex` 中新增 `Scope.RequeueAfter(d time.Duration)`（最早非零时长胜出、非短路）与 `ClockOrReal(clk)`。
  - 将 `admissionRetries` 与 `WorkspaceRetentionReconciler` 的 `defer gate.Reopen` 保留在领域本地，不对 `reconcilex` 做过度泛化。
  - 将纯 StorageClass WFFC（`BindsOnFirstConsumer`）和 PVC 告警事件检查（`FindProvisioningFailure`）迁移至 `pkg/k8s/volumeclaim`，将 `IsPodTerminal` 迁移至 `pkg/k8s/conditions`。
  - 统一采用 Go 1.27 标准库（`new(expr)`、`cmp.Or`、`errors.AsType[T]`、`slices`/`maps`，以及用于纯计时器测试的 `testing/synctest`）和显式强类型配置合并；从 `go.mod` 中移除基于反射的 `dario.cat/mergo` 和单点使用的 `github.com/sourcegraph/conc`。
- **默认值与优先级的单一真相源**：
  - 权威默认常量（DinD 镜像、归档默认值）仅定义在 `managerconfig` 中。
  - `ConfigSnapshot` 先完成基础默认值与默认规则解析，再构建灰度 `EvalContext`，随后一次性评估 Rollouts 与 `RuntimeDefinition`。
  - 删除遗留的 `mergeDockerPlacement` 和 `runtimeDefPlanned` 回退分支；Storage Archive 辅助工作负载直接复用解析后的 `RuntimeDefinition` 调度配置并清空 `RuntimeClassName`。
- **按 7 个独立切片渐进交付（Slice 0 至 Slice 6）**：
  - **Slice 0**：结构重构前的独立 P0/P1 正确性热修（配套回归测试）。
  - **Slice 1**：`pkg/k8s/*` 扩展 + `WorkspaceWarmPool` 迁入 `reconcilex` + WarmPool 配置热更新扇出。
  - **Slice 2**：领域 Store、`RuntimePod`、`ConfigSnapshot`、单一 `Store` 装配，以及代码品味与依赖清理。
  - **Slice 3**：抽离 Storage Archive 与 Workspace 运行时规划包，打破全部 6 条包内循环依赖。
  - **Slice 4**：将 `WorkspaceExec` 与 `WorkspaceRetention` Reconciler 迁入 `reconcilex`。
  - **Slice 5**：将 `WorkspaceEnvironment` Reconciler 迁入 `reconcilex`（将 12 处手写状态更新路径与单次 4 连写收敛为单次刷新）。
  - **Slice 6**：两步完成 `WorkspaceReconciler` 迁移（6a：阶段拆解 + 4 对象规划结构 + 特性模块；6b：接入 `reconcilex.Runner` + `Scope`）。

## 测试决策

- **核心测试接缝（尽可能高层、复用既有接缝）**：
  1. **Reconciler 边界（`Reconciler.Reconcile(ctx, ctrl.Request)` 搭配 `k8stest` fake client + `managerconfig.NewStaticStore`）**：全部 5 个 Reconciler 的主集成测试接缝，断言持久化后的 Kubernetes API 状态（创建/删除的 Pod、PVC、Job、Secret、ResourceClaimTemplate、Status Conditions、`ObservedGeneration`、`RuntimePodName`、重入队时长，以及规划拒绝时的零副作用）。
  2. **纯规划与配置解析接缝（`ConfigSnapshot.Resolve*`、`PlanRuntimeDefinition`、特性 `Plan`、归档状态跃迁）**：无需 fake client 的纯单元测试，验证 4 层配置优先级、灰度求值顺序、能力矩阵与失败 Reason。
  3. **库原语接缝（`pkg/k8s/reconcilex`、`pkg/k8s/volumeclaim`、`pkg/k8s/conditions`）**：自包含的 `-race` 单元测试，验证 `Scope.RequeueAfter` 折叠、`BindsOnFirstConsumer`、`FindProvisioningFailure` 与 `IsPodTerminal`。
- **高质量测试标准**：
  - 仅断言外部可观测行为（持久化 Kubernetes 对象、Status Conditions、返回的 `ctrl.Result` 以及发出的事件/指标），绝不断言私有辅助函数调用次数或内部结构体字段。
  - Slice 0–5 中的每个 Bug 都必须先编写复现失败的回归测试并附带 `ROOT CAUSE:` 头部注释，再合入修复。
  - 遵循 `AGENTS.md` 命名规范（`Test<UnitOrBehavior>` 搭配短句 `t.Run` 子测试），并在每个触及的包上运行 `make lint-fix` 与 `go test -count=1 -race`。
- **代码库既有先例**：
  - `internal/controllers/needy/`：`reconcilex.Runner`/`Scope` 控制器测试与 `common.go` 目录布局。
  - `pkg/k8s/reconcilex/`：`Runner`/`Scope`/`Kube` 单元测试。
  - `internal/controllers/workspaces/` 中既有的 `k8stest.NewFakeClientBuilder` 测试套件。

## 范围之外

- 修改 `Workspace`、`Workspace Environment`、`WorkspaceExec`、`WorkspaceWarmPool` 或 `RuntimeDefinition` 的 CRD Schema、API 版本或线缆格式。
- 实现独立的 `RuntimeDefinition` 状态校验 Reconciler（归属 `configs.rc.ayaka.io` 单独跟踪）。
- 重构 `internal/controllers/repositories/`、`internal/controllers/configs/`、`internal/datad/` 或 `envbuild/`。
- 替换 `controller-runtime` 或引入第三方 DI / Patch 框架（`go.uber.org/fx`、`fluxcd/pkg/runtime/patch`、`cluster-api/util/patch`）。
- 修改 `Workspace` 生命周期初始化容器的挂载隔离安全策略（作为独立安全切片跟踪）。

## 延伸参考

- 详细架构图、行级 Bug 复现定位与重构后包/调用关系图见 [2026-12-18-workspaces-controller-refactor-design.md](2026-12-18-workspaces-controller-refactor-design.md)。
- Go 依赖与标准库选型裁决见 [2026-12-18-workspaces-ecosystem-scouting-review.md](2026-12-18-workspaces-ecosystem-scouting-review.md)。
