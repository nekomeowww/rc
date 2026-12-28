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

本页说明 rc 可以在哪里运行 <RcWorkspace />，并介绍 <RcDevice />：rc 在 Workspace 旁边运行的模拟器、仿真器和其他设备实例。

`rc` manager 总是运行在 <TechLinux /> 上。Workspace 用 `spec.os`（`linux`、`windows` 或 `darwin`）选择平台，在 Linux 上再用 `spec.runtimeClassName` 选择隔离运行时。每张卡片都链接到对应的配置页面。

## 运行时与平台 {#runtimes-and-platforms}

下面按<KubernetesNode>节点</KubernetesNode>的操作系统分组介绍运行时和 <RcDevice />。成熟度标签与[支持矩阵](../support-matrix.md)一致，支持矩阵还列出了每个平台的功能。<TechSysbox /> 和 Hyper-V provider 还不在支持矩阵中。各操作系统的 <RcWorkspace /> 功能（终端、GUI、<RcWorktree /> 挂载）见仓库 README 中的[平台支持表](../../../../../../README.md#platform-support)。

### Linux {#linux}

Linux 运行时由 <KubernetesRuntimeClass /> 名称决定：rc 按前缀把它匹配到内置的能力预设（`kata`、`gvisor` 或 `runsc`、`sysbox`；其他名称按 `runc` 处理），[RuntimeDefinition](../../../configuration/runtime-definitions.md) 可以覆盖预设。见[选择运行时](../runtimes/README.md)和[隔离](../../operate/security/isolation.md)。iOS 模拟器 Device 也运行在 <TechLinux /> <KubernetesPod /> 中。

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

Virtual Kubelet provider 把一台 Mac 主机注册为 <Kubernetes /> 节点，并把每个 Pod 作为 <TechMacOS /> 虚拟机运行。rc 把这样的 Pod 当作虚拟机而不是容器：没有 home <KubernetesPVC />，也不能挂载 <RcRepository /> 和 Worktree。

<FeatureGrid min="15rem">

<Feature icon="i-mingcute-apple-fill" kind="虚拟机" title="macOS（Virtual Kubelet）" :badges="['Beta']" link="for-macos-cluster.md" :items="items.macos" :mark-labels="markLabels">

Mac 主机上的 macOS 虚拟机，由 `macOS-vz-kubelet` provider 运行。

</Feature>

</FeatureGrid>

### Windows {#windows}

Windows Workspace 可以通过 Virtual Kubelet provider 作为带桌面的 Hyper-V 虚拟机运行，也可以作为不带桌面的 <TechWindows /> 容器运行在 Windows 节点上。要把一台 Windows 11 机器接入为实验性工作节点，见 [Windows 11 节点配置](for-windows-11-worker.md)。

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
Device 是实验性的 `v1alpha1` API。使用 `x86Sim` 驱动的 iOS 模拟器已经发布。API 接受的其他驱动（`peachSim`、`android`、`qemu` 和 `external`），以及相应的 <TechAndroid /> 模拟器、QEMU Linux 虚拟机和<TechRaspberryPi>树莓派</TechRaspberryPi>，仍处于**提议**阶段：rc 还不能运行它们。见[术语与概念](../../../../../TERMS_AND_CONCEPTS.md#devices)和 [Device 运行时设计](../../../../../design/device-runtime.md)。已测试的部分列在[验证情况](#device-evidence)中。
:::

Device 是一个持久的虚拟或物理设备，例如 iOS 模拟器，运行在自己的 <KubernetesPod /> 中。rc 负责调度它、保存它的状态，并暴露它原生的端点。rc 不封装 UI 自动化（`tap`、`swipe`、WebDriver），这些属于设备镜像，或者 rc 之上的 Agent。

`devices.rc.ayaka.io/v1alpha1` 组中的三种资源描述 <RcDevice />：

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

Device 控制器（[`internal/controllers/devices/device`](../../../../../../internal/controllers/devices/device/)）读取 <RcDeviceDefinition />，用与 <RcWorkspace /> 相同的 RuntimeDefinition 解析器规划运行时，写入访问令牌，然后认领一个预热池 Pod 或创建状态 <KubernetesPVC />。接着它启动 Device Pod，并通过 `rc-kube` 中 `device` <RcModule>模块</RcModule>的生命周期服务驱动客户机。暂停会在运行中的 Pod 里暂停客户机。挂起会停止客户机并删除 Pod，但保留状态 PVC。

`rcctl devices attach NAME WORKSPACE` 把 Device 挂接到同一命名空间中的 Workspace。控制器会把 `/run/rc/devices/manifest.json`（已挂接的 Device、它们的 <KubernetesService /> 地址和端点）以及每个 Device 的限定范围令牌写入 Workspace，不需要重启其 Pod，也不需要 Kubernetes 凭据。

```sh
rcctl devices list-possible
rcctl -n development devices create ios-dev -d <definition> --workspace dev
rcctl -n development devices port-forward ios-dev stream
```

其他命令见 [`rcctl devices`](../../cli/devices.md)。

### 验证情况 {#device-evidence}

| 部分 | 在本仓库中的状态 |
| --- | --- |
| <KubernetesCRD /> 和控制器 | `DeviceDefinition`、`Device` 和 `DeviceWarmPool` 控制器已在 `rc-manager` 中注册（[`cmd/rc-manager/main.go`](../../../../../../cmd/rc-manager/main.go)）。 |
| Pod 内驱动 | `rc-kube` 中只实现了 `x86Sim` 驱动（无需 root、无需 KVM 的 iOS 模拟，[`pkg/x86sim`](../../../../../../pkg/x86sim/)），代码在 [`internal/datad/deviceserver`](../../../../../../internal/datad/deviceserver/)。schema 也接受 `peachSim`、`android`、`qemu` 和 `external`，但 `rc-kube` 没有对应的驱动。 |
| 单元测试和集成测试 | 控制器（[`internal/controllers/devices`](../../../../../../internal/controllers/devices/)）、`x86Sim` 驱动和生命周期服务（[`internal/datad/deviceserver`](../../../../../../internal/datad/deviceserver/)）、`x86sim` 客户端（[`pkg/x86sim`](../../../../../../pkg/x86sim/)）和 [`rcctl devices`](../../../../../../internal/rcctl/commands/devices/) 都有单元测试。一个 envtest 套件检查 <RcDevice /> 和 <RcDeviceWarmPool /> 的 watch（[`watches_integration_test.go`](../../../../../../internal/controllers/devices/watches_integration_test.go)）。 |
| 端到端测试 | Kind e2e 套件在 <RcRunnerImage>runner 镜像</RcRunnerImage>上创建一个 `x86Sim` Device，检查其 Pod 正常运行、`device` 模块报告 `Running`（[`test/e2e/device_test.go`](../../../../../../test/e2e/device_test.go)）。Kind 中没有模拟器镜像，所以客户机启动本身没有被测试。 |
| 示例 | [`config/samples/devices_v1alpha1_*.yaml`](../../../../../../config/samples/) |

## 下一步 {#next-steps}

- [支持矩阵](../support-matrix.md)：各平台和运行时的功能。
- [选择运行时](../runtimes/README.md)：比较并安装 `runc`、gVisor、Kata CLH 和 Sysbox。
- [Docker（DinD）](../features/docker.md)和 [GPU](../features/gpu.md)：依赖运行时的功能。
- [Device 运行时设计](../../../../../design/device-runtime.md)：Device 模型，包括仍在规划中的驱动。
