<script setup>
import Mark from '../../../../.vitepress/components/shared/Mark.vue'
</script>

# 支持矩阵

`rc` 的最低 <Kubernetes />、容器运行时与存储要求，以及操作系统、隔离运行时与归档方案的兼容关系。在安装 `rc`、新增运行时或<KubernetesNode>节点</KubernetesNode>池以及升级节点前，先核对本页要求。

| 状态 | 含义 |
| --- | --- |
| <Mark mark="yes">支持</Mark> | 已支持。 |
| <Mark mark="partial">部分支持</Mark> | 需满足特定条件（见对应脚注）。 |
| <Mark mark="no">不支持</Mark> | 不支持。 |
| <Mark mark="no">暂不支持</Mark> | 该平台尚未支持。 |

## Kubernetes 与集群要求 {#kubernetes-and-cluster-requirements}

| 要求 | 适用范围 | 最低要求 |
| --- | --- | --- |
| `ImageVolume`（KEP-4639） | `rc` `v0.52.2`+ 运行 <RcWorkspace /> 的所有 <TechLinux /> <KubernetesNode>节点</KubernetesNode> | <Kubernetes /> `1.35` 与 <TechContainerd /> `2.1`，或支持 `ImageVolume` 的 CRI-O |
| `PodCertificateRequest` | 启用 <RcDatad /> mTLS 的 <TechKata>Kata</TechKata> CLH Workspace | Kubernetes `1.37`，或启用 `PodCertificateRequest`、`PodCertificates` 与 `ClusterTrustBundle` 特性门控的更早版本，并配合 SPIRE 签发器（`spiffe.io/spire`） |
| <KubernetesCSI>CSI 存储驱动</KubernetesCSI> | 所有 Workspace | 支持动态制备、`volumeBindingMode: Immediate` 与 CSI <KubernetesPVC /> 克隆（`dataSource` 或 `VolumeSnapshot`）；不支持 `WaitForFirstConsumer` |
| <TechS3 /> 对象存储 | 仅在启用 `storageArchive` 时需要 | 任意兼容 S3 的对象存储（如搭配 IRSA 或 Pod Identity 的 AWS S3、MinIO、Cloudflare R2、Ceph RGW） |

`rc` 通过 <KubernetesImageVolume /> 将 <RcKube />、`tini` 与 `env-tools` 只读挂载进 <KubernetesPod />，没有 init 容器回退路径。在不支持 `ImageVolume` 的节点上，Pod 会停留在 `ContainerCreating`，kubelet 报错不支持 `image` 卷源或在镜像卷上使用 `subPath`。将 `rc` 升级至 `v0.52.2` 或更高版本前，先升级全部 Linux 节点的 kubelet 与 `containerd`。

相关文档：[StorageClass 要求](../operate/storage-volumes.md#storageclass-requirements)、[Sandbox Gateway](../operate/security/sandbox-gateway.md)。

## 操作系统与隔离运行时 {#operating-systems-and-isolation-runtimes}

| 能力 | Linux `runc` | Linux `gVisor` | Linux `Kata CLH` | macOS（`vz`） | Windows 11 |
| --- | :---: | :---: | :---: | :---: | :---: |
| **成熟度** | GA（开发用途） | GA（多租户） | GA（多租户） | Beta | 实验性 |
| **多租户隔离** | <Mark mark="no">不支持</Mark> | <Mark mark="yes">支持</Mark> | <Mark mark="yes">支持</Mark> | <Mark mark="partial">部分支持（单租户虚拟机）</Mark> | <Mark mark="no">不支持</Mark> |
| **<TechDocker>Docker-in-Docker</TechDocker>** | <Mark mark="partial">部分支持</Mark>[^runc-dind] | <Mark mark="no">不支持</Mark> | <Mark mark="yes">支持</Mark>[^kata-dind] | <Mark mark="no">不支持</Mark> | <Mark mark="no">不支持</Mark> |
| **`Block` 主目录 PVC** | <Mark mark="no">不支持</Mark> | <Mark mark="no">不支持</Mark> | <Mark mark="yes">支持（`virtio-blk`）</Mark> | <Mark mark="no">不支持</Mark> | <Mark mark="no">不支持</Mark> |
| **`ext4-block` 归档** | <Mark mark="no">不支持</Mark> | <Mark mark="no">不支持</Mark> | <Mark mark="yes">支持</Mark> | <Mark mark="no">不支持</Mark> | <Mark mark="no">不支持</Mark> |
| **`kopia` 归档** | <Mark mark="yes">支持</Mark> | <Mark mark="yes">支持</Mark>[^gvisor-kopia] | <Mark mark="yes">支持</Mark> | <Mark mark="no">不支持</Mark> | <Mark mark="no">不支持</Mark> |
| **datad mTLS** | <Mark mark="yes">支持（`csi` 或 `podCertificate`）</Mark> | <Mark mark="yes">支持（`csi` 或 `podCertificate`）</Mark> | <Mark mark="yes">支持，需要配置（`podCertificate`）</Mark>[^kata-pcr] | <Mark mark="no">暂不支持</Mark> | <Mark mark="no">暂不支持</Mark> |
| **`WorkspaceWarmPool`** | <Mark mark="yes">支持</Mark>[^warmpool-dp] | <Mark mark="yes">支持</Mark>[^warmpool-dp] | <Mark mark="partial">部分支持</Mark>[^warmpool-kata] | <Mark mark="no">暂不支持</Mark> | <Mark mark="no">暂不支持</Mark> |
| **<TechLXCFS /> 资源视图** | <Mark mark="yes">支持</Mark> | <Mark mark="partial">自带视图</Mark>[^lxcfs] | <Mark mark="partial">自带视图</Mark>[^lxcfs] | <Mark mark="no">不支持</Mark> | <Mark mark="no">不支持</Mark> |

相关文档：[隔离](../operate/security/isolation.md)（隔离边界）、[平台支持](../../../../../README.md#platform-support)（各操作系统上的 <RcWorkspace /> 终端、GUI、AUV 与 <RcWorktree /> 挂载支持）、[选择运行时](runtimes/README.md)、[macOS Workspace](targets/for-macos-cluster.md)、[Windows Workspace](targets/for-windows-11-cluster.md)。

## 存储与归档 {#storage-and-archival}

| 能力 | `Filesystem` + `kopia`（`pod` 恢复） | `Filesystem` + `kopia`（`job` 恢复） | `Block` + `ext4-block` |
| --- | :---: | :---: | :---: |
| **<KubernetesPVC /> `volumeMode`** | `Filesystem` | `Filesystem` | `Block` |
| **<TechLinux /> `runc`** | <Mark mark="yes">支持</Mark> | <Mark mark="yes">支持</Mark> | <Mark mark="no">不支持</Mark> |
| **Linux `gVisor`** | <Mark mark="partial">部分支持</Mark>[^gvisor-kopia] | <Mark mark="yes">支持（推荐）</Mark> | <Mark mark="no">不支持</Mark> |
| **Linux `Kata CLH`** | <Mark mark="partial">部分支持</Mark>[^kata-kopia] | <Mark mark="partial">部分支持</Mark>[^kata-kopia] | <Mark mark="yes">支持（推荐）</Mark>[^kata-block] |
| **需要裸 `Block` <KubernetesCSI>CSI 驱动</KubernetesCSI>** | 不需要 | 不需要 | 需要 |
| **恢复时间与文件数量无关** | <Mark mark="no">否</Mark> | <Mark mark="no">否</Mark> | <Mark mark="yes">是</Mark> |

> [!TIP]
> 同一集群可同时运行 `Kata CLH`（`Block` + `ext4-block`）与 `gVisor`（`Filesystem` + `kopia`，配合 `archiveRestoreMode: job`），通过 `rollouts.*` 规则按运行时路由配置。见[存储与 S3 归档](../operate/storage-archive.md)与[渐进式发布](../../configuration/rollouts.md)。

[^runc-dind]: `runc` 上需要特权容器，不适用于不可信多租户负载。
[^kata-dind]: 设置 `docker.lazy: true`，将 `dockerd` 启动延迟至首次调用 <TechDocker />。
[^gvisor-kopia]: 在 `gVisor` 上应配置 `archiveRestoreMode: job` 与 `restoreParallel: 16`。在 <KubernetesPod /> 内执行 Kopia 恢复会经过 <TechGvisor /> Sentry，耗时高出 2 倍以上。
[^kata-pcr]: 需配置 `spiffe.mode: podCertificate`。宿主机 `spire-agent.sock` 无法穿过 `virtio-fs`，因此 `Kata CLH` 仅支持 `PodCertificateRequest`，不能使用 `csi` 模式。
[^warmpool-dp]: 启用 `spec.dataPlane.enabled: true` 的 <RcWorkspace /> 会回退为冷创建而非认领预热 Pod，因为在认领前无法签发其 SPIFFE ID。
[^warmpool-kata]: 当 Workspace `spec.resources` 与预热池模板一致时支持 `Kata CLH`。上述 datad 限制同样适用。
[^lxcfs]: `gVisor` 与 `Kata CLH` 已提供沙箱范围的 `/proc` 与 `/sys`，无需 LXCFS。`runtime.lxcfsDir` 仅适用于 `runc` <KubernetesNode>节点</KubernetesNode>；在 `Kata CLH` 或 `gVisor` 节点上设置会导致 `FailedMount`。
[^kata-kopia]: 已支持，但 `Kata CLH` 上的 `Filesystem` PVC 需经过 `virtio-fs`，在小文件密集场景下元数据开销较高。优先选用 `Block`（`virtio-blk`）搭配 `ext4-block`。
[^kata-block]: 需要裸 `Block` CSI 驱动（`topolvm-thin`、OpenEBS LVM 或 `democratic-csi` iSCSI），并在 <TechKata>Kata</TechKata> drop-in 配置中启用 `block_device_cache_direct = true`。

## 后续步骤 {#next-steps}

- [安装](installation.md)：安装 `rc`。
- [部署指南](README.md)：选择部署组合。
- [镜像仓库与升级](../operate/registries-and-upgrades.md)：规划镜像同步与升级。
