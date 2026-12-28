# Doctor

本页帮助你用 `rcctl doctor` 找出损坏的存储、缺失的运行时 <KubernetesPod />、过期的状态、删除阻塞以及 <RcRuntimeDefinition /> 问题。

`rcctl doctor` 是只读的：它从不删除、更新或 patch 任何对象。当 <RcWorkspace /> 迟迟没有就绪、对象无法删除时运行它，并在每次升级 `rc` 之前运行它。

## 前提条件 {#prerequisites}

- 对要检查的<KubernetesNamespace>命名空间</KubernetesNamespace>有读取权限的 `rcctl`。见[安装 `rcctl`](../deploy/installation.md#install-rcctl)。
- 升级之前：目标版本的 `rcctl`。

## 运行 doctor {#run-doctor}

```sh
rcctl -n development doctor
rcctl doctor -A -o json
```

| 参数 | 含义 | 默认值 |
| --- | --- | --- |
| `-n`、`-A`（`--all-namespaces`） | 一个命名空间，或所有命名空间。缺少权限的部分显示为 `unknown`。 | 当前命名空间 |
| `-o`（`--output`） | `table`、`wide`、`json` 或 `yaml` | |
| `--large-pvc` | 报告请求容量达到或超过该值的 <KubernetesPVC />（不是实际用量） | `100Gi` |
| `--unhealthy-for` | 某个状况持续不健康多久之后才报告 | `30m` |
| `--unused-for` | <RcWorktree /> 的最短存在时间和执行不活跃时间。这并不能证明数据可以安全删除。 | `168h` |
| `--manager-namespace`、`--manager-configmap`、`--manager-configmap-key` | 从哪里读取管理器配置 | `rc-system`、`rc-manager-config`、`config.yaml` |

警告和提示输出到 stderr。结构化的 stdout 只包含一个文档。

## doctor 报告什么 {#what-doctor-reports}

Doctor 报告运行时和存储故障、引用关系、属主身份、删除阻塞以及 <KubernetesPVC /> 请求。请求容量不等于实际用量，也不等于可回收的存储。缺少权限的部分保持为 `unknown`；但只要另一种资源能成功列出，仍然可以证明它所引用的依赖不存在。

Doctor 读取控制器在 status 中发布的决策，不会在客户端重新推导：

| 发现 | 来源 |
| --- | --- |
| `MissingStorage`、`PVCConflict` | `StorageReady`（<RcWorkspace />、<RcWorkspaceEnvironment />、<RcRepository />）或 `VolumeReady`（<RcWorktree />），原因为 `VolumeClaimLost` 或 `VolumeClaimConflict` |
| `MissingRuntime`、`TerminalRuntimePod` | Workspace 的 `RuntimeReady`，原因为 `RuntimeMissing` 或 `RuntimeTerminal`。消息说明运行时是已完成还是失败，以及原因。`Ready` 可能先列出别的状况，所以 doctor 读取 `RuntimeReady` |
| `DeletionPending`、`DeletionBlocker` | `DeletionBlocked`（Workspace、Worktree、Repository）：原因、消息以及距上次转换的时间。其他资源类型，以及控制器写入该状况之前的这些类型，改为显示它们的 finalizer |
| `StorageUnpublished` | status 中没有给出 PVC。Doctor 从不根据对象名称推测 PVC 名称 |
| 执行完成时间 | <RcWorkspaceExec />、<RcWorktreeExec />、<RcRepositoryExec /> 和 <RcRepositorySync /> 上的 `status.completedAt` |
| Workspace 证据 `idle-suspend-at`、`delete-at`、`active-executions` | `status.lifecycle`；`none` 表示没有安排自动操作 |

以下检查保留在客户端，因为 status 无法报告它们：

- 对 status 中给出的 PVC 和 <KubernetesPod /> 做一次存在性检查。如果该对象不存在，即使 `Ready` 为 `True`，doctor 也会报告 `MissingStorage` 或 `MissingRuntime`：status 可能已过期，或者控制器可能已停止运行。
- 当 `status.observedGeneration` 低于 generation 时报告 `StaleStatus`。
- 没有属主引用的 PVC，以及能否从 rc 资源追溯到它们。
- 对 RBAC 隐藏的资源类型报告 `VisibilityUnknown`、`RuntimeUnknown` 和 `StorageUnknown`。
- 阈值类检查：`LongUnhealthy`、`LargeStorageRequest`，以及来自 PVC 事件的 `ProvisioningFailure`。

## 升级前检查 RuntimeDefinition {#check-runtimedefinitions-before-an-upgrade}

Doctor 还会用你所运行的 `rcctl` 版本中的解析器检查 [RuntimeDefinition](../../configuration/runtime-definitions.md)。请在升级管理器之前，运行目标版本的 `rcctl`：

```sh
rcctl doctor -A
rcctl doctor -A --manager-namespace rc-system --manager-configmap rc-manager-config
```

RuntimeDefinition 不再叠加。每个工作负载只应用一个定义：选中它的定义中优先级最高的那个。定义与工作负载之间的冲突会导致解析失败。Doctor 报告会发生哪些变化：

| 发现 | 含义 | 修复 |
| --- | --- | --- |
| `RuntimeDefinitionTie` | 两个或更多定义以相同的最高优先级选中该 <RcWorkspace /> 或 <RcDevice />。它无法启动；正在运行的会保留 <KubernetesPod />，但报告 `RuntimeResolved=False` | 提高其中一个定义的优先级，或收窄 `spec.match` |
| `RuntimeSchedulingConflict` | 应用的定义和工作负载把同一个 `nodeSelector` 键设为不同的值，或都设置了 `affinity`，或设置了不同的 `hostUsers` | 从其中一方删除该字段 |
| `RuntimeResolutionRejected` | 解析器因其他原因拒绝该工作负载，例如运行时不提供某个 Feature | 阅读消息中的原因 |
| `RuntimeDefinitionStacking` | 多个定义选中该工作负载。只有列出的第一个生效；只由其他定义设置的字段不再作用于它 | 把这些定义合并为每个目标一个 |
| `RuntimeDefinitionInvalid` | 该定义在此版本中验证失败（例如 `match.when` 无法编译）。它不会成为候选 | 修复该定义 |
| `RuntimeDefinitionNotAccepted` | 集群报告 `Accepted=False`，但该定义在此版本中有效。管理器可能运行的是另一个版本 | 检查管理器版本 |
| `RuntimeDefinitionNotValidated` | 还没有 RuntimeDefinition 控制器验证过当前 generation。升级前出现这种情况是正常的 | 无需处理 |
| `LegacyDockerPlacement` | 管理器配置仍然设置了已被移除的 `docker.nodeSelector` 或 `docker.tolerations` | 把调度要求写成一个匹配 <TechDocker /> 运行时构建的 RuntimeDefinition |
| `ManagerConfigUnavailable` | Doctor 无法读取或解码管理器配置，因此使用了内置默认值 | 检查 `--manager-namespace` 和 `--manager-configmap` |

这些检查的工作方式：

- Doctor 自己验证每个定义，不信任它的 `Accepted` 状况，因为运行旧版管理器的集群没有 RuntimeDefinition 控制器。
- 它从 <KubernetesConfigMap /> 读取管理器配置，看不到管理器的命令行参数。它在报告已移除的 Docker 调度字段之后会忽略它们，因此其他设置仍然生效。
- 它用与控制器相同的代码解析每个 Workspace 和 Device，并把 status 中给出了运行时 Pod 的 Workspace 视为正在运行。
- 运行时相关的发现位于 JSON 和 YAML 输出的 `runtime` 下。

`rcctl workspace get` 和 `rcctl device get` 显示每个工作负载记录在 `status.runtime` 中的 <RcResolvedRuntime />，以及它的 `RuntimeResolved` 和 `Outdated` 状况。

执行历史不属于 doctor 或清理的范围：每个 Workspace 的 <RcKube>supervisor</RcKube> 负责保留和裁剪它，`rcctl ps -a` 可以列出它。见 [`design/workspace-exec-history.md`](../../../../design/workspace-exec-history.md)。

`rcctl` 的测试（`go test ./internal/rcctl/...`）使用一个拒绝所有非 GET 请求的本地 HTTP 夹具，没有测试会使用真实集群。

## 后续步骤 {#next-steps}

- [镜像仓库与升级](registries-and-upgrades.md#upgrade-rc)：完整的升级步骤。
- [可观测性](observability.md)：指向问题的指标和告警。
- [命令行界面](../cli/README.md)：查看 <RcWorkspace /> 和进程。
