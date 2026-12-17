# Workspaces 控制器重构与 `reconcilex` Go 1.27 打磨 —— RSI 日志

- **日期**：2026-12-18
- **分支**：`refactor/workspaces-reconcilex`（基于 `origin/main` `ab7af9f9`）
- **参考文档**：`docs/ai/references/workspaces/`（`spec`、`design`、`ecosystem-scouting-review`、`api-and-reconcilex-primitives-design`）

## 变更摘要

1. **Bug 加固（Slice 0 + Codex Review）**：
   - 修复了 11 个已核实的 P0/P1/P2 审计 Bug（`reasonStarting` 覆写 WarmPool `RuntimePodName`、`EnvDefaults` `Block` 模式死锁、`completeArchiveRestoreJob` 检查点顺序、归档唤醒期间 Worktree/Repository 锁抖动、`WorkspaceEnvironment` Commit `capturedImage` 恢复、WarmPool 临时 Docker PVC 泄漏、`effectiveArchivePlacement` 遵循 `RuntimeDefinition.Placement`、`cleanupWorkspaceArchive` S3 前缀清理竞态、`EditorIdleTimeout` 饿死构建与 GC、热挂载准入退避、Docker PVC 按实际 `VolumeMode` 复用及归档失败保留历史元数据）。
   - 修复了 3 处超 63 字符 K8s Job 命名 Bug（`repositoryBootstrapJobName`、`storagearchive.PushJobName`、`storagearchive.RestoreJobName`），改用防碰撞的 `k8sutils.FormatDNS1123LabelWithHash`（只要规范化改变了输入或长度超过 63 字符即附加哈希）。
   - 处理了全部 4 项 `codex review` 指出点（持久化 `spec.docker.volume` PVC 不打临时 Docker 标签、经清洗的短 Job 名同样附加哈希、为 `WorkspaceExecReconciler` 启用 `WithRunnerOptimisticLock`、对齐 `workspacemodel` Docker 卷名与 `rcplatform.DockerDataVolumeName`）。
2. **`pkg/k8s/*` Operator 框架演进（Go 1.27）**：
   - `pkg/k8s/reconcilex`：在 `*Kube` 上新增 Go 1.27 泛型方法（`GetOne`、`GetCachedOne`、`ListMany`、`ListCachedMany`、`DeleteOne`、`EnsureOne`、`EnsureOwnedBy`、`AdoptInto`、`AwaitDeletedOne`），在 `*Scope[T]` 上新增（`EnsureOwnedOne`、`Adopt`、`RequeueAfter`、`RequeueUntil`、`Clock`、`Now`），并新增 `ClockOrReal`、`WithClock`、`ConditionError` + `WithOnConditionError`、`FieldIndex[T]` + `EnqueueMapper`、`RegisterIf`、`HasGVK`。
   - `pkg/k8s/podspec`：分层作用域回调 + 不可变模板继承的声明式 Mount/Pod 构建器（`NewPod`/`Extend`/`OverrideContainer`、`NewJob`/`Extend`/`PodFrom`/`MustBuild`，含 `Audit`），已在 `internal/storagearchive/pod.go` 实战验证。
   - `pkg/k8s/conditions`：新增 `IsPodTerminal`、`Remove`、`Sync`。
   - `pkg/k8s/volumeclaim`：新增 `EnsureSize`、`ObserveResize`、`AllowsExpansion`，采用 Go 1.26 `errors.AsType`。
3. **生态与架构清理**：
   - 从 `go.mod` 移除 `dario.cat/mergo`（替换为显式强类型合并 + `cmp.Or`）与 `github.com/sourcegraph/conc`，并通过 `.golangci.yml` `depguard` 永久防回退。
   - 抽离 `internal/storagearchive/`（约 1,500 行）与 `internal/workspacemodel/`（`RuntimePodStore`、`ExecStore`、`HotMountPodStore`、`WarmPoolStore`）。
   - 将 `internal/controllers/workspaces/` 中全部 5 个 Reconciler 迁入 `reconcilex.Runner`，将 `(*WorkspaceReconciler).Reconcile` 从 694 行 / 130 分支拆解为 3 行入口包装 + 53 行阶段编排器，移除两个 `context.Context` 隐式偷运 key，去除 17 个文件的冗余 `workspace_` 前缀，并修复 `Makefile` `arch-metrics`。
4. **校准后的 `.alint/` 规则（Fixtures 100% 精确率 / 100% 召回率）**：
   - 新增 `k8s/checkpoint-before-destructive-cleanup`、`design/no-context-business-smuggling`、`k8s/respect-existing-resource-immutability`，并加固 `design/idiomatic-go-taste`（拦截临时构造兄弟 Reconciler 与过早拆碎的微小辅助函数）。

## 延后跟进候选切片

- **在其余构建器中推广 `pkg/k8s/podspec`**：`internal/runtime/platform/pods.go`（顺带修复既有的初始化容器 Secret 挂载暴露问题）、`internal/runtime/platform/build_pod.go`、`internal/controllers/workspaces/hot_mount.go`、`internal/controllers/repositories/` 与 `internal/needypod/`。
- **抽离 `internal/workspaceruntime/`**（`RuntimeDefinition` 规划器 + GPU/DRA 规划器）以及 **纯 StorageArchive FSM**（`(ArchiveState, Observation) -> (NextStatus, []Effect)`）。
- **在独立清理 PR 中用 Go 1.27 标准库 `import "uuid"` 替换全仓 `github.com/google/uuid`**。
- **横向可扩展的 Driver/Provider 注册表**：凭据驱动（当前在 3 个控制器中分别 switch）、Prefix 环境物化器以及 `WorkspaceExec` 目标适配器。
- **待 `WorkspaceReconciler` 阶段拆解稳定后，将 `resolvedWorkspace`（58 字段）拆分为 4 个按生命周期划分的结构体**（`RuntimePlan`、`HomeStorageState`、`EnvironmentBinding`、`MountAndSidecarPlan`）与可插拔 `features.Feature` 模块。
