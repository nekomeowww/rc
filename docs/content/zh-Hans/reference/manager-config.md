# rc-manager-config 字段

`rc-manager-config`（`apiVersion: config.rc.ayaka.io/v1alpha1`）完整字段参考。文档配置、热加载行为与常见示例见 [rc-manager-config](../configuration/manager-config.md)。

表格约定：

- **字段：** `config.yaml` 内的 YAML 路径。
- **默认值：** <RcManager>manager</RcManager> 内置默认值（<TechHelm>Helm chart</TechHelm> 会覆盖部分字段，见 [Helm Chart](../configuration/helm.md#manager-configuration)）。
- **标志 / 环境变量：** 显式设置时优先于文档的 CLI 标志或 `RC_ARCHIVE_*` 环境变量；“无”表示仅能通过 ConfigMap 配置。

取值规则：

- 空字符串视为未设置，保持下层配置不变。
- 指针类型字段（`*bool`、`*int`）会保留显式的 `false` 或 `0`。
- 时长遵循 <TechGo /> 语法（`15m`、`1h`、`24h`）；资源量遵循 <Kubernetes /> 语法（`20Gi`、`500m`）。
- 严格模式解码会拒绝包含任意未知键的整份文档。

源码：Go 类型见 [`internal/managerconfig/types.go`](../../../../internal/managerconfig/types.go)、[`defaults.go`](../../../../internal/managerconfig/defaults.go) 与 [`rollout.go`](../../../../internal/managerconfig/rollout.go)；参数映射见 [`cmd/rc-manager/options_config.go`](../../../../cmd/rc-manager/options_config.go)；完整示例见 [`config/manager/manager_config.example.yaml`](../../../../config/manager/manager_config.example.yaml)。

## 顶层 {#top-level}

| 字段 | 类型 | 默认值 | 说明 |
| --- | --- | --- | --- |
| `apiVersion` | string | `config.rc.ayaka.io/v1alpha1` | Schema 版本（其他取值一律拒绝；Helm chart 自动注入）。 |
| `runtime` | object | | [运行时镜像与宿主机目录](#runtime)。 |
| `lifecycle` | object | | [保留期限](#lifecycle)。 |
| `docker` | object | | [Docker-in-Docker sidecar](#docker)。 |
| `needy` | object | | [needy Actor](#needy)（仅启动时读取）。 |
| `storageArchive` | object | | [home 卷归档](#storagearchive)。 |
| `gpu` | object | | [GPU 分配](#gpu)。 |
| `dataPlane` | object | | [数据面身份](#dataplane)。 |
| `defaults` | object | | [单对象默认值与条件规则](#defaults)。 |
| `rollouts` | object | | [渐进式发布标志](#rollouts)。 |

## `runtime` {#runtime}

用于 <RcWorkspacePod /> 的默认镜像与宿主机目录。

| 字段 | 类型 | 默认值 | 标志 / 环境变量 | 说明 |
| --- | --- | --- | --- | --- |
| `runtime.runnerImage` | string | `ghcr.io/nekomeowww/rc/runner:latest` | `--runner-image` | <RcWorkspace /> 未设 `spec.image` 且无 Home 环境时的 <TechLinux /> <RcRunnerImage>runner 镜像</RcRunnerImage>（不能为空）。<RcRepository /> 与 <RcWorktree /> Job 仅在 manager 启动时读取一次。 |
| `runtime.windowsRunnerImage` | string | `""` | `--windows-runner-image` | <TechWindows /> Workspace 的 runner 镜像。 |
| `runtime.darwinRunnerImage` | string | `""` | `--darwin-runner-image` | <TechMacOS>macOS</TechMacOS>（`darwin`）Workspace 的 runner 镜像。 |
| `runtime.darwinWorkspaceRoot` | string | `""` | `--darwin-workspace-root` | macOS 工作节点存放 Workspace home 的宿主机绝对路径；设置前 Darwin Workspace 阻塞于 `DarwinWorkspaceRootRequired`。 |
| `runtime.lxcfsDir` | string | `""` | `--lxcfs-dir` | <TechLXCFS /> 服务的宿主机绝对目录（如 `/var/lib/lxcfs`）；为空时禁用 LXCFS 挂载。 |
| `runtime.rcKubeImage` | string | `ghcr.io/nekomeowww/rc/rc-kube:<release>`（开发构建为 `latest`） | `--rc-kube-image` | 通过 <KubernetesImageVolume /> 挂载以向 Linux Pod 注入 `rc-kube` 与 `tini` 的镜像。 |
| `runtime.envToolsImage` | string | `ghcr.io/nekomeowww/rc/env-tools:<release>`（开发构建为 `latest`） | `--env-tools-image` | 挂载至 <RcWorkspaceEnvironment /> 构建 Pod 的工具镜像。 |
| `runtime.podLevelResources` | bool | `false` | `--enable-pod-level-resources` | 在 Workspace Pod 上写入 Pod 级 `spec.resources`，使运行时与 sidecar 共享 Pod 资源配额（需 Kubernetes 支持 Pod 级资源）。 |
| `runtime.hotMounts` | bool | `false`（Helm chart 按 `rcNode.enabled` 设置） | `--enable-hot-mounts` | 为运行时支持 Worktree 热挂载的 Linux Workspace Pod 加入 `rc-node` 的热挂载总线（[ADR 0018](../../../adr/0018-hot-mount-worktrees-through-a-node-plugin.md)）。只有当 `rc-node` 运行在每个运行 Linux Workspace 的节点上时才开启：没有 `rc-node` 的节点上，kubelet 无法启动带总线的 Pod。关闭时，Worktree 挂载为静态 Pod 卷。 |

若节点未运行 LXCFS 却设置了 `lxcfsDir`，kubelet 会报 `FailedMount`；可通过 [`rollouts.lxcfsDir`](#rollouts) 按运行时关闭。

## `lifecycle` {#lifecycle}

自动保留与清理期限（无对应 CLI 标志）。

| 字段 | 类型 | 默认值 | 说明 |
| --- | --- | --- | --- |
| `lifecycle.workspaceStartTimeout` | duration | `1h` | 启动中的 Workspace 转为 `Ready` 前的最短空闲宽限期（须为正数）。 |
| `lifecycle.temporaryWorkspaceStartTimeout` | duration | `15m` | <RcTemporaryWorkspace>临时 Workspace</RcTemporaryWorkspace>（如 `rcctl run` 创建）在无执行记录时的最长存活时间（须为正数）。 |
| `lifecycle.temporaryWorkspaceCleanupDelay` | duration | `5m` | 临时 Workspace 内进程全部退出后、执行删除前的宽限期（须为正数）。 |

## `docker` {#docker}

单 Workspace 的 <TechDocker>Docker-in-Docker</TechDocker> sidecar（`Workspace.spec.docker`）。

| 字段 | 类型 | 默认值 | 标志 / 环境变量 | 说明 |
| --- | --- | --- | --- | --- |
| `docker.runtimeClass` | string | `""` | `--docker-runtime-class` | 启用 Docker 且未设 `spec.runtimeClassName` 的 Linux Workspace 所分配的 <KubernetesRuntimeClass />（如 `kata-clh-runtime-rs`），优先于 `defaults.workspace.runtimeClassName`。 |
| `docker.allowUnsafeDefaultRuntime` | bool | `false` | `--docker-allow-unsafe-default-runtime` | 允许在宿主机内核上运行特权 Docker（`UnsafePrivileged`，即 <TechRunc /> 内置模式）的 Feature Gate；关闭时解析失败（`FeatureGateRefused`）。严禁用于多租户集群。 |
| `docker.dindImage` | string | `docker:28-dind` | `--docker-dind-image` | Docker-in-Docker sidecar 镜像（Helm chart 设为 `docker:29-dind`）。 |
| `docker.storageClass` | string | `""` | `--docker-storage-class` | `/var/lib/docker` 卷的 <KubernetesStorageClass />；为空时，临时 Workspace 使用 `emptyDir`，未指定 StorageClass 的持久 Docker 卷使用集群默认 StorageClass（[`internal/k8s/podspec/docker.go`](../../../../internal/k8s/podspec/docker.go)、[`infra.go`](../../../../internal/objects/workspaces/workspace/infra.go)）。 |
| `docker.storageVolumeMode` | string | `filesystem` | `--docker-storage-volume-mode` | `filesystem` 或 `block`（`block` 适用于 <TechKata>Kata</TechKata> `virtio-blk`）。 |
| `docker.defaultStorage` | quantity | `20Gi` | `--docker-default-storage` | Docker <KubernetesPVC /> 容量（须为正数）。 |
| `docker.registryMirror` | string | `""` | `--docker-registry-mirror` | 传递给 `dockerd` 的拉取代理镜像仓库 URL。 |
| `docker.lazy` | bool | `false` | `--docker-lazy` | 在首次连接 Docker socket 时按需拉起 `dockerd`，而非随 Pod 启动。 |

`docker.nodeSelector` 与 `docker.tolerations` 已移除：严格解码会直接拒绝，`rcctl doctor` 亦会告警。请在匹配 Docker RuntimeClass 的 [RuntimeDefinition](../configuration/runtime-definitions.md) 中声明节点调度规则。

## `needy` {#needy}

[needy Actor](../configuration/components.md#needy-actors) 与执行器 Workspace 配置。`image` 为空时关闭。**仅在 manager 启动时读取**——任意改动 `needy` 字段的热加载均会整体被拒。

| 字段 | 类型 | 默认值 | 标志 / 环境变量 | 说明 |
| --- | --- | --- | --- | --- |
| `needy.image` | string | `""` | `--needy-image` | 提供 `needy` 的镜像，用于守护进程、<RcActor /> runner 及向执行器 Workspace 注入二进制。 |
| `needy.kvmGroup` | int64 | `0` | `--needy-kvm-group` | <TechKVM /> 节点上 `/dev/kvm` 所属用户组（`0` 不添加附加组，不可为负）；对应 Helm value `needyKvmGroup`。 |
| `needy.controllerNamespace` | string | `POD_NAMESPACE` | `--needy-controller-namespace` | needy NetworkPolicy 放行访问各守护进程的 manager <KubernetesNamespace>命名空间</KubernetesNamespace>；为空时不放行任何 manager Pod。 |
| `needy.kvmResource` | string | `""` | `--needy-kvm-resource` | 暴露 `/dev/kvm` 的扩展资源名；`daemonKvm` 为 `true` 时必填。 |
| `needy.kvmNodeSelector` | map[string]string | `{}` | `--needy-kvm-node-selector` | 需要 KVM 的 Pod 节点选择器。 |
| `needy.kvmTolerations` | []Toleration | `[]` | `--needy-kvm-tolerations` | 需要 KVM 的 Pod 容忍度。 |
| `needy.daemonKvm` | bool | `false` | `--needy-daemon-kvm` | 将守护进程调度至 KVM 节点以本地执行镜像构建步骤。 |
| `needy.daemonStorageClass` | string | `""` | `--needy-daemon-storage-class` | 守护进程状态 PVC 的 StorageClass；为空时使用 `emptyDir`（重启丢失运行历史）。 |
| `needy.gatewayBlockCIDRs` | []string | `["10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16"]` | `--needy-gateway-block-cidrs` | Actor 出口网关拒绝访问的有效 CIDR 列表（如集群 Pod、Service 与节点网段）。 |
| `needy.networkPolicies` | bool | `false` | `--needy-network-policies` | 由 manager 维护守护进程与 Actor runner 的 NetworkPolicy（需支持策略执行的 CNI）。 |

## `storageArchive` {#storagearchive}

将已挂起 Workspace 的 home 卷归档至兼容 <TechS3 /> 的对象存储或 CSI <KubernetesVolumeSnapshot />（[存储与 S3 归档](../guide/operate/storage-archive.md)）。默认值见 [`internal/objects/workspaces/archive/config.go`](../../../../internal/objects/workspaces/archive/config.go)；环境变量叠加见 [`options_config.go`](../../../../cmd/rc-manager/options_config.go) 中的 `archiveEnvironment`。

| 字段 | 类型 | 默认值 | 标志 / 环境变量 | 说明 |
| --- | --- | --- | --- | --- |
| `storageArchive.clusterName` | string | `""` | `RC_ARCHIVE_CLUSTER_NAME` | 写入 S3 对象键前缀的集群标识。 |
| `storageArchive.bucket` | string | `""` | `RC_ARCHIVE_S3_BUCKET` | 存放 home 卷归档的 S3 存储桶。 |
| `storageArchive.region` | string | `""` | `RC_ARCHIVE_AWS_REGION` | 存储桶所属区域。 |
| `storageArchive.endpoint` | string | `""` | `RC_ARCHIVE_S3_ENDPOINT` | 自定义兼容 S3 端点 URL（使用 AWS S3 时留空）。 |
| `storageArchive.disableTLS` | bool | `false` | `RC_ARCHIVE_S3_DISABLE_TLS` | 禁用到端点的 TLS（仅限本地/开发端点）。 |
| `storageArchive.accessRoleARN` | string | `""` | `RC_ARCHIVE_ACCESS_ROLE_ARN` | 通过 STS 扮演的 IAM 角色 ARN，用于签发单 Workspace、限定前缀的临时凭据。 |
| `storageArchive.afterSuspended` | duration | `1h` | `RC_ARCHIVE_AFTER_SUSPENDED` | Workspace 挂起后触发 home 归档的等待时长（不可为负）。 |
| `storageArchive.sessionDuration` | duration | `1h` | `RC_ARCHIVE_SESSION_DURATION` | STS `AssumeRole` 会话有效期（`15m` 至 `12h`）。 |
| `storageArchive.format` | string | `kopia` | `RC_ARCHIVE_FORMAT` | `kopia`（文件级增量）、`ext4-block`（原始 `Block` PVC 已分配 ext4 块，zstd 压缩）或 `volume-snapshot`（CSI VolumeSnapshot，不经 S3 传输）。 |
| `storageArchive.restoreMode` | string | `pod` | `RC_ARCHIVE_RESTORE_MODE` | 唤醒时 S3 恢复位置：`pod`（唤醒 Pod 内的 init 容器）或 `job`（创建 Pod 前执行的独立 `runc` <KubernetesJob />）。 |
| `storageArchive.restoreParallel` | int | `8` | `RC_ARCHIVE_RESTORE_PARALLEL` | Kopia 恢复并发度（须为正数）。 |
| `storageArchive.blockArchiveImage` | string | `ghcr.io/nekomeowww/rc/block-archive:<release>` | `RC_ARCHIVE_BLOCK_ARCHIVE_IMAGE` | `ext4-block` 归档与恢复 Job 使用的镜像。 |
| `storageArchive.holdImage` | string | `registry.k8s.io/pause:3.10` | `RC_ARCHIVE_HOLD_IMAGE` | 归档 Job 运行期间用于占位节点本地 PVC 的轻量暂停镜像。 |
| `storageArchive.kopia` | object | | | 见 [`storageArchive.kopia`](#storagearchive-kopia)。 |
| `storageArchive.volumeSnapshot` | object | | | 见 [`storageArchive.volumeSnapshot`](#storagearchive-volumesnapshot)。 |
| `storageArchive.kopiaImage` | string | `""` | | 已弃用，请改用 `kopia.image`。 |
| `storageArchive.kopiaResources` | object | 无 | | 已弃用，请改用 `kopia.resources`（字段：`cpuRequest`、`memoryRequest`、`cpuLimit`、`memoryLimit`）。 |

### `storageArchive.kopia` {#storagearchive-kopia}

| 字段 | 类型 | 默认值 | 标志 / 环境变量 | 说明 |
| --- | --- | --- | --- | --- |
| `storageArchive.kopia.image` | string | `kopia/kopia:0.22.3` | `RC_ARCHIVE_KOPIA_IMAGE` | 归档与恢复所用的 Kopia 镜像。 |
| `storageArchive.kopia.resources` | ResourceRequirements | requests `100m` CPU、`256Mi` 内存；limits `2` CPU、`2Gi` 内存 | `RC_ARCHIVE_KOPIA_CPU_REQUEST`、`RC_ARCHIVE_KOPIA_MEMORY_REQUEST`、`RC_ARCHIVE_KOPIA_CPU_LIMIT`、`RC_ARCHIVE_KOPIA_MEMORY_LIMIT` | Kopia 容器资源配额（各项均须为正数）。 |
| `storageArchive.kopia.contentCacheMB` | int | `512` | `RC_ARCHIVE_KOPIA_CONTENT_CACHE_MB` | Kopia 内容缓存上限（MiB，须为正数）。 |
| `storageArchive.kopia.metadataCacheMB` | int | `256` | `RC_ARCHIVE_KOPIA_METADATA_CACHE_MB` | Kopia 元数据缓存上限（MiB，须为正数）。 |
| `storageArchive.kopia.tmpfsSize` | quantity | `2Gi` | `RC_ARCHIVE_KOPIA_TMPFS_SIZE` | Kopia 缓存与临时文件所用的内存型 `emptyDir` 容量上限（须为正数）。 |
| `storageArchive.kopia.extraArgs` | []string | `[]` | | 传给 Kopia 命令的额外参数（各项不可为空）。 |
| `storageArchive.kopia.extraEnvs` | []EnvVar | `[]` | | Kopia 容器的额外环境变量（每项须含 `name`）。 |

### `storageArchive.volumeSnapshot` {#storagearchive-volumesnapshot}

当 `format` 为 `volume-snapshot` 或 Workspace 指定了 `spec.storage.archive.volumeSnapshot` 时生效（Workspace 级字段可逐项覆盖）。

| 字段 | 类型 | 默认值 | 说明 |
| --- | --- | --- | --- |
| `storageArchive.volumeSnapshot.snapshotClassName` | string | `""` | Home 快照使用的 VolumeSnapshotClass（留空采用集群默认）。 |
| `storageArchive.volumeSnapshot.keepLatest` | int | `2` | 每次归档后按 Workspace 保留的就绪快照数（`1`–`10`）。 |
| `storageArchive.volumeSnapshot.restoreStorageClassName` | string | `""` | 仅用于从快照恢复 home PVC 的 StorageClass；新建空 home 沿用常规 StorageClass。 |
| `storageArchive.volumeSnapshot.fallbackStorageClassName` | string | `""` | 从快照制备 PVC 报 `ProvisioningFailed` 时重试使用的回退 StorageClass。 |

### 机密的归档设置 {#secret-archive-settings}

仅通过环境变量读取，绝不写入 `rc-manager-config`：`RC_ARCHIVE_REPO_PASSWORD_SECRET`、`RC_ARCHIVE_STATIC_ACCESS_KEY_ID`、`RC_ARCHIVE_STATIC_SECRET_ACCESS_KEY`。请从 Kubernetes <KubernetesSecret /> 注入。

## `gpu` {#gpu}

控制 `Workspace.spec.gpu` 到 Pod 资源的映射方式。

| 字段 | 类型 | 默认值 | 标志 / 环境变量 | 说明 |
| --- | --- | --- | --- | --- |
| `gpu.mode` | string | `Extended` | 无 | `Extended`（requests/limits 中的设备插件扩展资源）或 `DRA`（Workspace 拥有的 `resource.k8s.io/v1` `ResourceClaimTemplate`）。 |
| `gpu.resource` | string | `nvidia.com/gpu` | `--gpu-resource` | `Extended` 模式下对应 `spec.gpu.count` 的扩展资源。 |
| `gpu.memoryResource` | string | `nvidia.com/gpumem` | `--gpu-memory-resource` | `Extended` 模式下对应 `spec.gpu.memory` 的扩展资源（向上取整至整 MiB）。 |
| `gpu.coresResource` | string | `nvidia.com/gpucores` | `--gpu-cores-resource` | `Extended` 模式下对应 `spec.gpu.cores`（百分比）的扩展资源。 |
| `gpu.dra.deviceClassName` | string | `""` | 无 | Workspace 未设 `spec.gpu.deviceClassName` 时使用的默认 <KubernetesDRA /> DeviceClass；`mode` 为 `DRA` 时必填。 |
| `gpu.dra.driverType` | string | `HostDevice` | 无 | `HostDevice`（宿主机设备节点，适用于 `runc`、<TechSysbox />、<TechGvisor />）或 `VFIO`（PCIe 直通，适用于 <TechKata>Kata</TechKata>）；决定工作负载在 <RcRuntimeDefinition /> 中所需的 GPU 能力模式。 |
| `gpu.dra.memoryCapacityKey` | string | `memory` | 无 | 由 `spec.gpu.memory` 填充的 DRA 容量键。 |
| `gpu.dra.coresCapacityKey` | string | `cores` | 无 | 由 `spec.gpu.cores` 填充的 DRA 容量键。 |

## `dataPlane` {#dataplane}

Workspace <RcDatad /> 服务的 SPIFFE 身份配置（[Data Plane Gateway 与 mTLS](../guide/operate/security/sandbox-gateway.md)）。

| 字段 | 类型 | 默认值 | 标志 / 环境变量 | 说明 |
| --- | --- | --- | --- | --- |
| `dataPlane.gatewaySPIFFEID` | string | `""` | `--data-plane-gateway-spiffe-id` | <RcSandboxGateway /> 的 SPIFFE ID。Workspace datad 服务仅接受该 ID 的 mTLS 连接；为空时启用 `spec.dataPlane.enabled: true` 的 Workspace 会失败。 |
| `dataPlane.spiffeSocketDir` | string | 为空时为 `/spiffe-workload-api` | `--data-plane-spiffe-socket-dir` | Workspace Pod 中 SPIFFE 卷挂载路径（`CSI` 模式为 Workload API socket 目录，`PodCertificate` 模式为凭据目录）。 |
| `dataPlane.podCertificateSigner` | string | `""` | `--data-plane-pod-certificate-signer` | Kubernetes `PodCertificateRequest` 签发器（如 `spiffe.io/spire`）；设置后 Pod 改用投射 Pod 证书（`PodCertificate` 模式）而非 `csi.spiffe.io` socket（`CSI` 模式）。Kata 仅支持 `PodCertificate`。 |

## `defaults` {#defaults}

Workspace 或 WorkspaceEnvironment 省略字段时的回退默认值及有序条件规则（所有匹配规则按列表顺序依次生效；无对应 CLI 标志）。

### `defaults.workspace` {#defaults-workspace}

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `defaults.workspace.image` | string | 默认 Linux runner 镜像（优先于 `runtime.runnerImage`）。 |
| `defaults.workspace.runtimeClassName` | string | 默认 RuntimeClass。 |
| `defaults.workspace.automountServiceAccountToken` | bool | 默认 <KubernetesServiceAccount /> token 自动挂载开关；仅对 Linux 与原生 Windows Workspace 生效，Darwin 与 Hyper-V 虚拟机除非显式设置否则保持 `false`。 |
| `defaults.workspace.storage.storageClassName` | string | 默认 home StorageClass。 |
| `defaults.workspace.storage.volumeMode` | string | `Filesystem` 或 `Block`。 |
| `defaults.workspace.docker.enabled` | bool | 在 Linux Workspace 上默认启用 Docker（须配置 `docker.runtimeClass` 或 `docker.allowUnsafeDefaultRuntime`）。 |
| `defaults.workspace.warmPoolRef.name` | string | 默认认领的 <RcWorkspaceWarmPool />。 |

### `defaults.env` {#defaults-env}

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `defaults.env.storage.storageClassName` | string | WorkspaceEnvironment 卷的默认 StorageClass。 |
| `defaults.env.storage.volumeMode` | string | `Filesystem` 或 `Block`。 |

### `defaults.rules[]` {#defaults-rules}

每条规则由[规则匹配器](#rule-matcher)字段、`workspace` 叠加（同 `defaults.workspace` 结构）和 `env` 叠加（同 `defaults.env` 结构）组成。

## `rollouts` {#rollouts}

渐进式发布标志，结构为 `{default, rules[]}`，按列表顺序取首条匹配规则（省略 `default` 则回退至基础字段）。每条规则包含[规则匹配器](#rule-matcher)字段与 `value`。详见[渐进式发布](../configuration/rollouts.md)。

| 字段 | 值类型 | 覆盖目标 | 允许取值 |
| --- | --- | --- | --- |
| `rollouts.homeVolumeMode` | string | Workspace 未设时的 home 卷模式 | `Filesystem`、`Block` |
| `rollouts.runnerImage` | string | `runtime.runnerImage`（晚于 defaults） | 非空白 |
| `rollouts.rcKubeImage` | string | `runtime.rcKubeImage` | 非空白 |
| `rollouts.lxcfsDir` | string | `runtime.lxcfsDir` | 空字符串（禁用 LXCFS）或绝对路径 |
| `rollouts.dockerDinDImage` | string | `docker.dindImage` | 非空白 |
| `rollouts.dockerStorageVolumeMode` | string | `docker.storageVolumeMode` | `filesystem`、`block` |
| `rollouts.archiveKopiaImage` | string | `storageArchive.kopia.image` | 非空白 |
| `rollouts.archiveRestoreParallel` | int | `storageArchive.restoreParallel` | 正数 |
| `rollouts.archiveRestoreMode` | string | `storageArchive.restoreMode` | `pod`、`job` |
| `rollouts.archiveFormat` | string | `storageArchive.format` | `kopia`、`ext4-block`、`volume-snapshot` |
| `rollouts.archiveAfterSuspended` | duration | `storageArchive.afterSuspended` | 非负数 |
| `rollouts.features.<name>` | bool | 具名功能开关 | `true`、`false`（当前仅消费覆盖 `docker.lazy` 的 `features.dockerLazy`） |

## 规则匹配器 {#rule-matcher}

由 `defaults.rules[]` 与全部 rollout 规则共用。所有已设字段均须同时匹配（逻辑与），空字段匹配全部对象。源码：[`defaults.go`](../../../../internal/managerconfig/defaults.go)、[`rollout.go`](../../../../internal/managerconfig/rollout.go)、[`cel.go`](../../../../internal/managerconfig/cel.go)。

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `name` | string | 必填，列表内唯一；记录于指标、决策归因与 Pod rollouts 注解。 |
| `matchNamespaces` | []string | 匹配命名空间的 glob 模式（`path.Match`）。 |
| `matchRuntimeClasses` | []string | 匹配 RuntimeClass 名称的 glob 模式。 |
| `matchLabels` | map[string]string | 必须以指定值存在的精确标签。 |
| `matchAnnotations` | map[string]string | 必须以指定值存在的精确注解。 |
| `when` | string | CEL 布尔表达式（开销上限 `1000`）；可用变量：`name`、`uid`、`runtimeClass`、`labels`、`annotations`、`hasGPU`、`hasResourceClaims`，以及含 `namespace` 的 map `workspace` 与 `env`。编译错误将拒绝整份文档。 |
| `percentage` | int | `0`–`100`（省略表示全部匹配对象）。 |
| `bucketBy` | string | `percentage` 的稳定哈希键：`workspace.uid`（默认）、`workspace.name`、`namespace`、`label:<key>` 或 `annotation:<key>`。缺失指定标签或注解时回退至 UID。 |

## ConfigMap 标志 {#configmap-flags}

| 标志 | 默认值 | 说明 |
| --- | --- | --- |
| `--configmap-name` | `rc-manager-config` | manager 命名空间（`POD_NAMESPACE`）中的 <KubernetesConfigMap /> 名称；设为空值将禁用 ConfigMap 加载。 |
| `--configmap-key` | `config.yaml` | 存放文档的数据键。 |
| `--configmap-required` | `false` | ConfigMap 不存在时阻止 manager 启动。 |
