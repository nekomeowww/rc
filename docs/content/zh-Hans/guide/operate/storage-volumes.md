# 存储卷：Filesystem 与 Block

rc 将所有持久卷创建为 <Kubernetes /> <KubernetesPVC>PersistentVolumeClaim</KubernetesPVC>（PVC），支持 `Filesystem` 与 `Block` 两种卷模式：

- **`Filesystem`**（<Kubernetes /> 默认模式）：kubelet 将就绪文件系统挂载至容器。在 <TechKata>Kata</TechKata> 等虚拟机运行时下，文件需经 `virtio-fs` 进入 guest。
- **`Block`**：容器直接挂载原始块设备，由 rc 在 <KubernetesPod /> 内格式化为 ext4 并挂载。在 Kata 下，设备作为 `virtio-blk` 磁盘接入，guest 内核原生运行 ext4。

## rc 创建哪些卷 {#which-volumes-rc-creates}

| 卷 | 归属 | 模式 | 模式决定方式 |
| --- | --- | --- | --- |
| <RcWorkspace /> home（`/home/agent`） | Workspace | `Filesystem` 或 `Block` | 见 [rc 如何选择 home 卷模式](#how-rc-picks-the-home-volume-mode)。 |
| <TechDocker /> 临时数据（`/var/lib/docker`） | Workspace | `Filesystem` 或 `Block` | `docker.storageVolumeMode`（`filesystem` 或 `block`），可通过 `rollouts.dockerStorageVolumeMode` 按运行时覆盖。仅在设置 `docker.storageClass` 时生效。 |
| Docker 持久数据（`spec.docker.volume`） | Workspace | `Filesystem` | 固定为 `Filesystem`（见下方警告）。 |
| Docker 数据（未配置 <KubernetesStorageClass />） | Workspace | 无 | 大小为 `docker.defaultStorage` 的内存型 `emptyDir`，计入 <KubernetesPod /> 内存配额。 |
| <RcWorkspaceEnvironment /> <RcEnvironmentRevision /> 卷 | WorkspaceEnvironment | `Filesystem` 或 `Block` | `rcctl env create --volume-mode`、`spec.storage.volumeMode` 或 `defaults.env.storage.volumeMode`。 |
| <RcPrefixEnvironment /> 的 Workspace 副本 | Workspace | 与源 Revision 一致 | <KubernetesCSIVolumeClone>CSI 卷克隆</KubernetesCSIVolumeClone>保留源卷模式。 |
| <RcRepository /> 镜像卷 | Repository | `Filesystem` | 固定为 `Filesystem`。 |
| <RcWorktree /> 检出卷 | Worktree | `Filesystem` | 固定为 `Filesystem`，克隆自 Repository <KubernetesPVC />。 |

::: warning 持久 Docker 卷忽略 `volumeMode`
`spec.docker.volume` 的类型 `PersistentStorageSpec` 虽然包含 `volumeMode` 字段，但控制器创建持久 Docker PVC 时未透传该字段（[`dockerpvcs.NewPersistent`](../../../../../internal/models/dockerpvcs/dockerpvcs.go)），因此始终为 `Filesystem`。如需 `Block` Docker 磁盘，请改用临时 Docker 卷（配置 `docker.storageClass` 与 `docker.storageVolumeMode: block`）。
:::

Docker 卷生命周期：

- **临时卷（`<workspace>-docker-ephemeral`）：** Workspace 挂起时删除。若开启存储归档，则在温挂起期间保留，归档完成后删除（[存储归档](storage-archive.md)）。
- **持久卷（`<workspace>-docker`）：** 跨挂起与重启保留，仅随 Workspace 删除。

## rc 如何选择 home 卷模式 {#how-rc-picks-the-home-volume-mode}

创建新的 home <KubernetesPVC /> 时，控制器按以下优先级求值（首个非空值生效）：

1. 目标 <RcWorkspace /> 的 `spec.storage.volumeMode`（`rcctl workspace create --volume-mode`）。
2. `rollouts.homeVolumeMode` 中首条匹配规则，否则取其 `default`。
3. `rc-manager-config` 的 `defaults.workspace.storage.volumeMode`。
4. `Filesystem`。

选定后还会执行两项校验：

- **既有来源不可变：** 已有 home PVC、从归档恢复的卷或从 <RcHomeEnvironment /> 克隆的卷均沿用原模式。若显式指定的 `spec.storage.volumeMode` 与之冲突，Workspace 将阻塞并报告 `IncompatibleRuntimeCapabilities`。
- **运行时能力校验：** 每个 <KubernetesRuntimeClass /> 通过 <RcRuntimeDefinition /> 声明支持的模式。来自默认值的非支持模式会自动回退；显式指定则会以 `IncompatibleRuntimeCapabilities` 阻塞。

内置预设（[`pkg/k8s/runtimedef/defaults.go`](../../../../../pkg/k8s/runtimedef/defaults.go)）：

| RuntimeClass 名称前缀 | 支持的模式 |
| --- | --- |
| `kata` | `Filesystem`、`Block` |
| `gvisor` 或 `runsc` | `Filesystem` |
| `sysbox` | `Filesystem` |
| 其他名称（如 `runc` 或未指定） | `Filesystem`、`Block` |

可通过 [RuntimeDefinition](../../configuration/runtime-definitions.md) 的 `capabilities.storage.volume.modes` 覆盖上述列表。PVC 创建后卷模式不可更改，`homeVolumeMode` 的渐进发布仅影响新建 home。

### `Block` 卷如何挂载 {#how-a-block-volume-is-mounted}

每个 `Block` PVC 都会在 <KubernetesPod /> 中注入一个运行 `rc-kube mount-block` 的原生 sidecar（[`container_mount_block.go`](../../../../../internal/k8s/podspec/container_mount_block.go)、[`pkg/blockdev`](../../../../../pkg/blockdev/)）：

```mermaid
sequenceDiagram
  participant K as kubelet
  participant S as mount-home sidecar（特权）
  participant R as rc-kube 容器
  K->>S: 挂接原始设备 /dev/rc-block-home
  S->>S: 若为空白则格式化为 ext4
  S->>S: 若设备更大则扩展 ext4
  S->>S: 把 ext4 挂载到内存型桥接目录下
  S-->>K: 写入就绪文件（启动探针通过）
  K->>R: 启动，并挂载桥接目录（HostToContainer）
  Note over S,R: sidecar 一直持有挂载直到 Pod 停止
```

- **生命周期：** sidecar 负责格式化空白设备、在 PVC 扩容后扩展 ext4 文件系统，并保持挂载直至 Pod 终止。
- **挂载传播：** 文件系统通过配置了 `Bidirectional` 挂载传播的内存型 `emptyDir` 暴露给同 Pod 其他容器（在 <TechKata>Kata</TechKata> 下位于 guest tmpfs，支持挂载传播）。
- **Docker 卷一致：** `Block` Docker 卷采用相同机制，对应 sidecar 为 `mount-docker-data`。

::: warning 挂载 sidecar 需要特权
格式化与挂载原始块设备需要 root 及 `privileged: true`。在 Kata 下该权限仅限于 microVM 内部；在 `runc` 下 sidecar 为宿主机特权容器，仅应在可信集群中将 `Block` 与 `runc` 搭配使用（[隔离](security/isolation.md#block-volume-sidecar)）。
:::

## StorageClass 要求 {#storageclass-requirements}

| 要求 | 适用场景 | 说明 |
| --- | --- | --- |
| <KubernetesCSI>CSI 驱动</KubernetesCSI> | 所有卷 | rc 将所有卷创建为 <KubernetesPVC />。 |
| <KubernetesCSIVolumeClone />（`dataSource` 类型为 `PersistentVolumeClaim`） | <RcWorktree />、<RcWorkspaceEnvironment /> 与 <RcPrefixEnvironment /> 副本 | 若默认 <KubernetesStorageClass /> 非 CSI 驱动供应，`rcctl env create` 会拒绝执行。 |
| 支持 `volumeMode: Block` | `Block` home、环境与 <TechDocker /> 磁盘 | 常见实现：TopoLVM `topolvm-thin`、OpenEBS LVM、`democratic-csi` iSCSI、Ceph RBD。 |
| `allowVolumeExpansion: true` | 在线扩容 home | 调大 `spec.storage.size` 可在线扩容 PVC，不支持缩容。 |
| `VolumeSnapshotClass` | `volume-snapshot` 归档格式 | 见[存储归档](storage-archive.md)。 |

**绑定模式**（适用于 <RcWorkspace /> home）：

- **`Immediate`：** <KubernetesPVC /> 先完成绑定，随后调度 <KubernetesPod />。
- **`WaitForFirstConsumer`：** Workspace Pod 调度时触发 home PVC 绑定。
- **节点本地 `WaitForFirstConsumer`**（`topolvm.io`、`rancher.io/local-path`、`local.csi.openebs.io`、`openebs.io/local`）：克隆卷必须落在源 PVC 所在<KubernetesNode>节点</KubernetesNode>。rc 会将 Workspace Pod 固定到被克隆<RcWorkspaceEnvironment>环境</RcWorkspaceEnvironment>所在的节点；若两个克隆源位于不同节点，Workspace 将阻塞并报告 `EnvironmentNodeConflict`。

源码：[`pkg/k8s/volumeclaim/binding.go`](../../../../../pkg/k8s/volumeclaim/binding.go)、[`storage_home.go`](../../../../../internal/controllers/workspaces/workspace/storage_home.go)。

::: tip Kind 环境
Kind 自带的 `standard`（`local-path`）<KubernetesStorageClass /> 不支持卷克隆。本地开发可运行 `make setup-kind` 安装 `csi-driver-host-path` 并创建 `csi-hostpath-sc`（[用 Kind 在本地试用](../deploy/installation.md#try-locally-with-kind)）。
:::

## 选择模式 {#choose-a-mode}

| | `Filesystem` | `Block` |
| --- | --- | --- |
| 运行时 | 全部 | <TechKata>Kata</TechKata>、`runc`（内置预设） |
| Kata 下的 I/O 路径 | 经由 `virtio-fs`，大量小文件开销高 | `virtio-blk` 磁盘配原生 ext4，无 `virtio-fs` 元数据开销 |
| 大量小文件（`node_modules`、`.git`、Cargo） | Kata 下较慢 | 快 |
| 额外 <KubernetesPod /> 容器 | 无 | 每卷一个特权 `mount-block` sidecar |
| 归档格式 | `kopia`、`volume-snapshot` | `ext4-block`、`kopia`、`volume-snapshot` |
| 归档与恢复耗时随什么增长 | 文件数与字节数（`kopia`） | 已分配块数（`ext4-block`） |
| <RcWorkspaceWarmPool>预热池</RcWorkspaceWarmPool> | 支持 | 支持 |

按运行时选型建议：

- **<TechGvisor /> / <TechSysbox />：** 选用 `Filesystem`（不支持 `Block`）。
- **<TechKata>Kata</TechKata>：** home 与 <TechDocker /> 均选用 `Block`，避开 `virtio-fs` 并启用 `ext4-block` 归档（`values-baremetal-kata.yaml` 预设即采用此配置）。
- **<TechRunc />：** 默认选用 `Filesystem`；仅在需要 `ext4-block` 归档且信任集群运行特权 sidecar 时改用 `Block`。

## 配置模式 {#configure-the-mode}

在混合运行时集群中，通过 `rollouts` 按运行时分发卷模式：

```yaml
managerConfig:
  config:
    rollouts:
      homeVolumeMode:
        default: Filesystem
        rules:
          - name: block-kata
            matchRuntimeClasses: ["kata-*"]
            value: Block
      dockerStorageVolumeMode:
        default: filesystem
        rules:
          - name: block-kata
            matchRuntimeClasses: ["kata-*"]
            value: block
    docker:
      storageClass: topolvm-thin
```

为单个 <RcWorkspace /> 或<RcWorkspaceEnvironment>环境</RcWorkspaceEnvironment>指定模式：

```sh
rcctl -n development workspace create dev \
  --runtime-class kata-clh-runtime-rs \
  --storage-class topolvm-thin \
  --volume-mode Block
```

```sh
rcctl -n development env create dev --storage-class topolvm-thin --volume-mode Block
```

注意大小写区分：home 与环境配置使用 `Filesystem` / `Block`，`docker.storageVolumeMode` 使用 `filesystem` / `block`。

## 验证 {#verify}

```sh
kubectl -n development get workspace dev -o jsonpath='{.status.homeVolumeClaimName}{"\n"}'
kubectl -n development get pvc -o custom-columns=NAME:.metadata.name,MODE:.spec.volumeMode,CLASS:.spec.storageClassName,STATUS:.status.phase
rcctl -n development exec dev -- df -hT /home/agent
```

使用 `Block` home 时，`df -hT` 在 `/home/agent` 下显示 `ext4`，且 <KubernetesPod /> 包含 `restartPolicy: Always` 的 `mount-home` init 容器（原生 sidecar）。

## 故障排查 {#troubleshooting}

| 现象 | 可能原因 | 解决方法 |
| --- | --- | --- |
| `IncompatibleRuntimeCapabilities`：`Requested volumeMode=... conflicts with home PVC volumeMode=...` | 既有、恢复或克隆来源的 home 采用另一种卷模式。 | 移除 `spec.storage.volumeMode`，或新建 <RcWorkspace />。 |
| `IncompatibleRuntimeCapabilities`：`RuntimeClass ... does not support volumeMode=Block` | 在 <TechGvisor /> 或 <TechSysbox /> 上显式请求了 `Block`。 | 改用 `Filesystem`，或切换至支持 `Block` 的运行时。 |
| `EnvironmentNodeConflict` | 两个被克隆的<RcWorkspaceEnvironment>环境</RcWorkspaceEnvironment>位于不同<KubernetesNode>节点</KubernetesNode>的节点本地存储上。 | 在目标节点重建其中一个环境，或改用网络存储。 |
| home <KubernetesPVC /> 持续 `Pending` | <KubernetesStorageClass /> 无法供应卷，或在 `Immediate` 模式下无法克隆。 | 查看 `kubectl describe pvc` 与 <KubernetesCSI>CSI 驱动</KubernetesCSI>日志，并运行 `rcctl doctor`。 |
| <KubernetesPod /> 卡在 `mount-home` 启动探针 | 块设备格式化或挂载失败（例如设备上已有其他文件系统）。 | 检查 sidecar 日志：`kubectl logs POD -c mount-home`。 |
| <TechDocker /> 耗尽 Pod 内存 | 未设置 `docker.storageClass`，`/var/lib/docker` 回退为内存型 `emptyDir`。 | 配置 `docker.storageClass` 或 `spec.docker.volume`。 |

## 下一步 {#next-steps}

- [存储归档](storage-archive.md)：将闲置 home 卷释放至 <TechS3 /> 或 <KubernetesCSI /> 快照。
- [选择运行时](../deploy/runtimes/README.md)：对比 <TechKata>Kata</TechKata>、<TechGvisor />、<TechSysbox /> 与 `runc`。
- [渐进式发布](../../configuration/rollouts.md)：按运行时或比例灰度切换卷模式。
