# 隔离

从安全边界角度对比 rc 支持的容器运行时，并列出所有以特权模式运行的组件。

在 Kubernetes 中，<KubernetesRuntimeClass /> 用于为 <KubernetesPod /> 选择底层运行时。rc 按 <RcWorkspace /> 的 RuntimeClass 名称前缀匹配内置能力预设，再在其上叠加至多一个 [RuntimeDefinition](../../../configuration/runtime-definitions.md)，以确定 <TechDocker>Docker-in-Docker</TechDocker>、GPU 模式与 SPIFFE 投递方式。安装与<KubernetesNode>节点</KubernetesNode>规划见[选择运行时](../../deploy/runtimes/README.md)，平台支持矩阵见[支持矩阵](../../deploy/support-matrix.md)。

## 每个 Linux Workspace 都具备的设置 {#what-every-linux-workspace-gets}

无论选用哪种运行时，<TechLinux /> <RcWorkspace /> 的运行时容器均强制启用以下安全上下文：

- UID 与 GID 均为 `1000`（`runAsNonRoot: true`）
- `allowPrivilegeEscalation: false`
- 丢弃全部 Linux capability
- `RuntimeDefault` seccomp 配置

源码：[`internal/k8s/podspec/security_context.go`](../../../../../../internal/k8s/podspec/security_context.go)。

上述约束限制了容器内进程权限，但不改变容器与<KubernetesNode>节点</KubernetesNode>的内核共享关系——后者由容器运行时决定。

## 比较各种运行时 {#compare-the-runtimes}

| | `runc`（默认） | <TechGvisor />（`gvisor*`、`runsc*`） | <TechKata>Kata</TechKata>（`kata*`） | <TechSysbox />（`sysbox*`） |
| --- | --- | --- | --- | --- |
| 内核隔离 | 共享宿主机内核（同<KubernetesNode>节点</KubernetesNode>所有 <KubernetesPod /> 共用） | 每 Pod 一个用户态内核（gVisor Sentry）隔离宿主机内核 | 每 Pod 独立硬件虚拟化 microVM，运行独立客户机内核 | 共享宿主机内核，配合用户命名空间（`hostUsers: false`） |
| 适合运行不受信任代码 | 否 | 是 | 是 | rc 未作保证，请查阅 Sysbox 官方文档 |
| <TechDocker>Docker-in-Docker</TechDocker> | 特权 sidecar（仅当 `docker.allowUnsafeDefaultRuntime: true`） | 不可用 | microVM 内的特权 sidecar | 非特权 sidecar |
| GPU 模式 | 宿主机设备 | NVIDIA `nvproxy` | VFIO 直通 | 宿主机设备 |
| <RcDatad /> 的 SPIFFE 投递 | <KubernetesCSI /> socket 或 Pod 证书 | CSI socket 或 Pod 证书 | 仅 Pod 证书 | CSI socket 或 Pod 证书 |
| <TechLXCFS /> | 支持 | 不支持 | 不支持 | 不支持 |

能力列源自 [`pkg/k8s/runtimedef/defaults.go`](../../../../../../pkg/k8s/runtimedef/defaults.go) 中的内置预设，按 <KubernetesRuntimeClass /> 前缀匹配（其余名称或未指定均命中 `runc`），可通过 <RcRuntimeDefinition /> 在集群级覆盖。多租户适用性以[支持矩阵](../../deploy/support-matrix.md)为准。

> [!NOTE]
> rc 不会安装底层运行时，仅负责在 Pod 上写入 `runtimeClassName`。实际隔离强度取决于节点部署的运行时 handler，请确认每个 RuntimeClass 指向预期实现。

### runc {#runc}

Kubernetes 默认运行时，依赖 <TechLinux /> 命名空间、cgroup 与上述安全上下文隔离进程，但共享宿主机内核。内核漏洞或同节点特权容器均可击穿边界，仅适用于本地开发、单租户可信集群或不支持嵌套虚拟化的 GPU 节点。

### gVisor {#gvisor}

为每个 Pod 运行独立用户态内核（Sentry），拦截绝大多数系统调用后再按需与宿主机内核交互。内置预设禁用 Docker-in-Docker；在 gVisor 上启用 Docker 会在运行时解析阶段报 `IncompatibleRuntimeCapabilities`。

### Kata {#kata}

在带独立客户机内核的轻量 microVM 中运行每个 Pod，要求工作节点提供 <TechKVM>`/dev/kvm`</TechKVM>。即便容器发生逃逸，攻击面仍被限制在虚拟机内部。

由于宿主机 Unix socket 无法跨越虚拟机边界，Kata Workspace 无法挂载 `csi.spiffe.io` Workload API socket，必须为 datad 启用 Pod 证书模式（`dataPlane.podCertificateSigner`）（[选择 SPIFFE 投递模式](sandbox-gateway.md#choose-a-spiffe-delivery-mode)）。

## Docker-in-Docker {#docker-in-docker}

配置 `Workspace.spec.docker.enabled: true` 会向 <RcWorkspacePod /> 注入 `dockerd` sidecar。该 sidecar 始终以 root 运行，是否需要特权取决于运行时的 Docker 模式（[`internal/k8s/podspec/features/docker/docker.go`](../../../../../../internal/k8s/podspec/features/docker/docker.go)）：

| Docker 模式 | 运行时 | Sidecar 权限 | 安全影响 |
| --- | --- | --- | --- |
| `unprivileged` | <TechSysbox /> | root，非特权 | 借助用户命名空间运行 `dockerd`，无需 `privileged: true`；不支持 Block 模式 Docker 存储。 |
| `privileged` | <TechKata>Kata</TechKata> | 客户机 VM 内 `privileged: true` | 仅在客户机内核内拥有特权，microVM 硬件边界仍然有效。 |
| `unsafePrivileged` | `runc` | 宿主机 `privileged: true` | 具备<KubernetesNode>节点</KubernetesNode>完全控制权，且 <RcWorkspace /> 内代码可通过 Docker socket 触及。 |
| `disabled` | <TechGvisor /> | 无 | 不允许开启 Docker。 |

`unsafePrivileged` 受开关保护：除非在 [rc-manager-config](../../../reference/manager-config.md#docker) 显式开启 `docker.allowUnsafeDefaultRuntime: true`，否则在 `runc` 上开启 Docker 会因 `FeatureGateRefused` 解析失败。

> [!WARNING]
> 运行不受信任代码的集群严禁开启 `docker.allowUnsafeDefaultRuntime: true`。`runc` 上的特权容器可直接接管宿主机及同节点上的全部 <KubernetesPod />。

若希望未显式指定 `runtimeClassName` 的 Docker <TechLinux /> Workspace 自动落到安全运行时，请配置 `docker.runtimeClass`（例如指向 Kata <KubernetesRuntimeClass />）。

## 热挂载节点插件 {#hot-mount-node-plugin}

在 <TechLinux /> 上，rc 支持在不重建 <KubernetesPod /> 的前提下将 <RcWorktree /> 热挂载到运行中的 <RcWorkspace />（[ADR 0018](../../../../../adr/0018-hot-mount-worktrees-through-a-node-plugin.md)、[Workspace 运行时设计](../../../../../design/workspace-runtime.md)）。特权部分运行在 Workspace <KubernetesNamespace>命名空间</KubernetesNamespace>之外：

| 组件 | 运行位置 | 权限 |
| --- | --- | --- |
| 热挂载总线 | Workspace Pod 上 `hotmounts.workspaces.rc.ayaka.io` 驱动的两个内联 CSI 卷，位于 `/workspace` 与 `/mnt/rc/worktrees`，使用 `HostToContainer` 传播 | 无特权，不使用 `hostPath` |
| Carrier Pod | Workspace 命名空间，与 Workspace Pod 位于同一<KubernetesNode>节点</KubernetesNode> | Pod 安全 `restricted` 级别 |
| `rc-node` | rc 系统命名空间中的 DaemonSet | 特权，负责在总线中挂载与卸载 Worktree |

Carrier Pod 规格（[`internal/models/carrierpods/carrierpods.go`](../../../../../../internal/models/carrierpods/carrierpods.go)）：

- 引用被热挂载的 Worktree <KubernetesPVC />，使 kubelet 在节点上准备这些卷；自身容器并不挂载它们。
- 以非 root 用户运行，`allowPrivilegeEscalation: false`，丢弃全部 capability，根文件系统只读，使用 `RuntimeDefault` seccomp 配置。
- 不挂载 <KubernetesServiceAccount /> 令牌。
- 使用 rc-kube 镜像。

热挂载不再要求 Workspace 命名空间放行特权 Pod 或 `hostPath` 卷；若没有其他功能需要更高权限，该命名空间可以强制 `restricted` 级别 Pod 安全准入。其他功能仍可能需要更高权限，例如 [LXCFS](../../deploy/features/lxcfs.md) 或部分运行时上的 Docker。RuntimeDefinition 可通过 `storage.hotMount.supported: false` 关闭热挂载；此时 Worktree 挂载改为静态 Pod 卷，挂载变更会替换运行时 Pod。

## Block 卷 sidecar {#block-volume-sidecar}

当 <TechLinux /> <RcWorkspace /> 挂载原始 `Block` 卷（如 <TechKata>Kata</TechKata> 上的 `Block` home）时，rc 会注入一个以 root 和 `privileged: true` 运行的原生 `rc-kube` sidecar，负责格式化、挂载并持有设备（[`internal/k8s/podspec/container_mount_block.go`](../../../../../../internal/k8s/podspec/container_mount_block.go)）。在 Kata 下该特权仅作用于客户机 VM 内部。执行流程见 [`Block` 卷如何挂载](../storage-volumes.md#how-a-block-volume-is-mounted)。

## 选择运行时 {#choose-a-runtime}

| 场景 | 建议运行时 |
| --- | --- |
| 本地开发、单可信用户 | `runc` |
| 无需 <TechDocker /> 的不受信任 Agent，且<KubernetesNode>节点</KubernetesNode>无 `/dev/kvm` | <TechGvisor /> |
| 需要 Docker 构建或完整 <TechLinux /> 内核的不受信任 Agent | <TechKata>Kata</TechKata> |
| 无需虚拟机实现 Docker-in-Docker，且节点已装 Sysbox | <TechSysbox /> |

单集群可同时运行多种运行时：通过 [rc-manager-config](../../../configuration/manager-config.md) 的 `defaults.rules` 与 `rollouts` 分发流量，并借助 <RcRuntimeDefinition /> 将不同运行时调度到对应<KubernetesNode>节点</KubernetesNode>（[在一个集群中运行多种运行时](../../deploy/runtimes/README.md#run-several-runtimes-in-one-cluster)）。

## 另请参阅 {#see-also}

- [安全模型](README.md)
- [自定义资源：RuntimeDefinition](../../../reference/crds/configs/runtime-definition.md)
- [运行时配置与 DRA GPU 设计](../../../../../design/runtime-profiles-and-dra-gpu.md)
