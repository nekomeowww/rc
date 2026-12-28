<script setup>
import RuntimeHero from '../../../../../.vitepress/components/runtimes/RuntimeHero.vue'

// Each line names a row of the matrix on "Choose a Runtime"; its mark comes from
// `.vitepress/components/runtimes/capabilities.ts`, so this page and the matrix agree.
const items = [
  { id: 'untrusted', text: '可运行不受信任的代码：每个 Pod 一个 guest 内核' },
  { id: 'docker', text: 'Docker 在 guest 内运行（特权）' },
  { id: 'gpu', text: 'GPU 通过 VFIO 直通' },
  { id: 'block', text: '`Block` 卷以 `virtio-blk` 磁盘进入 guest' },
  { id: 'lxcfs', text: '不使用 LXCFS：guest 自带 `/proc` 视图' },
  { id: 'dataPlane', text: 'datad mTLS 只支持 `PodCertificate`' },
  { id: 'resize', text: '不能原地调整：修改资源会替换 Pod', mark: 'partial' },
  { id: 'noKvm', text: '节点需要 `/dev/kvm`', mark: 'partial' },
  { id: 'warmPool', text: '预热池，要求 `spec.resources` 与池模板一致' },
]

const markLabels = { yes: '支持：', no: '不支持：', partial: '有条件：', unknown: 'rc 未说明：' }
</script>

# Kata Containers

本页帮助你在使用 Cloud Hypervisor 的 Kata Containers（Kata CLH）上运行 <RcWorkspace />，并规划<KubernetesNode>节点</KubernetesNode>规格。

<RuntimeHero logo="kata-containers" kind="微虚拟机" :badges="['GA（多租户）']" runtime="kata" runtime-class-label="RuntimeClass" runtime-class="`kata*`，例如 `kata-clh-runtime-rs`" :items="items" :labels="markLabels" />

Kata 把每个 <KubernetesPod /> 放进一台带独立 guest 内核的轻量虚拟机中启动。rc 记录并调优的是 Rust 运行时的 Cloud Hypervisor shim：`kata-clh-runtime-rs`。逃出容器的进程仍然在虚拟机里。

## 何时选择它 {#when-to-choose-it}

- 需要 <TechDocker /> 或 `buildx` 的不可信 Agent。
- 需要完整 <TechLinux /> 内核兼容性的 <RcWorkspace />，<TechGvisor /> 无法提供这一点。
- 有 `/dev/kvm` 的<KubernetesNode>节点</KubernetesNode>：裸金属，或支持嵌套虚拟化的云实例。

在没有 `/dev/kvm` 的节点上，请选择 [gVisor](gvisor.md)。

## 前提条件 {#prerequisites}

- 一个满足[支持矩阵](../support-matrix.md)的集群。
- 有 `/dev/kvm` 的节点。检查和标记节点的方法见 [KVM](../features/kvm.md)。
- 这些节点上装有带 `clh-runtime-rs` shim 的 Kata Containers，并有一个名称以 `kata` 开头的 <KubernetesRuntimeClass />。chart 可以同时安装两者（见[安装并调优 `kata-deploy`](#install-and-tune-kata-deploy)）。
- 如果要使用 `Block`（`virtio-blk`）home 卷和 <TechDocker /> 卷：一个支持裸 `Block` 的 <KubernetesCSI /> <KubernetesStorageClass />，例如 TopoLVM `topolvm-thin`、OpenEBS LVM 或 `democratic-csi` iSCSI。见[存储卷](../../operate/storage-volumes.md)。
- 如果要使用 <RcDatad />：<KubernetesPod /> 证书（`PodCertificateRequest`），它需要 <Kubernetes /> 1.37 或[支持矩阵](../support-matrix.md#kubernetes-and-cluster-requirements)中列出的 feature gate。

## rc 应用的设置 {#what-rc-applies}

| 能力 | 预设值 | 含义 |
| --- | --- | --- |
| <TechDocker /> | `privileged` | `dockerd` sidecar 只在 guest 虚拟机内是特权的，在宿主机上不是。不需要不安全开关。 |
| GPU | `vfio` | 通过 PCIe 直通进入微虚拟机。使用 <KubernetesDRA /> 时设置 `driverType: VFIO`。 |
| datad 身份 | 仅 `PodCertificate` | 宿主机的 SPIRE socket 无法穿过 `virtio-fs` 进入虚拟机。请设置 `dataPlane.podCertificateSigner`。 |
| CPU 和内存调整 | `rebuild` | 资源变更会替换 <KubernetesPod />。 |
| home 卷模式 | `Filesystem`、`Block` | `Block` <KubernetesPVC /> 以 `virtio-blk` 磁盘进入 guest。 |
| <TechLXCFS /> | 不支持 | guest 内核已经提供自己的 `/proc` 和 `/sys`。不要为这些<KubernetesNode>节点</KubernetesNode>设置 `runtime.lxcfsDir`。 |

来源：[`pkg/k8s/runtimedef/defaults.go`](../../../../../../pkg/k8s/runtimedef/defaults.go)。每个字段的说明见 [RuntimeDefinition 参考](../../../configuration/runtime-definitions.md#capabilities)。

**块设备。** 使用 `Block` 时，home 中的文件不经过 `virtio-fs`，而 `virtio-fs` 处理大量小文件很慢。rc 会增加一个 `rc-kube` sidecar，负责格式化、挂载并持有该设备。它是特权的，但只在 guest 虚拟机内。`Block` home 还支持 `ext4-block` 归档，其恢复时间取决于已分配的块，而不是文件数量。见[存储卷](../../operate/storage-volumes.md#choose-a-mode)。

## 部署带惰性 Docker-in-Docker 的 Kata CLH {#deploy-kata-clh-with-lazy-docker-in-docker}

下面这段 <TechHelm /> values 为每个 <RcWorkspace /> 提供一台 Kata 微虚拟机，并带有以下设置：

- 裸 `Block`（`virtio-blk`）home 卷和 <TechDocker /> 卷；
- Pod 级资源核算，让运行时容器和 `dockerd` sidecar 共享同一个 <KubernetesPod /> cgroup 预算；
- 惰性 `dockerd`：`dockerd` 只在第一次访问 Docker socket 时启动，节省启动时间和空闲内存。

```yaml
managerConfig:
  config:
    runtime:
      # Accounts for the runtime container and the dockerd sidecar at the Pod cgroup boundary.
      podLevelResources: true
      # Do not set lxcfsDir: Kata microVMs already show a guest-scoped /proc and /sys.
    docker:
      runtimeClass: kata-clh-runtime-rs
      dindImage: docker:28-dind
      storageClass: topolvm-thin
      storageVolumeMode: block
      defaultStorage: 20Gi
      lazy: true
    defaults:
      workspace:
        runtimeClassName: kata-clh-runtime-rs
        storage:
          storageClassName: topolvm-thin
          volumeMode: Block
        docker:
          enabled: true
```

`docker.runtimeClass` 是使用 Docker 的 Workspace 所用的 RuntimeClass。当 `defaults.workspace.docker.enabled` 为 `true` 时，Workspace 默认使用 Docker，并在该 RuntimeClass 下运行。

`charts/rc/examples/values-baremetal-kata.yaml` 是包含这些设置的完整预设。

## 安装并调优 `kata-deploy` {#install-and-tune-kata-deploy}

当你的 <TechKVM /> <KubernetesNode>节点</KubernetesNode>还没有安装 Kata Containers 时使用本节。chart 可以替你安装它，同时安装 Node Feature Discovery，后者会给 KVM 节点打上 `feature.node.kubernetes.io/kvm: "true"` 标签：

```yaml
node-feature-discovery:
  enabled: true

kata-deploy:
  enabled: true
```

内置的 `kata-deploy` subchart 只安装 `clh-runtime-rs` shim，只装到带该标签的节点上，并设置自己的 Cloud Hypervisor drop-in 配置。见 [`charts/rc/values.yaml`](../../../../../../charts/rc/values.yaml) 中的 `kata-deploy`，完整的裸金属部署见 `charts/rc/examples/values-baremetal-full-stack.yaml`。

<details>
<summary>从上游 chart 安装 <code>kata-deploy</code></summary>

从 Kata Containers 官方 OCI <TechHelm>Helm chart</TechHelm> 安装 `kata-deploy`，并启用 Cloud Hypervisor runtime-rs shim：

```sh
helm upgrade --install kata-deploy \
  oci://ghcr.io/kata-containers/kata-deploy-charts/kata-deploy \
  --namespace kube-system \
  --set shims.clh-runtime-rs.enabled=true \
  --set shims.clh-runtime-rs.supportedArches="{amd64,arm64}" \
  --set shims.clh-runtime-rs.runtimeClass.overhead.memory=1536Mi \
  --set runtimeClasses.enabled=true \
  --set runtimeClasses.createDefault=false
```

应用一份为 `rc` <RcWorkspace /> 调优的 Cloud Hypervisor drop-in 配置。把它放进你的 `kata-deploy` Helm values，或者放到 KVM 节点上的 `/opt/kata/share/defaults/kata-containers/config.d/99-rc-tuning.toml`：

```toml
[hypervisor.clh]
# Return freed guest pages to the host, so memory freed after a build
# or while idle does not stay pinned inside the microVM.
reclaim_guest_freed_memory = true

# Do not reserve an extra idle vCPU per microVM; rely on Pod CPU limits.
overhead_vcpus = 0

# Bypass the host page cache for raw Block (virtio-blk) PVCs, so the host
# and the guest do not both cache the same pages.
block_device_cache_direct = true

# Tune virtio-fs submount propagation, worker threads, and file handles for
# shared mounts (hot Worktrees, ImageVolume, ConfigMaps, Secrets).
# Cap thread-pool-size at 8 to bound host-side virtiofsd memory inside the Pod cgroup.
virtio_fs_extra_args = ["--announce-submounts", "--thread-pool-size=8", "--inode-file-handles=prefer"]
```

</details>

部署前先检查 <KubernetesRuntimeClass />：

```sh
kubectl get runtimeclass kata-clh-runtime-rs
```

## 按 `limits.memory` 规划 Kata 节点 {#size-kata-nodes-for-limits-memory}

> [!IMPORTANT]
> 请按 `limits.memory` 而不是 `requests.memory` 规划 Kata <TechKVM /> <KubernetesNode>节点</KubernetesNode>。在 `kata-clh-runtime-rs` 下，即使 `requests.memory` 更低，Cloud Hypervisor 给 guest 虚拟机的内存最多也可达 <KubernetesPod /> 内存 `limits` 的总和，其中包括 `docker:28-dind` 等 sidecar。

在 Kata 节点池上遵循四条规则：

1. 如果某种实例类型的可分配内存小于最大 <RcWorkspace /> 规格的 `limits.memory` 总和（运行时容器、`dockerd` sidecar 和额外开销），不要把 Kata Workspace 调度到它上面。
2. 把 `kata-clh-runtime-rs` <KubernetesRuntimeClass /> 的 `overhead.podFixed.memory` 调到 `kata-deploy` 默认的 `130Mi` 以上。推荐 `1536Mi`，与 `charts/rc/values.yaml` 一致。宿主机侧的 `virtiofsd`、`cloud-hypervisor`、`kata-shim`、KVM 页表以及 dentry 和 inode slab 与 guest 的 `shmem` 共用 Pod 的 cgroup。只有 `130Mi` 时，guest 页缓存写满后，宿主机内存 cgroup 会 OOM kill `cloud-hypervisor`（`SandboxChanged`，退出码 `255`）。
3. 在 `kata-deploy` 中保持 `reclaim_guest_freed_memory = true`，让 guest 内释放的内存归还给宿主机。
4. 在提高内存超卖比之前，先把节点上所有微虚拟机的活跃内存加起来。

## 为 Workspace 选择它 {#select-it-for-a-workspace}

在 <RcWorkspace /> 上设置 <KubernetesRuntimeClass />，或者让 `docker.runtimeClass` 为开启 <TechDocker /> 的 Workspace 选择它：

```yaml
apiVersion: workspaces.rc.ayaka.io/v1alpha1
kind: Workspace
metadata:
  name: builder
  namespace: agents
spec:
  image: ghcr.io/nekomeowww/rc/runner:latest
  runtimeClassName: kata-clh-runtime-rs
  docker:
    enabled: true
  storage:
    size: 40Gi
    volumeMode: Block
```

或者使用 `rcctl`：

```sh
rcctl -n agents workspace create builder --runtime-class kata-clh-runtime-rs --docker
```

WorkspaceWarmPool 以同样的方式使用 `spec.runtimeClassName`。只有当 Workspace 的 `spec.resources` 与池模板一致时，它才能为 Kata Workspace 提供 Pod。

要让 Kata <KubernetesPod /> 留在 <TechKVM /> <KubernetesNode>节点</KubernetesNode>上，请添加一个带节点选择器的 <RcRuntimeDefinition />。见 [Kata 示例](../../../configuration/runtime-definitions.md#kata-kvm-nodes-block-storage-pinned-pods)。

## 验证 {#verify}

```sh
rcctl -n agents workspace create smoke-kata --runtime-class kata-clh-runtime-rs --docker

# Guest kernel, virtio-blk device, and lazy Docker startup
rcctl -n agents exec smoke-kata -- sh -c 'uname -r && lsblk && docker info --format "{{.ServerVersion}}"'

# Runtime features lists docker=Privileged
rcctl -n agents workspace get smoke-kata

rcctl -n agents workspace delete smoke-kata
```

`uname -r` 显示 guest 内核，它与<KubernetesNode>节点</KubernetesNode>的内核不同。`lsblk` 列出 `Block` 卷对应的 `virtio-blk` 磁盘。

## 限制 {#limitations}

- 每台微虚拟机占用的内存最多可达 <KubernetesPod /> 的 `limits.memory`。见[规划 Kata 节点](#size-kata-nodes-for-limits-memory)。
- 启动比 <TechGvisor /> 慢。在[参考基线](../../operate/performance.md#reference-baselines)中，Kata 的热恢复约 11 秒，gVisor 约 2 秒。
- `Filesystem` <KubernetesPVC /> 经过 `virtio-fs`，大量小文件会带来额外的元数据开销。建议使用 `Block`。
- datad 需要 Pod 证书。`csi` SPIFFE 模式不可用。
- 使用 VFIO GPU 时，<RcWorkspace /> 内的 <TechDocker /> 拿不到 CDI spec。见 [GPU](../features/gpu.md)。
- 依据：[支持矩阵](../support-matrix.md)把 Kata CLH 标为 GA（多租户），[性能](../../operate/performance.md)页有它的参考基线。仓库中没有在真实 Kata <KubernetesNode>节点</KubernetesNode>上运行的自动化测试；上面的验证步骤是手动冒烟测试。

## 另请参阅 {#see-also}

- [选择运行时](README.md)
- [KVM](../features/kvm.md)
- [Docker（DinD）](../features/docker.md)
- [存储归档](../../operate/storage-archive.md)
- [隔离](../../operate/security/isolation.md#kata)
