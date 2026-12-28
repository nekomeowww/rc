# 存储归档

本页说明 rc 如何归档已挂起 <RcWorkspace /> 的 home 卷、如何在下次启动时恢复它，以及如何配置归档。

Workspace 挂起时，它的 <KubernetesPod /> 停止，但 home <KubernetesPVC /> 仍然保持绑定。这会占用存储；在节点本地存储（例如 NVMe 上的 TopoLVM）上，还会让 PVC 绑定在某一个<KubernetesNode>节点</KubernetesNode>上。存储归档更进一步：经过一段宽限期后，rc 把 home 卷复制到 <TechS3 /> 或 <KubernetesCSI /> <KubernetesVolumeSnapshot />，删除 PVC，并在 Workspace 再次启动时恢复它。

归档是可选的，并且只支持 <TechLinux />。

## 前提条件 {#prerequisites}

这些命令都是只读的。它们假定 <TechHelm /> release 名为 `rc`、安装在命名空间 `rc-system` 中。按你打算使用的格式检查对应的项。

<Prerequisites>
<Prerequisite title="rc 已安装" command="kubectl -n rc-system get deploy rc-controller-manager" />
<Prerequisite title="用于 Workspace 主目录的 StorageClass" command="kubectl get storageclass">

它满足 [StorageClass 要求](storage-volumes.md#storageclass-requirements)。

</Prerequisite>
<Prerequisite title="S3 格式：能访问的存储桶" command="aws s3 ls s3://<bucket>/">

用于 `kopia` 和 `ext4-block`。一个兼容 <TechS3 /> 的存储桶，以及一个 IAM 角色或静态凭据；使用 AWS S3 以外的存储时，加上 `--endpoint-url`。见[密钥与 IAM](#secrets-and-iam)。

</Prerequisite>
<Prerequisite title="S3 格式：manager 拿到了归档密钥" command="kubectl -n rc-system get deploy rc-controller-manager -o yaml | grep RC_ARCHIVE_">

`RC_ARCHIVE_REPO_PASSWORD_SECRET` 通过 `extraEnv` 或 `extraEnvFrom` 从 <KubernetesSecret /> 注入。`kopia` 需要它，`ext4-block` 不需要。

</Prerequisite>
<Prerequisite title="volume-snapshot：快照 CRD 和 VolumeSnapshotClass" command="kubectl get crd volumesnapshots.snapshot.storage.k8s.io volumesnapshotcontents.snapshot.storage.k8s.io volumesnapshotclasses.snapshot.storage.k8s.io
kubectl get volumesnapshotclass">

CSI 快照控制器也必须在运行，并且该类要与你的 <KubernetesCSI>CSI 驱动</KubernetesCSI>匹配。

</Prerequisite>
</Prerequisites>

## 归档如何工作 {#how-archiving-works}

### 生命周期 {#the-lifecycle}

```mermaid
flowchart TD
  A["Active<br/>Pod 运行中，home PVC 已绑定"] -- "挂起：<br/>空闲超时、maxRunDuration<br/>或 rcctl workspace stop" --> W["WarmSuspended<br/>Pod 已删除，PVC 保留"]
  W -- "在 afterSuspended 之前启动" --> A
  W -- "afterSuspended 已过" --> R["Archiving<br/>推送 Job 或 VolumeSnapshot"]
  R -- "归档期间启动：<br/>取消归档" --> A
  R -- "归档已验证" --> D["Archived<br/>home PVC 已删除"]
  D -- "启动" --> S["Restoring<br/>从归档重建 PVC"]
  S --> A
```

Workspace 上的 `status.storageArchive.state` 显示当前状态：`Active`、`WarmSuspended`、`Archiving`、`Archived` 或 `Restoring`。`status.storageArchive.snapshotID` 指向最近一次已验证的归档，`lastError` 记录最近一次失败。

逐步说明：

1. **挂起。** <RcWorkspace /> 因任何原因挂起：`spec.idleTimeout`、`spec.maxRunDuration` 或 `rcctl workspace stop`。它的 <KubernetesPod /> 被删除，home <KubernetesPVC /> 保留。
2. **温挂起。** 对于 <TechS3 /> 格式，rc 先在 home PVC 所在<KubernetesNode>节点</KubernetesNode>上启动一个很小的占位 Pod（镜像为 `storageArchive.holdImage`，默认 `registry.k8s.io/pause`），带有注解 `karpenter.sh/do-not-disrupt: "true"`。它防止自动扩缩器在 PVC 仍在时移除该节点。在这段时间内唤醒很快：PVC 仍然绑定着。`volume-snapshot` 格式不需要占位 Pod，因为它面向网络挂接的卷。
3. **归档。** 当 `afterSuspended` 已过（默认 `1h`），rc 归档 home 卷：
   - `kopia`：一个 <KubernetesJob /> 向 S3 创建增量 Kopia 快照。
   - `ext4-block`：一个 Job 把原始设备上已分配的 ext4 块用 zstd 压缩后流式写入 S3。
   - `volume-snapshot`：rc 为 home PVC 创建一个 <KubernetesCSI /> `VolumeSnapshot`。
4. **释放。** rc 在 status 中记录归档后，删除 home PVC（带 UID 前置条件，所以绝不会删除替代的 PVC）、临时 <TechDocker /> PVC、占位 Pod 和归档 Job。此时节点可以缩容。
5. **恢复。** 下次启动时，rc 在 Workspace Pod 运行前重建 home PVC。见[恢复](#restore)。

任何时刻的启动都会先取消占位 Pod 或正在运行的归档 Job，所以 Workspace 绝不会基于写了一半的归档运行。

来源：[`internal/objects/workspaces/workspace/archive.go`](../../../../../internal/objects/workspaces/workspace/archive.go)、
[`internal/objects/workspaces/archive/`](../../../../../internal/objects/workspaces/archive/)。

### 归档哪些内容 {#what-is-archived}

| 卷 | 是否归档 | 归档时发生什么 |
| --- | --- | --- |
| home 卷（`/home/agent`） | 是 | 复制到归档，然后删除 PVC。 |
| 临时 Docker 卷（`<workspace>-docker-ephemeral`） | 否 | 删除。其中的镜像和容器会丢失。 |
| 持久 Docker 卷（`spec.docker.volume`） | 否 | 原样保留。 |
| <RcWorktree /> 挂载、<RcPrefixEnvironment>Prefix 环境</RcPrefixEnvironment>副本 | 否 | 原样保留。 |

`kopia` 格式会跳过可以重建的缓存：包含 `CACHEDIR.TAG` 的目录，以及 `.cache`、`.npm/_cacache`、`.pnpm-store`、`.cargo/registry/cache` 和 `__pycache__`
（[`kopia_push.sh`](../../../../../internal/objects/workspaces/archive/scripts/kopia_push.sh)）。
`ext4-block` 和 `volume-snapshot` 复制整个卷。

### 归档格式 {#the-archive-formats}

| | `kopia` | `ext4-block` | `volume-snapshot` |
| --- | --- | --- | --- |
| 存储内容 | 文件级增量快照 | 用 zstd 压缩的已分配 ext4 块 | CSI `VolumeSnapshot` 对象（例如 EBS 快照） |
| 存放位置 | S3 | S3 | 你的 CSI 驱动的快照存储 |
| home 卷模式 | `Filesystem` 或 `Block` | 仅 `Block`。`Filesystem` home 会回退到 `kopia`。 | 两者皆可。恢复时保留源模式。 |
| 归档工作 | 一个 Job 运行 `kopia snapshot create` | 一个 Job 运行 `e2fsck`，然后把 `partclone.ext4` 通过管道传给 `zstd` 和 `aws s3 cp` | 由 CSI 驱动创建快照 |
| 恢复 | `restore-home` init 容器（`restoreMode: pod`）或 Job（`restoreMode: job`） | 总是 Job | 以快照为 `dataSource` 创建新 PVC。没有 Job。 |
| 恢复时间随什么增长 | 文件数和字节数 | 已分配的块 | 取决于驱动（有些是懒加载） |
| 加密 | Kopia 使用从 `RC_ARCHIVE_REPO_PASSWORD_SECRET` 派生的每 Workspace 密码加密 | rc 不加密。使用存储桶加密（SSE-S3 或 KMS）。 | 由你的存储后端提供 |
| 每个 Workspace 保留 | 最近 5 个快照 | 最近 5 个对象 | `keepLatest`（默认 `2`，范围 `1` 到 `10`） |
| 最适合 | 使用 `Filesystem` home 的 `runc` 和 <TechGvisor /> | 使用 `Block` home 的 <TechKata>Kata</TechKata>；大量小文件 | 具备网络块存储和快照的云环境 |

来源：[`kopia_push.sh`](../../../../../internal/objects/workspaces/archive/scripts/kopia_push.sh)、
[`block_push.sh`](../../../../../internal/objects/workspaces/archive/scripts/block_push.sh)、
[`config.go`](../../../../../internal/objects/workspaces/archive/config.go)。

### 恢复 {#restore}

启动时发生什么，取决于 `status.storageArchive.snapshotID` 中快照的格式：

| 快照 | 恢复 |
| --- | --- |
| `volume-snapshot` | rc 以该 <KubernetesVolumeSnapshot /> 为 `dataSource` 创建 home PVC。设置 `restoreStorageClassName` 时，恢复的 PVC 使用该 <KubernetesStorageClass />。如果供应失败（`ProvisioningFailed`）且设置了 `fallbackStorageClassName`，rc 用该类重试。 |
| `kopia`，`restoreMode: pod` | Workspace Pod 获得一个 `restore-home` init 容器，在运行时启动前把快照恢复到新 PVC 中。 |
| `kopia`，`restoreMode: job` | 先由一个单独的 `runc` Job 恢复到新 PVC，然后 Workspace Pod 启动。 |
| `ext4-block` | 一个 Job 把块写回新的 `Block` PVC。`ext4-block` 快照不能恢复到 `Filesystem` PVC 上。 |

S3 恢复使用存放在每 Workspace <KubernetesSecret /> 中的短期凭据。rc 在恢复期间刷新它们，并在 Workspace Ready 后删除。失败的恢复会以退避方式重试（原因 `RestoreFailed`）。

### 保留与清理 {#retention-and-cleanup}

- 每次归档都会取代上一次成为当前归档。较旧的归档会按[归档格式](#the-archive-formats)表中“每个 Workspace 保留”一行的数量清理。
- 删除 Workspace 会删除它的归档 Pod 和 Job、它的 VolumeSnapshot、它的凭据 Secret，以及在开启归档时它的整个 S3 前缀。
- Workspace 的 S3 前缀默认为 `<clusterName>/<namespace>/<workspace>`。`spec.storage.archive.prefix` 可以覆盖它。

## 开启归档 {#turn-archiving-on}

归档需要两样东西：manager 知道归档到哪里（`rc-manager-config` 中的 `storageArchive`），以及 <RcWorkspace /> 主动选择加入。

::: warning 每个 Workspace 都必须选择加入
只有 `storageArchive` 部分不会归档任何东西。只有设置了 `spec.storage.archive.enabled: true` 的 Workspace 才会被归档
（[`archive.Enabled`](../../../../../internal/objects/workspaces/archive/config.go)）。
`rcctl workspace create` 没有对应的标志，所以请在清单中设置，或使用 `kubectl patch`。格式解析为 `volume-snapshot` 的 Workspace 同样需要 `enabled: true`。
:::

### 1. 配置 manager {#_1-configure-the-manager}

使用 `kopia`（默认格式）的 S3：

```yaml
# Helm values. Never put secrets inside managerConfig.config.
serviceAccount:
  annotations:
    eks.amazonaws.com/role-arn: arn:aws:iam::123456789012:role/rc-controller-manager

extraEnv:
  - name: RC_ARCHIVE_REPO_PASSWORD_SECRET
    valueFrom:
      secretKeyRef:
        name: rc-archive-secret
        key: repo-password-secret

managerConfig:
  config:
    storageArchive:
      clusterName: my-cluster
      bucket: my-workspace-archives
      region: us-east-1
      accessRoleARN: arn:aws:iam::123456789012:role/rc-archive-access
      afterSuspended: 24h
      format: kopia
      restoreMode: pod
```

改用 CSI <KubernetesVolumeSnapshot />：

```yaml
managerConfig:
  config:
    storageArchive:
      afterSuspended: 1h
      format: volume-snapshot
      volumeSnapshot:
        snapshotClassName: ebs-snapshots   # empty uses the cluster default class
        keepLatest: 2
        # restoreStorageClassName: gp3-restore
        # fallbackStorageClassName: gp3
```

所有字段见
[`storageArchive` 参考](../../reference/manager-config.md#storagearchive)。

### 2. 让 Workspace 选择加入 {#_2-opt-in-a-workspace}

```yaml
apiVersion: workspaces.rc.ayaka.io/v1alpha1
kind: Workspace
metadata:
  name: dev
  namespace: development
spec:
  idleTimeout: 2h
  storage:
    size: 50Gi
    archive:
      enabled: true
      afterSuspended: 30m        # optional, overrides the manager default
```

或者对已有的 Workspace：

```sh
kubectl -n development patch workspace dev --type merge \
  -p '{"spec":{"storage":{"archive":{"enabled":true}}}}'
```

`spec.storage.archive` 下的每 Workspace 覆盖项：

| 字段 | 含义 |
| --- | --- |
| `enabled` | 为该 Workspace 开启归档。 |
| `afterSuspended` | 归档前的宽限期。`0s` 表示挂起后立即归档。 |
| `prefix` | S3 键前缀。默认 `<clusterName>/<namespace>/<workspace>`。 |
| `s3.bucket`、`s3.region` | 使用其他存储桶或区域。设置 `s3` 还会在集群格式为 `volume-snapshot` 时让该 Workspace 继续使用 <TechS3 />。 |
| `volumeSnapshot` | 为该 Workspace 使用 CSI VolumeSnapshot，可选 `snapshotClassName`、`keepLatest`、`restoreStorageClassName` 和 `fallbackStorageClassName`。 |
| `image`、`imagePullPolicy`、`imagePullSecrets` | 该 Workspace 归档和恢复容器使用的 Kopia 镜像。 |
| `env`、`resources`、`restoreParallel` | Kopia 容器的调优参数。`restoreParallel` 范围为 `1` 到 `64`。 |

### 3. 按运行时路由格式和恢复模式 {#_3-route-the-format-and-restore-mode-per-runtime}

在混合多种运行时的集群中，用 [rollout](../../configuration/rollouts.md) 按运行时选择格式。本例为 <TechKata>Kata</TechKata> `Block` home 使用 `ext4-block`，并让 <TechGvisor /> 的 Kopia 恢复在原生 <KubernetesJob /> 中运行：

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
      archiveFormat:
        default: kopia
        rules:
          - name: block-kata
            matchRuntimeClasses: ["kata-*"]
            value: ext4-block
      archiveRestoreMode:
        default: pod
        rules:
          - name: gvisor-runc-restore
            matchRuntimeClasses: ["gvisor"]
            value: job
```

`rollouts.archiveAfterSuspended`、`rollouts.archiveRestoreParallel` 和 `rollouts.archiveKopiaImage` 以同样的方式路由其他归档设置。

<details>
<summary>大型 Kopia 恢复的调优 values</summary>

把这些字段加到第 1 步的 `storageArchive` 配置段中。上面示例中的 rollouts 已经把 Kata 路由到 `ext4-block`，并把 gVisor 的恢复放到 Job 中。

```yaml
managerConfig:
  config:
    storageArchive:
      sessionDuration: 1h
      restoreParallel: 16
      blockArchiveImage: ghcr.io/nekomeowww/rc/block-archive:<version>
      holdImage: registry.k8s.io/pause:3.10
      kopia:
        image: kopia/kopia:0.22.3
        contentCacheMB: 64
        metadataCacheMB: 256
        tmpfsSize: 1Gi
        resources:
          requests:
            cpu: 250m
            memory: 512Mi
          limits:
            cpu: "2"
            memory: 2Gi
```

</details>

### 为什么这样设置 {#why-these-settings}

| 设置 | 原因 |
| --- | --- |
| `gvisor` 使用 `archiveRestoreMode: job` | 使用 `restoreMode: pod` 时，Kopia 恢复作为 init 容器在 gVisor <KubernetesPod /> 内运行，gVisor Sentry 会拦截每个小文件的系统调用。`job` 在 gVisor Pod 启动前，在单独的原生 `runc` Job 中运行恢复。 |
| `restoreParallel: 16` | 在高带宽<KubernetesNode>节点</KubernetesNode>上，Kopia 恢复期间并行拉取更多 S3 对象。默认值为 `8`。 |
| `contentCacheMB: 64`、`metadataCacheMB: 256`、`tmpfsSize: 1Gi`、`kopia.resources.limits.memory: 2Gi` | 有上限的缓存和 tmpfs 防止大型恢复耗尽内存或占满节点 tmpfs。 |
| `afterSuspended: 24h` | 最近挂起的 Workspace 留在本地 NVMe 上，工作日内可以快速唤醒。空闲的 Workspace 在夜间归档，让 Karpenter 或其他自动扩缩器可以移除节点。 |

## 密钥与 IAM {#secrets-and-iam}

::: danger 绝不要把密钥写进 rc-manager-config
通过 <TechHelm /> values 的 `extraEnv` 或 `extraEnvFrom`，从 Kubernetes <KubernetesSecret /> 注入 `RC_ARCHIVE_REPO_PASSWORD_SECRET` 和任何静态 <TechS3 /> 凭据。
:::

1. **`RC_ARCHIVE_REPO_PASSWORD_SECRET`**：一个高熵主密钥。rc 从它派生每个 <RcWorkspace /> 的 Kopia 仓库密码。`kopia` 需要它；`ext4-block` 没有它也能工作。把它存放在 Secret 中（例如 `rc-system` 中的 `rc-archive-secret`）。
2. **IAM 角色**（`serviceAccount.annotations` 和 `storageArchive.accessRoleARN`）：
   - 控制器的 IAM 角色（IRSA 或 EKS Pod Identity）必须被允许对 `storageArchive.accessRoleARN` 调用 `sts:AssumeRole`。rc 传入一个限定到每个 Workspace S3 前缀的内联会话策略，所以每个归档或恢复 <KubernetesJob /> 只能访问它自己的前缀。
   - 控制器还需要 `s3:ListBucket` 和 `s3:DeleteObject`，以便在删除 Workspace 时删除其前缀。
   - 对于 AWS 以外的 S3 兼容存储（MinIO、R2、Ceph RGW），设置 `storageArchive.endpoint`，并在 `RC_ARCHIVE_STATIC_ACCESS_KEY_ID` 和 `RC_ARCHIVE_STATIC_SECRET_ACCESS_KEY` 中提供静态凭据。`disableTLS: true` 只用于本地开发。
3. **S3 存储桶**：开启服务端加密（SSE-S3 或 KMS）并阻止公共访问。rc 不加密 `ext4-block` 对象。

## 验证 {#verify}

```sh
# Suspend, then watch the state move through WarmSuspended, Archiving, Archived
rcctl -n development workspace stop dev
kubectl -n development get workspace dev -w \
  -o custom-columns=NAME:.metadata.name,ARCHIVE:.status.storageArchive.state,SNAPSHOT:.status.storageArchive.snapshotID

# While archiving: the hold Pod and the push Job
kubectl -n development get pods,jobs -l workspaces.rc.ayaka.io/workspace=dev

# After Archived: the home PVC is gone
kubectl -n development get pvc

# Start again and watch Restoring, then Active
rcctl -n development workspace start dev
```

如果不想等待，可以在测试 <RcWorkspace /> 上设置 `afterSuspended: 0s`。

## 安全地恢复 CSI 快照归档 {#restore-csi-snapshot-archives-safely}

本节适用于 `volume-snapshot` 格式。

- 在发布新控制器之前，先升级 <RcWorkspace /> <KubernetesCRD /> 和 manager RBAC。
- 在修改已归档 Workspace 的 <KubernetesRuntimeClass /> 之前，检查 `status.storageArchive.sourceVolumeMode`。恢复会保留原始卷模式，即使默认值已经改变。如果请求的模式或运行时与之冲突，请选择兼容的运行时，或在唤醒 Workspace 之前把数据迁移到新的快照。
- 对于较旧的归档，控制器以集群范围的 `get` 权限读取已绑定的 `VolumeSnapshotContent`，并检查快照身份。如果它无法验证绑定或模式，请在重试前检查快照控制器及其 content 记录。

这一行为由
[控制器测试](../../../../../internal/controllers/workspaces/workspace/suspend_archive_test.go)
（`TestVolumeSnapshotArchive`）和
[绑定检查](../../../../../internal/models/volumesnapshots/volumesnapshots_test.go)覆盖。

## 安全地运行 TopoLVM {#run-topolvm-safely}

TopoLVM <KubernetesPVC /> 是节点本地的：每个 `topolvm-thin` PVC 位于一个<KubernetesNode>节点</KubernetesNode>上。

- **匹配容忍度。** 如果你给专用设备节点池加了污点，请在 `topolvm-node` DaemonSet 上添加匹配的 `deviceTolerations`，让 TopoLVM 在 <RcWorkspacePod /> 到达之前运行在每个设备节点上。

::: warning 修改调度位置前先归档
当 Workspace 处于 `WarmSuspended` 且本地 PVC 尚未归档时，不要修改它的 `nodeSelector`、`tolerations` 或 `runtimeClassName`。否则运行时 Pod 和归档辅助 <KubernetesJob /> 会永远互相等待。请等 Workspace 进入 `Archived` 后再把它迁移到其他节点池。
:::

使用网络挂接的 `Block` <KubernetesStorageClass />（例如 `democratic-csi` iSCSI、OpenEBS，或支持 CSI 克隆的 Ceph RBD）时，PVC 不会固定在一个节点上。Workspace 唤醒时无需归档即可在节点之间迁移，因此归档变为可选。把 `defaults.workspace.storage.storageClassName` 和 `docker.storageClass` 设置为该类。

## 故障排查 {#troubleshooting}

| 现象 | 可能原因 | 解决方法 |
| --- | --- | --- |
| 已挂起的 <RcWorkspace /> 一直停留在 `WarmSuspended` | `afterSuspended` 尚未到期，或 Workspace 没有 `spec.storage.archive.enabled: true`。 | 检查 Workspace spec 和 `status.suspendedAt`。 |
| 完全没有 `status.storageArchive` | 该 Workspace 未开启归档，或不是 <TechLinux />。 | 设置 `spec.storage.archive.enabled: true`。 |
| 设置了 `lastError` 且推送 <KubernetesJob /> 失败 | 存储桶、区域、IAM 配置错误，或缺少 `RC_ARCHIVE_REPO_PASSWORD_SECRET`。 | 查看 Job 日志（`kubectl logs job/...`）。rc 会以退避方式重试。 |
| 启动一直停在 `Restoring` | 恢复 Job 或 `restore-home` init 容器很慢或失败。 | 查看其日志。在 <TechGvisor /> 上使用 `archiveRestoreMode: job`。 |
| `cannot restore ext4-block archive snapshot onto a Filesystem home PVC` | 归档之后格式或 home 卷模式发生了变化。 | 使用 `Block` home（支持 `Block` 的运行时）恢复。 |
| `volume-snapshot` 恢复的 <KubernetesPVC /> 一直 `Pending` | <KubernetesStorageClass /> 无法从快照供应。 | 设置 `fallbackStorageClassName`，或检查 <KubernetesCSI>CSI 驱动</KubernetesCSI>的快照支持。 |

要对归档和恢复失败设置告警，见[可观测性](observability.md)。
要进行集群范围的检查，运行 [`rcctl doctor`](doctor.md)。

## 下一步 {#next-steps}

- [存储卷](storage-volumes.md)：`Filesystem` 与 `Block`，以及 <KubernetesStorageClass /> 要求。
- [预热池](warm-pools.md)：预先准备 <KubernetesPVC /> 和 <KubernetesPod /> 以加快创建。
- [`storageArchive` 参考](../../reference/manager-config.md#storagearchive)：所有字段。
