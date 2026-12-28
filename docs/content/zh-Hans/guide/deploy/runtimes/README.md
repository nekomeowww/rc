<script setup>
import Feature from '../../../../../.vitepress/components/features/Feature.vue'
import FeatureGrid from '../../../../../.vitepress/components/features/FeatureGrid.vue'
import IsolationLevels from '../../../../../.vitepress/components/runtimes/IsolationLevels.vue'
import RuntimeChooser from '../../../../../.vitepress/components/runtimes/RuntimeChooser.vue'
import RuntimeMatrix from '../../../../../.vitepress/components/runtimes/RuntimeMatrix.vue'

// 标记和能力模式来自 `.vitepress/components/runtimes/capabilities.ts`，选择器的结论来自
// `.vitepress/components/deploy/plan.ts` 中的 `chooseRuntime`。
const levels = [
  {
    title: '共享宿主机内核',
    boundary: 'Linux namespace、cgroup 和 seccomp',
    runtimes: [
      { logo: 'runc', label: 'runc' },
      { logo: 'sysbox', label: 'Sysbox' },
    ],
    isolates: [
      { text: '每个 Pod 的文件、进程和网络', covered: true },
      { text: '容器内的 root（Sysbox，`hostUsers: false`）', covered: true },
      { text: '宿主机内核', covered: false },
    ],
    costs: [
      '没有额外开销',
      '内核漏洞或特权容器可以影响到节点',
    ],
  },
  {
    title: '用户态内核',
    boundary: '每个 Pod 一个 gVisor Sentry',
    runtimes: [
      { logo: 'gvisor', label: 'gVisor' },
    ],
    isolates: [
      { text: '每个 Pod 的文件、进程和网络', covered: true },
      { text: '大部分系统调用，由 gVisor 处理', covered: true },
      { text: 'Workspace 内的 Docker', covered: false },
    ],
    costs: [
      '系统调用更慢，例如大量小文件读取',
    ],
  },
  {
    title: '微虚拟机',
    boundary: 'KVM 虚拟机中的 guest 内核',
    runtimes: [
      { logo: 'kata-containers', label: 'Kata Containers' },
    ],
    isolates: [
      { text: '每个 Pod 的文件、进程和网络', covered: true },
      { text: '宿主机内核：每个 Pod 有自己的 guest 内核', covered: true },
      { text: 'Docker，只在 guest 内是特权的', covered: true },
    ],
    costs: [
      '节点需要 `/dev/kvm`',
      '启动更慢',
      'guest 内存最多可达 Pod 的 `limits.memory`',
    ],
  },
]

const levelLabels = {
  caption: '隔离级别',
  isolates: '隔离了什么',
  costs: '代价',
  covered: '已隔离：',
  notCovered: '未隔离：',
}

const matrixRuntimes = {
  runc: { title: 'runc', link: 'runc.md' },
  gvisor: { title: 'gVisor', link: 'gvisor.md' },
  kata: { title: 'Kata CLH', link: 'kata.md' },
  sysbox: { title: 'Sysbox', link: 'sysbox.md' },
}

const matrixLabels = {
  capability: '能力',
  close: '关闭',
  caption: '运行时能力',
  marks: { yes: '支持', no: '不支持', partial: '有条件支持', unknown: 'rc 未说明' },
}

const rows = [
  {
    id: 'untrusted',
    title: '不可信代码',
    link: '../support-matrix.md',
    cells: {
      runc: { note: '进程与节点上所有 Pod 共享宿主机内核。' },
      sysbox: { note: 'rc 没有评估 Sysbox 是否适合不可信代码。它运行在宿主机内核上，带 user namespace（`hostUsers: false`）。它的威胁模型见 Sysbox 文档。' },
    },
  },
  {
    id: 'docker',
    title: 'Docker',
    link: '../features/docker.md#runtime-compatibility',
    cells: {
      runc: { note: '宿主机上的特权 `dockerd` sidecar。除非设置 `docker.allowUnsafeDefaultRuntime: true`，否则以 `FeatureGateRefused` 拒绝。只用于可信集群。' },
      gvisor: { note: '开启 Docker 的 Workspace 会以 `IncompatibleRuntimeCapabilities` 失败。' },
      kata: { note: 'sidecar 只在 guest 虚拟机内是特权的，在宿主机上不是。建议使用 `docker.lazy: true`。' },
      sysbox: { note: 'sidecar 以 root 运行，但不带 `privileged: true`。Docker 存储不能使用 `Block`。' },
    },
  },
  {
    id: 'gpu',
    title: 'GPU',
    link: '../features/gpu.md#match-the-runtime',
    cells: {
      gvisor: { note: 'gVisor 的 `nvproxy` 把 CUDA 调用转发给宿主机驱动。' },
      kata: { note: '通过 PCIe 直通进入微虚拟机。使用 DRA 时设置 `driverType: VFIO`。Workspace 内的 Docker 拿不到 CDI spec。' },
    },
  },
  {
    id: 'block',
    title: '`Block` 卷',
    link: '../../operate/storage-volumes.md#choose-a-mode',
    cells: {
      runc: { note: '预设允许，但每个卷都会在宿主机上增加一个特权 `mount-block` sidecar。只在可信集群中使用。' },
      kata: { note: 'PVC 以 `virtio-blk` 磁盘进入 guest。这样可以绕开 `virtio-fs`，并支持 `ext4-block` 归档。' },
    },
  },
  {
    id: 'lxcfs',
    title: 'LXCFS',
    link: '../features/lxcfs.md',
    cells: {
      gvisor: { note: 'gVisor 已经提供沙箱范围的 `/proc` 和 `/sys`。不要为这些节点设置 `lxcfsDir`。' },
      kata: { note: 'guest 内核已经提供自己的 `/proc` 和 `/sys`。不要为这些节点设置 `lxcfsDir`。' },
      sysbox: { note: '预设设置了 `storage.lxcfs.supported: false`，rc 不会挂载 LXCFS。' },
    },
  },
  {
    id: 'dataPlane',
    title: 'datad mTLS',
    link: '../../connect/data-plane.md',
    cells: {
      runc: { note: '两种 SPIFFE 模式都可用：`CSI` 和 `PodCertificate`。' },
      gvisor: { note: '两种 SPIFFE 模式都可用：`CSI` 和 `PodCertificate`。' },
      sysbox: { note: '两种 SPIFFE 模式都可用：`CSI` 和 `PodCertificate`。' },
      kata: { note: '需要配置：设置 `spiffe.mode: podCertificate`，它需要 Kubernetes 1.37 或 `PodCertificateRequest` 相关 feature gate。宿主机的 SPIRE socket 无法穿过 `virtio-fs` 进入虚拟机，所以 `CSI` 模式不可用。' },
    },
  },
  {
    id: 'resize',
    title: '资源调整',
    link: '../../../configuration/runtime-definitions.md#capabilities',
    cells: {
      gvisor: { note: 'rc 通过替换 Pod 来应用新的 CPU 或内存大小，所以 Workspace 会重启。' },
      kata: { note: 'rc 通过替换 Pod 来应用新的 CPU 或内存大小，所以 Workspace 会重启。' },
      sysbox: { note: 'rc 通过替换 Pod 来应用新的 CPU 或内存大小，所以 Workspace 会重启。' },
    },
  },
  {
    id: 'noKvm',
    title: '无需 `/dev/kvm`',
    link: '../features/kvm.md',
    cells: {
      kata: { note: '每个 Pod 都是一台 Cloud Hypervisor 微虚拟机，所以节点需要 KVM。' },
    },
  },
  {
    id: 'warmPool',
    title: '预热池',
    link: '../../operate/warm-pools.md',
    cells: {
      kata: { note: '要求 Workspace 的 `spec.resources` 与池模板一致。' },
    },
  },
  {
    id: 'platforms',
    title: 'Windows/macOS',
    hint: '仅 Linux Workspace',
    link: '../targets/devices.md',
  },
  {
    id: 'warmResume',
    title: '热恢复',
    hint: '参考基线',
    link: '../../operate/performance.md#reference-baselines',
    cells: {
      kata: { note: '测量条件：`Block` 卷、`docker.lazy: true` 和 `overhead_vcpus = 0`。' },
    },
  },
  {
    id: 'maturity',
    title: '成熟度',
    link: '../support-matrix.md',
    cells: {
      runc: { text: 'GA（开发）', note: 'Kind e2e 测试套件的所有 Workspace 测试都运行在默认运行时上，包括 `UnsafePrivileged` 模式的 Docker。' },
      gvisor: { text: 'GA（多租户）', note: '依据是支持矩阵的标签和性能页的参考基线。仓库中没有在真实 gVisor 节点上运行的自动化测试。' },
      kata: { text: 'GA（多租户）', note: '依据是支持矩阵的标签和性能页的参考基线。仓库中没有在真实 Kata 节点上运行的自动化测试。' },
      sysbox: { text: 'GA', note: 'GA，由维护者测试。仓库中有检查预设的单元测试，以及检查渲染出的 Pod 的 kwok e2e 测试。支持矩阵中暂时还没有 Sysbox 一列。' },
    },
  },
]

const chooserLabels = {
  title: '你的 Workspace 需要什么？',
  hint: '勾选所有符合的项，推荐结果会随之更新。',
  recommended: '推荐的运行时',
  alternatives: '也可以考虑',
  reset: '清除选择',
}

const questions = [
  { id: 'untrusted', icon: 'i-mingcute-safe-shield-line', title: 'Workspace 会运行我不信任的代码', description: 'AI Agent，或其他团队的用户' },
  { id: 'docker', icon: 'i-mingcute-layers-line', title: 'Workspace 需要 Docker 或 buildx' },
  { id: 'gpu', icon: 'i-mingcute-gpu-line', title: 'Workspace 需要 GPU' },
  { id: 'noKvm', icon: 'i-mingcute-chip-line', title: '我的节点没有 /dev/kvm', description: '例如不支持嵌套虚拟化的普通云虚拟机' },
  { id: 'dataPlane', icon: 'i-mingcute-terminal-line', title: '通过 datad 进行 SSH 或 SDK 访问' },
  { id: 'platforms', icon: 'i-mingcute-windows-line', title: 'Windows 或 macOS Workspace' },
]

const chooserRuntimes = {
  runc: { title: 'runc', link: 'runc.md', summary: '默认运行时。共享宿主机内核，适用于可信集群。' },
  gvisor: { title: 'gVisor', link: 'gvisor.md', summary: '每个 Pod 一个用户态内核。不支持 Docker，也不需要 KVM。' },
  kata: { title: 'Kata Containers', link: 'kata.md', summary: '每个 Pod 一台 KVM 微虚拟机。在 guest 内运行 Docker。' },
  sysbox: { title: 'Sysbox', link: 'sysbox.md', summary: '不需要 `privileged: true` 的 Docker，运行在宿主机内核的 user namespace 中。' },
}

const notes = {
  unsafeDocker: '`runc` 上的 Docker 会在宿主机内核上运行一个特权 sidecar。它需要 `docker.allowUnsafeDefaultRuntime: true`，只适用于本地 Kind 这类可信的单租户集群。',
  kataPodCertificate: 'Kata 只支持 `PodCertificate` SPIFFE 模式，它需要 Kubernetes 1.37 或更高版本，或开启 `PodCertificateRequest` 和 `ClusterTrustBundle` feature gate。',
  noKvmDocker: 'Kata 需要 `/dev/kvm`。没有它时，gVisor 可以隔离不可信代码，但不能运行 Docker。请为 Docker Workspace 增加 KVM 节点，或者不开启 Docker。',
  sysboxDocker: 'Sysbox 在宿主机内核上运行 `dockerd`，不需要 `privileged: true`。rc 没有评估它是否适合不可信代码。',
  kataKernel: '如果 Agent 需要完整的 Linux 内核，并且节点有 `/dev/kvm`，请改用 Kata。',
  gpuMode: '每种运行时都有 GPU 模式：`runc` 和 Sysbox 用宿主机设备，gVisor 用 `nvproxy`，Kata 用 VFIO 直通。请确认你的 GPU 驱动支持对应模式。',
  platforms: '运行时只作用于 Linux Workspace。Windows 和 macOS Workspace 运行在各自的节点上，见设备与运行时。',
}
</script>

# 选择运行时

本页帮助你为 <TechLinux /> <RcWorkspacePod /> 选择容器运行时，并在一个集群中运行多种运行时。

Pod 的 <Kubernetes /> <KubernetesRuntimeClass /> 决定它的底层运行时。rc 为每个 Workspace Pod 设置 `runtimeClassName`，并根据这个名称决定 <RcWorkspace /> 可以使用什么。它按名称的小写前缀选择内置预设（`kata`、`gvisor` 或 `runsc`、`sysbox`；其他名称一律使用 `runc` 预设）。[RuntimeDefinition](../../../configuration/runtime-definitions.md) 可以修改预设。rc 不安装运行时，隔离强度取决于<KubernetesNode>节点</KubernetesNode>上安装的运行时。

## 隔离级别 {#isolation-levels}

各运行时的区别在于 <RcWorkspace /> 进程与宿主机内核之间隔着什么。隔离越强，代价越高。

<IsolationLevels :levels="levels" :labels="levelLabels" />

此外，每个 <TechLinux /> 运行时容器都以 UID `1000` 运行，丢弃所有 Linux capability，禁止提权，并使用 `RuntimeDefault` seccomp 配置。威胁模型和所有特权组件见[隔离](../../operate/security/isolation.md)。

## 比较运行时 {#compare-the-runtimes}

点击行标题可以打开对应的指南，点击带信息标记的值可以查看说明。在窄屏上可以左右滚动表格。

<RuntimeMatrix :labels="matrixLabels" :runtimes="matrixRuntimes" :rows="rows" />

**依据。** <TechDocker />、GPU、卷、<TechLXCFS />、SPIFFE 和资源调整这几行来自 [`pkg/k8s/runtimedef/defaults.go`](../../../../../../pkg/k8s/runtimedef/defaults.go) 中的内置预设，由 [`defaults_test.go`](../../../../../../pkg/k8s/runtimedef/defaults_test.go) 测试。它们说明 rc 允许什么，而不是你<KubernetesNode>节点</KubernetesNode>上的运行时实际做了什么。kwok e2e 测试 [`runtime_profiles_dra_test.go`](../../../../../../test/e2e/kwok/runtime_profiles_dra_test.go) 检查了渲染出的 <TechSysbox /> <KubernetesPod />，以及 <TechGvisor /> 拒绝 Docker 的行为。“成熟度”一行说明了每种运行时在真实节点上的依据。

## 找到你的运行时 {#find-your-runtime}

<RuntimeChooser :labels="chooserLabels" :questions="questions" :runtimes="chooserRuntimes" :notes="notes" />

选择器与[部署指南](../README.md#plan-your-deployment)中的向导使用同一个规划逻辑。简而言之：

| 你的情况 | 运行时 |
| --- | --- |
| 本地 Kind，或单个可信团队 | [runc](runc.md) |
| 不需要 <TechDocker /> 的不可信 Agent，或者<KubernetesNode>节点</KubernetesNode>没有 `/dev/kvm` | [gVisor](gvisor.md) |
| 需要 Docker、`buildx` 或完整 <TechLinux /> 内核的不可信 Agent | [Kata Containers](kata.md) |
| 不用特权容器、也不用虚拟机的 Docker | [Sysbox](sysbox.md) |

## 在一个集群中运行多种运行时 {#run-several-runtimes-in-one-cluster}

一个集群可以运行多种运行时。常见的做法是：<TechDocker /> <RcWorkspace /> 运行在 <TechKVM /> <KubernetesNode>节点</KubernetesNode>上的 <TechKata>Kata</TechKata> 中，轻量沙箱运行在普通节点上的 <TechGvisor /> 中。以下四项设置决定每个 Workspace 的去向：

| 内容 | 设置位置 | 示例 |
| --- | --- | --- |
| Workspace 使用哪个 <KubernetesRuntimeClass /> | `spec.runtimeClassName`、`defaults.workspace.runtimeClassName` 和 `defaults.rules`，以及开启 Docker 的 Workspace 使用的 `docker.runtimeClass` | Docker Workspace 使用 `kata-clh-runtime-rs`，其他使用 `gvisor` |
| 每种运行时在哪些节点上运行 | 带 `spec.pod.nodeSelector` 和 `tolerations` 的 <RcRuntimeDefinition /> | `kata-*` 调度到 `feature.node.kubernetes.io/kvm: "true"` |
| 按运行时区分存储和归档设置 | 带 `matchRuntimeClasses` 的 `rollouts` 规则 | `kata-*` 使用 `Block` home 卷，其他使用 `Filesystem` |
| <TechLXCFS /> | `runtime.lxcfsDir`，用 `rollouts.lxcfsDir` 按运行时清除 | `runc` 开启，`kata-*` 和 `gvisor` 关闭 |

对于开启 Docker 且未设置 `spec.runtimeClassName` 的 Workspace，`docker.runtimeClass` 优先于 `defaults.workspace.runtimeClassName`。完整顺序见[配置](../../../configuration/README.md)。

### 在一个集群中同时运行 Kata 和 gVisor {#kata-and-gvisor-in-one-cluster}

从 [Kata 的 values](kata.md#deploy-kata-clh-with-lazy-docker-in-docker) 开始，把基础默认值改为 `Filesystem`，再用 `rollouts` 路由 Kata 专用的值：

```diff
     defaults:
       workspace:
-        runtimeClassName: kata-clh-runtime-rs
         storage:
           storageClassName: topolvm-thin
-          volumeMode: Block
-        docker:
-          enabled: true
+          volumeMode: Filesystem
+    rollouts:
+      homeVolumeMode:
+        default: Filesystem
+        rules:
+          - name: kata-virtio-blk
+            matchRuntimeClasses: ["kata-*"]
+            value: Block
+      dockerStorageVolumeMode:
+        default: filesystem
+        rules:
+          - name: kata-docker-block
+            matchRuntimeClasses: ["kata-*"]
+            value: block
+      features:
+        dockerLazy:
+          default: true
```

<details>
<summary>完整的混合集群 Helm values</summary>

```yaml
managerConfig:
  config:
    runtime:
      podLevelResources: true
      # Do not set lxcfsDir on Kata and gVisor only clusters, or Pods fail with FailedMount.
    docker:
      runtimeClass: kata-clh-runtime-rs
      dindImage: docker:28-dind
      storageClass: topolvm-thin
      storageVolumeMode: block
      defaultStorage: 20Gi
      lazy: true
    defaults:
      workspace:
        storage:
          storageClassName: topolvm-thin
          volumeMode: Filesystem
    rollouts:
      homeVolumeMode:
        default: Filesystem
        rules:
          - name: kata-virtio-blk
            matchRuntimeClasses: ["kata-*"]
            value: Block
      dockerStorageVolumeMode:
        default: filesystem
        rules:
          - name: kata-docker-block
            matchRuntimeClasses: ["kata-*"]
            value: block
      features:
        dockerLazy:
          default: true
```

</details>

`charts/rc/examples/values-eks-production.yaml` 是这种部署的完整预设，并按运行时路由 <TechS3 /> 归档（Kata 用 `ext4-block`，gVisor 用 `kopia` 加 `job` 恢复）。规则如何匹配见[渐进式发布](../../../configuration/rollouts.md)。如何把每种运行时放到对应节点上，见[把每种运行时放到对应节点上](#place-each-runtime-on-its-nodes)。

### 把每种运行时放到对应节点上 {#place-each-runtime-on-its-nodes}

为每种运行时编写一个带节点放置规则的 [RuntimeDefinition](../../../configuration/runtime-definitions.md)。它们的 `runtimeClasses` glob 互不重叠时，没有工作负载会有两个候选，也不需要设置 `priority`：

```yaml
apiVersion: configs.rc.ayaka.io/v1alpha1
kind: RuntimeDefinition
metadata:
  name: gvisor-nodes
spec:
  match:
    runtimeClasses: ["gvisor*", "runsc*"]
  pod:
    nodeSelector:
      sandbox.example.com/runtime: gvisor
---
apiVersion: configs.rc.ayaka.io/v1alpha1
kind: RuntimeDefinition
metadata:
  name: kata-clh
spec:
  match:
    runtimeClasses: ["kata-*"]
  pod:
    nodeSelector:
      feature.node.kubernetes.io/kvm: "true"
```

特殊情况（例如带 GPU 的 Kata Workspace 要放到有 GPU 的 KVM 节点上）需要第二个定义，并设置更高的 `priority`。定义不会叠加，所以它要重复 KVM 选择器：

```yaml
apiVersion: configs.rc.ayaka.io/v1alpha1
kind: RuntimeDefinition
metadata:
  name: kata-gpu
spec:
  priority: 50
  match:
    runtimeClasses: ["kata-*"]
    when: "hasGPU || hasResourceClaims"
  pod:
    nodeSelector:
      feature.node.kubernetes.io/kvm: "true"
      accelerator: nvidia-gpu
```

使用 <TechHelm /> 时，把每个定义放在 `runtimeDefinitions` 下。见 [Helm Chart](../../../configuration/helm.md#runtimedefinitions)。要查看某个 Workspace 得到了哪个定义，见[检查结果](../../../configuration/runtime-definitions.md#check-the-result)。

| 错误 | 现象 | 解决方法 |
| --- | --- | --- |
| 两个定义以相同优先级选中同一个工作负载 | `RuntimeResolved=False`，原因为 `RuntimeDefinitionTie` | 提高其中一个的 `priority`，或收窄 `spec.match` |
| 期望两个定义合并 | 低优先级定义的字段丢失。`rcctl doctor` 报告 `RuntimeDefinitionStacking` | 每个目标合并成一个定义 |
| 虚拟机运行时的 RuntimeClass 名称没有已知前缀，例如 `my-vm` | 它得到 `runc` 预设：不安全的 Docker、LXCFS、原地调整资源 | 重命名 RuntimeClass，或编写一个声明正确能力的定义 |
| Docker 的调度设置仍写在 `docker.nodeSelector` 或 `docker.tolerations` 中 | 被忽略。`rcctl doctor` 报告 `LegacyDockerPlacement` | 把调度设置移到一个匹配 Docker RuntimeClass 的定义中 |

### 为每种运行时设置 LXCFS {#set-lxcfs-for-each-runtime}

LXCFS 让 `runc` Workspace 看到自己的内存、CPU 和运行时长。Kata 和 gVisor 已经提供 guest 范围的 `/proc` 和 `/sys`。

| 集群 | `runtime.lxcfsDir` |
| --- | --- |
| 只有 Kata 或 gVisor | 不要设置。在没有 LXCFS 的节点上，kubelet 会以 `FailedMount` 让 <KubernetesPod /> 启动失败。 |
| 只有 `runc` | 在节点上安装 LXCFS，并设置为 `/var/lib/lxcfs`。 |
| `runc` 与 Kata 或 gVisor 混用 | 设置为 `/var/lib/lxcfs`，并用 `rollouts.lxcfsDir` 为 `kata-*` 和 `gvisor` 清除它。 |

具体的 values 和节点配置见 [LXCFS](../features/lxcfs.md)。

## 下一步 {#next-steps}

<FeatureGrid min="15rem">

<Feature logo="runc" kind="容器" title="runc" :badges="['默认']" link="runc.md">

默认运行时，以及受不安全开关保护的 Docker。

</Feature>

<Feature logo="gvisor" kind="用户态内核" title="gVisor" :badges="['GA']" link="gvisor.md">

在没有 KVM 的节点上运行 Agent 沙箱。

</Feature>

<Feature logo="kata-containers" kind="微虚拟机" title="Kata Containers" :badges="['GA']" link="kata.md">

每个 Pod 一台 KVM 微虚拟机，支持 Docker。

</Feature>

<Feature logo="sysbox" kind="容器" title="Sysbox" :badges="['GA']" link="sysbox.md">

不需要特权容器的 Docker。

</Feature>

<Feature icon="i-lucide-sliders-horizontal" title="RuntimeDefinition" link="../../../configuration/runtime-definitions.md">

修改预设，并把运行时放到对应节点上。

</Feature>

</FeatureGrid>
