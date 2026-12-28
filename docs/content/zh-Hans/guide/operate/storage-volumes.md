# 存储卷：Filesystem 与 Block

本页说明 rc 会创建哪些卷、它如何在 `Filesystem` 和 `Block` 两种卷模式之间选择，以及你的 <KubernetesStorageClass /> 必须支持什么。

Kubernetes <KubernetesPVC>PersistentVolumeClaim</KubernetesPVC>（PVC）有一个卷模式：

- **`Filesystem`**（<Kubernetes /> 默认值）：kubelet 把一个现成的文件系统挂载到容器中。在 <TechKata>Kata</TechKata> 这类虚拟机运行时下，文件系统通过 `virtio-fs` 到达 guest。
- **`Block`**：容器拿到一个原始块设备，必须自己在上面建立文件系统。rc 把它格式化为 ext4 并在 <KubernetesPod /> 内挂载。在 Kata 下，设备以 `virtio-blk` 磁盘的形式到达 guest，guest 内核原生运行 ext4。

## rc 创建哪些卷 {#which-volumes-rc-creates}

| 卷 | 所有者 | 模式 | 如何选择模式 |
| --- | --- | --- | --- |
| <RcWorkspace /> home（`/home/agent`） | Workspace | `Filesystem` 或 `Block` | 见 [rc 如何选择 home 卷模式](#how-rc-picks-the-home-volume-mode)。 |
| <TechDocker /> 数据，临时（`/var/lib/docker`） | Workspace | `Filesystem` 或 `Block` | `docker.storageVolumeMode`（`filesystem` 或 `block`），可用 `rollouts.dockerStorageVolumeMode` 按运行时设置。仅在设置了 `docker.storageClass` 时使用。 |
| Docker 数据，持久（`spec.docker.volume`） | Workspace | `Filesystem` | 目前总是 `Filesystem`。见下方说明。 |
| Docker 数据，无 <KubernetesStorageClass /> | Workspace | 无 | 大小为 `docker.defaultStorage` 的内存型 `emptyDir`。它计入 <KubernetesPod /> 的内存。 |
| <RcWorkspaceEnvironment /> <RcEnvironmentRevision>Revision</RcEnvironmentRevision>（修订版本）卷 | WorkspaceEnvironment | `Filesystem` 或 `Block` | `rcctl env create --volume-mode`、`spec.storage.volumeMode` 或 `defaults.env.storage.volumeMode`。 |
| <RcPrefixEnvironment>Prefix 环境</RcPrefixEnvironment>在 Workspace 中的副本 | Workspace | 与源 Revision 相同 | <KubernetesCSIVolumeClone>CSI 克隆</KubernetesCSIVolumeClone>保留源的模式。 |
| <RcRepository /> 镜像 | Repository | `Filesystem` | 总是 `Filesystem`。 |
| <RcWorktree /> 检出 | Worktree | `Filesystem` | 总是 `Filesystem`，从 Repository <KubernetesPVC /> 克隆。 |

::: warning 持久 Docker 卷忽略 `volumeMode`
`spec.docker.volume` 的类型是 `PersistentStorageSpec`，它有 `volumeMode` 字段，但控制器创建持久 Docker PVC 时不使用它
（[`dockerpvcs.NewPersistent`](../../../../../internal/models/dockerpvcs/dockerpvcs.go)），
所以它总是 `Filesystem`。需要 `Block` Docker 磁盘时，使用临时 Docker 卷（`docker.storageClass` 配合 `docker.storageVolumeMode: block`）。
:::

Docker 卷的生命周期：

- 临时 Docker PVC（`<workspace>-docker-ephemeral`）在 Workspace 挂起时删除。当 Workspace 开启了存储归档时，它在 Workspace 温挂起期间保留，归档完成后删除。见[存储归档](storage-archive.md)。
- 持久 Docker PVC（`<workspace>-docker`）在挂起和重启之间保留，随 Workspace 一起删除。

## rc 如何选择 home 卷模式 {#how-rc-picks-the-home-volume-mode}

控制器按以下顺序决定新 home <KubernetesPVC /> 的模式，第一个已设置的值生效：

1. Workspace 上的 `spec.storage.volumeMode`（`rcctl workspace create
   --volume-mode`）。
2. `rollouts.homeVolumeMode` 中匹配的规则，然后是它的 `default`。
3. `rc-manager-config` 中的 `defaults.workspace.storage.volumeMode`。
4. `Filesystem`。

然后进行两项检查：

- **已有的来源优先。** 当 home 已经存在、从归档恢复或从 <RcHomeEnvironment>Home 环境</RcHomeEnvironment>克隆时，它保留来源的模式。与之不一致的显式 `spec.storage.volumeMode` 会阻塞 <RcWorkspace />，原因为 `IncompatibleRuntimeCapabilities`。
- **运行时必须支持该模式。** 每个 <KubernetesRuntimeClass /> 都有一个支持的模式列表（它的 <RcRuntimeDefinition />）。当模式来自默认值而运行时不支持时，rc 回退到一个受支持的模式。当你显式要求该模式时，Workspace 被阻塞，原因为 `IncompatibleRuntimeCapabilities`。

各运行时内置的卷支持，来自
[`pkg/k8s/runtimedef/defaults.go`](../../../../../pkg/k8s/runtimedef/defaults.go)：

| RuntimeClass 名称前缀 | 支持的模式 |
| --- | --- |
| `kata` | `Filesystem`、`Block` |
| `gvisor` 或 `runsc` | `Filesystem` |
| `sysbox` | `Filesystem` |
| 其他任何名称（例如 `runc`，或无 RuntimeClass） | `Filesystem`、`Block` |

[RuntimeDefinition](../../configuration/runtime-definitions.md) 可以为某个 RuntimeClass 修改这个列表（`capabilities.storage.volume.modes`）。

PVC 创建后卷模式不能更改。`homeVolumeMode` 的 rollout 只影响新的 home。

### `Block` 卷如何挂载 {#how-a-block-volume-is-mounted}

对每个 `Block` PVC，<KubernetesPod /> 会得到一个运行 `rc-kube mount-block` 的原生 sidecar 容器
（[`container_mount_block.go`](../../../../../internal/k8s/podspec/container_mount_block.go)、
[`pkg/blockdev`](../../../../../pkg/blockdev/)）：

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

- sidecar 格式化空白设备，在 PVC 扩容后扩展文件系统，挂载它，并保持挂载直到 Pod 停止。
- 挂载通过一个使用 `Bidirectional` 挂载传播的内存型 `emptyDir` 到达其他容器。在 <TechKata>Kata</TechKata> 下，内存型卷位于 guest 的 tmpfs 中，挂载传播在那里可以工作。
- Docker 使用同样的方式，配有自己的 sidecar `mount-docker-data`。

::: warning 挂载 sidecar 是特权容器
格式化和挂载块设备需要 root 和 `privileged: true`。在 Kata 下，这个特权留在 microVM 内。在 `runc` 下，该 sidecar 是宿主机上的特权容器。只在可信集群上将 `Block` 与 `runc` 搭配使用。见[隔离](security/isolation.md#block-volume-sidecar)。
:::

## StorageClass 要求 {#storageclass-requirements}

| 要求 | 用于 | 说明 |
| --- | --- | --- |
| <KubernetesCSI>CSI 驱动</KubernetesCSI> | 所有场景 | rc 把每个卷都创建为 <KubernetesPVC />。 |
| <KubernetesCSIVolumeClone>CSI 卷克隆</KubernetesCSIVolumeClone>（kind 为 `PersistentVolumeClaim` 的 `dataSource`） | <RcWorktree />、<RcWorkspaceEnvironment /> 和 <RcPrefixEnvironment>Prefix 环境</RcPrefixEnvironment>副本 | 当默认 <KubernetesStorageClass /> 不由任何 CSI 驱动供应时，`rcctl env create` 会拒绝。 |
| 支持 `volumeMode: Block` | `Block` home、环境和 <TechDocker /> 磁盘 | 示例：TopoLVM `topolvm-thin`、OpenEBS LVM、`democratic-csi` iSCSI、Ceph RBD。 |
| `allowVolumeExpansion: true` | 创建后扩大 home | 更大的 `spec.storage.size` 会在线扩容 PVC。大小不能缩小。 |
| VolumeSnapshotClass | `volume-snapshot` 归档格式 | 见[存储归档](storage-archive.md)。 |

**绑定模式。** 两种绑定模式都适用于 <RcWorkspace /> home：

- 使用 `volumeBindingMode: Immediate` 时，<KubernetesPVC /> 先绑定，<KubernetesPod /> 随后。
- 使用 `WaitForFirstConsumer` 时，home PVC 在 Workspace Pod 调度时绑定。
- 使用<KubernetesNode>节点</KubernetesNode>本地的 `WaitForFirstConsumer` 类（供应者为 `topolvm.io`、`rancher.io/local-path`、`local.csi.openebs.io` 或 `openebs.io/local`）时，克隆必须落在其源 PVC 所在的节点上。rc 把 Workspace Pod 固定到它所克隆的<RcWorkspaceEnvironment>环境</RcWorkspaceEnvironment>所在的节点。两个克隆来源的环境位于不同节点时，Workspace 被阻塞，原因为 `EnvironmentNodeConflict`。

来源：[`pkg/k8s/volumeclaim/binding.go`](../../../../../pkg/k8s/volumeclaim/binding.go)、
[`storage_home.go`](../../../../../internal/controllers/workspaces/workspace/storage_home.go)。

::: tip Kind
Kind 的 `standard`（`local-path`）<KubernetesStorageClass /> 不能克隆卷。本地开发时，`make setup-kind` 会安装 `csi-driver-host-path` 并创建 `csi-hostpath-sc`。见[用 Kind 在本地试用](../deploy/installation.md#try-locally-with-kind)。
:::

## 选择模式 {#choose-a-mode}

| | `Filesystem` | `Block` |
| --- | --- | --- |
| 运行时 | 全部 | <TechKata>Kata</TechKata>、`runc`（内置预设） |
| 在 Kata 下 | 文件经过 `virtio-fs`，大量小文件时较慢 | 使用原生 ext4 的 `virtio-blk` 磁盘，没有 `virtio-fs` 的元数据开销 |
| 大量小文件（`node_modules`、`.git`、Cargo） | 在 Kata 下较慢 | 快 |
| 额外的 <KubernetesPod /> 组件 | 无 | 每个卷一个特权 `mount-block` sidecar |
| 归档格式 | `kopia`、`volume-snapshot` | `ext4-block`、`kopia`、`volume-snapshot` |
| 归档和恢复时间随什么增长 | 文件数和字节数（`kopia`） | 已分配的块（`ext4-block`） |
| <RcWorkspaceWarmPool>预热池</RcWorkspaceWarmPool> | 支持 | 支持 |

按运行时选择：

- **<TechGvisor /> 或 <TechSysbox />：** `Filesystem`。这些运行时不支持 `Block`。
- **<TechKata>Kata</TechKata>：** home 和 <TechDocker /> 都用 `Block`。它避开 `virtio-fs`，并启用 `ext4-block` 归档。`values-baremetal-kata.yaml` 预设就是这样配置的。
- **`runc`：** `Filesystem`，除非你需要 `ext4-block` 归档，并且信任集群运行特权 sidecar。

## 配置模式 {#configure-the-mode}

按运行时配置，适用于混合多种运行时的集群：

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

为单个 <RcWorkspace /> 配置：

```sh
rcctl -n development workspace create dev \
  --runtime-class kata-clh-runtime-rs \
  --storage-class topolvm-thin \
  --volume-mode Block
```

为单个<RcWorkspaceEnvironment>环境</RcWorkspaceEnvironment>配置：

```sh
rcctl -n development env create dev --storage-class topolvm-thin --volume-mode Block
```

注意拼写不同：home 和环境的模式是 `Filesystem` 和 `Block`，而 `docker.storageVolumeMode` 取值为 `filesystem` 和 `block`。

## 验证 {#verify}

```sh
kubectl -n development get workspace dev -o jsonpath='{.status.homeVolumeClaimName}{"\n"}'
kubectl -n development get pvc -o custom-columns=NAME:.metadata.name,MODE:.spec.volumeMode,CLASS:.spec.storageClassName,STATUS:.status.phase
rcctl -n development exec dev -- df -hT /home/agent
```

对于 `Block` home，`df -hT` 在 `/home/agent` 上显示 `ext4`，并且 <KubernetesPod /> 有一个 `restartPolicy: Always` 的 `mount-home` init 容器（原生 sidecar）。

## 故障排查 {#troubleshooting}

| 现象 | 可能原因 | 解决方法 |
| --- | --- | --- |
| `IncompatibleRuntimeCapabilities`：`Requested volumeMode=... conflicts with home PVC volumeMode=...` | home 已存在、已恢复或以另一种模式克隆。 | 去掉 `spec.storage.volumeMode`，或创建新的 <RcWorkspace />。 |
| `IncompatibleRuntimeCapabilities`：`RuntimeClass ... does not support volumeMode=Block` | 你在 <TechGvisor /> 或 <TechSysbox /> 上要求了 `Block`。 | 使用 `Filesystem`，或支持 `Block` 的运行时。 |
| `EnvironmentNodeConflict` | 两个被克隆的<RcWorkspaceEnvironment>环境</RcWorkspaceEnvironment>位于不同<KubernetesNode>节点</KubernetesNode>的节点本地存储上。 | 在另一个节点上重建其中一个环境，或使用网络存储。 |
| home <KubernetesPVC /> 一直处于 `Pending` | <KubernetesStorageClass /> 无法供应，或（使用 `Immediate` 时）无法克隆。 | 检查 `kubectl describe pvc` 和 <KubernetesCSI>CSI 驱动</KubernetesCSI>日志。运行 `rcctl doctor`。 |
| <KubernetesPod /> 卡在 `mount-home` 启动探针 | 设备无法格式化或挂载，例如它上面已有其他文件系统。 | 查看 sidecar 日志：`kubectl logs POD -c mount-home`。 |
| <TechDocker /> 占满 Pod 的内存 | 没有 `docker.storageClass`，所以 `/var/lib/docker` 是内存型 `emptyDir`。 | 设置 `docker.storageClass` 或 `spec.docker.volume`。 |

## 下一步 {#next-steps}

- [存储归档](storage-archive.md)：把闲置的 home 卷释放到 <TechS3 /> 或 <KubernetesCSI /> 快照。
- [选择运行时](../deploy/runtimes/README.md)：<TechKata>Kata</TechKata>、<TechGvisor />、<TechSysbox /> 和 `runc`。
- [渐进式发布](../../configuration/rollouts.md)：按运行时或百分比发布模式变更。
