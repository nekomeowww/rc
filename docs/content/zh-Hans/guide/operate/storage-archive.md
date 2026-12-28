# 存储归档

当 <RcWorkspace /> 挂起后，其 <KubernetesPod /> 终止，但 home <KubernetesPVC /> 仍保持绑定——既占用存储空间，在节点本地存储（如 NVMe 上的 TopoLVM）下还会将 PVC 锁定在单个<KubernetesNode>节点</KubernetesNode>上。启用可选的<RcStorageArchive>存储归档</RcStorageArchive>（仅支持 <TechLinux />）后，rc 会在宽限期结束后将 home 卷转存至 <TechS3 /> 或 <KubernetesCSI /> <KubernetesVolumeSnapshot />，释放 PVC 以便节点缩容，并在下次启动时自动恢复。

## 前提条件 {#prerequisites}

以下命令均为只读检查，默认 <TechHelm /> release 名为 `rc`、位于<KubernetesNamespace>命名空间</KubernetesNamespace> `rc-system`。按拟采用的归档格式核对对应条目。

<Prerequisites>
<Prerequisite title="rc 已安装" command="kubectl -n rc-system get deploy rc-controller-manager" />
<Prerequisite title="用于 Workspace 主目录的 StorageClass" command="kubectl get storageclass">

满足 [StorageClass 要求](storage-volumes.md#storageclass-requirements)。

</Prerequisite>
<Prerequisite title="S3 格式：可访问的对象存储桶" command="aws s3 ls s3://<bucket>/">

适用于 `kopia` 与 `ext4-block`。需具备兼容 <TechS3 /> 的存储桶及 IAM 角色或静态凭据；非 AWS S3 需附加 `--endpoint-url`。见[密钥与 IAM](#secrets-and-iam)。

</Prerequisite>
<Prerequisite title="S3 格式：manager 已注入归档密钥" command="kubectl -n rc-system get deploy rc-controller-manager -o yaml | grep RC_ARCHIVE_">

`RC_ARCHIVE_REPO_PASSWORD_SECRET` 通过 `extraEnv` 或 `extraEnvFrom` 从 <KubernetesSecret /> 注入。`kopia` 必填，`ext4-block` 无需此项。

</Prerequisite>
<Prerequisite title="volume-snapshot：快照 CRD 与 VolumeSnapshotClass" command="kubectl get crd volumesnapshots.snapshot.storage.k8s.io volumesnapshotcontents.snapshot.storage.k8s.io volumesnapshotclasses.snapshot.storage.k8s.io
kubectl get volumesnapshotclass">

集群需运行 CSI 快照控制器，且快照类与 <KubernetesCSI>CSI 驱动</KubernetesCSI>匹配。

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

`status.storageArchive.state` 反映当前阶段（`Active`、`WarmSuspended`、`Archiving`、`Archived`、`Restoring`）；`snapshotID` 记录最近一次已验证的归档，`lastError` 保存最近一次错误信息。

1. **挂起：** 由 `spec.idleTimeout`、`spec.maxRunDuration` 或 `rcctl workspace stop` 触发。<KubernetesPod /> 被删除，home <KubernetesPVC /> 保持绑定。
2. **温挂起：** 采用 <TechS3 /> 格式时，rc 会在 home PVC 所在<KubernetesNode>节点</KubernetesNode>拉起轻量占位 Pod（`storageArchive.holdImage`，默认 `registry.k8s.io/pause`），并附加 `karpenter.sh/do-not-disrupt: "true"` 注解，防止自动扩缩器在归档前回收节点。此阶段唤醒直接复用已绑定的 PVC，速度最快。`volume-snapshot` 面向网络卷，无需占位 Pod。
3. **归档：** 超过 `afterSuspended`（默认 `1h`）后，rc 执行快照：
   - `kopia`：通过 <KubernetesJob /> 向 S3 推送增量 Kopia 快照。
   - `ext4-block`：通过 Job 将原始块设备上已分配的 ext4 块经 zstd 压缩后流式写入 S3。
   - `volume-snapshot`：为 home PVC 创建 <KubernetesCSI /> `VolumeSnapshot`。
4. **释放：** 归档校验并写入 status 后，rc 按 UID 前置条件删除 home PVC（防止误删新创建的替代卷），并清理临时 <TechDocker /> PVC、占位 Pod 与归档 Job，此时节点可安全缩容。
5. **恢复：** 下次启动时，rc 在拉起 Workspace Pod 前重建 home PVC（见[恢复](#restore)）。

任意阶段触发启动都会先取消占位 Pod 或运行中的归档 Job，确保 Workspace 不会挂载到未写完的归档上。

源码：[`internal/objects/workspaces/workspace/archive.go`](../../../../../internal/objects/workspaces/workspace/archive.go)、[`internal/objects/workspaces/archive/`](../../../../../internal/objects/workspaces/archive/)。

### 归档哪些内容 {#what-is-archived}

| 卷 | 是否归档 | 归档时行为 |
| --- | --- | --- |
| home 卷（`/home/agent`） | 是 | 复制到归档后删除 PVC。 |
| 临时 Docker 卷（`<workspace>-docker-ephemeral`） | 否 | 直接删除，其中镜像与容器不保留。 |
| 持久 Docker 卷（`spec.docker.volume`） | 否 | 原样保留。 |
| <RcWorktree /> 挂载、<RcPrefixEnvironment /> 副本 | 否 | 原样保留。 |

- **`kopia` 缓存排除：** 自动跳过包含 `CACHEDIR.TAG` 的目录，以及 `.cache`、`.npm/_cacache`、`.pnpm-store`、`.cargo/registry/cache` 与 `__pycache__`（[`kopia_push.sh`](../../../../../internal/objects/workspaces/archive/scripts/kopia_push.sh)）。
- **整卷格式：** `ext4-block` 与 `volume-snapshot` 完整复制整块卷，不做路径排除。

### 归档格式 {#the-archive-formats}

| | `kopia` | `ext4-block` | `volume-snapshot` |
| --- | --- | --- | --- |
| 存储内容 | 文件级增量快照 | zstd 压缩的已分配 ext4 块 | CSI `VolumeSnapshot`（如 EBS 快照） |
| 存储后端 | S3 | S3 | CSI 驱动对应的快照存储 |
| home 卷模式 | `Filesystem` 或 `Block` | 仅 `Block`（`Filesystem` 自动回退至 `kopia`） | 两者皆可（恢复保留原模式） |
| 归档机制 | Job 执行 `kopia snapshot create` | Job 执行 `e2fsck`，再经 `partclone.ext4` 管道传给 `zstd` 与 `aws s3 cp` | CSI 驱动直接打快照 |
| 恢复机制 | `restore-home` init 容器（`restoreMode: pod`）或 Job（`restoreMode: job`） | 始终通过 Job 恢复 | 以快照为 `dataSource` 创建新 PVC（无 Job） |
| 恢复耗时随什么增长 | 文件数与字节数 | 已分配块数 | 取决于驱动实现（部分支持懒加载） |
| 加密方式 | Kopia 使用由 `RC_ARCHIVE_REPO_PASSWORD_SECRET` 派生的每 Workspace 密码加密 | rc 不加密，需启用存储桶加密（SSE-S3 或 KMS） | 由底层存储后端提供 |
| 每 Workspace 保留份数 | 最近 5 个快照 | 最近 5 个对象 | `keepLatest`（默认 `2`，范围 `1`–`10`） |
| 适用场景 | 使用 `Filesystem` home 的 `runc` 与 <TechGvisor /> | 使用 `Block` home 且小文件密集的 <TechKata>Kata</TechKata> | 支持原生快照的云网络块存储 |

源码：[`kopia_push.sh`](../../../../../internal/objects/workspaces/archive/scripts/kopia_push.sh)、[`block_push.sh`](../../../../../internal/objects/workspaces/archive/scripts/block_push.sh)、[`config.go`](../../../../../internal/objects/workspaces/archive/config.go)。

### 恢复 {#restore}

启动时的恢复路径由 `status.storageArchive.snapshotID` 中记录的格式决定：

| 快照格式 | 恢复路径 |
| --- | --- |
| `volume-snapshot` | 以该 <KubernetesVolumeSnapshot /> 为 `dataSource` 创建 home PVC；若配置了 `restoreStorageClassName` 则优先使用该 <KubernetesStorageClass />，供应失败（`ProvisioningFailed`）且设置了 `fallbackStorageClassName` 时自动回退重试。 |
| `kopia`，`restoreMode: pod` | 在 Workspace Pod 中添加 `restore-home` init 容器，运行时启动前将快照恢复至新 PVC。 |
| `kopia`，`restoreMode: job` | 先由独立的原生 `runc` Job 将数据恢复至新 PVC，再启动 Workspace Pod。 |
| `ext4-block` | 通过 Job 将块数据写回新的 `Block` PVC，不支持恢复到 `Filesystem` PVC。 |

S3 恢复使用存放在每 Workspace <KubernetesSecret /> 中的短期凭据，恢复期间自动刷新，Workspace 进入 `Ready` 后自动删除。恢复失败时按退避策略重试（原因 `RestoreFailed`）。

### 保留与清理 {#retention-and-cleanup}

- **旧快照裁剪：** 每次新归档校验通过后替换当前快照，并按[归档格式](#the-archive-formats)表中的保留份数清理更早版本。
- **删除 Workspace：** 同步清理关联的归档 Pod/Job、VolumeSnapshot、临时凭据 Secret；若开启归档，同时删除该 Workspace 对应的整个 S3 前缀。
- **S3 前缀：** 默认为 `<clusterName>/<namespace>/<workspace>`，可通过 `spec.storage.archive.prefix` 覆写。

## 开启归档 {#turn-archiving-on}

启用归档需同时满足两项条件：在 `rc-manager-config` 中配置 `storageArchive`，并在目标 <RcWorkspace /> 上显式开启。

::: warning 每个 Workspace 必须显式启用
仅配置 `storageArchive` 不会触发任何归档。只有设置 `spec.storage.archive.enabled: true` 的 Workspace 才会执行归档（[`archive.Enabled`](../../../../../internal/objects/workspaces/archive/config.go)），`volume-snapshot` 格式同样如此。`rcctl workspace create` 未提供归档标志，请在清单中声明或使用 `kubectl patch`。
:::

### 1. 配置 manager {#_1-configure-the-manager}

使用 S3 与 `kopia`（默认格式）：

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

完整字段见 [`storageArchive` 参考](../../reference/manager-config.md#storagearchive)。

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

或对已有 Workspace 执行 patch：

```sh
kubectl -n development patch workspace dev --type merge \
  -p '{"spec":{"storage":{"archive":{"enabled":true}}}}'
```

`spec.storage.archive` 下的单 Workspace 覆写项：

| 字段 | 说明 |
| --- | --- |
| `enabled` | 为当前 Workspace 开启归档。 |
| `afterSuspended` | 归档前宽限期；设为 `0s` 表示挂起后立即归档。 |
| `prefix` | S3 键前缀（默认 `<clusterName>/<namespace>/<workspace>`）。 |
| `s3.bucket`、`s3.region` | 指定其他存储桶或区域；即使集群默认格式为 `volume-snapshot`，配置 `s3` 后该 Workspace 仍使用 <TechS3 />。 |
| `volumeSnapshot` | 为该 Workspace 指定 CSI VolumeSnapshot（支持 `snapshotClassName`、`keepLatest`、`restoreStorageClassName`、`fallbackStorageClassName`）。 |
| `image`、`imagePullPolicy`、`imagePullSecrets` | 覆盖该 Workspace 归档与恢复容器的 Kopia 镜像配置。 |
| `env`、`resources`、`restoreParallel` | Kopia 容器调优项（`restoreParallel` 范围 `1`–`64`）。 |

### 3. 按运行时路由格式和恢复模式 {#_3-route-the-format-and-restore-mode-per-runtime}

混合运行时集群可通过 [rollouts](../../configuration/rollouts.md) 按运行时选择格式与恢复模式。下例为 <TechKata>Kata</TechKata> `Block` home 启用 `ext4-block`，并将 <TechGvisor /> 的 Kopia 恢复路由至原生 `runc` <KubernetesJob />：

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

`rollouts.archiveAfterSuspended`、`rollouts.archiveRestoreParallel` 与 `rollouts.archiveKopiaImage` 支持同样的路由方式。

<details>
<summary>大型 Kopia 恢复的调优 values</summary>

将以下字段并入第 1 步的 `storageArchive` 配置段。上方 rollout 规则已将 Kata 路由至 `ext4-block`、将 gVisor 恢复路由至 Job。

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
| `gvisor` → `archiveRestoreMode: job` | `restoreMode: pod` 会在 gVisor <KubernetesPod /> 内以 init 容器运行 Kopia，每个小文件的系统调用都要经过 Sentry。改用 `job` 会在 gVisor Pod 启动前由独立原生 `runc` Job 完成恢复。 |
| `restoreParallel: 16` | 在高带宽<KubernetesNode>节点</KubernetesNode>上提高 S3 并发拉取数（默认 `8`）。 |
| `contentCacheMB: 64`、`metadataCacheMB: 256`、`tmpfsSize: 1Gi`、`kopia.resources.limits.memory: 2Gi` | 限制缓存与 tmpfs 上限，防止大型恢复触发 OOM 或写满节点 tmpfs。 |
| `afterSuspended: 24h` | 白天短时挂起的 Workspace 留在本地 NVMe 实现快速唤醒，空闲过夜后再归档，方便 Karpenter 等自动扩缩器回收节点。 |

## 密钥与 IAM {#secrets-and-iam}

::: danger 绝不要把密钥写进 rc-manager-config
`RC_ARCHIVE_REPO_PASSWORD_SECRET` 与所有静态 <TechS3 /> 凭据必须通过 <TechHelm /> 的 `extraEnv` 或 `extraEnvFrom` 从 <Kubernetes /> <KubernetesSecret /> 注入。
:::

1. **`RC_ARCHIVE_REPO_PASSWORD_SECRET`：** 高熵主密钥，存放在 Secret（如 `rc-system` 中的 `rc-archive-secret`）中。rc 据此派生每个 <RcWorkspace /> 的 Kopia 仓库密码；`kopia` 必填，`ext4-block` 不依赖该密钥。
2. **IAM 角色**（`serviceAccount.annotations` 与 `storageArchive.accessRoleARN`）：
   - **按前缀限定 STS 会话：** 控制器的 IAM 角色（IRSA 或 EKS Pod Identity）需有权限对 `storageArchive.accessRoleARN` 调用 `sts:AssumeRole`。rc 会附加内联会话策略，将每个归档或恢复 <KubernetesJob /> 限制在对应 Workspace 的 S3 前缀内。
   - **前缀清理：** 控制器还需 `s3:ListBucket` 与 `s3:DeleteObject` 权限，以便删除 Workspace 时清理其前缀。
   - **非 AWS S3 存储**（MinIO、R2、Ceph RGW）：配置 `storageArchive.endpoint`，并注入 `RC_ARCHIVE_STATIC_ACCESS_KEY_ID` 与 `RC_ARCHIVE_STATIC_SECRET_ACCESS_KEY`。`disableTLS: true` 仅限本地开发使用。
3. **S3 存储桶加固：** 开启服务端加密（SSE-S3 或 KMS）并阻止公开访问；rc 不对 `ext4-block` 对象做应用层加密。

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

测试验证时可在测试 <RcWorkspace /> 上设置 `afterSuspended: 0s` 跳过宽限期。

## 安全地恢复 CSI 快照归档 {#restore-csi-snapshot-archives-safely}

适用于 `volume-snapshot` 格式的运维约束：

- **升级顺序：** 发布新版控制器前，先升级 <RcWorkspace /> <KubernetesCRD /> 与 manager RBAC。
- **卷模式兼容：** 更改已归档 Workspace 的 <KubernetesRuntimeClass /> 前，先核对 `status.storageArchive.sourceVolumeMode`。恢复始终保留原卷模式（不受集群默认值变更影响）；若目标运行时不兼容，需改选兼容运行时或在唤醒前将数据迁移至新快照。
- **绑定校验：** 处理较早归档时，控制器以集群级 `get` 权限读取已绑定的 `VolumeSnapshotContent` 核验快照身份。若校验失败，请先排查快照控制器与 `VolumeSnapshotContent` 记录再重试。

测试覆盖：[`suspend_archive_test.go`](../../../../../internal/controllers/workspaces/workspace/suspend_archive_test.go)（`TestVolumeSnapshotArchive`）、[`volumesnapshots_test.go`](../../../../../internal/models/volumesnapshots/volumesnapshots_test.go)。

## 安全地运行 TopoLVM {#run-topolvm-safely}

TopoLVM <KubernetesPVC />（`topolvm-thin`）为节点本地存储，每个 PVC 固定在单个<KubernetesNode>节点</KubernetesNode>上。

- **匹配污点容忍：** 若为专用设备节点池配置了污点，需在 `topolvm-node` DaemonSet 上添加匹配的 `deviceTolerations`，确保 TopoLVM 在 <RcWorkspacePod /> 调度前已在所有设备节点就绪。

::: warning 修改调度位置前先归档
当 Workspace 处于 `WarmSuspended` 且本地 PVC 尚未归档时，不要修改 `nodeSelector`、`tolerations` 或 `runtimeClassName`，否则运行时 Pod 与归档辅助 <KubernetesJob /> 会永久相互等待。请待 `status.storageArchive.state` 进入 `Archived` 后再迁移至其他节点池。
:::

若采用网络挂接的 `Block` <KubernetesStorageClass />（如 `democratic-csi` iSCSI、OpenEBS 或支持 CSI 克隆的 Ceph RBD），PVC 不再绑定单节点，Workspace 唤醒时可直接跨节点调度，归档随之变为可选项。将 `defaults.workspace.storage.storageClassName` 与 `docker.storageClass` 指向该类即可。

## 故障排查 {#troubleshooting}

| 现象 | 可能原因 | 解决方法 |
| --- | --- | --- |
| 已挂起的 <RcWorkspace /> 停留在 `WarmSuspended` | `afterSuspended` 尚未到期，或未配置 `spec.storage.archive.enabled: true`。 | 核对 Workspace spec 与 `status.suspendedAt`。 |
| 缺少 `status.storageArchive` | Workspace 未开启归档，或非 <TechLinux /> 工作负载。 | 设置 `spec.storage.archive.enabled: true`。 |
| `lastError` 非空且推送 <KubernetesJob /> 失败 | 存储桶、区域、IAM 策略错误，或缺少 `RC_ARCHIVE_REPO_PASSWORD_SECRET`。 | 查看 Job 日志（`kubectl logs job/...`）；rc 会按退避策略重试。 |
| 启动停留在 `Restoring` | 恢复 Job 或 `restore-home` init 容器缓慢或报错。 | 检查容器日志；<TechGvisor /> 下改用 `archiveRestoreMode: job`。 |
| `cannot restore ext4-block archive snapshot onto a Filesystem home PVC` | 归档后修改了归档格式或 home 卷模式。 | 改用支持 `Block` 的运行时以 `Block` home 恢复。 |
| `volume-snapshot` 恢复的 <KubernetesPVC /> 持续 `Pending` | <KubernetesStorageClass /> 无法基于快照供应卷。 | 配置 `fallbackStorageClassName`，或检查 <KubernetesCSI>CSI 驱动</KubernetesCSI>快照支持情况。 |

归档与恢复告警见[可观测性](observability.md)；集群级巡检请运行 [`rcctl doctor`](doctor.md)。

## 下一步 {#next-steps}

- [存储卷](storage-volumes.md)：`Filesystem` 与 `Block` 对比及 <KubernetesStorageClass /> 要求。
- [预热池](warm-pools.md)：预先准备 <KubernetesPVC /> 与 <KubernetesPod /> 加速全新创建。
- [`storageArchive` 参考](../../reference/manager-config.md#storagearchive)：完整字段说明。
