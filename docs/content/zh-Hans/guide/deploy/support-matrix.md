<script setup>
import Mark from '../../../../.vitepress/components/shared/Mark.vue'
</script>

# 支持矩阵

本页帮助你确认 `rc` 支持哪些 <Kubernetes /> 版本、操作系统、隔离运行时和存储布局，以及其中哪些可以一起使用。

请在安装 `rc` 之前、添加运行时或<KubernetesNode>节点</KubernetesNode>类型之前，以及升级节点之前查看本页。其他页面提到的最低版本要求都以本页为准。

表格中使用以下词语：

| 词语 | 含义 |
| --- | --- |
| <Mark mark="yes">支持</Mark> | 已支持。 |
| <Mark mark="partial">部分支持</Mark> | 在满足某个条件时支持。脚注说明具体条件。 |
| <Mark mark="no">不支持</Mark> | 不支持。 |
| <Mark mark="no">暂不支持</Mark> | 该平台尚未支持。 |

## Kubernetes 与集群要求 {#kubernetes-and-cluster-requirements}

| 要求 | 适用范围 | 最低要求 |
| --- | --- | --- |
| `ImageVolume`（KEP-4639） | `rc` `v0.52.2` 及更高版本中，每个运行 <RcWorkspace /> 的 <TechLinux /> <KubernetesNode>节点</KubernetesNode> | <Kubernetes /> `1.35` 和 `containerd` `2.1`，或支持 `ImageVolume` 的 CRI-O |
| `PodCertificateRequest` | 启用 datad mTLS 的 <TechKata>Kata</TechKata> CLH Workspace | Kubernetes `1.37`，或开启了 `PodCertificateRequest`、`PodCertificates` 和 `ClusterTrustBundle` 特性门控的更早版本，并需要一个 SPIRE 签发器（`spiffe.io/spire`） |
| <KubernetesCSI>CSI 存储驱动</KubernetesCSI> | 所有 Workspace | 动态制备、`volumeBindingMode: Immediate`，以及 CSI <KubernetesPVC /> 克隆（`dataSource` 或 `VolumeSnapshot`）。不支持 `WaitForFirstConsumer`。 |
| <TechS3 /> 对象存储 | 仅在启用 `storageArchive` 时需要 | 任意兼容 S3 的存储，例如使用 IRSA 或 Pod Identity 的 AWS S3、MinIO、Cloudflare R2 或 Ceph RGW |

`rc` 通过 `ImageVolume` 把 `rc-kube`、`tini` 和 `env-tools` 以只读方式挂载进 <KubernetesPod />。没有 init 容器回退方案。在不支持 `ImageVolume` 的节点上，Pod 会停留在 `ContainerCreating`，kubelet 会报告不支持 `image` 卷来源，或<KubernetesImageVolume>镜像卷</KubernetesImageVolume>上不支持 `subPath` 的错误。在把 `rc` 升级到 `v0.52.2` 或更高版本之前，请先升级每个 Linux 节点上的 kubelet 和 `containerd`。

存储细节见 [StorageClass 要求](../operate/storage-volumes.md#storageclass-requirements)。网关配置见 [Sandbox Gateway](../operate/security/sandbox-gateway.md)。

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

各运行时隔离了什么，见[隔离](../operate/security/isolation.md)。各操作系统上的 <RcWorkspace /> 功能（终端、GUI、AUV、<RcWorktree /> 挂载）见[平台支持](../../../../../README.md#platform-support)。配置方法见[选择运行时](runtimes/README.md)、[macOS Workspace](targets/for-macos-cluster.md) 和 [Windows Workspace](targets/for-windows-11-cluster.md)。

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
> 一个集群可以同时运行 `Kata CLH`（`Block` + `ext4-block`）和 `gVisor`（`Filesystem` + `kopia`，并设置 `archiveRestoreMode: job`）。用 `rollouts.*` 规则按运行时路由各项设置。见[存储与 S3 归档](../operate/storage-archive.md)和[渐进式发布](../../configuration/rollouts.md)。

[^runc-dind]: 在 `runc` 上需要特权容器。对不可信的多租户工作负载不安全。
[^kata-dind]: 设置 `docker.lazy: true`，让 `dockerd` 在进程第一次使用 <TechDocker /> 时才启动。
[^gvisor-kopia]: 在 `gVisor` 上，请使用 `archiveRestoreMode: job` 并设置 `restoreParallel: 16`。在 <KubernetesPod /> 内执行的 Kopia 恢复运行在 <TechGvisor /> Sentry 中，速度慢 2 倍以上。
[^kata-pcr]: 需要配置：设置 `spiffe.mode: podCertificate`。宿主机的 `spire-agent.sock` 无法穿过 `virtio-fs`，因此 `Kata CLH` 需要 `PodCertificateRequest`，不能使用 `csi` 模式。
[^warmpool-dp]: 设置了 `spec.dataPlane.enabled: true` 的 <RcWorkspace /> 会冷创建，而不是认领预热 Pod，因为它的 SPIFFE ID 在认领之前无法存在。
[^warmpool-kata]: 当 Workspace 的 `spec.resources` 与池模板一致时，可以在 `Kata CLH` 上使用。上面关于 datad 的规则同样适用。
[^lxcfs]: `gVisor` 和 `Kata CLH` 自带按沙箱隔离的 `/proc` 和 `/sys`，所以不需要 LXCFS。`runtime.lxcfsDir` 只适用于 `runc` <KubernetesNode>节点</KubernetesNode>。不要为 `Kata CLH` 和 `gVisor` 节点设置它，否则 Pod 会因 `FailedMount` 失败。
[^kata-kopia]: 支持，但 `Kata CLH` 上的 `Filesystem` PVC 要经过 `virtio-fs`，在小文件密集的工作负载上会增加元数据开销。建议使用 `Block`（`virtio-blk`）搭配 `ext4-block`。
[^kata-block]: 需要裸 `Block` CSI 驱动（`topolvm-thin`、OpenEBS LVM 或 `democratic-csi` iSCSI），并在 <TechKata>Kata</TechKata> 的 drop-in 配置中设置 `block_device_cache_direct = true`。

## 后续步骤 {#next-steps}

- [安装](installation.md)：安装 `rc`。
- [部署指南](README.md)：选择一种组合。
- [镜像仓库与升级](../operate/registries-and-upgrades.md)：安全地升级 `rc`。
