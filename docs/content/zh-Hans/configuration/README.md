# 配置

本节说明 rc 如何配置：你要部署哪些部分、每项设置位于哪里，以及多个层级设置同一个值时以哪个为准。完整的字段列表见[参考](../reference/README.md)。

## 从这里开始 {#start-here}

<Cards>

<Card icon="i-lucide-boxes" title="组件" link="components.md">

了解什么运行在哪里、谁与谁通信，以及每个部分由哪些设置配置。

</Card>

<Card icon="i-lucide-ship-wheel" title="Helm Chart" link="helm.md">

使用 Helm chart 安装、配置和升级 rc。

</Card>

<Card icon="i-lucide-sliders-horizontal" title="rc-manager-config" link="manager-config.md">

设置 manager 的集群级默认值，并在不重启的情况下修改它们。

</Card>

<Card icon="i-lucide-cpu" title="RuntimeDefinition" link="runtime-definitions.md">

描述每个 RuntimeClass 能做什么，以及它的 Pod 运行在哪里。

</Card>

<Card icon="i-lucide-split" title="渐进式发布" link="rollouts.md">

先把一个新值交给一组 Workspace，再扩大范围或撤销。

</Card>

</Cards>

## 四个层级 {#the-four-layers}

rc 的配置分为四层。每一层是一种不同的对象，通常由不同的人负责，变化的频率也不同：

1. **安装时取值。** <TechHelm>Helm chart</TechHelm> 的 values（或 Kustomize 清单）决定存在哪些 <KubernetesDeployment />、<KubernetesService />、RBAC 对象和 manager 命令行标志。
2. **集群默认值。** `rc-manager-config` <KubernetesConfigMap /> 保存 <RcManager>manager</RcManager> 的集群级默认值，例如 <RcRunnerImage>runner 镜像</RcRunnerImage>、<TechDocker>Docker-in-Docker</TechDocker>、归档、GPU 模式和 <RcDatad /> 身份。
3. **集群策略对象。** 集群作用域的<KubernetesCRD>自定义资源</KubernetesCRD>描述某种运行时或设备型号能做什么，以及它的 <KubernetesPod /> 如何放置。<RcRuntimeDefinition /> 为 <KubernetesRuntimeClass /> 做这件事，<RcDeviceDefinition /> 为设备型号做这件事。
4. **单个对象的 spec。** <RcWorkspace />、<RcWorkspaceEnvironment />、<RcWorkspaceWarmPool />、<RcDevice /> 或 <RcRepository /> 的 spec 说明这一个对象需要什么。

| 层级 | 位置 | 通常由谁修改 | 修改何时生效 | 操作指南 | 参考 |
| --- | --- | --- | --- | --- | --- |
| Helm values | `charts/rc/values.yaml` 和你的 values 文件 | 平台运维人员 | `helm upgrade` 时 | [Helm Chart](helm.md) | [Helm values](../reference/helm-values.md) |
| Manager 标志 | manager Deployment 的 `args` | 平台运维人员 | manager 重启时 | [以哪个值为准](#which-value-wins-in-the-manager) | [rc-manager](../reference/cli/rc-manager.md) |
| `rc-manager-config` | manager 命名空间中的 ConfigMap，键为 `config.yaml` | 平台运维人员 | 保存时（热加载），`needy` 除外 | [rc-manager-config](manager-config.md) | [字段](../reference/manager-config.md) |
| RuntimeDefinition、DeviceDefinition | 集群作用域的自定义资源 | 平台运维人员 | 每个工作负载下一次调谐时 | [RuntimeDefinition](runtime-definitions.md) | [RuntimeDefinition](../reference/crds/configs/runtime-definition.md)、[DeviceDefinition](../reference/crds/devices/device-definition.md) |
| Workspace 及其他 spec | 命名空间作用域的自定义资源 | 用户、Agent、`rcctl` | 该对象下一次调谐时 | [概念](../guide/get-started/concepts.md) | [自定义资源](../reference/crds/README.md) |

Helm chart 根据 `managerConfig.config` 渲染 ConfigMap，根据 `runtimeDefinitions` 渲染 RuntimeDefinition。所以使用 Helm 时，第 1 到第 3 层可以来自同一个 values 文件。但在运行时它们仍是独立的：你可以直接编辑 ConfigMap 或某个 RuntimeDefinition，manager 读取的是线上的对象。下一次 `helm upgrade` 会把 values 文件中的内容写回去。

## Manager 中以哪个值为准 {#which-value-wins-in-the-manager}

manager 按从低到高的优先级，把内置默认值、`rc-manager-config` 文档、受支持的 `RC_ARCHIVE_*` 环境变量和已设置的命令行标志合并为一份经过校验、不可变的快照。保持默认值的标志不会覆盖 <KubernetesConfigMap />。[rc-manager-config](manager-config.md#which-value-wins) 说明了这个顺序，并列出 Kustomize 清单中优先于文档的标志。

Helm chart 只传入少数几个标志，[Manager](helm.md#the-manager) 列出了它们。大多数 `rc-manager-config` 字段都有对应的标志，例如 `runtime.runnerImage` 对应 `--runner-image`。[字段参考](../reference/manager-config.md)列出了每个字段对应的标志或环境变量。

## 单个 Workspace 以哪个值为准 {#which-value-wins-for-one-workspace}

manager 快照还不是最终结果。对每个 <RcWorkspace />，控制器会把快照与集群策略和 Workspace spec 组合起来。每一行都按从低到高的优先级阅读：

| 值 | 顺序（从低到高） |
| --- | --- |
| <TechLinux /> Workspace 和 <RcWorkspaceWarmPool /> 的 <RcRunnerImage>runner 镜像</RcRunnerImage> | `runtime.runnerImage` → `defaults.workspace.image` → 按顺序匹配的 `defaults.rules` → `rollouts.runnerImage.default` → 第一条匹配的 `rollouts.runnerImage` 规则 → `Workspace.spec.image` |
| <RcRepository /> 和 <RcWorktree /> 的 runner 镜像 | manager 启动时的 `runtime.runnerImage`。要使修改生效，请重启 manager。 |
| <KubernetesRuntimeClass /> | `defaults.workspace.runtimeClassName`（及匹配的规则）→ 启用 <TechDocker /> 时的 `docker.runtimeClass` → `Workspace.spec.runtimeClassName` |
| home 卷模式 | `Filesystem` → `defaults.workspace.storage.volumeMode` 及匹配的规则 → `rollouts.homeVolumeMode` → `Workspace.spec.storage.volumeMode` |
| Workspace <KubernetesServiceAccount /> token 自动挂载 | 运行时默认值（Linux 和 Windows 为 `true`，Darwin 和 Hyper-V 虚拟机为 `false`）→ `defaults.workspace.automountServiceAccountToken` 及匹配的规则（仅 Linux 和原生 Windows）→ `Workspace.spec.automountServiceAccountToken` |
| <RcWorkspaceEnvironment /> 存储 | `defaults.env` → 带 `env` 叠加的匹配规则 → WorkspaceEnvironment 上显式的存储字段 |
| <RcCapability>能力</RcCapability> | RuntimeClass 的内置预设 → 生效的那一个 <RcRuntimeDefinition /> |
| <KubernetesPod /> 放置（`nodeSelector`、`affinity`、`tolerations`、`hostUsers`） | 生效的 RuntimeDefinition 与工作负载自身的设置合并。冲突会导致解析失败。 |
| <RcDevice /> 存储 | 内置 `10Gi` → <RcDeviceDefinition /> `spec.defaults` → Device 或 <RcDeviceWarmPool /> 的请求 |

说明：

- `defaults.rules` 看到的是应用默认值之前 Workspace 已有的 RuntimeClass。渐进式发布和 RuntimeDefinition 看到的是应用默认值之后的 RuntimeClass。
- 每个 WorkspaceWarmPool 用它自己的元数据进行匹配，而不是用之后认领其 Pod 的 Workspace 的元数据。
- Windows 和 Darwin Workspace 使用各自平台的镜像设置（`runtime.windowsRunnerImage`、`runtime.darwinRunnerImage`），并跳过 Linux 的放置默认值。
- 已有的 <KubernetesPVC /> 或克隆源可能会限制 home 卷模式。与之冲突的显式请求会导致规划失败。
- RuntimeDefinition 不会叠加。恰好有一个生效。见 [RuntimeDefinition](runtime-definitions.md)。

来源：[`resolved_test.go`](../../../../internal/managerconfig/resolved_test.go)、[`defaults_test.go`](../../../../internal/managerconfig/defaults_test.go)、[`device.go`](../../../../internal/managerconfig/device.go)、[`runtime_definition_test.go`](../../../../internal/controllers/workspaces/workspace/runtime_definition_test.go) 和 [`cmd/rc-manager/main.go`](../../../../cmd/rc-manager/main.go)。

## 修改一个值会发生什么 {#what-happens-when-you-change-a-value}

编辑 <KubernetesConfigMap /> 无需重启即可重新加载，`needy` 除外。[修改何时生效](manager-config.md#when-a-change-takes-effect)列出了每种编辑对运行中 <RcWorkspace /> 的影响。其他层级：

| 修改 | 对运行中 Workspace 的影响 |
| --- | --- |
| 编辑 <RcRuntimeDefinition /> | 运行时计划发生变化的 Workspace 变为 `Outdated`，原因为 `RuntimeDefinitionAdvanced`。`spec.updatePolicy` 决定 <KubernetesPod /> 是在空闲时被替换（`ReplaceWhenIdle`）还是保持不变（`Pin`）。 |
| 编辑 Workspace spec | Workspace 控制器调谐它。有些修改会原地调整大小，另一些会在没有活动进程时替换运行时 Pod。 |

来源：[Workspace 运行时设计](../../../design/workspace-runtime.md)。

## 下一步 {#next-steps}

- [安装](../guide/deploy/installation.md)：逐步安装 rc。
- [Doctor](../guide/operate/doctor.md)：在升级前检查配置。
