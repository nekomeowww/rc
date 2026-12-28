<script setup>
import Feature from '../../../../.vitepress/components/features/Feature.vue'
import FeatureGrid from '../../../../.vitepress/components/features/FeatureGrid.vue'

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

`rc` 是一套运行在 <Kubernetes /> 上的云端开发环境。你可以在集群里为每个项目或任务拉起一台独立的 <RcWorkspace />——日常写代码时，它用起来就像一台随时待命的远程开发机；需要跑自动化任务时，也可以直接交给编码 Agent 当作隔离沙箱。

> [!NOTE]
> `rc` 仍在积极开发中，<KubernetesCRD>CRD</KubernetesCRD> 处于 `v1alpha1` 阶段，字段可能随版本调整。

## 怎么用它开发 {#working-in-a-workspace}

使用 `rc` 不必改变平时的开发习惯，它支持多种常见的接入方式：

- **编辑器与终端**：支持标准 <TechSSH />，可以直接用 <TechVSCode>VS Code</TechVSCode>、JetBrains 等编辑器的远程开发功能连上去写代码，也可以在终端里操作。
- **命令行工具**：配合 `rc` 自带的 CLI（<Rcctl />），在本地就能拉起开发机、查看日志或同时管理多台环境。
- **Agent 与自动化平台**：兼容 <TechE2B /> 和 <TechOpenSandbox /> 协议，方便把同一套开发机直接作为 Agent 沙箱调用。

工作间隙合上电脑，或者把开发机暂时休眠以节省集群算力，再次回来时依然可以无缝回到离开前的环境与工作区状态——不用重新配工具链，跑在后台的编译和服务也不会因为网络波动而中断。

## 为什么会这样设计 {#how-the-pieces-fit}

在集群里借算力做日常开发，如果直接用普通容器或临时云主机，通常很快会碰到几个老问题：每次开新分支都要重新拉一遍大仓库、重装依赖；容器一重建或网络一闪断，手头的进度和配置就没了；同时开几个任务或让多个 Agent 并行干活时，彼此还容易把同一份代码改乱。

`rc` 把代码仓库、工作分支、工具链和计算资源拆开管理，日常用起来大概是这样一条自然的流程：

1. **先把仓库同步到集群里**：通过 <RcRepository /> 在集群内保留一份 <TechGit /> 镜像，之后不必反复从远端拉取。
2. **需要新分支时秒级复制一份**：从镜像分出独立的 <RcWorktree />，几秒内就能拿到一份互不干扰的完整仓库，多分支或多 Agent 并行工作也不会互相影响。
3. **挂进开发机直接开工**：把代码挂到 Workspace 即可开始开发，在 <TechLinux /> 上甚至不用重启就能随时挂载新分支；因为存储和算力相互独立，即使开发机休眠或底层 <KubernetesPod /> 重建，也能回到之前的工作区状态。
4. **把常用工具链沉淀下来**（可选）：团队或个人常用的依赖与配置可以保存为 <RcWorkspaceEnvironment />（通过 <RcEnvSpec /> 声明或从交互会话中捕获），新开开发机直接复用，并支持用 <RcEnva /> 按 shell 切换。

由于这些对象都直接建立在 Kubernetes 之上，除日常命令外，也可以自然融入现有的 <KubernetesKubectl /> 和 GitOps 工作流。想进一步了解底层组件如何协作，可以查看[组件](components/README.md)。

## 平台与运行时 {#platforms-and-runtimes}

`rc` 控制面始终运行在 <TechLinux /> 上。Workspace 可以运行在下列四个平台上，点击卡片可查看对应的配置页面。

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

在 Linux 上，Workspace Pod 的 <KubernetesRuntimeClass /> 决定使用哪种隔离运行时。同一集群可以只用一种运行时，也可以按节点池混用多种。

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

各平台与运行时的详细功能覆盖和成熟度级别见[支持矩阵](../deploy/support-matrix.md)（<TechSysbox /> 通过内置 <RcRuntimeDefinition /> 预设支持，未列入支持矩阵）。

## 从哪里开始 {#where-to-go-next}

<Cards min="19rem">

<Card icon="i-lucide-square-terminal" title="开发者" link="quick-start.md">

动手拉起第一台开发机并连上去试试。从**快速开始**入手。

</Card>

<Card icon="i-lucide-bot" title="编码 Agent 与平台" link="../connect/README.md">

通过 SSH 或 E2B、OpenSandbox SDK 接入隔离沙箱。从**协议与 SDK**入手。

</Card>

<Card icon="i-lucide-layers" title="平台团队" link="../environments/README.md">

定义并在多个 Workspace 间复用统一工具链。从 **Workspace 环境**入手。

</Card>

<Card icon="i-lucide-server-cog" title="集群运维人员" link="../deploy/installation.md">

在 Kubernetes 上安装、扩展并加固 `rc`。从**安装**入手。

</Card>

</Cards>

想先了解资源模型可以看[概念](concepts.md)，查看完整能力清单见[功能特性](features.md)，准备从零搭建集群直接看[安装](../deploy/installation.md)。
