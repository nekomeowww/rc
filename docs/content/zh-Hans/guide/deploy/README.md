<script setup>
import CombinationGrid from '../../../../.vitepress/components/deploy/CombinationGrid.vue'
import DeployWizard from '../../../../.vitepress/components/deploy/DeployWizard.vue'

// 卡片网格和向导共用这份列表，二者不会不一致。运行时和预设来自
// `.vitepress/components/deploy/plan.ts`。
const combinations = [
  {
    id: 'trusted',
    icon: 'i-mingcute-laptop-line',
    goal: '可信开发环境或本地 Kind',
    settings: [
      { label: 'home 存储', value: '`Filesystem` PVC' },
      { label: 'S3 归档', value: ['无', '`kopia`'] },
      { label: 'datad mTLS', value: ['`csi`', '`podCertificate`'] },
    ],
  },
  {
    id: 'untrusted',
    icon: 'i-mingcute-safe-shield-line',
    goal: '不可信 Agent，不需要 Docker',
    settings: [
      { label: 'home 存储', value: '`Filesystem` PVC' },
      { label: 'S3 归档', value: '`kopia`，并设置 `archiveRestoreMode: job`' },
      { label: 'datad mTLS', value: ['`csi`', '`podCertificate`'] },
    ],
  },
  {
    id: 'untrustedDocker',
    icon: 'i-mingcute-layers-line',
    goal: '不可信 Agent，需要 Docker 或 buildx',
    settings: [
      { label: 'home 存储', value: '`Block` PVC（`virtio-blk`）' },
      { label: 'S3 归档', value: '`ext4-block`' },
      { label: 'datad mTLS', value: '仅 `podCertificate`（Kubernetes 1.37 或更高版本）' },
    ],
  },
  {
    id: 'mixed',
    icon: 'i-mingcute-transfer-horizontal-line',
    goal: '同一集群中同时运行两类沙箱',
    settings: [
      { label: 'home 存储', value: '按运行时路由' },
      { label: 'S3 归档', value: '按运行时路由' },
      { label: 'datad mTLS', value: '`podCertificate`' },
    ],
  },
]

const wizard = {
  labels: {
    steps: ['你是谁？', '你需要什么？', '你的方案'],
    progress: '向导进度',
    roleHint: '选择最符合的一项。',
    needsHint: '可以多选，也可以不选。方案会随你的选择实时更新。',
    next: '下一步',
    back: '上一步',
    reset: '重新开始',
    summary: '目前：',
    runtime: '运行时',
    preset: 'Helm 预设',
    install: '安装预设',
    values: '加入 my-overrides.yaml',
    valuesHint: '这些值来自 chart 和下面的指南。请替换其中的占位符。',
    reading: '接下来读',
  },
  roles: [
    { id: 'local', icon: 'i-mingcute-laptop-line', title: '试用 rc', description: '在笔记本或本地 Kind 集群上' },
    { id: 'team', icon: 'i-mingcute-group-line', title: '开发者或团队', description: '为可信仓库提供共享的开发 Workspace' },
    { id: 'agents', icon: 'i-mingcute-terminal-box-ai-line', title: 'Agent 平台构建者', description: '为不可信的 Agent 代码提供沙箱' },
    { id: 'operator', icon: 'i-mingcute-server-line', title: '集群运维人员', description: '在生产环境中为大量用户运行 rc' },
  ],
  needs: [
    { id: 'isolation', icon: 'i-mingcute-safe-shield-line', title: '隔离不可信代码' },
    { id: 'docker', icon: 'i-mingcute-layers-line', title: 'Workspace 中使用 Docker 或 buildx' },
    { id: 'gpu', icon: 'i-mingcute-gpu-line', title: 'GPU' },
    { id: 'dataPlane', icon: 'i-mingcute-terminal-line', title: 'SSH 或 SDK 访问（datad）' },
    { id: 'archive', icon: 'i-mingcute-cloud-line', title: '把空闲的 home 归档到 S3' },
    { id: 'platforms', icon: 'i-mingcute-windows-line', title: 'Windows 或 macOS Workspace' },
    { id: 'warmPool', icon: 'i-mingcute-flash-line', title: '快速启动（预热池）' },
    { id: 'devices', icon: 'i-mingcute-cellphone-line', title: 'Device（模拟器、仿真器）' },
  ],
  notes: {
    unsafeDocker: '在 `runc` 上使用 Docker 会在宿主机内核上运行一个特权 sidecar。它需要 `docker.allowUnsafeDefaultRuntime: true`，只适合本地 Kind 这样可信的单租户集群。',
    kataPodCertificate: 'Kata CLH 只支持 `podCertificate` SPIFFE 模式，它需要 Kubernetes 1.37 或更高版本，或者开启 `PodCertificateRequest` 和 `ClusterTrustBundle` 特性门控。',
  },
  reading: {
    installation: { title: '安装', link: 'installation.md', description: '安装 chart 并运行冒烟测试' },
    supportMatrix: { title: '支持矩阵', link: 'support-matrix.md', description: '检查 Kubernetes、containerd 和 CSI 要求' },
    runtimes: { title: '选择运行时', link: 'runtimes/README.md', description: '比较、安装运行时并规划节点规格' },
    isolation: { title: '隔离', link: '../operate/security/isolation.md', description: '每种运行时隔离了什么' },
    storageVolumes: { title: '存储卷', link: '../operate/storage-volumes.md', description: 'home 的 StorageClass 和卷模式' },
    docker: { title: 'Docker（DinD）', link: 'features/docker.md', description: '在 Workspace 中开启 Docker' },
    gpu: { title: 'GPU', link: 'features/gpu.md', description: '设备插件或 DRA GPU' },
    lxcfs: { title: 'LXCFS', link: 'features/lxcfs.md', description: '在 runc 节点上提供 Workspace 自己的 /proc' },
    storageArchive: { title: '存储归档', link: '../operate/storage-archive.md', description: '把挂起的 home 归档到 S3 或快照' },
    dataPlane: { title: 'datad 前提条件', link: '../connect/data-plane.md', description: '网关配置和 Workspace 的 datad' },
    sandboxGateway: { title: 'Sandbox Gateway 与 mTLS', link: '../operate/security/sandbox-gateway.md', description: 'SPIRE 和网关' },
    warmPools: { title: '预热池', link: '../operate/warm-pools.md', description: '为全新的 Workspace 预先启动 Pod' },
    devices: { title: '设备与运行时', link: 'targets/devices.md', description: '平台、运行时和 Device' },
    macos: { title: 'macOS（Virtual Kubelet）', link: 'targets/for-macos-cluster.md', description: 'macOS 虚拟机' },
    windows: { title: 'Windows 11', link: 'targets/for-windows-11-cluster.md', description: 'Windows 容器，无桌面' },
    hyperv: { title: 'Windows（Virtual Kubelet）', link: 'targets/for-windows-hyperv-cluster.md', description: '带桌面的 Windows 虚拟机' },
    registries: { title: '镜像仓库与升级', link: '../operate/registries-and-upgrades.md', description: '镜像同步与安全升级' },
  },
}
</script>

# 部署指南

本页帮助你选出集群需要的 `rc` 功能，并把它们组合进一个 <TechHelm /> values 文件。

`rc` 没有统一的集群模板。部署由几个相互独立的部分组成：隔离运行时、存储布局、可选的 <TechS3 /> 归档、连接方式，以及可选的<RcWorkspaceWarmPool>预热池</RcWorkspaceWarmPool>。请在[安装](installation.md)之前阅读本页，或者在为运行中的集群添加功能时阅读。

## 规划你的部署 {#plan-your-deployment}

回答两个问题，得到推荐的运行时、<TechHelm /> 预设和阅读清单。方案与[常见组合](#common-combinations)以及下面的五个问题使用同一份数据。

<DeployWizard
  :labels="wizard.labels"
  :roles="wizard.roles"
  :needs="wizard.needs"
  :combinations="combinations"
  :reading="wizard.reading"
  :notes="wizard.notes"
/>

## 开始之前 {#before-you-start}

- 确认集群满足[支持矩阵](support-matrix.md)。它列出了 <Kubernetes />、`containerd` 和 <KubernetesCSI /> 的要求，以及哪些功能可以一起使用。
- 了解<KubernetesNode>节点</KubernetesNode>提供哪些 <KubernetesRuntimeClass />（`kubectl get runtimeclass`），以及哪些 <KubernetesStorageClass /> 支持 `volumeMode: Block`。

::: tip 各能力指南在哪里
本页只帮助你做选择。运行时和集群功能在“部署”下有各自的页面：[选择运行时](runtimes/README.md)、[GPU](features/gpu.md)、[Docker（DinD）](features/docker.md) 和 [LXCFS](features/lxcfs.md)。各平台见[设备与运行时](targets/devices.md)。日常运维指南在[运维](../operate/README.md)中：[存储卷](../operate/storage-volumes.md)、[存储归档](../operate/storage-archive.md)、[预热池](../operate/warm-pools.md)和[镜像仓库与升级](../operate/registries-and-upgrades.md)。
:::

## 常见组合 {#common-combinations}

找到最接近你目标的卡片，然后阅读下面对应的问题。

<CombinationGrid runtime-label="运行时" preset-label="起点" :combinations="combinations" />

如果只通过 `rcctl` 连接，可以忽略 datad mTLS 一行。所有预设都在 `charts/rc/examples/` 中。

## 回答五个问题 {#answer-five-questions}

### 1. Workspace 会运行不可信代码或 Docker-in-Docker 吗？ {#_1-will-workspaces-run-untrusted-code-or-docker-in-docker}

| 你的情况 | 选择 | 阅读 |
| --- | --- | --- |
| 可信仓库、本地 Kind 或单用户集群 | 默认的 `runc` 和 `charts/rc/examples/values-kind.yaml` | [runc](runtimes/runc.md) |
| 不需要 Docker 的不可信 AI Agent | `gVisor` 搭配 `Filesystem` <KubernetesPVC />。它提供系统调用级隔离，在[参考基线](../operate/performance.md)中热恢复约需 2-3 秒。 | [gVisor](runtimes/gvisor.md) |
| 需要 <TechDocker /> 或 `buildx` 的不可信 AI Agent | `Kata CLH`（`kata-clh-runtime-rs`）搭配裸 `Block` PVC（`virtio-blk`）和 `docker.lazy: true` | [Kata Containers](runtimes/kata.md)，[Docker（DinD）](features/docker.md)，`charts/rc/examples/values-baremetal-kata.yaml` |
| 同时需要轻量沙箱和 Docker 沙箱 | `gVisor` 与 `Kata CLH` 并存，存储和归档设置按运行时路由 | [渐进式发布](../../configuration/rollouts.md)，`charts/rc/examples/values-eks-production.yaml` |

各运行时隔离了什么，见[隔离](../operate/security/isolation.md)。

> [!TIP]
> 除非你运行的是宿主机上装有 <TechLXCFS /> 的 `runc` 节点，否则不要设置 `runtime.lxcfsDir`。见 [LXCFS](features/lxcfs.md)。

### 2. 空闲的 Workspace 应该把存储释放到 S3 吗？ {#_2-should-idle-workspaces-release-their-storage-into-s3}

挂起的 <RcWorkspace /> 总会停止它的 <KubernetesPod />。归档更进一步：它把 home PVC 复制到 <TechS3 /> 或 <KubernetesCSI /> <KubernetesVolumeSnapshot />，然后删除该 PVC。每个 Workspace 通过 `spec.storage.archive.enabled: true` 选择加入。

| 你的情况 | 选择 | 阅读 |
| --- | --- | --- |
| 不需要，PVC 保留在集群存储上 | 不设置 `storageArchive`。空闲的 Workspace 仍会停止 Pod，PVC 保持绑定。 | |
| 需要，使用 `Filesystem` PVC（`runc` 或 `gVisor`） | `kopia` 归档。在 `gVisor` 上还要设置 `archiveRestoreMode: job`。 | [存储归档](../operate/storage-archive.md) |
| 需要，使用裸 `Block` PVC（`Kata CLH`） | `ext4-block`（`partclone.ext4` 和 `zstd`），提供快速的块级快照和恢复 | [存储归档](../operate/storage-archive.md) |
| 需要，在提供网络块存储和 CSI 快照的云上 | `volume-snapshot`（没有 S3 传输 <KubernetesJob />） | [存储归档](../operate/storage-archive.md) |

### 3. 人和 Agent 如何连接到 Workspace？ {#_3-how-will-people-and-agents-connect-to-workspaces}

| 你的情况 | 选择 | 阅读 |
| --- | --- | --- |
| 只通过 `rcctl`（<Kubernetes /> API） | 不需要网关 | [命令行界面](../cli/README.md) |
| 通过 <TechSSH />，或 <TechE2B />、<TechOpenSandbox /> SDK | `rc-data-plane-gateway`（`dataPlaneGateway.enabled: true`）搭配 SPIFFE mTLS。SSH 还需要 `dataPlaneGateway.sshListen` 或 `unifiedTlsListen`。 | [Sandbox Gateway](../operate/security/sandbox-gateway.md)，[协议与 SDK](../connect/README.md)，[datad 前提条件](../connect/data-plane.md)，[SSH](../connect/ssh.md) |

SPIFFE mTLS 有两种身份传递方式。`runc` 和 `gVisor` <KubernetesNode>节点</KubernetesNode>同时支持 `spiffe.mode: csi` 和 `spiffe.mode: podCertificate`。`Kata CLH` 只支持 `podCertificate`（`PodCertificateRequest`），因为 `virtio-fs` 无法把宿主机的 Unix 套接字传入虚拟机。所需的 Kubernetes 版本见[支持矩阵](support-matrix.md#kubernetes-and-cluster-requirements)。

### 4. 需要在一秒内得到全新的 Workspace 吗？ {#_4-do-you-need-fresh-workspaces-in-under-one-second}

| 你的情况 | 选择 | 阅读 |
| --- | --- | --- |
| 2-12 秒的启动时间已经够快 | 不需要预热池 | 参考基线见[性能](../operate/performance.md) |
| 需要，在共享<KubernetesNamespace>命名空间</KubernetesNamespace>中创建大量全新沙箱 | 一个 `WorkspaceWarmPool`。它支持 `Filesystem` 和 `Block` PVC，只加速全新创建。开启了 datad 的 Workspace 会回退为冷创建。 | [预热池](../operate/warm-pools.md) |

### 5. 是否使用私有镜像仓库，或 macOS、Windows 节点？ {#_5-do-you-use-a-private-registry-or-macos-or-windows-nodes}

所有平台和运行时的概览见[设备与运行时](targets/devices.md)。

| 你的情况 | 选择 | 阅读 |
| --- | --- | --- |
| 私有或离线镜像仓库（例如 ECR 或 Harbor） | 同步所有发布镜像和辅助镜像，包括 `rc-kube` 和 `block-archive`。可以为 Docker-in-Docker 拉取设置 `docker.registryMirror`。 | [镜像仓库与升级](../operate/registries-and-upgrades.md) |
| <TechMacOS /> Workspace（`spec.os: darwin`） | 一个 macOS-vz-kubelet 节点 | [macOS（Virtual Kubelet）](targets/for-macos-cluster.md) |
| <TechWindows /> Workspace（`spec.os: windows`） | 一个 Windows 容器节点，或用于完整桌面的 Hyper-V 主机 | [Windows 11](targets/for-windows-11-cluster.md)，[Windows（Virtual Kubelet）](targets/for-windows-hyperv-cluster.md)，[Windows 11 节点配置](targets/for-windows-11-worker.md) |

## 从 Helm 预设开始 {#start-from-a-helm-preset}

Helm 按从左到右的顺序合并 `-f` 文件。从最接近的预设开始，把集群相关的覆盖值写在第二个文件中。

| 预设 | 适用场景 |
| --- | --- |
| `charts/rc/examples/values-kind.yaml` | 本地 Kind 或单节点开发集群：`csi-hostpath-sc`，控制器资源较小，没有 <TechS3 /> 归档 |
| `charts/rc/examples/values-baremetal-kata.yaml` | 裸金属或家庭实验室（`kubeadm`，iSCSI 或 TopoLVM，<TechKata>Kata</TechKata> CLH 在 chart 之外管理）：home 和 <TechDocker /> 使用裸 `Block` <KubernetesPVC />，`docker.lazy: true`，`runtime.podLevelResources: true`，不设置 `lxcfsDir` |
| `charts/rc/examples/values-baremetal-full-stack.yaml` | 用一个 <TechHelm /> release 部署裸金属环境：在 `rc` 旁边安装 NFD、`kata-deploy`（`kata-clh-runtime-rs`）、带 `ClusterSPIFFEID` 和 SPIRE PodCertificateRequest 签发器的 `spire`，以及一个可选的 <KubernetesCSI>CSI 驱动</KubernetesCSI> |
| `charts/rc/examples/values-eks-production.yaml` | 托管云或使用 Karpenter 的 AWS EKS：Kata CLH 和 <TechGvisor />，`ext4-block` 和 `kopia` S3 归档，`PodCertificateRequest` SPIFFE mTLS |
| `charts/rc/examples/values-sysbox-dra-gpu.yaml` | `sysbox-runc` 无特权 Docker-in-Docker、<Kubernetes /> <KubernetesDRA />（`resource.k8s.io/v1`）GPU，以及一个 `RuntimeDefinition` 覆盖层 |

使用预设和你的覆盖值安装：

```sh
helm upgrade --install rc oci://ghcr.io/nekomeowww/rc/charts/rc \
  --namespace rc-system --create-namespace \
  -f charts/rc/examples/values-baremetal-kata.yaml \
  -f my-overrides.yaml
kubectl rollout status deployment/rc-controller-manager -n rc-system
```

请先克隆仓库或下载预设文件。如果使用 Kustomize 部署，见[安装](installation.md#install-with-kustomize)和 [`rc-manager-config` 参考](../../configuration/manager-config.md)。

## 下一步 {#next-steps}

- [安装](installation.md)：安装 chart 并运行冒烟测试。
- [运维](../operate/README.md)：各项能力的日常运维，包括存储卷、<RcStorageArchive>存储归档</RcStorageArchive>和<RcWorkspaceWarmPool>预热池</RcWorkspaceWarmPool>。
- [Helm values 参考](../../configuration/helm.md)：chart 的全部配置值。
