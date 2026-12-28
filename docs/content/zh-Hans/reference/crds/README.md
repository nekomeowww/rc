# 自定义资源

rc 定义了 16 种 <KubernetesCRD>自定义资源</KubernetesCRD>，可通过 <Rcctl />、<KubernetesKubectl /> 或任意 <Kubernetes /> 客户端读写。各类型参考页列出全部 spec 与 status 字段、类型、默认值及校验规则，由 `config/crd/bases/` 中的 CRD schema 自动生成（源于 Go 类型定义）。

也可在集群中通过 `kubectl explain` 查询在线 schema，例如 `kubectl explain workspaces.spec.dataPlane`。

::: warning
所有 rc API 均为 `v1alpha1`。字段与行为可能在版本迭代间变更且不设弃用期，升级前请查阅[更新日志](../../changelog.md)。
:::

## Workspaces {#workspaces}

| 类型 | 职责 |
| --- | --- |
| [Workspace](workspaces/workspace.md) | 持久化开发实例：包含 home 卷、代码挂载、凭据及运行进程、服务与 Agent 的运行时 <KubernetesPod />。 |
| [WorkspaceEnvironment](workspaces/workspace-environment.md) | 由 <RcEnvSpec /> 定义的可复用环境，为 Workspace 提供镜像与 home，或在前缀目录下挂载工具链。 |
| [WorkspaceExec](workspaces/workspace-exec.md) | 在 <RcWorkspace /> 或 <RcEnvironmentDraft /> 内由 rc 管理的至多执行一次的命令（由 `rcctl exec`、`rcctl run` 创建）。 |
| [WorkspaceWarmPool](workspaces/workspace-warm-pool.md) | 预启动的 <TechLinux /> <RcWorkspacePod /> 与 home <KubernetesPVC /> 池，供新建 Workspace 即时认领。 |
| [Actor](workspaces/actor.md) | 单次 needy 运行实例：在 <TechFirecracker /> 虚拟机内运行驱动逻辑，并向执行器 Workspace 下发命令。 |

## Repositories {#repositories}

| 类型 | 职责 |
| --- | --- |
| [Repository](repositories/repository.md) | 镜像至持久化父卷的 <TechGit /> 远程仓库，供 Worktree 克隆。 |
| [RepositorySync](repositories/repository-sync.md) | 将 <RcRepository /> 与远程仓库同步一次的一次性请求。 |
| [RepositoryExec](repositories/repository-exec.md) | 在 <KubernetesJob /> 中针对 Repository 父卷运行一次的命令。 |
| [Worktree](repositories/worktree.md) | 从 Repository 克隆到独立子卷的隔离检出，供 Workspace 挂载。 |
| [WorktreeExec](repositories/worktree-exec.md) | 在 <KubernetesJob /> 中针对 <RcWorktree /> 子卷运行一次的命令。 |

## Devices {#devices}

| 类型 | 职责 |
| --- | --- |
| [DeviceDefinition](devices/device-definition.md) | 集群作用域的虚拟或物理设备规格及预打包资产定义。 |
| [Device](devices/device.md) | 基于 <RcDeviceDefinition /> 创建的受管设备实例。 |
| [DeviceWarmPool](devices/device-warm-pool.md) | 预启动并暂停的 <RcDevice /> Pod 池，支持快速认领与恢复。 |

## Configs {#configs}

| 类型 | 职责 |
| --- | --- |
| [Credential](configs/credential.md) | 引用 <KubernetesSecret /> 键并定义注入形式：SSH 密钥、HTTP Basic、Bearer 令牌、HTTP 请求头或进程文件/环境变量。 |
| [AgentCredential](configs/agent-credential.md) | 单个编码 Agent 的凭据文件（如 Codex `auth.json`）。 |
| [RuntimeDefinition](configs/runtime-definition.md) | 集群级 <KubernetesRuntimeClass /> <RcCapability>能力</RcCapability>与 <KubernetesPod /> 调度要求（[RuntimeDefinition](../../configuration/runtime-definitions.md)）。 |

## API 组 {#api-groups}

| API 组 | 版本 | 类型 |
| --- | --- | --- |
| `workspaces.rc.ayaka.io` | `v1alpha1` | [Workspace](workspaces/workspace.md)、[WorkspaceEnvironment](workspaces/workspace-environment.md)、[WorkspaceExec](workspaces/workspace-exec.md)、[WorkspaceWarmPool](workspaces/workspace-warm-pool.md)、[Actor](workspaces/actor.md) |
| `repositories.rc.ayaka.io` | `v1alpha1` | [Repository](repositories/repository.md)、[RepositorySync](repositories/repository-sync.md)、[RepositoryExec](repositories/repository-exec.md)、[Worktree](repositories/worktree.md)、[WorktreeExec](repositories/worktree-exec.md) |
| `devices.rc.ayaka.io` | `v1alpha1` | [DeviceDefinition](devices/device-definition.md)、[Device](devices/device.md)、[DeviceWarmPool](devices/device-warm-pool.md) |
| `configs.rc.ayaka.io` | `v1alpha1` | [Credential](configs/credential.md)、[AgentCredential](configs/agent-credential.md)、[RuntimeDefinition](configs/runtime-definition.md) |

通用约定：

- **状态与条件：** 每种资源均提供 `status` 子资源并在 `status.conditions` 中记录标准 `metav1.Condition`；`Ready` 始终由控制器上报的其他条件推导得出。
- **作用域：** <RcRuntimeDefinition /> 与 <RcDeviceDefinition /> 为集群作用域，其余资源均为命名空间作用域。
- **术语：** 遵循[术语与概念](../../../../TERMS_AND_CONCEPTS.md)。

## 另请参阅 {#see-also}

- [标签与注解](../labels-and-annotations.md)
- [rc-manager-config](../../configuration/manager-config.md)：上述资源的集群默认值。
- [概念](../../guide/get-started/concepts.md)
