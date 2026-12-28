# 隔离

本页从安全角度比较 rc 支持的容器运行时，并列出所有以特权方式运行的组件。

RuntimeClass 是为 <KubernetesPod /> 选择底层运行时的 <Kubernetes /> 对象。rc 读取每个 <RcWorkspace /> 的 <KubernetesRuntimeClass /> 名称，为它找到一个内置的能力预设，并在其上至多应用一个 [RuntimeDefinition](../../../configuration/runtime-definitions.md)。预设决定 Workspace 可以使用哪些功能，例如 <TechDocker>Docker-in-Docker</TechDocker>、GPU 模式和 SPIFFE 投递模式。安装和<KubernetesNode>节点</KubernetesNode>规格见[选择运行时](../../deploy/runtimes/README.md)。各平台支持哪些功能，见[支持矩阵](../../deploy/support-matrix.md)。

## 每个 Linux Workspace 都具备的设置 {#what-every-linux-workspace-gets}

无论使用哪种运行时，<RcWorkspace /> 的 <TechLinux /> 运行时容器都以如下设置运行：

- UID 和 GID 为 `1000`（`runAsNonRoot: true`）；
- `allowPrivilegeEscalation: false`；
- 丢弃所有 Linux capability；
- `RuntimeDefault` seccomp 配置。

来源：[`internal/k8s/podspec/security_context.go`](../../../../../../internal/k8s/podspec/security_context.go)。

这些设置限制了进程在容器内能做什么，但不改变容器与<KubernetesNode>节点</KubernetesNode>共享什么。后者取决于运行时。

## 比较各种运行时 {#compare-the-runtimes}

| | `runc`（默认） | <TechGvisor />（`gvisor*`、`runsc*`） | <TechKata>Kata</TechKata>（`kata*`） | <TechSysbox />（`sysbox*`） |
| --- | --- | --- | --- | --- |
| 内核 | 宿主机内核，与<KubernetesNode>节点</KubernetesNode>上的每个 <KubernetesPod /> 共享 | 宿主机内核前面每个 Pod 一个用户态内核（gVisor Sentry） | 每个 Pod 一个基于硬件虚拟化的 microVM，其中运行客户机内核 | 宿主机内核，带用户命名空间（`hostUsers: false`） |
| 适合运行不受信任的代码 | 否 | 是 | 是 | rc 未作说明；见 Sysbox 自己的文档 |
| <TechDocker>Docker-in-Docker</TechDocker> | 特权 sidecar，仅在 `docker.allowUnsafeDefaultRuntime: true` 时可用 | 不可用 | microVM 内的特权 sidecar | 非特权 sidecar |
| GPU 模式 | 宿主机设备 | NVIDIA `nvproxy` | VFIO 直通 | 宿主机设备 |
| <RcDatad /> 的 SPIFFE 投递 | <KubernetesCSI /> socket 或 Pod 证书 | CSI socket 或 Pod 证书 | 仅 Pod 证书 | CSI socket 或 Pod 证书 |
| <TechLXCFS /> | 支持 | 不支持 | 不支持 | 不支持 |

能力相关的各列来自 [`pkg/k8s/runtimedef/defaults.go`](../../../../../../pkg/k8s/runtimedef/defaults.go) 中的内置预设。rc 按 <KubernetesRuntimeClass /> 名称的前缀选择预设。其他任何名称，包括空名称，都使用 `runc` 预设。<RcRuntimeDefinition /> 可以为一个集群覆盖这些能力。“适合运行不受信任的代码”这一行遵循[支持矩阵](../../deploy/support-matrix.md)，其中 gVisor 和 Kata 被标为多租户。

> [!NOTE]
> rc 不安装这些运行时，只在 Pod 上设置 `runtimeClassName`。隔离的强度取决于节点上安装的运行时。请确认每个 RuntimeClass 名称都指向你期望的 handler。

### runc {#runc}

`runc` 是 Kubernetes 的默认运行时。进程通过 <TechLinux /> 命名空间、cgroup 和上述设置与节点隔离，但它们共享宿主机内核。内核漏洞或同一节点上的特权容器都可能打破这种隔离。`runc` 适用于本地开发、单租户的可信集群，或不支持嵌套虚拟化的 GPU 节点。

### gVisor {#gvisor}

gVisor 为每个 Pod 运行一个用户态内核，并在其中处理大多数系统调用，所以进程只能通过 gVisor 与宿主机内核交互。gVisor 上不能使用 Docker-in-Docker，因为预设禁用了它。在 gVisor 上启用 Docker 的 Workspace 会导致运行时解析失败，原因为 `IncompatibleRuntimeCapabilities`。

### Kata {#kata}

Kata 在一个拥有独立客户机内核的轻量虚拟机中启动每个 Pod。逃出容器的进程仍然在虚拟机内。Kata 需要节点上有 <TechKVM>`/dev/kvm`</TechKVM>。

由于虚拟机边界隔开了宿主机的 Unix socket，Kata Workspace 无法访问 `csi.spiffe.io` Workload API socket。在 Kata 上，请为 datad 使用 Pod 证书（`dataPlane.podCertificateSigner`）。见[选择 SPIFFE 投递模式](sandbox-gateway.md#choose-a-spiffe-delivery-mode)。

## Docker-in-Docker {#docker-in-docker}

`Workspace.spec.docker.enabled: true` 会为 <RcWorkspacePod /> 添加一个 `dockerd` sidecar，让进程可以构建和运行容器。该 sidecar 以 root 运行。它是否为特权容器取决于运行时的 Docker 模式（[`internal/k8s/podspec/features/docker/docker.go`](../../../../../../internal/k8s/podspec/features/docker/docker.go)）：

| Docker 模式 | 运行时 | Sidecar | 含义 |
| --- | --- | --- | --- |
| `unprivileged` | <TechSysbox /> | root，非特权 | 运行时的用户命名空间让 `dockerd` 无需 `privileged: true` 即可工作。不支持 Block 模式的 Docker 存储。 |
| `privileged` | <TechKata>Kata</TechKata> | 在客户机虚拟机内为 `privileged: true` | sidecar 在客户机内核中是特权的，而不是在宿主机上。虚拟机边界依然有效。 |
| `unsafePrivileged` | `runc` | 在宿主机上为 `privileged: true` | sidecar 拥有对<KubernetesNode>节点</KubernetesNode>的完全访问权限。在 <RcWorkspace /> 中运行的代码可以通过 Docker socket 访问它。 |
| `disabled` | <TechGvisor /> | 无 | Workspace 不能启用 Docker。 |

`unsafePrivileged` 模式受一个开关控制：除非在 [rc-manager-config](../../../reference/manager-config.md#docker) 中设置 `docker.allowUnsafeDefaultRuntime: true`，否则在 `runc` 上使用 Docker 会导致运行时解析失败，原因为 `FeatureGateRefused`。

> [!WARNING]
> 如果集群中的 Workspace 会运行你不信任的代码，不要设置 `docker.allowUnsafeDefaultRuntime: true`。`runc` 上的特权容器可以接管节点及其上的每个 <KubernetesPod />。

要默认把使用 Docker 的 Workspace 送到安全的运行时上，请设置 `docker.runtimeClass`，例如设为一个 Kata <KubernetesRuntimeClass />。之后，启用 Docker 且未设置 RuntimeClass 的 <TechLinux /> Workspace 就会使用它。

## 特权热挂载辅助 Pod {#privileged-hot-mount-helper}

在 <TechLinux /> 上，rc 可以在不替换 <KubernetesPod /> 的情况下把 <RcWorktree /> 添加到运行中的 <RcWorkspace />。这称为热挂载。运行时 Pod 在 `/workspace` 下有一个宿主机目录，其挂载传播方式为 `HostToContainer`。对于每个热挂载的 Worktree，控制器会在同一<KubernetesNode>节点</KubernetesNode>上启动一个辅助 Pod。辅助 Pod 挂载 Worktree 的 <KubernetesPVC />，并把它 bind mount 到该宿主机目录中，于是挂载就出现在运行时 Pod 内（[Workspace 运行时设计](../../../../../design/workspace-runtime.md)）。

辅助 Pod（[`internal/objects/workspaces/hot_mount.go`](../../../../../../internal/objects/workspaces/hot_mount.go)）：

- 运行在 Workspace 的<KubernetesNamespace>命名空间</KubernetesNamespace>中，以 root 运行，带有 `privileged: true` 和 `allowPrivilegeEscalation: true`；
- 使用 `Unconfined` seccomp 配置；
- 以 `Bidirectional` 挂载传播方式挂载 `/var/lib/rc/hot-mounts/<namespace>/<workspace UID>` 下的 `hostPath` 目录；
- 没有 <KubernetesServiceAccount /> 令牌；
- 运行 Workspace 的 <RcRunnerImage>runner 镜像</RcRunnerImage>。

如果辅助 Pod 在卸载前退出，控制器会用相同的宿主机路径启动一个特权清理 Pod，移除残留的挂载。

**取舍。** 热挂载可以在不重启 Workspace 进程的情况下添加和移除 Worktree。作为代价：

- Workspace 命名空间必须允许带 `hostPath` 卷的特权 Pod。Pod 安全准入级别为 `baseline` 或 `restricted` 时会拒绝它们。
- 这样一来，任何能在该命名空间中创建 Pod 的主体也都能创建特权 Pod。默认的 `rc-workspace` Role 可以创建 Pod，所以 Workspace 中的进程也可以。

在允许特权 Pod 的命名空间中运行不受信任的 Agent 之前，请权衡这一点。在创建 Workspace 时就挂载的 Worktree 是 Pod spec 的一部分，不需要辅助 Pod。

## Block 卷 sidecar {#block-volume-sidecar}

当 <TechLinux /> <RcWorkspace /> 挂载原始 `Block` 卷时（例如 <TechKata>Kata</TechKata> 上的 `Block` home），rc 会添加一个原生的 `rc-kube` sidecar，负责格式化、挂载并持有该设备。这个 sidecar 以 root 运行，并带有 `privileged: true`（[`internal/k8s/podspec/container_mount_block.go`](../../../../../../internal/k8s/podspec/container_mount_block.go)）。在 Kata 上，它只在客户机虚拟机内是特权的。sidecar 的步骤见 [`Block` 卷如何挂载](../storage-volumes.md#how-a-block-volume-is-mounted)。

## 选择运行时 {#choose-a-runtime}

| 场景 | 建议的运行时 |
| --- | --- |
| 本地开发，一个可信用户 | `runc` |
| 不需要 <TechDocker /> 的不受信任 Agent，<KubernetesNode>节点</KubernetesNode>上没有 `/dev/kvm` | <TechGvisor /> |
| 需要 Docker 构建或完整 <TechLinux /> 内核的不受信任 Agent | <TechKata>Kata</TechKata> |
| 不使用虚拟机的 Docker-in-Docker，节点上有 Sysbox | <TechSysbox /> |

你可以在一个集群中混用多种运行时。用 [rc-manager-config](../../../configuration/manager-config.md) 中的 `defaults.rules` 和 `rollouts` 为每类 <RcWorkspace /> 选择路由，并用 <RcRuntimeDefinition /> 把每种运行时放到合适的<KubernetesNode>节点</KubernetesNode>上。配置步骤见[在一个集群中运行多种运行时](../../deploy/runtimes/README.md#run-several-runtimes-in-one-cluster)。

## 另请参阅 {#see-also}

- [安全模型](README.md)
- [自定义资源：RuntimeDefinition](../../../reference/crds/configs/runtime-definition.md)
- [运行时配置与 DRA GPU 设计](../../../../../design/runtime-profiles-and-dra-gpu.md)
