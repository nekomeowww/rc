# 组件

本页介绍运维人员会部署或遇到的 rc 的每个部分。对每个部分，本页说明它做什么、运行在哪里、与谁通信，以及由哪些设置配置。

## 概览 {#overview}

```mermaid
flowchart TB
  subgraph user["User machine"]
    rcctl["rcctl"]
  end
  clients["E2B / OpenSandbox SDK<br/>SSH client"]
  subgraph cluster["Kubernetes cluster"]
    api["kube-apiserver"]
    manager["rc-controller-manager<br/>(controllers)"]
    needy["needy daemon (one per namespace)<br/>and Actor runner Pods"]
    gateway["Sandbox Gateway<br/>(optional Deployment)"]
    subgraph pod["Workspace Pod"]
      rckube["container rc-kube: rc-kube run<br/>supervisor, execd, envd, ssh modules"]
      docker["container docker (optional): rc-kube run<br/>docker and gpu-cdi modules"]
    end
  end
  rcctl -- "Kubernetes API and Pod exec" --> api
  manager -- "watch, write" --> api
  manager --> needy
  manager -- "creates Pods, PVCs, Jobs" --> pod
  clients -- "HTTPS / SSH" --> gateway
  gateway -- "mTLS" --> rckube
```

| 组件 | 运行形式 | 运行位置 | 配置方式 |
| --- | --- | --- | --- |
| [rc-manager](#rc-manager) | <KubernetesDeployment /> `<release>-controller-manager` | manager <KubernetesNamespace>命名空间</KubernetesNamespace> | <TechHelm /> values、manager 标志、`rc-manager-config` |
| [Sandbox Gateway](#data-plane-gateway) | Deployment `<release>-data-plane-gateway`（可选） | manager 命名空间 | `dataPlaneGateway.*` Helm values、网关标志、`rc-manager-config` 中的 `dataPlane` |
| [rc-kube](#rc-kube) | 每个 <RcWorkspacePod /> 和 <RcDevice /> <KubernetesPod>Pod</KubernetesPod> 的入口进程 | 用户命名空间 | <RcManager>manager</RcManager> 写入的 <RcPodManifest />；`runtime.rcKubeImage` |
| [rcctl](#rcctl) | CLI 二进制文件 | 用户或 CI 机器 | kubeconfig 和命令标志 |
| [预热池](#warm-pools) | 由 <RcWorkspaceWarmPool /> 和 <RcDeviceWarmPool /> 保持的空闲 Pod | 用户命名空间 | 预热池 spec、`defaults.workspace.warmPoolRef`、`rollouts` |
| [needy Actor](#needy-actors) | 每个命名空间一个 needy 守护进程，每个 <RcActor /> 一个 runner Pod | 含有 Actor 的用户命名空间 | `rc-manager-config` 中的 `needy`（仅在启动时读取）、Actor spec |
| [可选 subchart](#optional-subcharts) | 同一个 Helm release 中的社区 chart | 它们各自的命名空间和<KubernetesNode>节点</KubernetesNode> | `<subchart>.enabled` 及其下的 values |

## rc-manager {#rc-manager}

manager 是 rc 的控制平面。它是镜像 `ghcr.io/nekomeowww/rc/controller` 中的一个二进制文件 `/manager`。

**它做什么。** 它运行把<KubernetesCRD>自定义资源</KubernetesCRD>转换为 <KubernetesPod />、<KubernetesPVC />、<KubernetesJob /> 和 <KubernetesSecret /> 的控制器：

| API 组 | 控制器 |
| --- | --- |
| `configs.rc.ayaka.io` | <RcRuntimeDefinition />（校验并设置 `Accepted`）、<RcCredential />、<RcAgentCredential />，以及 `rc-manager-config` <KubernetesConfigMap /> 监听器 |
| `workspaces.rc.ayaka.io` | <RcWorkspace />、<RcWorkspaceEnvironment />、<RcWorkspaceWarmPool />、<RcWorkspaceExec />、<RcActor />，以及 needy 守护进程 |
| `repositories.rc.ayaka.io` | <RcRepository />、<RcRepositoryExec />、<RcRepositorySync />、<RcWorktree />、<RcWorktreeExec /> |
| `devices.rc.ayaka.io` | <RcDeviceDefinition />、<RcDevice />、<RcDeviceWarmPool /> |

该列表来自 [`cmd/rc-manager/main.go`](../../../../cmd/rc-manager/main.go) 中的 `buildControllerRegistrations`。<RcManager>manager</RcManager> 不注册任何准入 webhook。校验发生在 <KubernetesCRD /> schema（OpenAPI 和 CEL 规则）和控制器中，控制器以状态条件的形式报告问题。

**运行在哪里。** 在 manager <KubernetesNamespace>命名空间</KubernetesNamespace>中（例如 `rc-system`）。多于一个副本时，请保持领导者选举开启，这样只有一个副本进行调谐。

**与谁通信。** <Kubernetes /> API server。它通过 Pod exec 和 `rc-kube` 进程桥在 <RcWorkspacePod /> 中运行命令。开启归档时，它会创建 Job 以及用于 <TechS3 /> 的 STS 凭据。

**如何配置。**

| 配置项 | 位置 |
| --- | --- |
| 镜像、副本数、资源、RBAC、<KubernetesServiceAccount />、指标、探针 | <TechHelm /> values：`image.*`、`replicas`、`leaderElect`、`resources`、`serviceAccount.*`、`metrics.*`、`healthProbe.*`。见 [Helm Chart](helm.md#the-manager)。 |
| 集群级默认值（镜像、<TechDocker />、归档、GPU、<RcDatad />、默认值、渐进式发布） | [`rc-manager-config`](manager-config.md)，由 `managerConfig.config` 渲染 |
| 必须优先于 ConfigMap 的设置 | `extraArgs` 中的 manager 标志。见 [rc-manager](../reference/cli/rc-manager.md)。 |
| S3 归档和 <TechOpenTelemetry /> 导出所需的 Secret | `extraEnv` 和 `extraEnvFrom` |
| 每种运行时能做什么、运行在哪里 | <RcRuntimeDefinition /> |

使用 Helm chart 时，manager 在 `:8081` 上提供 `/healthz` 和 `/readyz`，在 `:8443` 上提供指标（HTTPS，使用 Kubernetes 认证）。见[可观测性](../guide/operate/observability.md)。

## Sandbox Gateway {#data-plane-gateway}

网关是 <TechE2B /> `envd`、<TechOpenSandbox /> `execd` 和 <TechSSH /> 客户端的公共入口。它是可选的，默认关闭。

**它做什么。** 它用 <RcWorkspace /> 访问令牌（或签名的 `/files` URL）认证每个请求，找到 Workspace 的运行时 <KubernetesPod />，并通过 mTLS 把请求转发给 Pod 内的服务器。Pod 只接受网关的 SPIFFE ID。见 [Sandbox Gateway 与 mTLS](../guide/operate/security/sandbox-gateway.md)。

**运行在哪里。** 作为 manager <KubernetesNamespace>命名空间</KubernetesNamespace>中独立的 <KubernetesDeployment /> 和 <KubernetesService />。它与 <RcManager>manager</RcManager> 使用同一个镜像，子命令为 `/manager data-plane-gateway`（[`internal/datad/gateway`](../../../../internal/datad/gateway/)）。

**与谁通信。**

- 客户端：HTTP `:8080`、一个可选的 SSH 端口（例如 `:2222`），以及一个同时承载 SSH 和 HTTPS 的可选单一 TLS 端口（例如 `:443`）。
- Kubernetes API server，只读：Workspace、Pod 和 Secret。
- SPIFFE Workload API socket（`csi` 模式）或投射的 Pod 证书（`podCertificate` 模式），用于它自己的身份。
- Workspace Pod 的上游端口：`execd` `44772`、`envd` `49983`、SSH `2222`。

**如何配置。**

| 配置项 | 位置 |
| --- | --- |
| 开启网关、监听器、Service、资源 | `dataPlaneGateway.*` Helm values。见 [Helm Chart](helm.md#data-plane-gateway)。 |
| 网关的 SPIFFE 身份 | `dataPlaneGateway.spiffe.*` Helm values |
| 限流、CORS、外部 TLS、SSH 选项 | `dataPlaneGateway.extraArgs` 中的网关标志。见[网关标志](../guide/operate/security/sandbox-gateway.md#gateway-flags)。 |
| <RcWorkspacePod /> 信任的身份 | `rc-manager-config` 中的 `dataPlane.gatewaySPIFFEID` 和 `dataPlane.podCertificateSigner` |
| 哪些 Workspace 提供 <RcDatad /> | 每个 Workspace 上的 `spec.dataPlane.enabled` |
| 哪些运行时支持哪种 SPIFFE 模式 | [RuntimeDefinition](runtime-definitions.md#capabilities) 中的 `capabilities.trust.spiffe.modes` |

## rc-kube {#rc-kube}

`rc-kube` 是 Pod 内的守护进程。它作为每个 <TechLinux /> <RcWorkspacePod /> 和 <RcDevice /> Pod 的入口进程运行。

**它做什么。** 它读取 <RcManager>manager</RcManager> 写入 <KubernetesPod /> 的 <RcPodManifest />，并运行它所在容器的 <RcModule />（`rc-kube run --container=NAME`）。Module 是 Pod 运行时中拥有独立状态的一部分。主要的 Module 有：

| 容器 | Module | 职责 |
| --- | --- | --- |
| `rc-kube`（运行时容器） | `supervisor` | 启动、跟踪 Workspace 进程并记录其日志。报告活动状态，使空闲挂起会等待进行中的工作。 |
| `rc-kube` | `dataplane-identity`、`execd`、`envd`、`ssh` | <RcDatad /> 服务器：基于 mTLS 的 <TechOpenSandbox /> `execd`、<TechE2B /> `envd` 和 <TechSSH />。只有 <RcWorkspace /> 开启 datad 时才运行。 |
| `rc-kube` | `initialize-actions`、`shell-activation`、`edit-session` | 生命周期动作、<RcActivation>环境 Activation</RcActivation>（激活）和环境编辑会话。 |
| `docker`（开启 <TechDocker /> 时的 sidecar） | `docker` | 运行 `dockerd`，在它退出时重启它，在懒启动模式下于第一次 socket 连接时启动它。 |
| `docker` | `gpu-cdi` | 写入 CDI spec，让嵌套容器可以使用 Pod 的 GPU。只有 sidecar 分到 GPU 时才运行。 |
| `rc-kube` | `opsserver` | 容器的健康检查监听器。 |
| `device` | `device` | 为 Device Pod 提供服务。 |

来源：[`internal/rckube`](../../../../internal/rckube/) 和 [`internal/datad/dataplane/dataplane.go`](../../../../internal/datad/dataplane/dataplane.go) 中的 Module 名称。

**运行在哪里。** 在每个 Pod 内。manager 把镜像 `runtime.rcKubeImage` 作为 `ImageVolume` 挂载，因此 `rc-kube` 和 `tini` 出现在 `/opt/rc/bin`，无需修改 <RcRunnerImage>runner 镜像</RcRunnerImage>。

**与谁通信。** 它的 supervisor 有一个本地控制 socket。manager 和 `rcctl` 通过 Pod exec（`rc-kube process ...`）访问它。datad 服务器只接受来自网关的 mTLS 连接。

**如何配置。** 你不需要直接配置 `rc-kube`。manager 根据 Workspace spec、`rc-manager-config` 和生效的 <RcRuntimeDefinition /> 决定它的 Module，并把它们写入 Pod Manifest。

| 配置项 | 位置 |
| --- | --- |
| 新 Pod 中的 `rc-kube` 版本 | `runtime.rcKubeImage`，或针对某个群组使用 `rollouts.rcKubeImage` |
| Docker sidecar | Workspace 上的 `spec.docker`，以及 `rc-manager-config` 的 `docker` 部分 |
| datad 服务器 | Workspace 上的 `spec.dataPlane.enabled`，以及 `dataPlane` 部分 |
| Pod 实际提供了什么 | 在 Pod 中运行 `rc-kube modules --probe`。加上 `--runtime-definition FILE` 时，它会把某个 RuntimeDefinition 声明的能力与 Pod 实际提供的进行比较。见 [RuntimeDefinition](runtime-definitions.md#check-a-runtimedefinition-against-a-real-pod)。 |

子命令见 [rc-kube 参考](../reference/cli/rc-kube.md)。

## rcctl {#rcctl}

`rcctl` 是面向用户、Agent 和运维人员的命令行工具。

**它做什么。** 它创建和管理 <RcWorkspace />、<RcWorkspaceEnvironment>Environment</RcWorkspaceEnvironment>、<RcRepository />、<RcWorktree />、<RcCredential />、<RcDevice /> 和执行。`rcctl doctor` 以只读方式审计集群，包括 <RcManager>manager</RcManager> 配置和 <RcRuntimeDefinition />。

**运行在哪里。** 在用户或 CI 机器上。它不部署到集群中。

**与谁通信。** <Kubernetes /> API server，使用当前的 kubeconfig context。它通过 Pod exec 和 `rc-kube` 进程桥在 <RcWorkspacePod /> 中运行命令，所以不需要网关。

**如何配置。** 通过 kubeconfig（`KUBECONFIG` 或 `--kubeconfig`）以及该用户的 Kubernetes RBAC。见 [rcctl](../guide/cli/README.md) 和 [rcctl 参考](../reference/cli/rcctl.md)。

## 预热池 {#warm-pools}

预热池让空闲 <KubernetesPod /> 保持就绪，使新对象在一秒内启动。

- **<RcWorkspaceWarmPool />** 保持已启动、home <KubernetesPVC /> 已格式化的 <TechLinux /> <RcWorkspacePod />。新 <RcWorkspace /> 认领其中一个，而不是自己创建。
- **<RcDeviceWarmPool />** 保持预先启动并已暂停的 <RcDevice /> Pod。

**运行在哪里。** 在预热池所在的<KubernetesNamespace>命名空间</KubernetesNamespace>中。由 <RcManager>manager</RcManager> 的预热池控制器维护。

**如何配置。**

| 配置项 | 位置 |
| --- | --- |
| 预热池的大小和模板 | WorkspaceWarmPool 或 DeviceWarmPool 的 spec。见[预热池](../guide/operate/warm-pools.md)。 |
| Workspace 默认从哪个预热池认领 | `rc-manager-config` 中的 `defaults.workspace.warmPoolRef.name` |
| 预热 Pod 的运行时和放置 | 与预热池自身元数据匹配的 <RcRuntimeDefinition /> |
| 逐步修改预热 Pod | `rollouts`。对解析出的模板的修改会替换空闲的预热 Pod。见[渐进式发布与预热池](rollouts.md#rollouts-and-warm-pools)。 |

## needy Actor {#needy-actors}

[needy](https://github.com/needy-dev/needy) 在 <RcActor /> 中运行一个驱动程序，例如编码 Agent。Actor 是一个没有网络接口的 <TechFirecracker /> VM。它的命令发送到充当 needy 执行器的 <RcWorkspace />。[KVM](../guide/deploy/features/kvm.md#needy-actors) 说明了 runner Pod 如何获得 `/dev/kvm`。

**运行在哪里。** <RcManager>manager</RcManager> 在每个含有 Actor 或执行器 Workspace 的<KubernetesNamespace>命名空间</KubernetesNamespace>中运行一个 needy 守护进程 <KubernetesDeployment />。每个 Actor 在 <TechKVM /> <KubernetesNode>节点</KubernetesNode>上获得一个 runner <KubernetesPod />。`needy.image` 为空时 needy 处于关闭状态。

**与谁通信。** runner 连接守护进程。manager 使用保存在 <KubernetesSecret /> 中的管理员客户端令牌与守护进程通信。Actor VM 只能通过守护进程的网关访问网络，该网关拒绝 `needy.gatewayBlockCIDRs`。

**如何配置。**

| 配置项 | 位置 |
| --- | --- |
| needy 镜像、KVM 放置、守护进程存储、NetworkPolicy | `rc-manager-config` 中的 `needy`。仅在启动时读取。见[修改 needy 设置](manager-config.md#change-needy-settings)。 |
| `/dev/kvm` 的用户组 | Helm value `needyKvmGroup`（传入 `--needy-kvm-group`）或 `needy.kvmGroup` |
| 一次运行 | Actor 资源（`workspaces.rc.ayaka.io`）。见 [Actor](../reference/crds/workspaces/actor.md)。 |

## 可选 subchart {#optional-subcharts}

Helm chart 可以在同一个 release 中安装集群前置组件：Node Feature Discovery、`kata-deploy`、SPIRE、TopoLVM、TrueNAS <KubernetesCSI>CSI 驱动</KubernetesCSI>和 NFS CSI 驱动。每个默认都是关闭的。[可选 subchart](helm.md#optional-subcharts) 列出了每个组件安装的内容以及相关的 rc 设置。

## 另请参阅 {#see-also}

- [配置](README.md)：各个层级及其优先级。
- [概念](../guide/get-started/concepts.md)：Workspace、Environment、Repository 及其他对象。
- [隔离](../guide/operate/security/isolation.md)：每种运行时隔离了什么。
