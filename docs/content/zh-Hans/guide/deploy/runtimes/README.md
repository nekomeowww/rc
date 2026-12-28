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
      sysbox: { note: 'rc 未将 Sysbox 评定为适用于不可信代码。Sysbox 运行在宿主机内核并启用 user namespace（`hostUsers: false`），威胁模型见 Sysbox 官方文档。' },
    },
  },
  {
    id: 'docker',
    title: 'Docker',
    link: '../features/docker.md#runtime-compatibility',
    cells: {
      runc: { note: '宿主机上的特权 `dockerd` sidecar。除非开启 `docker.allowUnsafeDefaultRuntime: true`，否则以 `FeatureGateRefused` 拒绝。仅限可信集群。' },
      gvisor: { note: '启用 Docker 的 Workspace 会以 `IncompatibleRuntimeCapabilities` 失败。' },
      kata: { note: 'sidecar 仅在 guest 虚拟机内拥有特权，不影响宿主机。建议开启 `docker.lazy: true`。' },
      sysbox: { note: 'sidecar 以 root 运行但不带 `privileged: true`。Docker 存储不支持 `Block` 模式。' },
    },
  },
  {
    id: 'gpu',
    title: 'GPU',
    link: '../features/gpu.md#match-the-runtime',
    cells: {
      gvisor: { note: 'gVisor `nvproxy` 将 CUDA 调用转发至宿主机驱动。' },
      kata: { note: '通过 PCIe 直通进入微虚拟机。搭配 DRA 时设置 `driverType: VFIO`。Workspace 内的 Docker 不会生成 CDI spec。' },
    },
  },
  {
    id: 'block',
    title: '`Block` 卷',
    link: '../../operate/storage-volumes.md#choose-a-mode',
    cells: {
      runc: { note: '预设允许，但每个卷会在宿主机增加一个特权 `mount-block` sidecar，仅限可信集群。' },
      kata: { note: 'PVC 以 `virtio-blk` 磁盘接入 guest，绕过 `virtio-fs` 并支持 `ext4-block` 归档。' },
    },
  },
  {
    id: 'lxcfs',
    title: 'LXCFS',
    link: '../features/lxcfs.md',
    cells: {
      gvisor: { note: 'gVisor 已提供沙箱范围的 `/proc` 与 `/sys`，不要为这些节点设置 `lxcfsDir`。' },
      kata: { note: 'guest 内核已提供独立的 `/proc` 与 `/sys`，不要为这些节点设置 `lxcfsDir`。' },
      sysbox: { note: '预设将 `storage.lxcfs.supported` 置为 `false`，rc 不会挂载 LXCFS。' },
    },
  },
  {
    id: 'dataPlane',
    title: 'datad mTLS',
    link: '../../connect/data-plane.md',
    cells: {
      runc: { note: '同时支持 `CSI` 与 `PodCertificate` 两种 SPIFFE 模式。' },
      gvisor: { note: '同时支持 `CSI` 与 `PodCertificate` 两种 SPIFFE 模式。' },
      sysbox: { note: '同时支持 `CSI` 与 `PodCertificate` 两种 SPIFFE 模式。' },
      kata: { note: '需配置 `spiffe.mode: podCertificate`，要求 Kubernetes 1.37 或开启 `PodCertificateRequest` 相关特性门控。宿主机 SPIRE socket 无法穿过 `virtio-fs` 进入虚拟机，因此不支持 `CSI` 模式。' },
    },
  },
  {
    id: 'resize',
    title: '资源调整',
    link: '../../../configuration/runtime-definitions.md#capabilities',
    cells: {
      gvisor: { note: 'rc 通过替换 Pod 应用新的 CPU 或内存配额，Workspace 会重启。' },
      kata: { note: 'rc 通过替换 Pod 应用新的 CPU 或内存配额，Workspace 会重启。' },
      sysbox: { note: 'rc 通过替换 Pod 应用新的 CPU 或内存配额，Workspace 会重启。' },
    },
  },
  {
    id: 'noKvm',
    title: '无需 `/dev/kvm`',
    link: '../features/kvm.md',
    cells: {
      kata: { note: '每个 Pod 运行在独立 Cloud Hypervisor 微虚拟机中，节点必须具备 KVM。' },
    },
  },
  {
    id: 'warmPool',
    title: '预热池',
    link: '../../operate/warm-pools.md',
    cells: {
      kata: { note: '要求 Workspace `spec.resources` 与预热池模板一致。' },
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
      kata: { note: '测量条件：`Block` 卷、`docker.lazy: true`、`overhead_vcpus = 0`。' },
    },
  },
  {
    id: 'maturity',
    title: '成熟度',
    link: '../support-matrix.md',
    cells: {
      runc: { text: 'GA（开发）', note: 'Kind e2e 套件在默认运行时上覆盖所有 Workspace 测试，包括 `UnsafePrivileged` 模式 Docker。' },
      gvisor: { text: 'GA（多租户）', note: '对应支持矩阵评级与性能页参考基线；仓库内暂无真实 gVisor 节点自动化测试。' },
      kata: { text: 'GA（多租户）', note: '对应支持矩阵评级与性能页参考基线；仓库内暂无真实 Kata 节点自动化测试。' },
      sysbox: { text: 'GA', note: 'GA，由维护者实测。仓库内包含预设单元测试与验证 Pod 渲染的 kwok e2e 测试；支持矩阵暂未单列 Sysbox。' },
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
  unsafeDocker: '`runc` 上的 Docker 会在宿主机内核运行特权 sidecar，需要开启 `docker.allowUnsafeDefaultRuntime: true`，仅适用于本地 Kind 等可信单租户集群。',
  kataPodCertificate: 'Kata 仅支持 `PodCertificate` SPIFFE 模式，需要 Kubernetes 1.37 及以上版本，或开启 `PodCertificateRequest` 与 `ClusterTrustBundle` 特性门控。',
  noKvmDocker: 'Kata 需要 `/dev/kvm`。无 KVM 时，gVisor 可隔离不可信代码但不支持 Docker。请为 Docker Workspace 增加 KVM 节点，或关闭 Docker。',
  sysboxDocker: 'Sysbox 在宿主机内核上运行 `dockerd`，无需 `privileged: true`。rc 未将其评定为适用于不可信代码。',
  kataKernel: '若 Agent 需要完整的 Linux 内核且节点具备 `/dev/kvm`，请改用 Kata。',
  gpuMode: '各运行时对应不同 GPU 模式：`runc` 与 Sysbox 使用宿主机设备，gVisor 使用 `nvproxy`，Kata 使用 VFIO 直通。请确认节点 GPU 驱动支持目标模式。',
  platforms: '容器运行时仅适用于 Linux Workspace。Windows 与 macOS Workspace 运行在各自专用节点上，见设备与运行时。',
}
</script>

# 选择运行时

每个 <TechLinux /> <RcWorkspacePod /> 通过 <Kubernetes /> `spec.runtimeClassName` 指定底层容器运行时。`rc` 根据该 <KubernetesRuntimeClass /> 名称的小写前缀（`kata`、`gvisor`/`runsc`、`sysbox`，其余均回退至 `runc`）选择内置能力预设，并支持通过 <RcRuntimeDefinition /> 覆盖。`rc` 本身不安装容器运行时，实际隔离边界取决于<KubernetesNode>节点</KubernetesNode>上部署的运行时。

## 隔离级别 {#isolation-levels}

各运行时在内核隔离强度与启动延迟、内存开销和宿主机硬件要求之间做权衡。

<IsolationLevels :levels="levels" :labels="levelLabels" />

此外，所有 <TechLinux /> 运行时容器均以 UID `1000` 运行，丢弃全部 Linux capability，禁止权限提升并启用 `RuntimeDefault` seccomp 配置。完整威胁模型与特权组件清单见[隔离](../../operate/security/isolation.md)。

## 比较运行时 {#compare-the-runtimes}

点击行标题可跳转至对应指南，点击带信息标记的单元格可查看运行时约束说明。

<RuntimeMatrix :labels="matrixLabels" :runtimes="matrixRuntimes" :rows="rows" />

**验证依据：** <TechDocker />、GPU、卷、<TechLXCFS />、SPIFFE 与资源调整行源自 [`pkg/k8s/runtimedef/defaults.go`](../../../../../../pkg/k8s/runtimedef/defaults.go) 中的内置预设（由 [`defaults_test.go`](../../../../../../pkg/k8s/runtimedef/defaults_test.go) 覆盖），描述的是 `rc` 允许的能力而非<KubernetesNode>节点</KubernetesNode>实际执行的行为。kwok e2e 测试 [`runtime_profiles_dra_test.go`](../../../../../../test/e2e/kwok/runtime_profiles_dra_test.go) 验证了 <TechSysbox /> <KubernetesPod /> 渲染结果与 <TechGvisor /> 拒绝 Docker 的逻辑；真实节点验证情况见“成熟度”一行。

## 找到你的运行时 {#find-your-runtime}

<RuntimeChooser :labels="chooserLabels" :questions="questions" :runtimes="chooserRuntimes" :notes="notes" />

选择器与[部署指南](../README.md#plan-your-deployment)向导共用同一套决策逻辑：

| 负载场景 | 运行时 |
| --- | --- |
| 本地 Kind 或单个可信团队 | [runc](runc.md) |
| 无需 <TechDocker /> 的不可信 Agent，或无 `/dev/kvm` 的<KubernetesNode>节点</KubernetesNode> | [gVisor](gvisor.md) |
| 需要 Docker、`buildx` 或完整 <TechLinux /> 内核兼容性的不可信 Agent | [Kata Containers](kata.md) |
| 无需特权容器且无需虚拟机的 Docker | [Sysbox](sysbox.md) |

## 在一个集群中运行多种运行时 {#run-several-runtimes-in-one-cluster}

生产集群常将 <TechKVM /> <KubernetesNode>节点</KubernetesNode>上的 <TechKata>Kata</TechKata>（承接 <TechDocker /> <RcWorkspace />）与普通节点上的 <TechGvisor />（承接轻量沙箱）混布。以下四项配置协同完成路由：

| 关注点 | 配置项 | 示例 |
| --- | --- | --- |
| 分配的 <KubernetesRuntimeClass /> | `spec.runtimeClassName`、`defaults.workspace.runtimeClassName` / `defaults.rules`，以及开启 Docker 时的 `docker.runtimeClass` | Docker Workspace → `kata-clh-runtime-rs`；其余 → `gvisor` |
| 节点调度 | 带 `spec.pod.nodeSelector` 与 `tolerations` 的 <RcRuntimeDefinition /> | `kata-*` → `feature.node.kubernetes.io/kvm: "true"` |
| 按运行时路由存储与归档 | 带 `matchRuntimeClasses` 的 `rollouts` 规则 | `kata-*` 用 `Block` home 卷，其余用 `Filesystem` |
| <TechLXCFS /> | `runtime.lxcfsDir`，用 `rollouts.lxcfsDir` 按运行时清除 | `runc` 启用，`kata-*` 与 `gvisor` 清除 |

对于开启 Docker 且未显式设置 `spec.runtimeClassName` 的 Workspace，`docker.runtimeClass` 优先于 `defaults.workspace.runtimeClassName`。完整优先级见[配置](../../../configuration/README.md)。

### 在一个集群中同时运行 Kata 和 gVisor {#kata-and-gvisor-in-one-cluster}

以 [Kata values](kata.md#deploy-kata-clh-with-lazy-docker-in-docker) 为基底，将默认存储模式改为 `Filesystem`，再通过 `rollouts` 为 Kata 路由 `Block` 模式：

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

包含按运行时路由 <TechS3 /> 归档（Kata 用 `ext4-block`，gVisor 用 `kopia` + `job` 恢复）的完整预设位于 `charts/rc/examples/values-eks-production.yaml`。规则匹配详见[渐进式发布](../../../configuration/rollouts.md)，节点调度见[把每种运行时放到对应节点上](#place-each-runtime-on-its-nodes)。

### 把每种运行时放到对应节点上 {#place-each-runtime-on-its-nodes}

为每种运行时配置独立的 <RcRuntimeDefinition />。只要 `runtimeClasses` glob 互不重叠，工作负载就不会命中多个候选，无需指定 `priority`：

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

针对更窄的子集（如带 GPU 的 Kata Workspace），新增更高 `priority` 的定义。由于定义之间不会叠加，需重复声明基础 KVM 选择器：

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

使用 <TechHelm /> 时，将这些对象写入 `runtimeDefinitions`（见 [Helm Chart](../../../configuration/helm.md#runtimedefinitions)）。排查 Workspace 命中的定义见[检查结果](../../../configuration/runtime-definitions.md#check-the-result)。

| 常见错误 | 现象 | 处理方式 |
| --- | --- | --- |
| 两个定义以相同优先级命中同一工作负载 | `RuntimeResolved=False`（`RuntimeDefinitionTie`） | 提高其中一个 `priority` 或收窄 `spec.match` |
| 误以为两个定义会合并 | 低优先级定义的字段丢失；`rcctl doctor` 报告 `RuntimeDefinitionStacking` | 合并为针对该目标的单个定义 |
| 虚拟机运行时使用未知 RuntimeClass 前缀（如 `my-vm`） | 回退为 `runc` 预设（不安全 Docker、LXCFS、原地扩缩容） | 重命名 RuntimeClass 或编写显式 RuntimeDefinition |
| Docker 调度规则仍留在 `docker.nodeSelector` / `docker.tolerations` | 被忽略；`rcctl doctor` 报告 `LegacyDockerPlacement` | 迁移到匹配 Docker RuntimeClass 的 RuntimeDefinition |

### 为每种运行时设置 LXCFS {#set-lxcfs-for-each-runtime}

由于 <TechKata>Kata</TechKata> 与 <TechGvisor /> 已自带 guest 范围的 `/proc` 与 `/sys`，<TechLXCFS /> 仅适用于 `runc` 节点：

| 集群布局 | `runtime.lxcfsDir` |
| --- | --- |
| 仅 Kata 或 gVisor | 留空；未安装 LXCFS 的节点会因 `FailedMount` 导致 <KubernetesPod /> 启动失败 |
| 仅 `runc` | 在节点安装 LXCFS 并设为 `/var/lib/lxcfs` |
| `runc` 与 Kata / gVisor 混布 | 设为 `/var/lib/lxcfs`，并用 `rollouts.lxcfsDir` 为 `kata-*` 与 `gvisor` 清除 |

节点部署与 Helm values 见 [LXCFS](../features/lxcfs.md)。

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
