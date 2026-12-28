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

`rc` 让你在 <Kubernetes /> 上运行持久化的开发 <RcWorkspace /> 与隔离的 Agent 沙箱。下面的每项能力都建立在标准的 Kubernetes 资源与配置之上，既可以用 <Rcctl /> 直接操作，也能自然融入 <KubernetesKubectl /> 和现有 GitOps 流程。如果你刚接触 `rc`，建议先看看[概览](README.md)和[概念](concepts.md)。

<FeatureGrid min="16rem">

<Feature icon="i-lucide-git-fork" title="Git worktree 优先" tone="amber" link="concepts.md#code-repositories-and-worktrees">

Repository 把 Git 远端镜像到 PVC 上，每个 Worktree 通过 CSI 克隆独立分出自己的分支。

</Feature>

<Feature icon="i-lucide-hard-drive" title="沙箱式 Workspace" tone="violet" link="concepts.md#workspaces">

Pod 停止后，主目录、凭据与挂载依然保留；空闲时自动挂起，需要时随时恢复。

</Feature>

<Feature icon="i-lucide-layers" title="Workspace 环境" tone="cyan" link="../environments/README.md">

基于 EnvSpec 文件构建或从交互会话中捕获可复用工具链，支持按 shell 灵活切换。

</Feature>

<Feature icon="i-lucide-activity" title="可分离的进程" tone="emerald" link="concepts.md#processes">

`rc-kube` 托管所有进程；关掉终端后，随时可以重新接入会话或回看日志。

</Feature>

<Feature icon="i-lucide-key-round" title="凭据管理" tone="orange" link="../cli/credentials.md">

Git 密钥、令牌与编码 Agent 登录凭据按需注入，仅对指定进程可见。

</Feature>

<Feature icon="i-lucide-terminal" title="SSH" tone="zinc" link="../connect/ssh.md">

经由网关使用标准 OpenSSH、`scp`、`sftp` 及编辑器远程 SSH，无需本地 kubeconfig。

</Feature>

<Feature icon="i-lucide-box" title="E2B SDK" tone="rose" link="../connect/e2b.md">

原生提供 E2B `envd` 协议，现有 E2B SDK 代码可直接把 Workspace 作为沙箱调用。

</Feature>

<Feature icon="i-lucide-package-open" title="OpenSandbox SDK" tone="fuchsia" link="../connect/opensandbox.md">

提供 OpenSandbox `execd` 协议，方便编排系统与编码 Agent 接入。

</Feature>

<Feature icon="i-lucide-cpu" title="GPU" tone="lime" link="../deploy/features/gpu.md">

通过设备插件、HAMi 或 Kubernetes DRA 使用整卡或共享 GPU，同时支持嵌套 Docker。

</Feature>

<Feature icon="i-lucide-microchip" title="KVM" tone="orange" link="../deploy/features/kvm.md">

将 Kata 微虚拟机和 needy Actor 调度到具备 `/dev/kvm` 的节点上。

</Feature>

<Feature icon="i-lucide-container" title="Docker" tone="blue" link="../deploy/features/docker.md">

每个 Workspace 配备独立 `dockerd` sidecar，支持首次访问 Docker socket 时按需懒启动。

</Feature>

<Feature icon="i-lucide-shield-check" title="沙箱隔离" tone="emerald" link="../deploy/runtimes/README.md">

支持 `runc`、gVisor、Kata Containers 与 Sysbox，可在集群内单独启用或按节点池混用。

</Feature>

<Feature icon="i-lucide-archive" title="归档与快照" tone="sky" link="../operate/storage-archive.md">

将空闲主目录卷转存至 S3 或 CSI VolumeSnapshot，下次启动时自动恢复。

</Feature>

<Feature icon="i-lucide-zap" title="预热池" tone="amber" link="../operate/warm-pools.md">

提前拉起 Pod 并格式化 PVC，让新建的 Workspace 在一秒内就绪。

</Feature>

<Feature icon="i-mingcute-linux-fill" title="Linux（带 GUI）" tone="violet" link="../../use-cases/run-gui-apps.md">

内置无头 Wayland 会话，适合桌面应用、无头浏览器与 Computer Use Agent。

</Feature>

<Feature icon="i-mingcute-apple-fill" title="macOS（带 GUI）" tone="zinc" :badges="['Beta']" link="../deploy/targets/for-macos-cluster.md">

通过 `macOS-vz-kubelet` Virtual Kubelet 运行 macOS 虚拟机，满足 Xcode 等 macOS 专属工具需求。

</Feature>

<Feature icon="i-mingcute-windows-fill" title="Windows（带 GUI）" tone="blue" link="../deploy/targets/for-windows-hyperv-cluster.md">

通过 `hyperv-vk` Virtual Kubelet 运行带完整交互桌面的 Hyper-V 虚拟机。

</Feature>

<Feature icon="i-mingcute-cellphone-line" title="iOS 模拟器" tone="sky" :badges="['实验性']" link="../deploy/targets/devices.md">

以受管 Device 的形式运行 Apple iOS 模拟器，由 rootless `x86sim` 驱动执行。

</Feature>

</FeatureGrid>

## 代码与存储 {#code-and-storage}

`rc` 将代码存放在 <Kubernetes /> 卷中，而不是打包进容器镜像：

- **Repository 与 Worktree**：<RcRepository /> 在父 <KubernetesPVC /> 上维护 <TechGit /> 远端的持久镜像；每个 <RcWorktree /> 都是该 PVC 的 <KubernetesCSIVolumeClone>CSI 卷克隆</KubernetesCSIVolumeClone>，拥有完整的 Git 仓库，开新分支无需再次拉取远端。见[概念](concepts.md#code-repositories-and-worktrees)与[命令行界面](../cli/worktree.md)。
- **热挂载 Worktree**：在 <TechLinux /> 上，无需重启即可将新的 Worktree 挂载到运行中的 <RcWorkspace />。见[挂载 Worktree](../cli/workspace.md#mount-worktrees)。
- **Filesystem 与 Block 卷模式**：主目录卷支持 `Filesystem` 与原始 `Block` PVC；在 <TechKata>Kata</TechKata> 运行时下，`Block` PVC 会以 `virtio-blk` 磁盘的形式直接接入微虚拟机。见[文件系统卷与块设备卷](../operate/storage-volumes.md)。
- **存储归档**（仅 Linux）：Workspace 挂起超过设定时间后，`rc` 可将其主目录卷转存至 <TechS3 />（`kopia` 或 `ext4-block`）或 CSI <KubernetesVolumeSnapshot />，随后释放 PVC，下次启动时自动恢复。见[归档与快照](../operate/storage-archive.md)。

## Workspace 与进程 {#workspaces-and-processes}

- **生命周期与自动挂起**：<RcWorkspace /> 组合了主目录卷、环境、挂载、凭据与计算资源。挂起时只回收 <KubernetesPod /> 而保留存储，支持按空闲超时或最长运行时间自动挂起。见[生命周期与自动挂起](../cli/workspace.md#lifetimes-and-auto-suspension)。
- **受托管的后台进程**：`rc-kube` 运行在每个 <RcWorkspacePod /> 内，负责托管进程并保留完整输出记录；即便断开终端，也可以随时通过 `rcctl attach` 重新连接或用 `rcctl logs` 查看日志。见[管理进程](../cli/ps.md#manage-processes)。
- **声明式或交互捕获环境**：既可以从 <RcEnvSpec />（支持 <TechDevContainer>Dev Container Feature</TechDevContainer>）构建 <RcWorkspaceEnvironment />，也可以用 `rcctl env edit` 和 `rcctl env commit` 从交互式配置中直接捕获。见 [Workspace 环境](../environments/README.md)。
- **预热池**：<RcWorkspaceWarmPool /> 预先启动 Linux Pod 并格式化 home PVC，新创建的 Workspace 直接认领现成资源，避免冷启动等待。见[预热池](../operate/warm-pools.md)。

## 连接 {#connect}

接入 <RcWorkspace /> 有两条路径：

- **Kubernetes API（`rcctl`）**：`rcctl exec`、`rcctl cp` 和 `rcctl workspace port-forward` 直接使用你的 kubeconfig 通过 <Kubernetes /> API 访问。
- **沙箱数据面（`datad`）**：按需启用 <RcDatad /> 后，由 `rc-kube` 提供 <TechSSH />、<TechE2B /> `envd` 和 <TechOpenSandbox /> `execd` 服务。外部客户端经由 <RcSandboxGateway />（`rc-data-plane-gateway`）接入，网关校验单 Workspace 访问令牌或 SSH 密钥后通过 mTLS 转发。见[协议与 SDK](../connect/README.md)与[datad 前提条件](../connect/data-plane.md)。

## 硬件与隔离 {#hardware-and-isolation}

- **GPU**：在 <RcWorkspace /> 中通过 `spec.gpu` 申请 GPU，<RcManager>管理器</RcManager>会自动转换为扩展资源（设备插件或 HAMi）或 <KubernetesDRA /> claim。见 [GPU](../deploy/features/gpu.md)。
- **Docker**：通过独立 `dockerd` sidecar 在 Workspace 内使用 <TechDocker />。运行不可信负载时请选用 <TechKata>Kata</TechKata>，因为 `runc` 下的 Docker 需要特权容器。见 [Docker（DinD）](../deploy/features/docker.md)与[运行时](../deploy/runtimes/README.md)。
- **沙箱隔离**：`runc` 与宿主机共享内核；<TechGvisor /> 为每个 <KubernetesPod /> 提供用户态内核；Kata CLH 将每个 Pod 放入 <TechKVM /> 微虚拟机；<TechSysbox /> 则可在非特权容器中运行 Docker。见[运行时](../deploy/runtimes/README.md)与[隔离](../operate/security/isolation.md)。
- **KVM 调度**：Kata CLH Workspace 与 <RcActor>needy Actor</RcActor> 依赖带 `/dev/kvm` 的<KubernetesNode>节点</KubernetesNode>，`rc` 通过节点标签完成调度，并为 needy runner Pod 透传 KVM 设备。见 [KVM](../deploy/features/kvm.md)。
- **LXCFS**：在 `runc` 上启用 <TechLXCFS /> 后，`free`、`top` 和 `nproc` 将准确显示 Workspace 自身的资源配额而非宿主机总量。见 [LXCFS](../deploy/features/lxcfs.md)。

<FeatureGrid min="10.5rem">

<Feature logo="runc" kind="容器" title="runc" :badges="['默认']" link="../deploy/runtimes/runc.md" :items="runtimeItems.runc" :mark-labels="markLabels" />

<Feature logo="gvisor" kind="用户态内核" title="gVisor" :badges="['多租户']" link="../deploy/runtimes/gvisor.md" :items="runtimeItems.gvisor" :mark-labels="markLabels" />

<Feature logo="kata-containers" kind="微虚拟机" title="Kata Containers" :badges="['多租户']" link="../deploy/features/kvm.md" :items="runtimeItems.kata" :mark-labels="markLabels" />

<Feature logo="sysbox" kind="容器" title="Sysbox" :badges="['GA']" link="../deploy/runtimes/sysbox.md" :items="runtimeItems.sysbox" :mark-labels="markLabels" />

</FeatureGrid>

## 平台 {#platforms}

Linux 是默认平台，支持 `rc` 的全部功能。<TechWindows /> <RcWorkspace /> 可运行在 Windows 容器中，需要完整桌面时则运行在 Hyper-V 虚拟机中；<TechMacOS /> Workspace 运行在 Mac 主机的虚拟机中。各平台与运行时的详细兼容性及成熟度见[支持矩阵](../deploy/support-matrix.md)。

- [macOS（Virtual Kubelet）](../deploy/targets/for-macos-cluster.md)
- [Windows（Hyper-V）](../deploy/targets/for-windows-hyperv-cluster.md)
- [Windows 11](../deploy/targets/for-windows-11-cluster.md)（实验性，无桌面）
- [设备与运行时](../deploy/targets/devices.md)

## 运维 {#operations}

- **可观测性**：<RcManager>管理器</RcManager>暴露 <TechPrometheus /> 指标，管理器与<RcSandboxGateway>网关</RcSandboxGateway>同时导出 <TechOpenTelemetry /> 指标与链路追踪。见[可观测性](../operate/observability.md)。
- **只读诊断**：`rcctl doctor` 用于排查损坏的存储、过期状态以及阻塞删除的资源，全程只读，不会改动集群状态。见 [Doctor](../operate/doctor.md)。
- **私有镜像与升级**：支持将镜像同步到私有仓库，并通过 <TechHelm /> 完成平滑升级。见[镜像仓库与升级](../operate/registries-and-upgrades.md)。
