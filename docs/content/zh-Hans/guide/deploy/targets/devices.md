<script setup>
import Feature from '../../../../../.vitepress/components/features/Feature.vue'
import FeatureGrid from '../../../../../.vitepress/components/features/FeatureGrid.vue'

// 成熟度标签来自支持矩阵；Sysbox 和 Hyper-V provider 还不在其中。
// 运行时的标记与 `.vitepress/components/runtimes/capabilities.ts` 一致。
const markLabels = { yes: '支持：', no: '不支持：', partial: '有条件：', unknown: 'rc 未说明：' }

const items = {
  runc: [
    { mark: 'no', text: '不能隔离不受信任的代码' },
    { mark: 'partial', text: 'Docker 需打开 `docker.allowUnsafeDefaultRuntime`' },
    { mark: 'yes', text: 'LXCFS 资源视图' },
    { mark: 'yes', text: '不需要 `/dev/kvm`' },
  ],
  gvisor: [
    { mark: 'yes', text: '可运行不受信任的代码' },
    { mark: 'no', text: 'Workspace 内不能运行 Docker' },
    { mark: 'partial', text: '不使用 LXCFS：gVisor 自带 `/proc` 视图' },
    { mark: 'yes', text: '不需要 `/dev/kvm`' },
  ],
  kata: [
    { mark: 'yes', text: '可运行不受信任的代码' },
    { mark: 'yes', text: 'Docker 在 guest 内运行（特权）' },
    { mark: 'partial', text: '不使用 LXCFS：guest 自带 `/proc` 视图' },
    { mark: 'partial', text: '节点需要 `/dev/kvm`' },
  ],
  sysbox: [
    { mark: 'unknown', text: 'rc 未评定其能否运行不受信任的代码' },
    { mark: 'yes', text: 'Docker 无需 `privileged: true`' },
    { mark: 'no', text: '不支持 `Block` 卷' },
    { mark: 'yes', text: '不需要 `/dev/kvm`' },
  ],
  ios: [
    { mark: 'yes', text: '`x86Sim` 驱动，无需 root、无需 KVM' },
    { mark: 'yes', text: '可挂接到同一命名空间中的 Workspace' },
    { mark: 'partial', text: '实验性的 `v1alpha1` API' },
  ],
  macos: [
    { mark: 'yes', text: 'Xcode、iOS 模拟器和其他只能在 macOS 上运行的工具' },
    { mark: 'no', text: '环境' },
    { mark: 'no', text: 'Repository 和 Worktree 挂载' },
    { mark: 'no', text: '端口转发' },
  ],
  hyperv: [
    { mark: 'yes', text: '桌面捕获和 GUI 自动化' },
    { mark: 'yes', text: 'Hyper-V GPU 分区（GPU-P）' },
    { mark: 'no', text: '没有 home PVC，不能挂载 Repository 和 Worktree' },
    { mark: 'partial', text: 'Pod 渲染有单元测试；没有 e2e 套件' },
  ],
  windows11: [
    { mark: 'yes', text: 'Repository 和 Worktree 挂载' },
    { mark: 'yes', text: '环境' },
    { mark: 'no', text: '没有交互式桌面' },
  ],
}
</script>

# 设备与运行时

`rc` <RcManager>manager</RcManager> 始终运行在 <TechLinux /> 上。各 <RcWorkspace /> 通过 `spec.os`（`linux`、`windows` 或 `darwin`）指定目标平台，并在 Linux 上通过 `spec.runtimeClassName` 指定隔离运行时。除 Workspace 外，rc 还可调度 <RcDevice />——在独立 <KubernetesPod /> 中运行的持久化模拟器、仿真器及设备实例。

## 运行时与平台 {#runtimes-and-platforms}

下表按<KubernetesNode>节点</KubernetesNode>操作系统列出支持的运行时与 <RcDevice />，每张卡片均链接至对应部署指南。

- **成熟度标签：** 与[支持矩阵](../support-matrix.md)一致，各平台能力详情亦收录于此（<TechSysbox /> 与 Hyper-V provider 尚未纳入支持矩阵）。
- **分 OS Workspace 能力：** 终端、GUI 与 <RcWorktree /> 挂载支持情况见仓库 README 的[平台支持表](../../../../../../README.md#platform-support)。

### Linux {#linux}

Linux 运行时依据 <KubernetesRuntimeClass /> 名称前缀匹配内置能力预设（`kata`、`gvisor` / `runsc`、`sysbox`，其余均按 <TechRunc /> 处理），并可通过 [RuntimeDefinition](../../../configuration/runtime-definitions.md) 覆盖。详见[选择运行时](../runtimes/README.md)与[隔离](../../operate/security/isolation.md)。iOS 模拟器 Device 同样运行在 <TechLinux /> <KubernetesPod /> 中。

<FeatureGrid min="15rem">

<Feature logo="runc" kind="容器，共享宿主机内核" title="runc" :badges="['GA（开发）']" link="../runtimes/runc.md" :items="items.runc" :mark-labels="markLabels">

默认运行时。适合本地 Kind 和单租户可信集群。

</Feature>

<Feature logo="gvisor" kind="用户态内核" title="gVisor" :badges="['GA（多租户）']" link="../runtimes/gvisor.md" :items="items.gvisor" :mark-labels="markLabels">

不需要 Docker 的不可信 Agent，节点上没有 `/dev/kvm`。

</Feature>

<Feature logo="kata-containers" kind="微虚拟机" title="Kata CLH" :badges="['GA（多租户）']" link="../runtimes/kata.md" :items="items.kata" :mark-labels="markLabels">

需要 Docker、`buildx` 或完整 Linux 内核的不可信 Agent。

</Feature>

<Feature logo="sysbox" kind="容器，user namespace" title="Sysbox" :badges="['GA']" link="../runtimes/sysbox.md" :items="items.sysbox" :mark-labels="markLabels">

在宿主机内核上运行 Docker，使用 `hostUsers: false`。

</Feature>

<Feature icon="i-mingcute-cellphone-line" kind="Device" title="iOS 模拟器" :badges="['实验性']" link="#devices" :items="items.ios" :mark-labels="markLabels">

作为受管 Device 的 Apple iOS 模拟器，每个运行在自己的 Linux Pod 中。

</Feature>

</FeatureGrid>

### macOS {#macos}

Virtual Kubelet provider 将 Mac 宿主机注册为 <Kubernetes /> <KubernetesNode>节点</KubernetesNode>，并将每个 <KubernetesPod /> 作为 <TechMacOS /> 虚拟机运行。由于 rc 按虚拟机而非容器管理此类 Pod，不提供 home <KubernetesPVC />，也不支持 <RcRepository /> 与 <RcWorktree /> 挂载。

<FeatureGrid min="15rem">

<Feature icon="i-mingcute-apple-fill" kind="虚拟机" title="macOS（Virtual Kubelet）" :badges="['Beta']" link="for-macos-cluster.md" :items="items.macos" :mark-labels="markLabels">

Mac 主机上的 macOS 虚拟机，由 `macOS-vz-kubelet` provider 运行。

</Feature>

</FeatureGrid>

### Windows {#windows}

Windows <RcWorkspace /> 支持两种形态：通过 Virtual Kubelet 运行带交互式桌面的 Hyper-V 虚拟机，或在 Windows <KubernetesNode>节点</KubernetesNode>上运行无桌面的 <TechWindows /> 容器。如需将 Windows 11 机器接入为实验性工作节点，见 [Windows 11 节点配置](for-windows-11-worker.md)。

<FeatureGrid min="15rem">

<Feature icon="i-mingcute-windows-fill" kind="虚拟机" title="Windows（Virtual Kubelet）" :badges="['桌面']" link="for-windows-hyperv-cluster.md" :items="items.hyperv" :mark-labels="markLabels">

带交互式桌面会话的 Hyper-V Windows 虚拟机，由 `hyperv-vk` 运行。

</Feature>

<Feature icon="i-mingcute-windows-line" kind="Windows 容器" title="Windows 11" :badges="['实验性', '无桌面']" link="for-windows-11-cluster.md" :items="items.windows11" :mark-labels="markLabels">

在 Windows 容器中构建和测试 Windows 软件。

</Feature>

</FeatureGrid>

## Device {#devices}

::: warning 实验性
Device 为实验性 `v1alpha1` API，当前仅发布了使用 `x86Sim` 驱动的 iOS 模拟器。schema 虽接受 `peachSim`、`android`、`qemu` 与 `external`（对应 <TechAndroid /> 模拟器、QEMU Linux 虚拟机及<TechRaspberryPi>树莓派</TechRaspberryPi>），但这些驱动仍处于**提议**阶段，rc 尚不执行。详见[术语与概念](../../../../../TERMS_AND_CONCEPTS.md#devices)、[Device 运行时设计](../../../../../design/device-runtime.md)与[验证情况](#device-evidence)。
:::

一个 <RcDevice /> 代表运行在独立 <KubernetesPod /> 中的持久化虚拟或物理设备（如 iOS 模拟器）。rc 负责调度、状态持久化与原生端点暴露，不封装 UI 自动化协议（`tap`、`swipe`、WebDriver），这类能力由设备镜像或上层 Agent 提供。

`devices.rc.ayaka.io/v1alpha1` 组包含三种资源：

<Cards min="14rem">
  <Card icon="i-mingcute-book-2-line" title="DeviceDefinition" link="../../../reference/crds/devices/device-definition.md" :badges="['集群级']">
    目录条目：平台（<code>AppleiOS</code>、<code>Android</code>、<code>LinuxVM</code>、<code>RaspberryPi</code>、<code>Custom</code>）、驱动、运行时镜像、外形、资源文件和端点。
  </Card>
  <Card icon="i-mingcute-cellphone-line" title="Device" link="../../../reference/crds/devices/device.md" :badges="['命名空间级']">
    从定义创建的一个实例。<code>spec.desiredState</code> 可以是 <code>Running</code>、<code>Paused</code> 或 <code>Suspended</code>。它拥有一个状态 PVC、一个 Pod、一个 Service 和访问令牌。
  </Card>
  <Card icon="i-mingcute-flash-line" title="DeviceWarmPool" link="../../../reference/crds/devices/device-warm-pool.md" :badges="['命名空间级']">
    预先启动的备用 Pod（<code>spec.replicas</code>，可选暂停），新 Device 可以认领它们以跳过冷启动。
  </Card>
</Cards>

```mermaid
flowchart LR
  def["DeviceDefinition<br/>(集群级)"]
  pool["DeviceWarmPool<br/>备用 Pod"]
  dev["Device"]
  pod["Device Pod<br/>rc-kube device 模块"]
  pvc[("状态 PVC")]
  ws["Workspace<br/>/run/rc/devices/"]
  def --> pool
  def --> dev
  pool -. "认领" .-> dev
  dev --> pod
  dev --> pvc
  dev -- "挂接：Service 地址和令牌" --> ws
  class def,pool,dev device
  class pod device
  class pvc storage
  class ws workspace
```

### Device 如何运行 {#how-a-device-runs}

- **调谐与生命周期：** Device 控制器（[`internal/controllers/devices/device`](../../../../../../internal/controllers/devices/device/)）读取 <RcDeviceDefinition />，通过与 <RcWorkspace /> 相同的 <RcRuntimeDefinition /> 解析器规划运行时，签发访问令牌，并认领 <RcDeviceWarmPool /> Pod 或新建状态 <KubernetesPVC />。Pod 内由 `rc-kube` 的 `device` <RcModule>模块</RcModule>驱动客户机：`Paused` 在运行中的 Pod 内暂停客户机，`Suspended` 停止客户机并删除 Pod，但保留状态 PVC。
- **挂接到 Workspace：** 在同一命名空间执行 `rcctl devices attach NAME WORKSPACE` 后，控制器向 Workspace 写入 `/run/rc/devices/manifest.json`（已挂接 Device、<KubernetesService /> 地址与端点）及按设备隔离的访问令牌，无需重启 Workspace Pod，也不暴露 Kubernetes 凭据。

```sh
rcctl devices list-possible
rcctl -n development devices create ios-dev -d <definition> --workspace dev
rcctl -n development devices port-forward ios-dev stream
```

完整命令参考见 [`rcctl devices`](../../cli/devices.md)。

### 验证情况 {#device-evidence}

| 部分 | 仓库当前状态 |
| --- | --- |
| <KubernetesCRD /> 与控制器 | `DeviceDefinition`、`Device` 与 `DeviceWarmPool` 控制器均已注册到 `rc-manager`（[`cmd/rc-manager/main.go`](../../../../../../cmd/rc-manager/main.go)）。 |
| Pod 内驱动 | `rc-kube` 仅实现 `x86Sim` 驱动（无需 root 与 KVM 的 <TechX86sim /> iOS 模拟，[`pkg/x86sim`](../../../../../../pkg/x86sim/)），位于 [`internal/datad/deviceserver`](../../../../../../internal/datad/deviceserver/)。schema 亦接受 `peachSim`、`android`、`qemu` 与 `external`，但 `rc-kube` 尚无对应实现。 |
| 单元测试与集成测试 | 控制器（[`internal/controllers/devices`](../../../../../../internal/controllers/devices/)）、`x86Sim` 驱动与生命周期服务（[`internal/datad/deviceserver`](../../../../../../internal/datad/deviceserver/)）、`x86sim` 客户端（[`pkg/x86sim`](../../../../../../pkg/x86sim/)）及 [`rcctl devices`](../../../../../../internal/rcctl/commands/devices/) 均有单元测试；envtest 套件校验 <RcDevice /> 与 <RcDeviceWarmPool /> 的 watch（[`watches_integration_test.go`](../../../../../../internal/controllers/devices/watches_integration_test.go)）。 |
| 端到端测试 | Kind e2e 套件在 <RcRunnerImage>runner 镜像</RcRunnerImage>上创建 `x86Sim` Device，校验 Pod 启动且 `device` 模块上报 `Running`（[`test/e2e/device_test.go`](../../../../../../test/e2e/device_test.go)）。因 Kind 环境不含模拟器镜像，未覆盖客户机真实启动。 |
| 示例 | [`config/samples/devices_v1alpha1_*.yaml`](../../../../../../config/samples/) |

## 下一步 {#next-steps}

- [支持矩阵](../support-matrix.md)：各平台与运行时的功能对比。
- [选择运行时](../runtimes/README.md)：对比并部署 `runc`、gVisor、Kata CLH 与 Sysbox。
- [Docker（DinD）](../features/docker.md)与 [GPU](../features/gpu.md)：依赖运行时的集群特性。
- [Device 运行时设计](../../../../../design/device-runtime.md)：Device 架构与规划中的驱动。
