# 配置

rc 将配置分为四个层级，从安装清单收敛到单对象 spec。完整字段见[参考](../reference/README.md)。

## 四个层级 {#the-four-layers}

1. **安装时取值** — <KubernetesDeployment />、<KubernetesService />、RBAC 与 <RcManager>manager</RcManager> 参数（<TechHelm /> / Kustomize）。
2. **集群默认值** — <RcRunnerImage>runner 镜像</RcRunnerImage>、<TechDocker>Docker-in-Docker</TechDocker>、<RcStorageArchive>归档</RcStorageArchive>、GPU 模式与 <RcDatad /> 身份（`rc-manager-config` <KubernetesConfigMap />）。
3. **集群策略** — <RcRuntimeDefinition />（<KubernetesRuntimeClass /> <RcCapability>能力</RcCapability>与调度规则）与 <RcDeviceDefinition />（设备型号）。
4. **单对象 spec** — <RcWorkspace />、<RcWorkspaceEnvironment />、<RcWorkspaceWarmPool />、<RcDevice /> 与 <RcRepository /> 声明。

| 层级 | 位置 | 维护者 | 生效时机 | 指南 | 参考 |
| --- | --- | --- | --- | --- | --- |
| <TechHelm /> values | `charts/rc/values.yaml` 及自定义文件 | 平台运维 | `helm upgrade` 时 | [Helm Chart](helm.md) | [Helm values](../reference/helm-values.md) |
| <RcManager>Manager</RcManager> 参数 | manager <KubernetesDeployment /> 的 `args` | 平台运维 | manager 重启时 | [Manager 优先级](#which-value-wins-in-the-manager) | [rc-manager](../reference/cli/rc-manager.md) |
| `rc-manager-config` | manager <KubernetesNamespace>命名空间</KubernetesNamespace> <KubernetesConfigMap />（`config.yaml`） | 平台运维 | 保存即热加载（`needy` 除外） | [rc-manager-config](manager-config.md) | [字段](../reference/manager-config.md) |
| <RcRuntimeDefinition />、<RcDeviceDefinition /> | 集群作用域<KubernetesCRD>自定义资源</KubernetesCRD> | 平台运维 | 工作负载下次调谐时 | [RuntimeDefinition](runtime-definitions.md) | [RuntimeDefinition](../reference/crds/configs/runtime-definition.md)、[DeviceDefinition](../reference/crds/devices/device-definition.md) |
| <RcWorkspace /> 及其他 spec | 命名空间作用域<KubernetesCRD>自定义资源</KubernetesCRD> | 用户、Agent、<Rcctl /> | 对象下次调谐时 | [概念](../guide/get-started/concepts.md) | [自定义资源](../reference/crds/README.md) |

- **<TechHelm />：** `managerConfig.config` 渲染 `rc-manager-config`，`runtimeDefinitions` 渲染 <RcRuntimeDefinition />，将第 1–3 层收拢在一份 values 文件中。
- **在线修改：** 运行时各 <Kubernetes /> 对象相互独立，直接编辑 <KubernetesConfigMap /> 或 <RcRuntimeDefinition /> 会立即生效，直到下次 `helm upgrade` 覆盖。

## Manager 中的优先级 {#which-value-wins-in-the-manager}

rc 的 <RcManager>manager</RcManager> 按从低到高合并四个来源，生成不可变、已校验的配置快照：

1. 内置默认值
2. `rc-manager-config`（`config.yaml`）
3. 受支持的 `RC_ARCHIVE_*` 环境变量
4. 显式设置的命令行参数

- **默认参数不覆盖：** 未显式设置的 CLI 参数让位于 `rc-manager-config`。多数配置项有对应参数（如 `--runner-image` → `runtime.runnerImage`）或环境变量，见[字段参考](../reference/manager-config.md)。
- **<TechHelm />：** 仅传少量参数（[Manager](helm.md#the-manager)），其余由 <KubernetesConfigMap /> 管理。
- **Kustomize：** 会传入额外参数覆盖 <KubernetesConfigMap />；合并规则与覆盖清单见 [rc-manager-config](manager-config.md#which-value-wins)。

## 单个 Workspace 的优先级 {#which-value-wins-for-one-workspace}

调谐时，控制器合并 <RcManager>manager</RcManager> 快照、集群策略与对象 spec（优先级从低到高）：

| 配置项 | 优先级（从低到高） |
| --- | --- |
| <TechLinux /> <RcWorkspace /> / <RcWorkspaceWarmPool /> <RcRunnerImage>runner 镜像</RcRunnerImage> | `runtime.runnerImage` → `defaults.workspace.image` → 按序匹配的 `defaults.rules` → `rollouts.runnerImage.default` → 首条匹配的 `rollouts.runnerImage` 规则 → `Workspace.spec.image` |
| <RcRepository /> / <RcWorktree /> <RcRunnerImage>runner 镜像</RcRunnerImage> | manager 启动时的 `runtime.runnerImage`（修改需重启 manager） |
| <KubernetesRuntimeClass /> | `defaults.workspace.runtimeClassName`（及匹配规则）→ 启用 <TechDocker /> 时的 `docker.runtimeClass` → `Workspace.spec.runtimeClassName` |
| Home 卷模式 | `Filesystem` → `defaults.workspace.storage.volumeMode` 及匹配规则 → `rollouts.homeVolumeMode` → `Workspace.spec.storage.volumeMode` |
| <RcWorkspace /> <KubernetesServiceAccount /> token 自动挂载 | 运行时默认值（<TechLinux /> / <TechWindows /> 为 `true`，Darwin / Hyper-V 虚拟机为 `false`）→ `defaults.workspace.automountServiceAccountToken` 及匹配规则（仅 <TechLinux /> 与原生 <TechWindows />）→ `Workspace.spec.automountServiceAccountToken` |
| <RcWorkspaceEnvironment /> 存储 | `defaults.env` → 含 `env` 叠加的匹配规则 → WorkspaceEnvironment 显式存储字段 |
| <RcCapability>运行时能力（Capabilities）</RcCapability> | <KubernetesRuntimeClass /> 内置预设 → 生效的单个 <RcRuntimeDefinition /> |
| <KubernetesPod /> 调度放置（`nodeSelector`、`affinity`、`tolerations`、`hostUsers`） | 生效的 <RcRuntimeDefinition /> 与工作负载设置合并（冲突则解析失败） |
| <RcDevice /> 存储 | 内置 `10Gi` → <RcDeviceDefinition /> `spec.defaults` → <RcDevice /> 或 <RcDeviceWarmPool /> 请求值 |

解析边界条件：

- **`defaults.rules` 先于默认值求值：** 规则看到应用默认值前的 <KubernetesRuntimeClass />；rollouts 与 <RcRuntimeDefinition /> 看到应用后的 RuntimeClass。
- **WarmPool 按自身元数据匹配：** 仅匹配 <RcWorkspaceWarmPool /> 自身元数据，不受后续认领其 <KubernetesPod /> 的 <RcWorkspace /> 影响。
- **<TechWindows /> / Darwin 跳过 <TechLinux /> 默认值：** 读取 `runtime.windowsRunnerImage` / `runtime.darwinRunnerImage`，并跳过 Linux 调度放置默认值。
- **已有存储限制卷模式：** 既有 <KubernetesPVC /> 或克隆源会限定 Home 卷模式，冲突请求会导致规划失败。
- **<RcRuntimeDefinition /> 不叠加：** 每个工作负载仅生效一个（[RuntimeDefinition](runtime-definitions.md)）。

源码：[`resolved_test.go`](../../../../internal/managerconfig/resolved_test.go)、[`defaults_test.go`](../../../../internal/managerconfig/defaults_test.go)、[`device.go`](../../../../internal/managerconfig/device.go)、[`runtime_definition_test.go`](../../../../internal/controllers/workspaces/workspace/runtime_definition_test.go)、[`cmd/rc-manager/main.go`](../../../../cmd/rc-manager/main.go)。

## 热加载与变更生效范围 {#what-happens-when-you-change-a-value}

- **`rc-manager-config`：** 保存即在 <RcManager>manager</RcManager> 内热加载，无需重启，`needy` 除外（[各字段生效时机](manager-config.md#when-a-change-takes-effect)）。
- **<RcRuntimeDefinition />：** 运行时计划变更的 <RcWorkspace /> 转为 `Outdated`（原因 `RuntimeDefinitionAdvanced`），由 `spec.updatePolicy` 决定空闲替换 <KubernetesPod />（`ReplaceWhenIdle`）或保持原状（`Pin`）。
- **<RcWorkspace /> spec：** 由 Workspace 控制器调谐——部分字段原地调整大小，其余在无活动进程时替换 <KubernetesPod />。

设计参考：[Workspace 运行时设计](../../../design/workspace-runtime.md)。

## 本节内容 {#start-here}

<Cards>

<Card icon="i-lucide-boxes" title="组件" link="components.md">

各组件运行位置、通信路径及对应配置。

</Card>

<Card icon="i-lucide-ship-wheel" title="Helm Chart" link="helm.md">

用官方 Helm chart 安装、配置与升级 rc。

</Card>

<Card icon="i-lucide-sliders-horizontal" title="rc-manager-config" link="manager-config.md">

集群级默认值与免重启热更新。

</Card>

<Card icon="i-lucide-cpu" title="RuntimeDefinition" link="runtime-definitions.md">

为 RuntimeClass 声明能力与 Pod 调度规则。

</Card>

<Card icon="i-lucide-split" title="渐进式发布" link="rollouts.md">

先向部分 Workspace 灰度新默认值，再扩量或回滚。

</Card>

</Cards>

## 下一步 {#next-steps}

- [安装](../guide/deploy/installation.md)：按步骤部署 rc。
- [Doctor](../guide/operate/doctor.md)：升级前校验集群配置。
