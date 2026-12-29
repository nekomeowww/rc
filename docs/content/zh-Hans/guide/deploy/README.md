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
      { label: 'datad mTLS', value: '仅 `podCertificate`（Kubernetes 1.37 及以上）' },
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
    unsafeDocker: '在 `runc` 上使用 Docker 会在宿主机内核运行特权 sidecar，需要开启 `docker.allowUnsafeDefaultRuntime: true`，仅适用于本地 Kind 等可信单租户集群。',
    kataPodCertificate: 'Kata CLH 仅支持 `podCertificate` SPIFFE 模式，需要 Kubernetes 1.37 及以上版本，或启用 `PodCertificateRequest` 与 `ClusterTrustBundle` 特性门控。',
  },
  reading: {
    installation: { title: '安装', link: 'installation.md', description: '安装 chart 并运行冒烟测试' },
    supportMatrix: { title: '支持矩阵', link: 'support-matrix.md', description: '检查 Kubernetes、containerd 和 CSI 要求' },
    runtimes: { title: '选择运行时', link: 'runtimes/README.md', description: '比较、安装运行时并规划节点规格' },
    isolation: { title: '隔离', link: '../operate/security/isolation.md', description: '各运行时的隔离边界' },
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

`rc` 部署由五项独立决策组合进一份 <TechHelm /> values 文件：隔离运行时、home 存储布局、可选的 <TechS3 /> 归档、客户端接入路径以及可选的<RcWorkspaceWarmPool>预热池</RcWorkspaceWarmPool>。在[安装](installation.md)前或向运行中的集群启用新能力前，先明确这些选型。

## 规划你的部署 {#plan-your-deployment}

选择角色与工作负载需求，生成推荐运行时、<TechHelm /> 预设与后续阅读清单。向导与[常见组合](#common-combinations)及下文五个问题共用同一套数据。

<DeployWizard
  :labels="wizard.labels"
  :roles="wizard.roles"
  :needs="wizard.needs"
  :combinations="combinations"
  :reading="wizard.reading"
  :notes="wizard.notes"
/>

## 开始之前 {#before-you-start}

- **集群基线：** 确认集群满足[支持矩阵](support-matrix.md)中的 <Kubernetes />、<TechContainerd /> 与 <KubernetesCSI /> 版本要求及功能兼容性约束。
- **节点与存储盘点：** 确认<KubernetesNode>节点</KubernetesNode>可用的 <KubernetesRuntimeClass />（`kubectl get runtimeclass`），以及支持 `volumeMode: Block` 的 <KubernetesStorageClass />。

::: tip 相关指南
- **运行时与集群能力：** [选择运行时](runtimes/README.md)、[GPU](features/gpu.md)、[Docker（DinD）](features/docker.md)、[LXCFS](features/lxcfs.md)、[Worktree 热挂载](features/hot-mounts.md)、[设备与运行时](targets/devices.md)。
- **日常运维：** [运维](../operate/README.md)、[存储卷](../operate/storage-volumes.md)、[存储归档](../operate/storage-archive.md)、[预热池](../operate/warm-pools.md)、[镜像仓库与升级](../operate/registries-and-upgrades.md)。
:::

## 常见组合 {#common-combinations}

选择最贴近目标的组合卡片，再对照下方五个问题核对细节。

<CombinationGrid runtime-label="运行时" preset-label="起点" :combinations="combinations" />

若仅通过 <Rcctl /> 访问，可忽略 <RcDatad /> mTLS 一行。所有预设文件位于 `charts/rc/examples/`。

## 回答五个问题 {#answer-five-questions}

### 1. Workspace 会运行不可信代码或 Docker-in-Docker 吗？ {#_1-will-workspaces-run-untrusted-code-or-docker-in-docker}

| 场景 | 选择 | 参考 |
| --- | --- | --- |
| 可信仓库、本地 Kind 或单用户集群 | 默认 <TechRunc /> 与 `charts/rc/examples/values-kind.yaml` | [runc](runtimes/runc.md) |
| 不需要 Docker 的不可信 AI Agent | <TechGvisor /> 搭配 `Filesystem` <KubernetesPVC />；提供系统调用级隔离，[参考基线](../operate/performance.md)中热恢复约 2–3 秒 | [gVisor](runtimes/gvisor.md) |
| 需要 <TechDocker /> 或 `buildx` 的不可信 AI Agent | <TechKata>Kata CLH</TechKata>（`kata-clh-runtime-rs`）搭配裸 `Block` PVC（`virtio-blk`）与 `docker.lazy: true` | [Kata Containers](runtimes/kata.md)、[Docker（DinD）](features/docker.md)、`charts/rc/examples/values-baremetal-kata.yaml` |
| 同时需要轻量沙箱与 Docker 沙箱 | `gVisor` 与 `Kata CLH` 并存，按运行时路由存储和归档配置 | [渐进式发布](../../configuration/rollouts.md)、`charts/rc/examples/values-eks-production.yaml` |

各运行时的隔离边界见[隔离](../operate/security/isolation.md)。

> [!TIP]
> 仅在宿主机安装了 <TechLXCFS /> 的 `runc` <KubernetesNode>节点</KubernetesNode>上设置 `runtime.lxcfsDir`。详见 [LXCFS](features/lxcfs.md)。

### 2. 空闲的 Workspace 应该把存储释放到 S3 吗？ {#_2-should-idle-workspaces-release-their-storage-into-s3}

挂起的 <RcWorkspace /> 都会停止其 <KubernetesPod />。归档在此基础上将 home <KubernetesPVC /> 复制到 <TechS3 /> 或 <KubernetesCSI /> <KubernetesVolumeSnapshot /> 后删除原 PVC；Workspace 通过 `spec.storage.archive.enabled: true` 按需启用。

| 需求 | 选择 | 参考 |
| --- | --- | --- |
| PVC 保留在集群存储上 | 不设置 `storageArchive`；空闲 Workspace 仍会停止 Pod，PVC 保持绑定 | |
| 归档 `Filesystem` PVC（`runc` 或 `gVisor`） | `kopia` 归档；`gVisor` 节点须同时设置 `archiveRestoreMode: job` | [存储归档](../operate/storage-archive.md) |
| 归档裸 `Block` PVC（`Kata CLH`） | `ext4-block`（`partclone.ext4` + `zstd`），提供快速块级快照与恢复 | [存储归档](../operate/storage-archive.md) |
| 支持 CSI 快照的云上块存储 | `volume-snapshot`（无需 S3 传输 <KubernetesJob />） | [存储归档](../operate/storage-archive.md) |

### 3. 人和 Agent 如何连接到 Workspace？ {#_3-how-will-people-and-agents-connect-to-workspaces}

| 接入方式 | 选择 | 参考 |
| --- | --- | --- |
| 仅通过 <Rcctl />（<Kubernetes /> API） | 无需网关 | [命令行界面](../cli/README.md) |
| 通过 <TechSSH />，或 <TechE2B /> / <TechOpenSandbox /> SDK | <RcSandboxGateway>rc-data-plane-gateway</RcSandboxGateway>（`dataPlaneGateway.enabled: true`）配合 SPIFFE mTLS；使用 SSH 时还需配置 `dataPlaneGateway.sshListen` 或 `unifiedTlsListen` | [Sandbox Gateway](../operate/security/sandbox-gateway.md)、[协议与 SDK](../connect/README.md)、[datad 前提条件](../connect/data-plane.md)、[SSH](../connect/ssh.md) |

SPIFFE mTLS 支持两种身份投递方式：

- **`runc` 与 `gVisor`：** 同时支持 `spiffe.mode: csi` 与 `spiffe.mode: podCertificate`。
- **`Kata CLH`：** 仅支持 `podCertificate`（`PodCertificateRequest`），因为 `virtio-fs` 无法将宿主机 Unix 套接字透传进虚拟机。所需 Kubernetes 版本见[支持矩阵](support-matrix.md#kubernetes-and-cluster-requirements)。

### 4. 需要在一秒内得到全新的 Workspace 吗？ {#_4-do-you-need-fresh-workspaces-in-under-one-second}

| 启动要求 | 选择 | 参考 |
| --- | --- | --- |
| 2–12 秒冷启动可接受 | 无需预热池 | 参考基线见[性能](../operate/performance.md) |
| 共享<KubernetesNamespace>命名空间</KubernetesNamespace>内需要亚秒级全新沙箱 | <RcWorkspaceWarmPool />——支持 `Filesystem` 与 `Block` PVC，仅加速全新创建；启用 <RcDatad /> 的 Workspace 会回退为冷创建 | [预热池](../operate/warm-pools.md) |

### 5. 是否使用私有镜像仓库，或 macOS、Windows 节点？ {#_5-do-you-use-a-private-registry-or-macos-or-windows-nodes}

各平台与运行时总览见[设备与运行时](targets/devices.md)。

| 需求 | 选择 | 参考 |
| --- | --- | --- |
| 私有或离线镜像仓库（如 ECR、Harbor） | 同步所有发布镜像与辅助镜像（含 <RcKube /> 与 `block-archive`）；可按需配置 `docker.registryMirror` 供 Docker-in-Docker 拉取 | [镜像仓库与升级](../operate/registries-and-upgrades.md) |
| <TechMacOS /> Workspace（`spec.os: darwin`） | `macos-vz-kubelet` 节点 | [macOS（Virtual Kubelet）](targets/for-macos-cluster.md) |
| <TechWindows /> Workspace（`spec.os: windows`） | Windows 容器节点，或提供完整桌面的 Hyper-V 主机 | [Windows 11](targets/for-windows-11-cluster.md)、[Windows（Virtual Kubelet）](targets/for-windows-hyperv-cluster.md)、[Windows 11 节点配置](targets/for-windows-11-worker.md) |

## 从 Helm 预设开始 {#start-from-a-helm-preset}

由于 <TechHelm /> 按从左到右顺序合并 `-f` 参数，建议以最接近的预设为基底，将集群覆盖项独立保存在第二个文件中。

| 预设 | 适用环境 |
| --- | --- |
| `charts/rc/examples/values-kind.yaml` | 本地 Kind 或单节点开发集群：`csi-hostpath-sc`、低控制器资源配额、无 <TechS3 /> 归档 |
| `charts/rc/examples/values-baremetal-kata.yaml` | 裸金属或实验室集群（`kubeadm`、iSCSI 或 TopoLVM、<TechKata>Kata</TechKata> CLH 在 chart 外管理）：home 与 <TechDocker /> 使用裸 `Block` <KubernetesPVC />，`docker.lazy: true`，`runtime.podLevelResources: true`，不设置 `lxcfsDir` |
| `charts/rc/examples/values-baremetal-full-stack.yaml` | 单 release 裸金属全栈：随 `rc` 一并安装 NFD、`kata-deploy`（`kata-clh-runtime-rs`）、带 `ClusterSPIFFEID` 与 SPIRE `PodCertificateRequest` 签发器的 `spire`，以及可选 <KubernetesCSI>CSI 驱动</KubernetesCSI> |
| `charts/rc/examples/values-eks-production.yaml` | 托管云或搭配 Karpenter 的 AWS EKS：Kata CLH 与 <TechGvisor /> 并存，`ext4-block` 与 `kopia` S3 归档，`PodCertificateRequest` SPIFFE mTLS |
| `charts/rc/examples/values-sysbox-dra-gpu.yaml` | <TechSysbox>`sysbox-runc`</TechSysbox> 无特权 Docker-in-Docker、<Kubernetes /> <KubernetesDRA />（`resource.k8s.io/v1`）GPU 及 <RcRuntimeDefinition /> 覆盖配置 |

先克隆仓库或下载预设文件，再携带覆盖文件执行安装：

```sh
helm upgrade --install rc oci://ghcr.io/nekomeowww/rc/charts/rc \
  --namespace rc-system --create-namespace \
  -f charts/rc/examples/values-baremetal-kata.yaml \
  -f my-overrides.yaml
kubectl rollout status deployment/rc-controller-manager -n rc-system
```

使用 Kustomize 部署见[安装](installation.md#install-with-kustomize)与 [`rc-manager-config` 参考](../../configuration/manager-config.md)。

## 下一步 {#next-steps}

- [安装](installation.md)：安装 chart 并运行冒烟测试。
- [运维](../operate/README.md)：存储卷、<RcStorageArchive>存储归档</RcStorageArchive>与<RcWorkspaceWarmPool>预热池</RcWorkspaceWarmPool>的日常运维。
- [Helm values 参考](../../configuration/helm.md)：完整 chart 配置项说明。
