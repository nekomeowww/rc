<script setup>
import Feature from '../../../../.vitepress/components/features/Feature.vue'
import FeatureGrid from '../../../../.vitepress/components/features/FeatureGrid.vue'

// The runtime lines match the matrix on "Choose a Runtime"
// (`.vitepress/components/runtimes/capabilities.ts`).
const runtimeItems = {
  runc: [
    { mark: 'no', text: '不受信任的代码' },
    { mark: 'partial', text: 'Docker 需打开开关' },
  ],
  gvisor: [
    { mark: 'yes', text: '不受信任的代码' },
    { mark: 'yes', text: '不需要 `/dev/kvm`' },
  ],
  kata: [
    { mark: 'yes', text: 'Docker 在 guest 内' },
    { mark: 'partial', text: '需要 `/dev/kvm`' },
  ],
  sysbox: [
    { mark: 'yes', text: '非特权 Docker' },
    { mark: 'unknown', text: '未评定能否运行不受信任的代码' },
  ],
}

const markLabels = { yes: '支持：', no: '不支持：', partial: '有条件：', unknown: 'rc 未说明：' }
</script>

# 功能特性

本页列出 rc 能做的事情，并为每项功能链接到说明其工作原理的页面。

rc 在 <Kubernetes /> 上运行持久化的开发 <RcWorkspace /> 和 Agent 沙箱。下面的每一项都是普通的 Kubernetes 资源或配置，所以你可以用 `rcctl`、`kubectl` 或 GitOps 工具来管理。如果你刚接触 rc，请先阅读[概览](README.md)和[概念](concepts.md)。

<FeatureGrid min="16rem">

<Feature icon="i-lucide-git-fork" title="Git worktree 优先" tone="amber" link="concepts.md#code-repositories-and-worktrees">

Repository 把 Git 远端镜像到 PVC 上。每个 Worktree 都是它的 CSI 克隆，拥有自己的分支。

</Feature>

<Feature icon="i-lucide-hard-drive" title="像沙箱一样的 Workspace" tone="violet" link="concepts.md#workspaces">

Pod 停止后，home、凭据和挂载都会保留。空闲的 Workspace 会挂起，之后可以再次启动。

</Feature>

<Feature icon="i-lucide-layers" title="Workspace 环境" tone="cyan" link="../environments/README.md">

从 EnvSpec 文件构建可复用的工具链，或从手动配置中捕获。可以在每个 shell 中切换。

</Feature>

<Feature icon="i-lucide-activity" title="可分离的进程" tone="emerald" link="concepts.md#processes">

`rc-kube` 托管每个进程。关闭终端后，可以重新连接或读取日志。

</Feature>

<Feature icon="i-lucide-key-round" title="凭据" tone="orange" link="../cli/credentials.md">

Git 密钥、令牌和编码 Agent 的登录凭据，只提供给你选中的进程。

</Feature>

<Feature icon="i-lucide-terminal" title="SSH" tone="zinc" link="../connect/ssh.md">

通过网关使用原生 OpenSSH、`scp`、`sftp` 和编辑器的远程 SSH，无需 kubeconfig。

</Feature>

<Feature icon="i-lucide-box" title="E2B SDK" tone="rose" link="../connect/e2b.md">

提供 E2B `envd` 协议，使用 E2B SDK 的代码可以把 Workspace 当作沙箱。

</Feature>

<Feature icon="i-lucide-package-open" title="OpenSandbox SDK" tone="fuchsia" link="../connect/opensandbox.md">

为编排系统和编码 Agent 提供 OpenSandbox `execd` 协议。

</Feature>

<Feature icon="i-lucide-cpu" title="GPU" tone="lime" link="../deploy/features/gpu.md">

通过设备插件、HAMi 或 Kubernetes DRA 使用整卡或共享 GPU，在 Docker 中也可以使用。

</Feature>

<Feature icon="i-lucide-microchip" title="KVM" tone="orange" link="../deploy/features/kvm.md">

把 Kata 微虚拟机和 needy Actor 调度到带 `/dev/kvm` 的节点上。

</Feature>

<Feature icon="i-lucide-container" title="Docker" tone="blue" link="../deploy/features/docker.md">

每个 Workspace 一个 `dockerd` sidecar。它可以延迟启动，在首次访问 Docker socket 时才运行。

</Feature>

<Feature icon="i-lucide-shield-check" title="沙箱隔离" tone="emerald" link="../deploy/runtimes/README.md">

在 `runc`、gVisor、Kata Containers 或 Sysbox 上运行 Workspace，可以单独使用，也可以在一个集群中混用。

</Feature>

<Feature icon="i-lucide-archive" title="归档与快照" tone="sky" link="../operate/storage-archive.md">

把空闲的 home 卷转存到 S3 或 CSI VolumeSnapshot，并在启动时恢复。

</Feature>

<Feature icon="i-lucide-zap" title="预热池" tone="amber" link="../operate/warm-pools.md">

提前启动的 Pod 和 PVC，让新的 Workspace 在一秒内启动。

</Feature>

<Feature icon="i-mingcute-linux-fill" title="Linux（带 GUI）" tone="violet" link="../../use-cases/run-gui-apps.md">

无头 Wayland 会话，用于桌面应用、浏览器和 Computer Use Agent。

</Feature>

<Feature icon="i-mingcute-apple-fill" title="macOS（带 GUI）" tone="zinc" :badges="['Beta']" link="../deploy/targets/for-macos-cluster.md">

通过 macOS-vz-kubelet 这个 Virtual Kubelet provider 运行 macOS 虚拟机，适合 Xcode 等只能在 macOS 上运行的工具。

</Feature>

<Feature icon="i-mingcute-windows-fill" title="Windows（带 GUI）" tone="blue" link="../deploy/targets/for-windows-hyperv-cluster.md">

通过 hyperv-vk 这个 Virtual Kubelet provider 运行带完整交互式桌面的 Hyper-V 虚拟机。

</Feature>

<Feature icon="i-mingcute-cellphone-line" title="iOS 模拟器" tone="sky" :badges="['实验性']" link="../deploy/targets/devices.md">

把 Apple iOS 模拟器作为受管理的 Device 运行，由无 root 的 x86sim 驱动执行。

</Feature>

</FeatureGrid>

## 代码与存储 {#code-and-storage}

rc 把代码保存在 <Kubernetes /> 卷上，而不是容器镜像里。

- **Repository 与 Worktree。** <RcRepository /> 是 <TechGit /> 远端在父 <KubernetesPVC /> 上的持久镜像。<RcWorktree /> 是这个 PVC 的 <KubernetesCSIVolumeClone>CSI 卷克隆</KubernetesCSIVolumeClone>，所以新建分支时不需要再次克隆远端。每个 Worktree 都有自己完整的 Git 仓库。见[概念](concepts.md#code-repositories-and-worktrees)和[命令行界面](../cli/worktree.md)。
- **无需重启即可挂载。** 在 <TechLinux /> 上，你可以把 Worktree 挂载到正在运行的 <RcWorkspace /> 中。见[挂载 Worktree](../cli/workspace.md#mount-worktrees)。
- **卷模式。** home 卷可以使用 `Filesystem` 或原始 `Block` PVC。在 <TechKata>Kata</TechKata> 下，`Block` PVC 以 `virtio-blk` 磁盘的形式进入微虚拟机。见[文件系统卷与块设备卷](../operate/storage-volumes.md)。
- **归档。** Workspace 挂起一段时间后，rc 可以把它的 home 卷复制到 <TechS3 />（`kopia` 或 `ext4-block`）或 CSI <KubernetesVolumeSnapshot />，删除 PVC，并在下次启动时恢复。该功能仅支持 Linux。见[归档与快照](../operate/storage-archive.md)。

## Workspace 与进程 {#workspaces-and-processes}

- **像沙箱一样的 Workspace。** <RcWorkspace /> 由 home 卷、环境、挂载、凭据和计算资源组成。挂起时会删除它的 <KubernetesPod />，但保留存储。它可以在空闲超时或达到最长运行时间后自动挂起。见[生命周期与自动挂起](../cli/workspace.md#lifetimes-and-auto-suspension)。
- **可分离的进程。** `rc-kube` 运行在每个 <RcWorkspacePod /> 中。它托管每个进程并保存进程记录，所以断开连接后 `rcctl attach` 和 `rcctl logs` 依然可用。见[管理进程](../cli/ps.md#manage-processes)。
- **Workspace 环境。** <RcWorkspaceEnvironment /> 描述工具、dotfiles 和语言运行时。你可以从 <RcEnvSpec /> 构建它（EnvSpec 可以使用 <TechDevContainer>Dev Container Feature</TechDevContainer>），也可以用 `rcctl env edit` 和 `rcctl env commit` 捕获交互式配置。见 [Workspace 环境](../environments/README.md)。
- **预热池。** <RcWorkspaceWarmPool /> 让 Linux Pod 提前启动、home PVC 提前格式化。新的 Workspace 会认领其中一个，而不是冷启动。见[预热池](../operate/warm-pools.md)。

## 连接 {#connect}

访问 <RcWorkspace /> 有两条路径。`rcctl exec`、`rcctl cp` 和 `rcctl workspace port-forward` 使用 <Kubernetes /> API 和你的 kubeconfig。可选的 <RcDatad /> 由 `rc-kube` 提供 <TechSSH />、<TechE2B /> `envd` 和 <TechOpenSandbox /> `execd`。客户端通过 `rc-data-plane-gateway` 访问它，网关校验每个 Workspace 的访问令牌或 SSH 密钥，再通过 mTLS 转发。见[协议与 SDK](../connect/README.md)和[datad 前提条件](../connect/data-plane.md)。

## 硬件与隔离 {#hardware-and-isolation}

- **GPU。** <RcWorkspace /> 通过 `spec.gpu` 申请 GPU。<RcManager>管理器</RcManager>把它转换为扩展资源（设备插件或 HAMi）或 <KubernetesDRA /> claim。见 [GPU](../deploy/features/gpu.md)。
- **Docker。** Workspace 可以通过 `dockerd` sidecar 运行 <TechDocker />。不可信的工作负载请使用 <TechKata>Kata</TechKata>：在 `runc` 上，Docker 需要特权容器。见 [Docker（DinD）](../deploy/features/docker.md)和[运行时](../deploy/runtimes/README.md)。
- **沙箱隔离。** `runc` 与宿主机共享内核，<TechGvisor /> 为每个 <KubernetesPod /> 增加一个用户态内核，Kata CLH 把每个 Pod 放进一台 <TechKVM /> 微虚拟机，<TechSysbox /> 不用特权容器即可运行 Docker。见[运行时](../deploy/runtimes/README.md)和[隔离](../operate/security/isolation.md)。
- **KVM。** Kata CLH Workspace 和 <RcActor>needy Actor</RcActor> 需要带 `/dev/kvm` 的<KubernetesNode>节点</KubernetesNode>。rc 通过节点标签调度它们，并为 needy runner Pod 提供 KVM 设备。见 [KVM](../deploy/features/kvm.md)。
- **LXCFS。** 在 `runc` 上，<TechLXCFS /> 让 `free`、`top` 和 `nproc` 显示 Workspace 自己的资源限制。见 [LXCFS](../deploy/features/lxcfs.md)。

<FeatureGrid min="10.5rem">

<Feature logo="runc" kind="容器" title="runc" :badges="['默认']" link="../deploy/runtimes/runc.md" :items="runtimeItems.runc" :mark-labels="markLabels" />

<Feature logo="gvisor" kind="用户态内核" title="gVisor" :badges="['多租户']" link="../deploy/runtimes/gvisor.md" :items="runtimeItems.gvisor" :mark-labels="markLabels" />

<Feature logo="kata-containers" kind="微虚拟机" title="Kata Containers" :badges="['多租户']" link="../deploy/features/kvm.md" :items="runtimeItems.kata" :mark-labels="markLabels" />

<Feature logo="sysbox" kind="容器" title="Sysbox" :badges="['GA']" link="../deploy/runtimes/sysbox.md" :items="runtimeItems.sysbox" :mark-labels="markLabels" />

</FeatureGrid>

## 平台 {#platforms}

Linux 是默认平台，支持所有功能。<TechWindows /> <RcWorkspace /> 运行在 Windows 容器中；需要完整桌面时，运行在 Hyper-V 虚拟机中。<TechMacOS /> Workspace 运行在 Mac 主机上的虚拟机中。[支持矩阵](../deploy/support-matrix.md)列出了每个平台和运行时可用的功能及其成熟度。

- [macOS（Virtual Kubelet）](../deploy/targets/for-macos-cluster.md)
- [Windows（Hyper-V）](../deploy/targets/for-windows-hyperv-cluster.md)
- [Windows 11](../deploy/targets/for-windows-11-cluster.md)（实验性，无桌面）
- [设备与运行时](../deploy/targets/devices.md)

## 运维 {#operations}

- **可观测性。** <RcManager>管理器</RcManager>提供 <TechPrometheus /> 指标；管理器和<RcSandboxGateway>网关</RcSandboxGateway>提供 <TechOpenTelemetry /> 指标与链路追踪。见[可观测性](../operate/observability.md)。
- **Doctor。** `rcctl doctor` 查找损坏的存储、过期的状态和阻止删除的问题。它从不修改任何对象。见 [Doctor](../operate/doctor.md)。
- **升级。** 把镜像同步到私有镜像仓库，并用 <TechHelm /> 升级。见[镜像仓库与升级](../operate/registries-and-upgrades.md)。
