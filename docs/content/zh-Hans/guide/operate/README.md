# 运维

本页是运维章节的导航：在[安装](../deploy/installation.md)之后，日常运行 rc 集群所需的各篇指南。

每篇指南讲解一项能力：它做什么、如何开启、如何确认它正常工作，以及如何排查问题。逐字段的设置见[配置](../../configuration/README.md)和[参考](../../reference/README.md)页面。

## 能力 {#capabilities}

| 指南 | 用途 |
| --- | --- |
| [GPU](../deploy/features/gpu.md) | 通过设备插件、HAMi 或 <KubernetesDRA /> 为 <RcWorkspace /> 提供整卡或共享 GPU，并在 <TechDocker>Docker-in-Docker</TechDocker> 中使用它们 |
| [存储卷](storage-volumes.md) | 了解 rc 会创建哪些 <KubernetesPVC />，选择 `Filesystem` 或 `Block`，并检查 <KubernetesStorageClass /> 要求 |
| [存储归档](storage-archive.md) | 把空闲的 home 卷释放到 <TechS3 />（`kopia`、`ext4-block`）或 <KubernetesCSI /> <KubernetesVolumeSnapshot />，并在启动时恢复 |
| [运行时](../deploy/runtimes/README.md)（位于“部署”下） | 在 `runc`、<TechGvisor />、<TechKata>Kata</TechKata> CLH 或 <TechSysbox /> 上运行 Workspace，并规划 Kata <KubernetesNode>节点</KubernetesNode>规格 |
| [预热池](warm-pools.md) | 保留预先启动的 <KubernetesPod /> 和 PVC，让全新的 Workspace 在一秒内就绪 |
| [LXCFS](../deploy/features/lxcfs.md) | 让每个 `runc` 容器在 `/proc` 中看到自己的 CPU 和内存 |
| [镜像仓库与升级](registries-and-upgrades.md) | 把镜像同步到私有镜像仓库，升级 <KubernetesCRD /> 和控制器，以及回滚 |

## 日常运维 {#day-to-day-operations}

| 指南 | 用途 |
| --- | --- |
| [可观测性](observability.md) | 抓取 `:8443/metrics`，导出 <TechOpenTelemetry />（`OTEL_EXPORTER_OTLP_*`），并基于指标告警 |
| [性能](performance.md) | 查看延迟基线和调优手段 |
| [Doctor](doctor.md) | 用 `rcctl doctor` 诊断 <KubernetesPVC />、过期状态、缺失的 <KubernetesPod /> 和删除阻塞 |
| [升级 runner 镜像](#upgrade-runner-images) | 把 <RcWorkspace /> 迁移到新的 <RcRunnerImage>runner 镜像</RcRunnerImage> |
| [构建自定义 Linux 镜像](#build-a-custom-linux-image) | 制作你自己的 runner 镜像 |
| [调度运行时 Pod](#place-runtime-pods) | 用<KubernetesNode>节点</KubernetesNode>选择器、容忍度、优先级类和 Pod 元数据调度 Workspace Pod |

## 相关页面 {#related-pages}

| 任务 | 页面 |
| --- | --- |
| 修改 `rc-manager-config` 字段并热加载 | [`rc-manager-config`](../../configuration/manager-config.md) |
| 按群组或百分比渐进发布运行时、存储或镜像变更 | [渐进式发布](../../configuration/rollouts.md) |
| 部署带 SPIFFE mTLS 的 `rc-data-plane-gateway`（`execd`、`envd`、<TechSSH />） | [Sandbox Gateway 与 mTLS](security/sandbox-gateway.md) |
| 规划新集群，或检查操作系统与运行时的兼容性 | [部署](../deploy/README.md)，[支持矩阵](../deploy/support-matrix.md) |

## 避开常见陷阱 {#avoid-common-traps}

> [!WARNING]
> 升级或规划节点规格之前，请检查以下几点。前两点会导致集群不可用。

1. **必须支持 `ImageVolume`。** `rc` `v0.52.2` 及更高版本通过 `ImageVolume` 挂载 `rc-kube`、`tini` 和 `env-tools`，没有 init 容器回退方案。请先升级工作<KubernetesNode>节点</KubernetesNode>。见[支持矩阵](../deploy/support-matrix.md#kubernetes-and-cluster-requirements)。
2. **<TechKata>Kata</TechKata> 的内存取决于 `limits.memory`。** Cloud Hypervisor 给 guest 分配的内存最多可达 <KubernetesPod /> 内存 `limits` 的总和（包括 `dockerd` sidecar），而不是 `requests.memory`。请按 `limits.memory` 总量规划 <TechKVM /> 节点，并保持 `reclaim_guest_freed_memory = true` 和 `runtime.podLevelResources: true`。见[规划 Kata 节点](../deploy/runtimes/kata.md#size-kata-nodes-for-limits-memory)。
3. **迁移 TopoLVM Workspace 之前先归档。** 节点本地的 `topolvm-thin` <KubernetesPVC /> 固定在一个节点上。不经归档就迁移挂起的 <RcWorkspace />，会让它的 Pod 和归档辅助 <KubernetesJob /> 卡住。请让 TopoLVM 的 `deviceTolerations` 与带污点的节点池匹配。见[安全地运行 TopoLVM](storage-archive.md#run-topolvm-safely)。
4. **在 Job 中恢复 <TechGvisor /> 归档，并限制缓存大小。** 把 `gvisor` 路由到 `archiveRestoreMode: job`（一个原生 `runc` Job），以避开 Sentry 的系统调用开销；设置 `restoreParallel: 16`，并限制 `contentCacheMB`、`metadataCacheMB`、`tmpfsSize` 和 `kopia.resources.limits.memory`。见[为什么这样设置](storage-archive.md#why-these-settings)。
5. **在只有 Kata 或 gVisor 的集群上不要设置 `runtime.lxcfsDir`。** 缺少 `/var/lib/lxcfs` 会导致 `FailedMount`。在混合集群上，用 `rollouts.lxcfsDir` 为 `kata-*` 和 `gvisor` 清除该值。见 [LXCFS](../deploy/features/lxcfs.md)。
6. **Kata 搭配 SPIFFE mTLS 需要 `PodCertificateRequest`。** 宿主机的 `spire-agent.sock` 无法穿过 `virtio-fs`。请同时设置 `managerConfig.config.dataPlane.podCertificateSigner: spiffe.io/spire` 和 `dataPlaneGateway.spiffe.mode: podCertificate`。见 [Sandbox Gateway](security/sandbox-gateway.md)。
7. **预热池只加速全新创建。** `WorkspaceWarmPool` 不会加速 `WarmSuspended` <RcWorkspace /> 的唤醒，只服务一个命名空间，会让 `spec.dataPlane.enabled: true` 的 Workspace 冷创建，并且在 Kata 上要求 `spec.resources` 完全一致。见[预热池](warm-pools.md)。

## 升级 runner 镜像 {#upgrade-runner-images}

空白 <RcWorkspace /> 使用 `spec.image`；`spec.image` 为空时使用 `runtime.runnerImage`。如果 Workspace 运行期间生效的镜像发生变化，<KubernetesPod /> 会保留当前镜像，并报告 `Outdated=True`，原因为 `ImageChangePending`。新镜像在下次启动时生效。`status.runtimeImage` 显示正在使用的镜像。从 `WorkspaceEnvironment` 创建的 Workspace 保留该<RcEnvironmentRevision>修订版本</RcEnvironmentRevision>的镜像。

```sh
kubectl patch workspace dev --type merge -p '{"spec":{"image":"ghcr.io/nekomeowww/rc/runner:<version>"}}'
rcctl workspace stop dev && rcctl workspace start dev
```

## 构建自定义 Linux 镜像 {#build-a-custom-linux-image}

在 <TechLinux /> 上（`v0.52.2` 及更高版本），控制器从只读的 `ImageVolume`（`runtime.rcKubeImage`）把 `rc-kube` 和 `tini` 挂载到每个 `Workspace` 和 `WorkspaceEnvironment` Pod 的 `/opt/rc/bin`。`WorkspaceEnvironment` Build（构建）Pod 还会把 `runtime.envToolsImage`（`pixi`、`proto`、`mise`、CA 证书包）挂载到 `/opt/rc/env-tools`。

由于 `rc` 会注入 `rc-kube` 和 `tini`，自定义 Linux 镜像只需要：

1. 你的工具，以及供生命周期脚本使用的 POSIX shell。
2. UID 和 GID `1000` 可以访问的文件。
3. `PATH` 上的 `rc-kube`，仅当你需要在挂起的 Workspace 上使用 `rcctl logs` 时才需要。
4. 会 source `/run/rc/env/profile.sh` 的启动文件，让交互式 `bash` 和 `zsh` 恢复它们的 `PATH`。官方 runner 在 `/etc/profile.d/zz-rc-env.sh` 和 `/etc/bash.bashrc` 中这样做。见 [Shell 启动文件](../environments/use.md#shell-startup-files)。

**Init 与进程回收。** 当 `rc-kube run --container=rc-kube` 作为 Linux PID 1 启动时，它会在注入的 `tini` 下重新执行自身；如果镜像设置了 `$RC_KUBE_INIT`（例如 `runner-wayland`），则在它下面重新执行。<TechWindows /> 和 <TechMacOS /> 镜像仍需自带 `rc-kube`。用 `bash hack/test-runner-reaping.sh <runner-image>` 测试自定义镜像。

## 调度运行时 Pod {#place-runtime-pods}

`rcctl workspace create` 和 `rcctl run` 接受 `--node-selector`、`--toleration`、`--priority-class`、`--pod-label` 和 `--pod-annotation`：

```sh
rcctl -n development workspace create dev \
  --image ghcr.io/nekomeowww/rc/runner:<version> \
  --storage-class csi-hostpath-sc \
  --priority-class workspace-standard \
  --pod-label example.com/tenant=team-a \
  --pod-annotation karpenter.sh/do-not-disrupt=true
```

> [!IMPORTANT]
> `rc.ayaka.io`（及其任意子域名）下的标签和注解键是保留的。修改 `spec.podMetadata` 会就地 patch 正在运行的 <KubernetesPod />。修改 `spec.priorityClassName` 会在活动的执行结束后替换空闲的 Pod。

<details>
<summary>从 AgentProcess 迁移到 WorkspaceExec</summary>

`WorkspaceExec` 取代了旧的 `AgentProcess` 资源（`rcctl agent`）。`rc` 不会迁移旧记录。请保存它们的日志并删除 `AgentProcess` 记录，然后一起升级 <KubernetesCRD />、控制器和 `rcctl`。

</details>
