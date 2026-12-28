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

Kata Containers 在带独立 guest 内核的轻量 <TechKVM /> 微虚拟机中运行每个 <KubernetesPod />。`rc` 针对 Rust Cloud Hypervisor shim（`kata-clh-runtime-rs`）提供调优与参考配置，使容器逃逸仍受限于微虚拟机边界内。

<RuntimeHero logo="kata-containers" kind="微虚拟机" :badges="['GA（多租户）']" runtime="kata" runtime-class-label="RuntimeClass" runtime-class="`kata*`，例如 `kata-clh-runtime-rs`" :items="items" :labels="markLabels" />

## 何时选择它 {#when-to-choose-it}

- 需要 <TechDocker /> 或 `buildx` 的不可信 Agent。
- 需要完整 <TechLinux /> 内核兼容性、超出 <TechGvisor /> 覆盖范围的 <RcWorkspace />。
- 具备 `/dev/kvm` 的<KubernetesNode>节点</KubernetesNode>（裸金属或支持嵌套虚拟化的云主机）。

无 `/dev/kvm` 的节点请选用 [gVisor](gvisor.md)。

## 前提条件 {#prerequisites}

- 满足[支持矩阵](../support-matrix.md)的集群。
- 暴露 `/dev/kvm` 的节点（检查与打标方法见 [KVM](../features/kvm.md)）。
- 节点已安装带 `clh-runtime-rs` shim 的 Kata Containers，并创建以 `kata` 开头的 <KubernetesRuntimeClass />（两者均可由 chart 安装，见[安装并调优 `kata-deploy`](#install-and-tune-kata-deploy)）。
- 如需使用 `Block`（`virtio-blk`）home 卷与 <TechDocker /> 卷：支持裸 `Block` 的 <KubernetesCSI /> <KubernetesStorageClass />，例如 TopoLVM `topolvm-thin`、OpenEBS LVM 或 `democratic-csi` iSCSI（见[存储卷](../../operate/storage-volumes.md)）。
- 如需启用 <RcDatad /> mTLS：<KubernetesPod /> 证书（`PodCertificateRequest`），要求 <Kubernetes /> 1.37 或启用[支持矩阵](../support-matrix.md#kubernetes-and-cluster-requirements)所列特性门控。

## rc 应用的设置 {#what-rc-applies}

| 能力 | 预设值 | 生效行为 |
| --- | --- | --- |
| <TechDocker /> | `privileged` | `dockerd` sidecar 仅在 guest 虚拟机内拥有特权，不影响宿主机，无需不安全开关 |
| GPU | `vfio` | 通过 PCIe 直通进入微虚拟机；搭配 <KubernetesDRA /> 时设置 `driverType: VFIO` |
| <RcDatad /> 身份 | 仅 `PodCertificate` | 宿主机 SPIRE socket 无法穿过 `virtio-fs`；需配置 `dataPlane.podCertificateSigner` |
| CPU 和内存调整 | `rebuild` | 资源变更通过替换 <KubernetesPod /> 生效 |
| home 卷模式 | `Filesystem`、`Block` | `Block` <KubernetesPVC /> 以 `virtio-blk` 磁盘接入 guest |
| <TechLXCFS /> | 不支持 | guest 内核已提供独立的 `/proc` 与 `/sys`；不要为这些<KubernetesNode>节点</KubernetesNode>设置 `runtime.lxcfsDir` |

源码：[`pkg/k8s/runtimedef/defaults.go`](../../../../../../pkg/k8s/runtimedef/defaults.go)；字段定义见 [RuntimeDefinition 能力参考](../../../configuration/runtime-definitions.md#capabilities)。

**块设备：** `Block` 模式让 home I/O 绕过 `virtio-fs`（避免小文件密集负载的性能损耗）。`rc` 会注入一个仅限 guest 虚拟机内特权的 <RcKube /> sidecar，负责格式化、挂载并持有块设备。`Block` home 同时支持 `ext4-block` 归档，恢复耗时随已分配块数而非文件数增长（见[存储卷](../../operate/storage-volumes.md#choose-a-mode)）。

## 部署带惰性 Docker-in-Docker 的 Kata CLH {#deploy-kata-clh-with-lazy-docker-in-docker}

以下 <TechHelm /> 配置片段为 Kata 微虚拟机启用裸 `Block`（`virtio-blk`）卷、运行时容器与 `dockerd` sidecar 共享的 <KubernetesPod /> 级 cgroup 核算，以及惰性 `dockerd`（首次访问 Docker socket 时才启动，降低启动耗时与空闲内存）：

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

`docker.runtimeClass` 决定启用 <TechDocker /> 的 Workspace 所用运行时；同时开启 `defaults.workspace.docker.enabled: true` 后将默认生效。完整预设见 `charts/rc/examples/values-baremetal-kata.yaml`。

## 安装并调优 `kata-deploy` {#install-and-tune-kata-deploy}

当 <TechKVM /> <KubernetesNode>节点</KubernetesNode>尚未安装 Kata Containers 时，可一并启用内置子 chart 与 Node Feature Discovery（后者为 KVM 节点自动打上 `feature.node.kubernetes.io/kvm: "true"` 标签）：

```yaml
node-feature-discovery:
  enabled: true

kata-deploy:
  enabled: true
```

内置 `kata-deploy` 子 chart 仅在带 KVM 标签的节点安装 `clh-runtime-rs`，并自动写入调优后的 Cloud Hypervisor drop-in 配置。参数见 [`charts/rc/values.yaml`](../../../../../../charts/rc/values.yaml) 中的 `kata-deploy`，完整裸金属预设见 `charts/rc/examples/values-baremetal-full-stack.yaml`。

<details>
<summary>从上游 chart 安装 <code>kata-deploy</code></summary>

从 Kata Containers 官方 OCI <TechHelm>Helm chart</TechHelm> 安装 `kata-deploy` 并启用 Cloud Hypervisor `runtime-rs` shim：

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

通过 `kata-deploy` Helm values 或 KVM 节点上的 `/opt/kata/share/defaults/kata-containers/config.d/99-rc-tuning.toml` 应用面向 `rc` 调优的 Cloud Hypervisor drop-in 配置：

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

部署 Workspace 前先确认 <KubernetesRuntimeClass /> 已就绪：

```sh
kubectl get runtimeclass kata-clh-runtime-rs
```

## 按 `limits.memory` 规划 Kata 节点 {#size-kata-nodes-for-limits-memory}

> [!IMPORTANT]
> 必须按 `limits.memory`（而非 `requests.memory`）规划 Kata <TechKVM /> <KubernetesNode>节点</KubernetesNode>容量。在 `kata-clh-runtime-rs` 下，即便 `requests.memory` 更低，Cloud Hypervisor 仍按 <KubernetesPod /> 内存 `limits` 总和（含 `docker:28-dind` 等 sidecar）为 guest 虚拟机分配内存上限。

Kata 节点池应遵守以下四条容量规则：

1. **覆盖最大 Workspace `limits.memory`：** 切勿将 Kata <RcWorkspace /> 调度到可分配内存小于最大 Workspace 规格 `limits.memory` 总和（运行时容器 + `dockerd` sidecar + RuntimeClass overhead）的机型上。
2. **将 `overhead.podFixed.memory` 提高至 `1536Mi`：** 不要保留 `kata-deploy` 默认的 `130Mi`（`charts/rc/values.yaml` 已设为 `1536Mi`）。宿主机侧的 `virtiofsd`、`cloud-hypervisor`、`kata-shim`、KVM 页表以及 dentry/inode slab 与 guest `shmem` 共用 Pod cgroup；保持 `130Mi` 时，guest 页缓存写满会触发宿主机 cgroup OOM kill `cloud-hypervisor`（`SandboxChanged`，退出码 `255`）。
3. **保持内存回收开启：** 在 `kata-deploy` 中保留 `reclaim_guest_freed_memory = true`，确保 guest 释放的页面归还宿主机。
4. **按活跃内存核算超卖：** 提高节点内存超卖比前，先统计同节点并发微虚拟机的活跃内存总和。

## 为 Workspace 选择它 {#select-it-for-a-workspace}

在 <RcWorkspace /> 中显式设置 `spec.runtimeClassName`，或由 `docker.runtimeClass` 自动路由开启 <TechDocker /> 的 Workspace：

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

或使用 <Rcctl />：

```sh
rcctl -n agents workspace create builder --runtime-class kata-clh-runtime-rs --docker
```

对于 <RcWorkspaceWarmPool />，同样通过 `spec.runtimeClassName` 指定运行时，但仅在 Workspace `spec.resources` 与预热池模板一致时才可认领。

如需将 Kata <KubernetesPod /> 固定调度到 <TechKVM /> <KubernetesNode>节点</KubernetesNode>，添加带节点选择器的 <RcRuntimeDefinition />（见 [Kata 示例](../../../configuration/runtime-definitions.md#kata-kvm-nodes-block-storage-pinned-pods)）。

## 验证 {#verify}

```sh
rcctl -n agents workspace create smoke-kata --runtime-class kata-clh-runtime-rs --docker

# Guest kernel, virtio-blk device, and lazy Docker startup
rcctl -n agents exec smoke-kata -- sh -c 'uname -r && lsblk && docker info --format "{{.ServerVersion}}"'

# Runtime features lists docker=Privileged
rcctl -n agents workspace get smoke-kata

rcctl -n agents workspace delete smoke-kata
```

确认 `uname -r` 返回 guest 内核版本（与<KubernetesNode>节点</KubernetesNode>宿主机内核不同），且 `lsblk` 列出 `Block` 卷对应的 `virtio-blk` 磁盘。

## 限制 {#limitations}

- **内存配额：** 每台微虚拟机内存上限对应 <KubernetesPod /> 的 `limits.memory` 总和（见[按 `limits.memory` 规划 Kata 节点](#size-kata-nodes-for-limits-memory)）。
- **启动延迟：** 慢于 <TechGvisor />（[参考基线](../../operate/performance.md#reference-baselines)中 Kata 热恢复约 11 秒，gVisor 约 2 秒）。
- **`virtio-fs` 元数据开销：** `Filesystem` <KubernetesPVC /> 需经 `virtio-fs`，小文件密集负载开销较高，优先使用 `Block`。
- **SPIFFE 传输：** <RcDatad /> 仅支持 `PodCertificate` 模式，不支持 `csi` 模式。
- **VFIO GPU 与 Docker：** 使用 VFIO GPU 时，嵌套 <TechDocker /> 不会生成 CDI spec（见 [GPU](../features/gpu.md)）。
- **验证覆盖范围：** [支持矩阵](../support-matrix.md)评级为 GA（多租户），[性能](../../operate/performance.md)提供参考基线；仓库内暂无真实 Kata <KubernetesNode>节点</KubernetesNode>自动化 CI 测试，上线后请运行上方冒烟验证。

## 另请参阅 {#see-also}

- [选择运行时](README.md)
- [KVM](../features/kvm.md)
- [Docker（DinD）](../features/docker.md)
- [存储归档](../../operate/storage-archive.md)
- [隔离](../../operate/security/isolation.md#kata)
