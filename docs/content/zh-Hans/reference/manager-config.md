# rc-manager-config 字段

本页列出 `rc-manager-config` 文档（`apiVersion: config.rc.ayaka.io/v1alpha1`）的每个字段。如何设置文档、它如何重新加载以及常见任务，见 [rc-manager-config](../configuration/manager-config.md)。

阅读表格的方式：

- **字段**是文档内的 YAML 路径。
- **默认值**是 manager 的内置值。Helm chart 会把部分字段设为它自己的值；见 [Helm Chart](../configuration/helm.md#manager-configuration)。
- **标志 / 环境变量**是可以设置同一字段的 manager 命令行标志或 `RC_ARCHIVE_*` 环境变量。已设置的标志或变量优先于文档。“无”表示只有文档能设置该字段。

取值语法：

- 空字符串表示“未设置”，所以较低层级的值保持不变。
- 类型为 `*bool` 或 `*int` 的字段会保留显式的 `false` 或 `0`。
- 时长使用 Go 语法，例如 `15m`、`1h` 或 `24h`。
- 数量使用 Kubernetes 语法，例如 `20Gi` 或 `500m`。
- 解码是严格的。未知的键会让整个文档失败。

Go 类型：[`internal/managerconfig/types.go`](../../../../internal/managerconfig/types.go)、[`defaults.go`](../../../../internal/managerconfig/defaults.go) 和 [`rollout.go`](../../../../internal/managerconfig/rollout.go)。标志对应关系：[`cmd/rc-manager/options_config.go`](../../../../cmd/rc-manager/options_config.go)。完整示例：[`config/manager/manager_config.example.yaml`](../../../../config/manager/manager_config.example.yaml)。

## 顶层 {#top-level}

| 字段 | 类型 | 默认值 | 说明 |
| --- | --- | --- | --- |
| `apiVersion` | string | `config.rc.ayaka.io/v1alpha1` | schema 版本。其他任何值都会被拒绝。Helm chart 会为你添加它。 |
| `runtime` | object | | [运行时镜像和宿主机目录](#runtime)。 |
| `lifecycle` | object | | [保留期限](#lifecycle)。 |
| `docker` | object | | [Docker-in-Docker sidecar](#docker)。 |
| `needy` | object | | [needy Actor](#needy)。仅在启动时读取。 |
| `storageArchive` | object | | [home 卷归档](#storagearchive)。 |
| `gpu` | object | | [GPU 分配](#gpu)。 |
| `dataPlane` | object | | [数据面身份](#dataplane)。 |
| `defaults` | object | | [单个对象的默认值和条件规则](#defaults)。 |
| `rollouts` | object | | [渐进式发布标志](#rollouts)。 |

## `runtime` {#runtime}

Workspace Pod 的默认镜像和宿主机目录。

| 字段 | 类型 | 默认值 | 标志 / 环境变量 | 说明 |
| --- | --- | --- | --- | --- |
| `runtime.runnerImage` | string | `ghcr.io/nekomeowww/rc/runner:latest` | `--runner-image` | 未设置 `spec.image` 且没有 Home 环境的 Workspace 使用的 Linux runner 镜像。不能为空。Repository 和 Worktree 的 Job 只在 manager 启动时读取它一次。 |
| `runtime.windowsRunnerImage` | string | `""` | `--windows-runner-image` | Windows Workspace 的 runner 镜像。 |
| `runtime.darwinRunnerImage` | string | `""` | `--darwin-runner-image` | macOS（`darwin`）Workspace 的 runner 镜像。 |
| `runtime.darwinWorkspaceRoot` | string | `""` | `--darwin-workspace-root` | macOS 工作节点上存放 Workspace home 的宿主机绝对路径。设置之前，Darwin Workspace 会因 `DarwinWorkspaceRootRequired` 而被阻塞。 |
| `runtime.lxcfsDir` | string | `""` | `--lxcfs-dir` | 由 LXCFS 提供的宿主机绝对目录，例如 `/var/lib/lxcfs`。为空时禁用 LXCFS 挂载。 |
| `runtime.rcKubeImage` | string | `ghcr.io/nekomeowww/rc/rc-kube:<release>`（开发构建为 `latest`） | `--rc-kube-image` | 作为 `ImageVolume` 挂载的镜像，用于把 `rc-kube` 和 `tini` 注入 Linux Pod。 |
| `runtime.envToolsImage` | string | `ghcr.io/nekomeowww/rc/env-tools:<release>`（开发构建为 `latest`） | `--env-tools-image` | 挂载到 WorkspaceEnvironment 构建 Pod 中的镜像。 |
| `runtime.podLevelResources` | bool | `false` | `--enable-pod-level-resources` | 在 Workspace Pod 上设置 Pod 级的 `spec.resources`，使运行时及其 sidecar 共享同一份 Pod 预算。需要支持 Pod 级资源的 Kubernetes 版本。 |

如果在没有运行 LXCFS 的节点上设置了 `lxcfsDir`，kubelet 会以 `FailedMount` 使 Pod 失败。可以用 [`rollouts.lxcfsDir`](#rollouts) 按运行时关闭它。

## `lifecycle` {#lifecycle}

自动保留期限。没有对应的标志。

| 字段 | 类型 | 默认值 | 说明 |
| --- | --- | --- | --- |
| `lifecycle.workspaceStartTimeout` | duration | `1h` | 正在启动的 Workspace 变为 Ready 之前的最短空闲宽限期。必须为正数。 |
| `lifecycle.temporaryWorkspaceStartTimeout` | duration | `15m` | 临时 Workspace（例如来自 `rcctl run`）在没有执行的情况下最多可以存在多久，之后被清理。必须为正数。 |
| `lifecycle.temporaryWorkspaceCleanupDelay` | duration | `5m` | 临时 Workspace 的进程退出后、删除它之前的宽限期。必须为正数。 |

## `docker` {#docker}

每个 Workspace 的 Docker-in-Docker sidecar（`Workspace.spec.docker`）。

| 字段 | 类型 | 默认值 | 标志 / 环境变量 | 说明 |
| --- | --- | --- | --- | --- |
| `docker.runtimeClass` | string | `""` | `--docker-runtime-class` | 赋给开启 Docker 且未设置 `spec.runtimeClassName` 的 Linux Workspace 的 RuntimeClass，例如 `kata-clh-runtime-rs`。它优先于 `defaults.workspace.runtimeClassName`。 |
| `docker.allowUnsafeDefaultRuntime` | bool | `false` | `--docker-allow-unsafe-default-runtime` | 在宿主机内核上运行特权 Docker 的 Feature Gate（Docker 模式 `UnsafePrivileged`，即 `runc` 的内置模式）。没有它时，在这类运行时上使用 Docker 会解析失败，原因为 `FeatureGateRefused`。不适用于多租户集群。 |
| `docker.dindImage` | string | `docker:28-dind` | `--docker-dind-image` | Docker-in-Docker sidecar 镜像。Helm chart 设置为 `docker:29-dind`。 |
| `docker.storageClass` | string | `""` | `--docker-storage-class` | `/var/lib/docker` 卷的 StorageClass。为空时，临时 Docker 卷使用 `emptyDir` 而不是 PVC；未设置 StorageClass 的持久 Docker 卷使用集群默认 StorageClass。来源：[`internal/k8s/podspec/docker.go`](../../../../internal/k8s/podspec/docker.go)、[`infra.go`](../../../../internal/objects/workspaces/workspace/infra.go)。 |
| `docker.storageVolumeMode` | string | `filesystem` | `--docker-storage-volume-mode` | `filesystem` 或 `block`。`block` 适用于 Kata `virtio-blk`。 |
| `docker.defaultStorage` | quantity | `20Gi` | `--docker-default-storage` | Docker PVC 的大小。必须为正数。 |
| `docker.registryMirror` | string | `""` | `--docker-registry-mirror` | 传给 `dockerd` 的拉取缓存镜像仓库 URL。 |
| `docker.lazy` | bool | `false` | `--docker-lazy` | 在第一次 Docker socket 连接时启动 `dockerd`，而不是在 Pod 启动时。 |

`docker.nodeSelector` 和 `docker.tolerations` 已被移除。严格解码会拒绝它们，`rcctl doctor` 会报告仍然设置了它们的 manager 配置。请用一个匹配 Docker RuntimeClass 的 [RuntimeDefinition](../configuration/runtime-definitions.md) 表达 Docker 的放置。

## `needy` {#needy}

[needy Actor](../configuration/components.md#needy-actors) 和执行器 Workspace 的设置。`image` 为空时 needy 处于关闭状态。**manager 只在启动时读取这一部分。** 修改任何 `needy` 字段的热加载会被整体拒绝。

| 字段 | 类型 | 默认值 | 标志 / 环境变量 | 说明 |
| --- | --- | --- | --- | --- |
| `needy.image` | string | `""` | `--needy-image` | 提供 `needy` 的镜像。守护进程和 Actor runner 在其中运行，执行器 Workspace 从中复制 `needy`。 |
| `needy.kvmGroup` | int64 | `0` | `--needy-kvm-group` | KVM 节点上拥有 `/dev/kvm` 的用户组。`0` 表示不添加附加组。不能为负数。Helm value `needyKvmGroup` 设置这个标志。 |
| `needy.controllerNamespace` | string | `POD_NAMESPACE` | `--needy-controller-namespace` | needy NetworkPolicy 允许访问每个守护进程的 manager 命名空间。为空时不允许任何 manager Pod。 |
| `needy.kvmResource` | string | `""` | `--needy-kvm-resource` | 暴露 `/dev/kvm` 的扩展资源。`daemonKvm` 为 `true` 时必填。 |
| `needy.kvmNodeSelector` | map[string]string | `{}` | `--needy-kvm-node-selector` | 需要 KVM 的 Pod 的节点选择器。 |
| `needy.kvmTolerations` | []Toleration | `[]` | `--needy-kvm-tolerations` | 需要 KVM 的 Pod 的容忍度。 |
| `needy.daemonKvm` | bool | `false` | `--needy-daemon-kvm` | 把守护进程放在 KVM 节点上，使它能自己构建镜像步骤。 |
| `needy.daemonStorageClass` | string | `""` | `--needy-daemon-storage-class` | 把守护进程状态保存在该 StorageClass 的 PVC 上。为空时使用 `emptyDir`，每次重启都会丢失运行历史。 |
| `needy.gatewayBlockCIDRs` | []string | `["10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16"]` | `--needy-gateway-block-cidrs` | Actor 网关拒绝的地址范围，例如集群的 Pod、Service 和节点地址范围。每个条目必须是有效的 CIDR。 |
| `needy.networkPolicies` | bool | `false` | `--needy-network-policies` | 让 manager 为守护进程和 Actor runner 维护 NetworkPolicy。需要能执行它们的 CNI。 |

## `storageArchive` {#storagearchive}

把已挂起 Workspace 的 home 卷归档到兼容 S3 的对象存储或 CSI VolumeSnapshot。设置方法见[存储与 S3 归档](../guide/operate/storage-archive.md)。

| 字段 | 类型 | 默认值 | 标志 / 环境变量 | 说明 |
| --- | --- | --- | --- | --- |
| `storageArchive.clusterName` | string | `""` | `RC_ARCHIVE_CLUSTER_NAME` | 用于 S3 对象键前缀的集群标识。 |
| `storageArchive.bucket` | string | `""` | `RC_ARCHIVE_S3_BUCKET` | 存放 home 卷归档的 S3 存储桶。 |
| `storageArchive.region` | string | `""` | `RC_ARCHIVE_AWS_REGION` | 存储桶所在的区域。 |
| `storageArchive.endpoint` | string | `""` | `RC_ARCHIVE_S3_ENDPOINT` | 自定义的兼容 S3 的端点 URL。使用 AWS S3 时留空。 |
| `storageArchive.disableTLS` | bool | `false` | `RC_ARCHIVE_S3_DISABLE_TLS` | 禁用到端点的 TLS。仅用于本地或开发端点。 |
| `storageArchive.accessRoleARN` | string | `""` | `RC_ARCHIVE_ACCESS_ROLE_ARN` | 通过 STS 扮演的 IAM 角色 ARN，用于签发按 Workspace、限定前缀的凭据。 |
| `storageArchive.afterSuspended` | duration | `1h` | `RC_ARCHIVE_AFTER_SUSPENDED` | Workspace 挂起后、归档其 home 之前的延迟。不能为负数。 |
| `storageArchive.sessionDuration` | duration | `1h` | `RC_ARCHIVE_SESSION_DURATION` | STS `AssumeRole` 会话的有效期。介于 `15m` 和 `12h` 之间。 |
| `storageArchive.format` | string | `kopia` | `RC_ARCHIVE_FORMAT` | `kopia`（文件级增量）、`ext4-block`（原始 `Block` PVC 中已分配的 ext4 块，用 zstd 压缩）或 `volume-snapshot`（CSI VolumeSnapshot，不传输到 S3）。 |
| `storageArchive.restoreMode` | string | `pod` | `RC_ARCHIVE_RESTORE_MODE` | 唤醒时 S3 恢复在哪里运行：`pod`（正在唤醒的运行时 Pod 中的 init 容器）或 `job`（在创建 Pod 之前运行的独立 `runc` Job）。 |
| `storageArchive.restoreParallel` | int | `8` | `RC_ARCHIVE_RESTORE_PARALLEL` | Kopia 恢复的并行度。必须为正数。 |
| `storageArchive.blockArchiveImage` | string | `ghcr.io/nekomeowww/rc/block-archive:<release>` | `RC_ARCHIVE_BLOCK_ARCHIVE_IMAGE` | `ext4-block` 归档和恢复 Job 的镜像。 |
| `storageArchive.holdImage` | string | `registry.k8s.io/pause:3.10` | `RC_ARCHIVE_HOLD_IMAGE` | 在归档 Job 运行期间占住节点本地 PVC 的小镜像。 |
| `storageArchive.kopia` | object | | | 见 [`storageArchive.kopia`](#storagearchive-kopia)。 |
| `storageArchive.volumeSnapshot` | object | | | 见 [`storageArchive.volumeSnapshot`](#storagearchive-volumesnapshot)。 |
| `storageArchive.kopiaImage` | string | `""` | | 已弃用。请使用 `kopia.image`。 |
| `storageArchive.kopiaResources` | object | 无 | | 已弃用。请使用 `kopia.resources`。字段：`cpuRequest`、`memoryRequest`、`cpuLimit`、`memoryLimit`。 |

默认值来自 [`internal/objects/workspaces/archive/config.go`](../../../../internal/objects/workspaces/archive/config.go)。环境变量叠加位于 [`options_config.go`](../../../../cmd/rc-manager/options_config.go) 中的 `archiveEnvironment`。

### `storageArchive.kopia` {#storagearchive-kopia}

| 字段 | 类型 | 默认值 | 标志 / 环境变量 | 说明 |
| --- | --- | --- | --- | --- |
| `storageArchive.kopia.image` | string | `kopia/kopia:0.22.3` | `RC_ARCHIVE_KOPIA_IMAGE` | 用于归档和恢复的 Kopia 镜像。 |
| `storageArchive.kopia.resources` | ResourceRequirements | requests `100m` CPU 和 `256Mi` 内存；limits `2` CPU 和 `2Gi` 内存 | `RC_ARCHIVE_KOPIA_CPU_REQUEST`、`RC_ARCHIVE_KOPIA_MEMORY_REQUEST`、`RC_ARCHIVE_KOPIA_CPU_LIMIT`、`RC_ARCHIVE_KOPIA_MEMORY_LIMIT` | Kopia 容器的资源。每个数量都必须为正数。 |
| `storageArchive.kopia.contentCacheMB` | int | `512` | `RC_ARCHIVE_KOPIA_CONTENT_CACHE_MB` | Kopia 内容缓存上限，单位 MiB。必须为正数。 |
| `storageArchive.kopia.metadataCacheMB` | int | `256` | `RC_ARCHIVE_KOPIA_METADATA_CACHE_MB` | Kopia 元数据缓存上限，单位 MiB。必须为正数。 |
| `storageArchive.kopia.tmpfsSize` | quantity | `2Gi` | `RC_ARCHIVE_KOPIA_TMPFS_SIZE` | 用于 Kopia 缓存和临时文件的内存型 `emptyDir` 的大小上限。必须为正数。 |
| `storageArchive.kopia.extraArgs` | []string | `[]` | | Kopia 命令的额外参数。条目不能为空。 |
| `storageArchive.kopia.extraEnvs` | []EnvVar | `[]` | | Kopia 容器的额外环境变量。每个都需要名称。 |

### `storageArchive.volumeSnapshot` {#storagearchive-volumesnapshot}

在 `format` 为 `volume-snapshot`，或 Workspace 设置了 `spec.storage.archive.volumeSnapshot` 时使用。Workspace 可以在那里覆盖每个字段。

| 字段 | 类型 | 默认值 | 说明 |
| --- | --- | --- | --- |
| `storageArchive.volumeSnapshot.snapshotClassName` | string | `""` | home 快照使用的 VolumeSnapshotClass。为空时使用集群默认的 VolumeSnapshotClass。 |
| `storageArchive.volumeSnapshot.keepLatest` | int | `2` | 每次归档后为每个 Workspace 保留的就绪快照数。介于 `1` 和 `10` 之间。 |
| `storageArchive.volumeSnapshot.restoreStorageClassName` | string | `""` | 只用于从快照恢复的 home PVC 的 StorageClass。新的空 home 保持它们正常的 StorageClass。 |
| `storageArchive.volumeSnapshot.fallbackStorageClassName` | string | `""` | 从快照制备 PVC 失败（`ProvisioningFailed`）时用于重试的 StorageClass。 |

### 机密的归档设置 {#secret-archive-settings}

这些设置只从环境变量读取，从不进入文档：`RC_ARCHIVE_REPO_PASSWORD_SECRET`、`RC_ARCHIVE_STATIC_ACCESS_KEY_ID` 和 `RC_ARCHIVE_STATIC_SECRET_ACCESS_KEY`。请从 Kubernetes Secret 设置它们。

## `gpu` {#gpu}

`Workspace.spec.gpu` 如何转换为 Pod 资源。

| 字段 | 类型 | 默认值 | 标志 / 环境变量 | 说明 |
| --- | --- | --- | --- | --- |
| `gpu.mode` | string | `Extended` | 无 | `Extended`（requests 和 limits 中的设备插件扩展资源）或 `DRA`（由 Workspace 拥有的 `resource.k8s.io/v1` ResourceClaimTemplate）。 |
| `gpu.resource` | string | `nvidia.com/gpu` | `--gpu-resource` | `Extended` 模式下用于 `spec.gpu.count` 的扩展资源。 |
| `gpu.memoryResource` | string | `nvidia.com/gpumem` | `--gpu-memory-resource` | `Extended` 模式下用于 `spec.gpu.memory` 的扩展资源，以整 MiB 为单位向上取整。 |
| `gpu.coresResource` | string | `nvidia.com/gpucores` | `--gpu-cores-resource` | `Extended` 模式下用于 `spec.gpu.cores`（百分比）的扩展资源。 |
| `gpu.dra.deviceClassName` | string | `""` | 无 | Workspace 未设置 `spec.gpu.deviceClassName` 时使用的 DRA DeviceClass。`mode` 为 `DRA` 时必填。 |
| `gpu.dra.driverType` | string | `HostDevice` | 无 | `HostDevice`（宿主机设备节点，适用于 `runc`、Sysbox 或 gVisor 等运行时）或 `VFIO`（PCIe 直通，适用于 Kata 等 VM 运行时）。它决定工作负载需要 RuntimeDefinition 的哪种 GPU 能力模式。 |
| `gpu.dra.memoryCapacityKey` | string | `memory` | 无 | 由 `spec.gpu.memory` 填充的 DRA 容量键。 |
| `gpu.dra.coresCapacityKey` | string | `cores` | 无 | 由 `spec.gpu.cores` 填充的 DRA 容量键。 |

## `dataPlane` {#dataplane}

Workspace 数据面的 SPIFFE 身份。完整的设置见 [Data Plane Gateway 与 mTLS](../guide/operate/security/sandbox-gateway.md)。

| 字段 | 类型 | 默认值 | 标志 / 环境变量 | 说明 |
| --- | --- | --- | --- | --- |
| `dataPlane.gatewaySPIFFEID` | string | `""` | `--data-plane-gateway-spiffe-id` | 数据面网关的 SPIFFE ID。Workspace 运行时只接受来自该 ID 的 mTLS 连接。为空时，设置了 `spec.dataPlane.enabled: true` 的 Workspace 会失败。 |
| `dataPlane.spiffeSocketDir` | string | 为空时为 `/spiffe-workload-api` | `--data-plane-spiffe-socket-dir` | Workspace Pod 中 SPIFFE 卷的挂载路径：CSI 模式下是 Workload API socket 目录，PodCertificate 模式下是凭据目录。 |
| `dataPlane.podCertificateSigner` | string | `""` | `--data-plane-pod-certificate-signer` | Kubernetes `PodCertificateRequest` 签发器，例如 `spiffe.io/spire`。设置后，Workspace Pod 获得投射的 Pod 证书（SPIFFE 模式 `PodCertificate`），而不是 `csi.spiffe.io` socket（模式 `CSI`）。Kata 只支持 `PodCertificate`。 |

## `defaults` {#defaults}

当 Workspace 或 WorkspaceEnvironment 省略某些值时应用的值，以及有序的条件规则。每条匹配的规则都会按列表顺序应用。没有对应的标志。

### `defaults.workspace` {#defaults-workspace}

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `defaults.workspace.image` | string | 默认的 Linux runner 镜像。优先于 `runtime.runnerImage`。 |
| `defaults.workspace.runtimeClassName` | string | 默认的 RuntimeClass。 |
| `defaults.workspace.automountServiceAccountToken` | bool | 是否默认挂载 ServiceAccount token。只对 Linux 和原生 Windows Workspace 生效；Darwin 和 Hyper-V 虚拟机运行时保持 `false`，除非 Workspace 自己设置。 |
| `defaults.workspace.storage.storageClassName` | string | 默认的 home StorageClass。 |
| `defaults.workspace.storage.volumeMode` | string | `Filesystem` 或 `Block`。 |
| `defaults.workspace.docker.enabled` | bool | 在 Linux Workspace 上默认开启 Docker。需要 `docker.runtimeClass` 或 `docker.allowUnsafeDefaultRuntime`。 |
| `defaults.workspace.warmPoolRef.name` | string | 默认认领的 WorkspaceWarmPool。 |

### `defaults.env` {#defaults-env}

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `defaults.env.storage.storageClassName` | string | WorkspaceEnvironment 卷的默认 StorageClass。 |
| `defaults.env.storage.volumeMode` | string | `Filesystem` 或 `Block`。 |

### `defaults.rules[]` {#defaults-rules}

每条规则包含[规则匹配器](#rule-matcher)字段、一个包含 `defaults.workspace` 字段的 `workspace` 叠加，以及一个包含 `defaults.env` 字段的 `env` 叠加。

## `rollouts` {#rollouts}

渐进式发布标志。每个标志的形式为 `{default, rules[]}`。第一条匹配的规则胜出。省略 `default` 时，该标志回退到基础字段。每条规则包含[规则匹配器](#rule-matcher)字段以及 `value`。rollout 如何工作，见[渐进式发布](../configuration/rollouts.md)。

| 字段 | 值类型 | 覆盖 | 允许的值 |
| --- | --- | --- | --- |
| `rollouts.homeVolumeMode` | string | Workspace 未设置时的 home 卷模式 | `Filesystem`、`Block` |
| `rollouts.runnerImage` | string | `runtime.runnerImage`（在 defaults 之后） | 非空白 |
| `rollouts.rcKubeImage` | string | `runtime.rcKubeImage` | 非空白 |
| `rollouts.lxcfsDir` | string | `runtime.lxcfsDir` | 空（禁用 LXCFS）或绝对路径 |
| `rollouts.dockerDinDImage` | string | `docker.dindImage` | 非空白 |
| `rollouts.dockerStorageVolumeMode` | string | `docker.storageVolumeMode` | `filesystem`、`block` |
| `rollouts.archiveKopiaImage` | string | `storageArchive.kopia.image` | 非空白 |
| `rollouts.archiveRestoreParallel` | int | `storageArchive.restoreParallel` | 正数 |
| `rollouts.archiveRestoreMode` | string | `storageArchive.restoreMode` | `pod`、`job` |
| `rollouts.archiveFormat` | string | `storageArchive.format` | `kopia`、`ext4-block`、`volume-snapshot` |
| `rollouts.archiveAfterSuspended` | duration | `storageArchive.afterSuspended` | 非负数 |
| `rollouts.features.<name>` | bool | 一个具名的功能开关 | `true`、`false`。目前只读取 `features.dockerLazy`（覆盖 `docker.lazy`）。 |

## 规则匹配器 {#rule-matcher}

`defaults.rules[]` 和每条 rollout 规则共享这些字段。所有已设置的字段都必须匹配（逻辑与）。空字段匹配所有对象。

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `name` | string | 必填。在其列表内唯一。显示在指标、归因和 rollouts Pod 注解中。 |
| `matchNamespaces` | []string | 匹配命名空间的 glob 模式（Go `path.Match`）。 |
| `matchRuntimeClasses` | []string | 匹配 RuntimeClass 名称的 glob 模式。 |
| `matchLabels` | map[string]string | 必须以这些值存在的标签。 |
| `matchAnnotations` | map[string]string | 必须以这些值存在的注解。 |
| `when` | string | CEL 布尔表达式，开销上限为 `1000`。变量：`name`、`uid`、`runtimeClass`、`labels`、`annotations`、`hasGPU`、`hasResourceClaims`，以及同样包含 `namespace` 的 map `workspace` 和 `env`。编译错误会让文档失败。 |
| `percentage` | int | `0` 到 `100`。省略表示所有匹配的对象。 |
| `bucketBy` | string | `percentage` 的稳定哈希键：`workspace.uid`（默认）、`workspace.name`、`namespace`、`label:<key>` 或 `annotation:<key>`。缺少对应的标签或注解时回退到 UID。 |

来源：[`defaults.go`](../../../../internal/managerconfig/defaults.go)、[`rollout.go`](../../../../internal/managerconfig/rollout.go) 和 [`cel.go`](../../../../internal/managerconfig/cel.go)。

## ConfigMap 标志 {#configmap-flags}

| 标志 | 默认值 | 说明 |
| --- | --- | --- |
| `--configmap-name` | `rc-manager-config` | manager 命名空间（`POD_NAMESPACE`）中的 ConfigMap。设为空值会禁用 ConfigMap 加载。 |
| `--configmap-key` | `config.yaml` | 存放文档的数据键。 |
| `--configmap-required` | `false` | ConfigMap 不存在时启动失败。 |
