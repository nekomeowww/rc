<script setup>
import Feature from '../../../../.vitepress/components/features/Feature.vue'
import FeatureGrid from '../../../../.vitepress/components/features/FeatureGrid.vue'
import Step from '../../../../.vitepress/components/steps/Step.vue'
import Steps from '../../../../.vitepress/components/steps/Steps.vue'

// Marks on the platform and runtime cards. The runtime lines match the matrix on
// "Choose a Runtime" (`.vitepress/components/runtimes/capabilities.ts`).
const platformItems = {
  linux: [
    { mark: 'yes', text: 'rc 的所有功能' },
    { mark: 'yes', text: '无头 Wayland GUI 应用' },
    { mark: 'yes', text: '不重启即可挂载 Worktree' },
  ],
  macos: [
    { mark: 'yes', text: 'Xcode 和 iOS 模拟器' },
    { mark: 'no', text: 'Environment' },
    { mark: 'no', text: 'Repository 和 Worktree 挂载' },
  ],
  hyperv: [
    { mark: 'yes', text: '完整的交互式桌面' },
    { mark: 'yes', text: 'Hyper-V GPU Partitioning' },
    { mark: 'no', text: 'Repository 和 Worktree 挂载' },
  ],
  win11: [
    { mark: 'yes', text: 'Repository 和 Worktree 挂载' },
    { mark: 'yes', text: 'Environment' },
    { mark: 'no', text: '交互式桌面' },
  ],
  runc: [
    { mark: 'no', text: '不受信任的代码' },
    { mark: 'partial', text: 'Docker，需打开不安全开关' },
    { mark: 'yes', text: 'LXCFS 资源视图' },
  ],
  gvisor: [
    { mark: 'yes', text: '不受信任的代码' },
    { mark: 'no', text: 'Docker' },
    { mark: 'yes', text: '不需要 `/dev/kvm`' },
  ],
  kata: [
    { mark: 'yes', text: '不受信任的代码' },
    { mark: 'yes', text: 'Docker 在 guest 内运行' },
    { mark: 'partial', text: '需要 `/dev/kvm`' },
  ],
  sysbox: [
    { mark: 'unknown', text: '未评定能否运行不受信任的代码' },
    { mark: 'yes', text: 'Docker 无需 `privileged: true`' },
    { mark: 'yes', text: '不需要 `/dev/kvm`' },
  ],
}

const markLabels = { yes: '支持：', no: '不支持：', partial: '有条件：', unknown: 'rc 未说明：' }
</script>

# 概览

本页介绍 rc 是什么、适合谁使用，以及它的各个部分如何协同工作。

rc 在 <Kubernetes /> 上运行持久化的开发 <RcWorkspace /> 和 Agent 沙箱。Workspace 是一台长期存在的开发机：<KubernetesPod /> 停止后，它的 home 目录、凭据和 Git 检出都会保留；终端断开后，它的进程仍会继续运行。开发者在终端中通过 <Rcctl /> 使用 Workspace。Agent 平台则通过 <TechE2B /> 或 <TechOpenSandbox /> SDK 把它当作沙箱使用。

> [!NOTE]
> rc 仍在积极开发中。它的 CRD 版本是 `v1alpha1`，在不同版本之间可能发生变化。

## rc 适合谁 {#who-rc-is-for}

<Cards min="19rem">

<Card icon="i-lucide-square-terminal" title="开发者" link="quick-start.md">

在终端里，于持久化 Workspace 中处理一个仓库。从**快速开始**入手。

</Card>

<Card icon="i-lucide-bot" title="编码 Agent 与 Agent 平台" link="../connect/README.md">

通过 `rcctl` 或 E2B、OpenSandbox SDK，为每次 Agent 运行提供独立的沙箱。从**协议与 SDK**入手。

</Card>

<Card icon="i-lucide-layers" title="平台团队" link="../environments/README.md">

在多个 Workspace 之间共享可复现的工具链。从 **Workspace 环境**入手。

</Card>

<Card icon="i-lucide-server-cog" title="集群运维人员" link="../deploy/installation.md">

安装、扩展 rc 并保障其安全。从**安装**入手。

</Card>

</Cards>

## 平台与运行时 {#platforms-and-runtimes}

`rc` 管理器始终运行在 <TechLinux /> 上。<RcWorkspace /> 可以运行在下列平台上，每一项都链接到对应的配置页面。

<FeatureGrid min="19rem">

<Feature icon="i-mingcute-linux-fill" kind="容器" title="Linux" tone="amber" :badges="['默认']" link="../deploy/targets/devices.md" :items="platformItems.linux" :mark-labels="markLabels">

支持 rc 的所有功能，包括无头 Wayland GUI 应用。

</Feature>

<Feature icon="i-mingcute-apple-fill" kind="虚拟机" title="macOS" tone="zinc" :badges="['Beta']" link="../deploy/targets/for-macos-cluster.md" :items="platformItems.macos" :mark-labels="markLabels">

通过 `macOS-vz-kubelet` 在 Mac 主机上运行 macOS 虚拟机。

</Feature>

<Feature icon="i-mingcute-windows-fill" kind="虚拟机" title="Windows（Hyper-V）" tone="sky" link="../deploy/targets/for-windows-hyperv-cluster.md" :items="platformItems.hyperv" :mark-labels="markLabels">

通过 `hyperv-vk` 运行带完整桌面的 Hyper-V 虚拟机。

</Feature>

<Feature icon="i-mingcute-windows-fill" kind="Windows 容器" title="Windows 11" tone="blue" :badges="['实验性', '无桌面']" link="../deploy/targets/for-windows-11-cluster.md" :items="platformItems.win11" :mark-labels="markLabels">

在 Windows 节点上运行 Windows 容器，不带桌面。

</Feature>

</FeatureGrid>

在 Linux 上，<RcWorkspacePod /> 的 <Kubernetes /> <KubernetesRuntimeClass /> 决定使用哪种隔离运行时。一个集群可以只用一种运行时，也可以混用多种。

<FeatureGrid min="19rem">

<Feature logo="runc" kind="容器" title="runc" :badges="['默认']" link="../deploy/runtimes/runc.md" :items="platformItems.runc" :mark-labels="markLabels">

与宿主机共享内核，适合可信集群。

</Feature>

<Feature logo="gvisor" kind="用户态内核" title="gVisor" :badges="['多租户']" link="../deploy/runtimes/gvisor.md" :items="platformItems.gvisor" :mark-labels="markLabels">

在没有 KVM 的节点上运行 Agent 沙箱。

</Feature>

<Feature logo="kata-containers" kind="微虚拟机" title="Kata Containers" :badges="['多租户']" link="../deploy/runtimes/kata.md" :items="platformItems.kata" :mark-labels="markLabels">

每个 Pod 一台 KVM 微虚拟机，支持 Docker。

</Feature>

<Feature logo="sysbox" kind="容器" title="Sysbox" :badges="['GA']" link="../deploy/runtimes/sysbox.md" :items="platformItems.sysbox" :mark-labels="markLabels">

不需要特权容器的 Docker。

</Feature>

</FeatureGrid>

runc、<TechGvisor /> 和 <TechKata>Kata</TechKata> 的标签是[支持矩阵](../deploy/support-matrix.md)中的成熟度，支持矩阵还列出了每种组合下可用的功能。<TechSysbox /> 不在支持矩阵中：rc 为 `sysbox*` RuntimeClass 内置了一个 <RcRuntimeDefinition /> 预设，端到端测试只在模拟（kwok）<KubernetesNode>节点</KubernetesNode>上检查 rc 生成的 <KubernetesPod /> spec。

## rc 能做什么 {#what-rc-does}

- **Git 原生存储。** <RcRepository /> 把一个 <TechGit /> 远端镜像到 <KubernetesPVC>PersistentVolumeClaim</KubernetesPVC>（PVC）上。<RcWorktree /> 是这个 PVC 的独立副本，通过 <KubernetesCSIVolumeClone>CSI 卷克隆</KubernetesCSIVolumeClone>生成，拥有自己的分支。创建 Worktree 时不需要再次克隆远端。
- **持久化 Workspace。** <RcWorkspace /> 会保留它的 home 目录、凭据和已挂载的 Worktree。在 <TechLinux /> 上，你可以把 Worktree 挂载到正在运行的 Workspace 中，无需重启。
- **受托管的进程。** 每条命令都在 `rc-kube` 下运行。`rc-kube` 是 <RcWorkspacePod /> 内的进程托管程序。终端断开后命令依然存活，输出也会被保留，所以你之后可以重新连接，或者读取日志。
- **可复用的环境。** <RcWorkspaceEnvironment /> 描述 Workspace 启动时带有的工具、dotfiles 和语言运行时。你可以在 <RcEnvSpec /> 文件中定义它，也可以手动配置后提交你所做的修改。一个 Workspace 可以挂载多个环境，并用 `enva` 在每个 shell 中切换。
- **兼容沙箱 SDK。** Workspace 可以通过 <RcSandboxGateway /> 提供 <TechE2B /> `envd` 和 <TechOpenSandbox /> `execd` 线协议，因此 Agent SDK 无需 <Kubernetes /> 访问权限即可使用它。

全部功能及其说明页面见[功能特性](features.md)。

## 各部分如何协同 {#how-the-pieces-fit}

rc 由四个部分组成：`rc-controller`（`rc-system` 中的 `rc-controller-manager` <KubernetesDeployment />）、每个 <RcWorkspacePod /> 内的 `rc-kube` 和 `enva`、你机器上的 `rcctl`，以及可选的 `rc-data-plane-gateway`。每个部分运行在哪里、与谁通信，见[组件](components/README.md)。

典型流程如下：

1. `rcctl` 通过 <Kubernetes /> API 创建资源。
2. `rc-controller` 发现这些资源，并创建存储和 <KubernetesPod />。
3. 在 Workspace Pod 中，`rc-kube` 启动并托管你的命令。
4. `rcctl` 通过 Kubernetes Pod exec 连接 `rc-kube`，用于终端、日志和文件复制。SDK 客户端则通过 `rc-data-plane-gateway` 连接。

Workspace 是普通的 Kubernetes 资源，所以你也可以用 `kubectl`、GitOps 工具或自己的控制器管理它们。各资源的说明见[概念](concepts.md)。

## 指南导览 {#map-of-the-guide}

可以按顺序阅读指南，也可以直接跳到你需要的步骤。

<Steps>

<Step title="开始使用" icon="i-lucide-rocket">

刚接触 rc？先了解它能做什么，再创建你的第一个 <RcWorkspace />。

[概览](README.md) · [功能特性](features.md) · [快速开始](quick-start.md) · [概念](concepts.md) · [组件](components/README.md)

</Step>

<Step title="使用 rc" icon="i-lucide-square-terminal">

每天在终端里使用 Workspace 工作。

[命令行界面](../cli/README.md) · [Workspace 环境](../environments/README.md)

</Step>

<Step title="部署" icon="i-lucide-server">

在集群上安装 rc，再按需添加功能和平台。

[安装](../deploy/installation.md) · [部署指南](../deploy/README.md) · [支持矩阵](../deploy/support-matrix.md)

功能特性：[GPU](../deploy/features/gpu.md) · [Docker（DinD）](../deploy/features/docker.md) · [LXCFS](../deploy/features/lxcfs.md) · [KVM](../deploy/features/kvm.md)

平台：[设备与运行时](../deploy/targets/devices.md) · [macOS](../deploy/targets/for-macos-cluster.md) · [Windows（Hyper-V）](../deploy/targets/for-windows-hyperv-cluster.md) · [Windows 11](../deploy/targets/for-windows-11-cluster.md) · [Windows 11 工作节点](../deploy/targets/for-windows-11-worker.md)

</Step>

<Step title="连接" icon="i-lucide-plug">

无需 kubeconfig，从 <TechSSH /> 客户端和沙箱 SDK 访问 Workspace。

[协议与 SDK](../connect/README.md) · [前提条件](../connect/data-plane.md) · [SSH](../connect/ssh.md) · [E2B](../connect/e2b.md) · [OpenSandbox](../connect/opensandbox.md)

</Step>

<Step title="运维" icon="i-lucide-activity">

在生产环境中日常运行 rc。

[运维概览](../operate/README.md) · [文件系统卷与块设备卷](../operate/storage-volumes.md) · [归档与快照](../operate/storage-archive.md) · [运行时](../deploy/runtimes/README.md) · [预热池](../operate/warm-pools.md) · [镜像仓库与升级](../operate/registries-and-upgrades.md) · [可观测性](../operate/observability.md) · [性能](../operate/performance.md) · [Doctor](../operate/doctor.md) · [安全](../operate/security/README.md)

</Step>

</Steps>

[使用场景](../../use-cases/README.md)有独立的标签页，其中包含[运行 GUI 应用](../../use-cases/run-gui-apps.md)等实践指南。其他标签页包含[配置](../../configuration/README.md)、[参考](../../reference/README.md)和[开发者](../../developer/README.md)资料。
