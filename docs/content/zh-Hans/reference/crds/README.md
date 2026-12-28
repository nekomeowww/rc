# 自定义资源

每个 rc 对象都是 Kubernetes 自定义资源，所以你可以用 `rcctl`、`kubectl` 或任何 Kubernetes 客户端读取和修改它。rc 定义了 16 种类型。每种类型都有自己的参考页面，列出每个 spec 和 status 字段，以及它的类型、默认值和校验规则。这些页面由 `config/crd/bases/` 中的 CRD schema 生成，而 CRD schema 由 Go 类型生成。

你也可以用 `kubectl explain` 从集群中读取 schema，例如 `kubectl explain workspaces.spec.dataPlane`。

::: warning
所有 rc API 都是 `v1alpha1`。字段和行为可能在不同版本之间发生变化，且没有弃用期。升级前请阅读[更新日志](../../changelog.md)。
:::

## Workspaces {#workspaces}

| 类型 | 说明 |
| --- | --- |
| [Workspace](workspaces/workspace.md) | 持久化的开发机器：一个 home 卷、代码挂载、凭据，以及运行进程、服务和 Agent 的运行时 Pod。 |
| [WorkspaceEnvironment](workspaces/workspace-environment.md) | 由 EnvSpec 定义的可复用环境，为 Workspace 提供镜像和 home，或在某个前缀下添加工具。 |
| [WorkspaceExec](workspaces/workspace-exec.md) | 在 Workspace 或环境草稿中由 rc 管理、最多运行一次的命令。由 `rcctl exec` 和 `rcctl run` 创建。 |
| [WorkspaceWarmPool](workspaces/workspace-warm-pool.md) | 预先启动的 Linux Workspace 运行时 Pod 和 home PVC，新的 Workspace 可以直接认领，而不必冷启动。 |
| [Actor](workspaces/actor.md) | 一次 needy 运行，其 actor 运行在 Firecracker 虚拟机中，并向执行器 Workspace 发送命令。 |

## Repositories {#repositories}

| 类型 | 说明 |
| --- | --- |
| [Repository](repositories/repository.md) | 镜像到持久化父卷中的 Git 远程仓库，Worktree 从中克隆。 |
| [RepositorySync](repositories/repository-sync.md) | 将 Repository 与其远程仓库同步一次的请求。 |
| [RepositoryExec](repositories/repository-exec.md) | 在 Job 中针对 Repository 父卷运行一次的命令。 |
| [Worktree](repositories/worktree.md) | 位于独立子卷中的隔离检出，从 Repository 克隆而来。Workspace 挂载 Worktree。 |
| [WorktreeExec](repositories/worktree-exec.md) | 在 Job 中针对 Worktree 子卷运行一次的命令。 |

## Devices {#devices}

| 类型 | 说明 |
| --- | --- |
| [DeviceDefinition](devices/device-definition.md) | 集群作用域的受支持虚拟或物理设备描述，以及它预先打包的资源。 |
| [Device](devices/device.md) | 基于 DeviceDefinition 创建的受管设备实例。 |
| [DeviceWarmPool](devices/device-warm-pool.md) | 预先启动并暂停的 Device Pod，可以快速认领和恢复。 |

## Configs {#configs}

| 类型 | 说明 |
| --- | --- |
| [Credential](configs/credential.md) | 对 Secret 键的引用，加上出示它们的方式：SSH 密钥、HTTP Basic、Bearer 令牌、HTTP 请求头，或进程文件和环境变量。 |
| [AgentCredential](configs/agent-credential.md) | 某个编码 Agent 的凭据文件，例如 Codex 的 `auth.json`。 |
| [RuntimeDefinition](configs/runtime-definition.md) | RuntimeClass 在集群范围内的能力和 Pod 要求。见 [RuntimeDefinition](../../configuration/runtime-definitions.md)。 |

## API 组 {#api-groups}

| 组 | 版本 | 类型 |
| --- | --- | --- |
| `workspaces.rc.ayaka.io` | `v1alpha1` | [Workspace](workspaces/workspace.md)、[WorkspaceEnvironment](workspaces/workspace-environment.md)、[WorkspaceExec](workspaces/workspace-exec.md)、[WorkspaceWarmPool](workspaces/workspace-warm-pool.md)、[Actor](workspaces/actor.md) |
| `repositories.rc.ayaka.io` | `v1alpha1` | [Repository](repositories/repository.md)、[RepositorySync](repositories/repository-sync.md)、[RepositoryExec](repositories/repository-exec.md)、[Worktree](repositories/worktree.md)、[WorktreeExec](repositories/worktree-exec.md) |
| `devices.rc.ayaka.io` | `v1alpha1` | [DeviceDefinition](devices/device-definition.md)、[Device](devices/device.md)、[DeviceWarmPool](devices/device-warm-pool.md) |
| `configs.rc.ayaka.io` | `v1alpha1` | [Credential](configs/credential.md)、[AgentCredential](configs/agent-credential.md)、[RuntimeDefinition](configs/runtime-definition.md) |

每种类型都有 `status` 子资源。条件是 `status.conditions` 中标准的 `metav1.Condition` 条目。对每种类型，`Ready` 由其控制器报告的其他条件派生。RuntimeDefinition 和 DeviceDefinition 是集群作用域的，其他类型都是命名空间作用域的。这里使用的词语遵循[术语与概念](../../../../TERMS_AND_CONCEPTS.md)。

## 另请参阅 {#see-also}

- [标签与注解](../labels-and-annotations.md)
- [rc-manager-config](../../configuration/manager-config.md)：这些资源的集群默认值。
- [概念](../../guide/get-started/concepts.md)
