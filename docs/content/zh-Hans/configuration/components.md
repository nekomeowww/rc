# 组件

rc 将控制面调谐、可选外部数据面入口、Pod 内运行时监管与 CLI 管理拆分到独立的二进制组件中。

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

| 组件 | 运行形式 | 运行位置 | 配置来源 |
| --- | --- | --- | --- |
| [rc-manager](#rc-manager) | <KubernetesDeployment /> `<release>-controller-manager` | manager <KubernetesNamespace>命名空间</KubernetesNamespace> | <TechHelm /> values、manager 参数、`rc-manager-config` |
| [Sandbox Gateway](#data-plane-gateway) | <KubernetesDeployment /> `<release>-data-plane-gateway`（可选） | manager 命名空间 | `dataPlaneGateway.*` Helm values、网关参数、`rc-manager-config` 中的 `dataPlane` |
| [rc-kube](#rc-kube) | 各 <RcWorkspace /> 与 <RcDevice /> <KubernetesPod /> 的入口进程 | 用户命名空间 | <RcManager>manager</RcManager> 写入的 <RcPodManifest />；`runtime.rcKubeImage` |
| [rcctl](#rcctl) | CLI 二进制文件 | 用户主机或 CI 机器 | kubeconfig 与命令参数 |
| [预热池](#warm-pools) | 由 <RcWorkspaceWarmPool /> 与 <RcDeviceWarmPool /> 维护的空闲 Pod | 用户命名空间 | 预热池 spec、`defaults.workspace.warmPoolRef`、`rollouts` |
| [needy Actor](#needy-actors) | 每命名空间一个 needy 守护进程，每 <RcActor /> 一个 runner Pod | 含 Actor 的用户命名空间 | `rc-manager-config` 中的 `needy`（仅启动时读取）、Actor spec |
| [可选 subchart](#optional-subcharts) | 同 Helm release 中的社区 chart | 各自命名空间与<KubernetesNode>节点</KubernetesNode> | `<subchart>.enabled` 及对应 subchart values |

## rc-manager {#rc-manager}

控制面二进制 `/manager`，打包于镜像 `ghcr.io/nekomeowww/rc/controller`。

- **职责：** 将 rc <KubernetesCRD>自定义资源</KubernetesCRD>调谐为 <KubernetesPod />、<KubernetesPVC />、<KubernetesJob /> 与 <KubernetesSecret />（见 [`cmd/rc-manager/main.go`](../../../../cmd/rc-manager/main.go) 中的 `buildControllerRegistrations`）。不注册准入 webhook；校验在 CRD OpenAPI/CEL schema 及控制器内完成，错误通过状态条件上报。
- **运行位置：** 部署在 manager <KubernetesNamespace>命名空间</KubernetesNamespace>（如 `rc-system`）。多副本部署须保持领导者选举开启，确保同时仅有一个副本执行调谐。
- **通信路径：** 访问 <Kubernetes /> API server，经由 Pod exec 与 <RcKube /> 进程桥在 <RcWorkspacePod /> 内执行命令；启用归档时创建归档 Job 并签发 <TechS3 /> STS 凭据。
- **端点（<TechHelm />）：** `:8081` 提供 `/healthz` 与 `/readyz`，`:8443` 通过 HTTPS + Kubernetes 认证暴露指标（[可观测性](../guide/operate/observability.md)）。

| API 组 | 控制器 |
| --- | --- |
| `configs.rc.ayaka.io` | <RcRuntimeDefinition />（校验并维护 `Accepted`）、<RcCredential />、<RcAgentCredential />、`rc-manager-config` <KubernetesConfigMap /> 监听器 |
| `workspaces.rc.ayaka.io` | <RcWorkspace />、<RcWorkspaceEnvironment />、<RcWorkspaceWarmPool />、<RcWorkspaceExec />、<RcActor />、needy 守护进程 |
| `repositories.rc.ayaka.io` | <RcRepository />、<RcRepositoryExec />、<RcRepositorySync />、<RcWorktree />、<RcWorktreeExec /> |
| `devices.rc.ayaka.io` | <RcDeviceDefinition />、<RcDevice />、<RcDeviceWarmPool /> |

配置项：

| 配置项 | 位置 |
| --- | --- |
| 镜像、副本数、资源、RBAC、<KubernetesServiceAccount />、指标、探针 | <TechHelm /> values：`image.*`、`replicas`、`leaderElect`、`resources`、`serviceAccount.*`、`metrics.*`、`healthProbe.*`（[Helm Chart](helm.md#the-manager)） |
| 集群级默认值（镜像、<TechDocker />、归档、GPU、<RcDatad />、默认值、渐进式发布） | [`rc-manager-config`](manager-config.md)，由 `managerConfig.config` 渲染 |
| 优先级高于 ConfigMap 的参数覆盖 | `extraArgs`（[rc-manager](../reference/cli/rc-manager.md)） |
| S3 归档凭据、<TechOpenTelemetry /> 导出配置 | `extraEnv`、`extraEnvFrom` |
| 各运行时能力与调度规则 | <RcRuntimeDefinition /> |

## Sandbox Gateway {#data-plane-gateway}

面向 <TechE2B /> `envd`、<TechOpenSandbox /> `execd` 与 <TechSSH /> 客户端的可选外部入口代理（默认关闭）。

- **职责：** 使用 <RcWorkspace /> 访问令牌（或签名 `/files` URL）鉴权请求，定位运行时 <KubernetesPod />，并通过 mTLS 转发至 Pod 内服务。Pod 仅信任网关的 SPIFFE ID（[Sandbox Gateway 与 mTLS](../guide/operate/security/sandbox-gateway.md)）。
- **运行位置：** manager <KubernetesNamespace>命名空间</KubernetesNamespace>内的独立 <KubernetesDeployment /> 与 <KubernetesService />，复用 manager 镜像并运行子命令 `/manager data-plane-gateway`（[`internal/datad/gateway`](../../../../internal/datad/gateway/)）。
- **通信路径：**
  - 对客户端监听 HTTP `:8080`、可选 SSH 端口（如 `:2222`），以及可选的 SSH/HTTPS 复用单 TLS 端口（如 `:443`）。
  - 只读访问 Kubernetes API server 上的 Workspace、Pod 与 Secret。
  - 通过 SPIFFE Workload API socket（`csi` 模式）或投射 Pod 证书（`podCertificate` 模式）获取自身身份。
  - 上游连接 Workspace Pod 的 `execd`（`44772`）、`envd`（`49983`）与 SSH（`2222`）端口。

配置项：

| 配置项 | 位置 |
| --- | --- |
| 开关、监听器、Service、资源 | `dataPlaneGateway.*` Helm values（[Helm Chart](helm.md#data-plane-gateway)） |
| 网关 SPIFFE 身份 | `dataPlaneGateway.spiffe.*` Helm values |
| 限流、CORS、外部 TLS、SSH 选项 | `dataPlaneGateway.extraArgs`（[网关标志](../guide/operate/security/sandbox-gateway.md#gateway-flags)） |
| <RcWorkspacePod /> 信任的网关身份 | `rc-manager-config` 中的 `dataPlane.gatewaySPIFFEID` 与 `dataPlane.podCertificateSigner` |
| 单 Workspace 启用 <RcDatad /> | Workspace 的 `spec.dataPlane.enabled` |
| 运行时支持的 SPIFFE 模式 | [RuntimeDefinition](runtime-definitions.md#capabilities) 中的 `capabilities.trust.spiffe.modes` |

## rc-kube {#rc-kube}

Pod 内运行时守护进程，作为每个 <TechLinux /> <RcWorkspacePod /> 与 <RcDevice /> Pod 的入口进程运行。

- **职责：** 读取 <RcManager>manager</RcManager> 写入的 <RcPodManifest />，运行所属容器对应的 <RcModule>Module</RcModule>（`rc-kube run --container=NAME`）。
- **运行位置：** 通过 <KubernetesImageVolume /> 将 `runtime.rcKubeImage` 挂载到每个 Pod 的 `/opt/rc/bin`（连同 `tini`），无需修改 <RcRunnerImage>runner 镜像</RcRunnerImage>。
- **通信路径：** supervisor 暴露本地控制 socket，由 manager 与 <Rcctl /> 经 Pod exec（`rc-kube process ...`）调用；<RcDatad /> 服务仅接受来自 <RcSandboxGateway /> 的 mTLS 连接。
- **配置方式：** 无需手工配置。manager 综合 Workspace spec、`rc-manager-config` 与生效的 <RcRuntimeDefinition /> 生成 Pod Manifest。子命令见 [rc-kube 参考](../reference/cli/rc-kube.md)。

核心 <RcModule>Module</RcModule>（[`internal/rckube`](../../../../internal/rckube/)、[`internal/datad/dataplane/dataplane.go`](../../../../internal/datad/dataplane/dataplane.go)）：

| 容器 | Module | 职责 |
| --- | --- | --- |
| `rc-kube`（运行时容器） | `supervisor` | 启动、跟踪并记录 Workspace 进程日志；上报活跃状态，使空闲挂起等待运行中任务结束。 |
| `rc-kube` | `dataplane-identity`、`execd`、`envd`、`ssh` | 基于 mTLS 的 <RcDatad /> 服务（<TechOpenSandbox /> `execd`、<TechE2B /> `envd`、<TechSSH />）；仅在 <RcWorkspace /> 启用 datad 时运行。 |
| `rc-kube` | `initialize-actions`、`shell-activation`、`edit-session` | 生命周期动作、<RcActivation>环境激活</RcActivation>与环境编辑会话。 |
| `docker`（启用 <TechDocker /> 时的 sidecar） | `docker` | 监管 `dockerd` 并在退出时重启；懒启动模式下在首次 socket 连接时拉起。 |
| `docker` | `gpu-cdi` | 生成 CDI spec 以向嵌套容器透传 Pod GPU；仅在 sidecar 分配到 GPU 时运行。 |
| `rc-kube` | `opsserver` | 容器健康检查监听器。 |
| `device` | `device` | 为 Device Pod 提供服务。 |

相关配置：

| 配置项 | 位置 |
| --- | --- |
| 新 Pod 使用的 `rc-kube` 版本 | `runtime.rcKubeImage`，或按群组使用 `rollouts.rcKubeImage` |
| Docker sidecar | Workspace 的 `spec.docker`；`rc-manager-config` 的 `docker` 节 |
| datad 服务 | Workspace 的 `spec.dataPlane.enabled`；`rc-manager-config` 的 `dataPlane` 节 |
| 实测 Pod 能力校验 | 在 Pod 内执行 `rc-kube modules --probe`（加 `--runtime-definition FILE` 比对声明，见 [RuntimeDefinition](runtime-definitions.md#check-a-runtimedefinition-against-a-real-pod)） |

## rcctl {#rcctl}

面向用户、Agent 与平台运维的命令行客户端。

- **职责：** 管理 <RcWorkspace />、<RcWorkspaceEnvironment />、<RcRepository />、<RcWorktree />、<RcCredential />、<RcDevice /> 及各类执行任务；`rcctl doctor` 对集群执行只读审计，检查 `rc-manager-config` 与 <RcRuntimeDefinition />。
- **运行位置：** 运行于本地开发机或 CI 主机，不部署至集群内。
- **通信路径：** 依据当前 kubeconfig context 访问 <Kubernetes /> API server，经 Pod exec 与 `rc-kube` 进程桥直连 <RcWorkspacePod />，不依赖网关。
- **配置方式：** 通过 `KUBECONFIG` / `--kubeconfig` 及调用者对应的 Kubernetes RBAC 控制权限（[rcctl 指南](../guide/cli/README.md)、[rcctl 参考](../reference/cli/rcctl.md)）。

## 预热池 {#warm-pools}

由 <RcManager>manager</RcManager> 在预热池所在<KubernetesNamespace>命名空间</KubernetesNamespace>内维护的空闲 <KubernetesPod /> 池，用于实现亚秒级启动。

- **<RcWorkspaceWarmPool />：** 维护已启动且已格式化 home <KubernetesPVC /> 的 <TechLinux /> <RcWorkspacePod />，供新建 <RcWorkspace /> 直接认领。
- **<RcDeviceWarmPool />：** 维护预启动并暂停的 <RcDevice /> Pod。

配置项：

| 配置项 | 位置 |
| --- | --- |
| 预热池容量与模板 | WorkspaceWarmPool 或 DeviceWarmPool spec（[预热池](../guide/operate/warm-pools.md)） |
| 新建 Workspace 默认认领的预热池 | `rc-manager-config` 中的 `defaults.workspace.warmPoolRef.name` |
| 预热 Pod 的运行时与调度放置 | 匹配预热池自身元数据的 <RcRuntimeDefinition /> |
| 预热 Pod 渐进更新 | `rollouts`；解析模板哈希变化后自动替换空闲预热 Pod（[渐进式发布与预热池](rollouts.md#rollouts-and-warm-pools)） |

## needy Actor {#needy-actors}

[needy](https://github.com/needy-dev/needy) 在 <RcActor />（无网络接口的 <TechFirecracker /> 虚拟机）中运行驱动程序（如编码 Agent），并将命令分发至充当执行器的 <RcWorkspace />。`/dev/kvm` 设备接入方式见 [KVM](../guide/deploy/features/kvm.md#needy-actors)。

- **运行位置：** `needy.image` 为空时处于关闭状态。启用后，<RcManager>manager</RcManager> 在每个含 Actor 或执行器 Workspace 的<KubernetesNamespace>命名空间</KubernetesNamespace>内运行一个 needy 守护进程 <KubernetesDeployment />，并在 <TechKVM /> <KubernetesNode>节点</KubernetesNode>上为每个 Actor 创建 runner <KubernetesPod />。
- **通信路径：** runner 连接同命名空间守护进程；manager 使用存放在 <KubernetesSecret /> 中的管理员令牌访问守护进程；Actor 虚拟机仅经由守护进程网关访问外部网络，网关拦截 `needy.gatewayBlockCIDRs`。

配置项：

| 配置项 | 位置 |
| --- | --- |
| needy 镜像、KVM 放置、守护进程存储、NetworkPolicy | `rc-manager-config` 中的 `needy`（仅启动时读取，见[修改 needy 设置](manager-config.md#change-needy-settings)） |
| `/dev/kvm` 附加用户组 | Helm value `needyKvmGroup`（传入 `--needy-kvm-group`）或 `needy.kvmGroup` |
| 单次运行 | Actor 资源（`workspaces.rc.ayaka.io`，见 [Actor](../reference/crds/workspaces/actor.md)） |

## 可选 subchart {#optional-subcharts}

rc 的 <TechHelm>Helm chart</TechHelm> 内置多款可选集群前置组件（均默认关闭）：Node Feature Discovery、`kata-deploy`、SPIRE、TopoLVM、TrueNAS <KubernetesCSI>CSI 驱动</KubernetesCSI>与 NFS CSI 驱动。安装内容及关联设置见[可选 subchart](helm.md#optional-subcharts)。

## 另请参阅 {#see-also}

- [配置](README.md)：配置层级与优先级。
- [概念](../guide/get-started/concepts.md)：Workspace、Environment、Repository 及其他核心对象。
- [隔离](../guide/operate/security/isolation.md)：各类运行时的隔离边界。
