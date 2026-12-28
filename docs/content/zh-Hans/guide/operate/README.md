# 运维

在完成[安装](../deploy/installation.md)后，rc 集群的日常运维涵盖存储、预热池、镜像升级、可观测性、集群诊断与自定义 runner 镜像。逐字段配置见[配置](../../configuration/README.md)与[参考](../../reference/README.md)。

## 能力 {#capabilities}

| 指南 | 覆盖范围 |
| --- | --- |
| [GPU](../deploy/features/gpu.md) | 通过设备插件、HAMi 或 <KubernetesDRA /> 为 <RcWorkspace /> 分配整卡或共享 GPU，支持在 <TechDocker>Docker-in-Docker</TechDocker> 内使用 |
| [存储卷](storage-volumes.md) | rc 创建的 <KubernetesPVC /> 类型、`Filesystem` 与 `Block` 模式选择及 <KubernetesStorageClass /> 要求 |
| [存储归档](storage-archive.md) | 将空闲 home 卷转存至 <TechS3 />（`kopia`、`ext4-block`）或 <KubernetesCSI /> <KubernetesVolumeSnapshot />，并在下次启动时恢复 |
| [运行时](../deploy/runtimes/README.md)（位于“部署”下） | 在 <TechRunc />、<TechGvisor />、<TechKata>Kata</TechKata> CLH 或 <TechSysbox /> 上运行 Workspace，以及 Kata <KubernetesNode>节点</KubernetesNode>规格规划 |
| [预热池](warm-pools.md) | 预先启动 <KubernetesPod /> 与 PVC，让全新 Workspace 在一秒内就绪 |
| [LXCFS](../deploy/features/lxcfs.md) | 让 `runc` 容器在 `/proc` 中看到独立的 CPU 与内存配额 |
| [镜像仓库与升级](registries-and-upgrades.md) | 同步镜像至私有仓库、升级 <KubernetesCRD /> 与控制器，以及安全回滚 |

## 日常运维 {#day-to-day-operations}

| 指南 | 覆盖范围 |
| --- | --- |
| [可观测性](observability.md) | 抓取 `:8443/metrics`、导出 <TechOpenTelemetry />（`OTEL_EXPORTER_OTLP_*`）及关键告警规则 |
| [性能](performance.md) | 生命周期耗时基线与提速调优手段 |
| [Doctor](doctor.md) | 用只读命令 `rcctl doctor` 排查 <KubernetesPVC />、过期状态、缺失 <KubernetesPod /> 与删除阻塞 |
| [升级 runner 镜像](#upgrade-runner-images) | 将 <RcWorkspace /> 切换至新版 <RcRunnerImage>runner 镜像</RcRunnerImage> |
| [构建自定义 Linux 镜像](#build-a-custom-linux-image) | 为 <TechLinux /> 构建自定义 runner 镜像 |
| [调度运行时 Pod](#place-runtime-pods) | 通过<KubernetesNode>节点</KubernetesNode>选择器、容忍度、优先级类与 Pod 元数据控制调度 |

## 相关页面 {#related-pages}

| 任务 | 页面 |
| --- | --- |
| 修改并热加载 `rc-manager-config` 字段 | [`rc-manager-config`](../../configuration/manager-config.md) |
| 按群组或比例渐进发布运行时、存储或镜像变更 | [渐进式发布](../../configuration/rollouts.md) |
| 部署带 SPIFFE mTLS 的 `rc-data-plane-gateway`（`execd`、`envd`、<TechSSH />） | [Sandbox Gateway 与 mTLS](security/sandbox-gateway.md) |
| 规划新集群或核对系统与运行时兼容性 | [部署](../deploy/README.md)、[支持矩阵](../deploy/support-matrix.md) |

## 避开常见陷阱 {#avoid-common-traps}

> [!WARNING]
> 升级集群或规划节点规格前，请先逐项核对以下约束。前两项不满足会导致工作负载无法调度或节点失稳。

1. **必须支持 `ImageVolume`。** `rc` `v0.52.2` 及之后版本通过 <KubernetesImageVolume /> 挂载 <RcKube />、`tini` 与 `env-tools`，已移除 init 容器回退路径。请先升级工作<KubernetesNode>节点</KubernetesNode>（[支持矩阵](../deploy/support-matrix.md#kubernetes-and-cluster-requirements)）。
2. **<TechKata>Kata</TechKata> 内存按 `limits.memory` 计。** Cloud Hypervisor 按 <KubernetesPod /> 内存 `limits` 总和（含 `dockerd` sidecar）为 guest 分配内存，而非 `requests.memory`。请按 `limits.memory` 总量规划 <TechKVM /> 节点，并保持 `reclaim_guest_freed_memory = true` 与 `runtime.podLevelResources: true`（[规划 Kata 节点](../deploy/runtimes/kata.md#size-kata-nodes-for-limits-memory)）。
3. **迁移 TopoLVM Workspace 前必须先归档。** 节点本地 `topolvm-thin` <KubernetesPVC /> 固定在单节点上。在未归档时修改已挂起 <RcWorkspace /> 的调度位置，会导致运行时 Pod 与归档辅助 <KubernetesJob /> 相互死锁。为带污点的节点池配置匹配的 TopoLVM `deviceTolerations`（[安全地运行 TopoLVM](storage-archive.md#run-topolvm-safely)）。
4. **在 Job 中恢复 <TechGvisor /> 归档并限制缓存上限。** 将 `gvisor` 路由到 `archiveRestoreMode: job`（原生 `runc` Job）以避开 Sentry 系统调用开销，配置 `restoreParallel: 16`，并限制 `contentCacheMB`、`metadataCacheMB`、`tmpfsSize` 与 `kopia.resources.limits.memory`（[为什么这样设置](storage-archive.md#why-these-settings)）。
5. **纯 Kata 或纯 gVisor 集群不要设置 `runtime.lxcfsDir`。** 节点缺少 `/var/lib/lxcfs` 会触发 `FailedMount`。混合集群请通过 `rollouts.lxcfsDir` 为 `kata-*` 与 `gvisor` 置空该字段（[LXCFS](../deploy/features/lxcfs.md)）。
6. **Kata 搭配 SPIFFE mTLS 必须使用 `PodCertificateRequest`。** 宿主机 `spire-agent.sock` 无法穿过 `virtio-fs`。需同时配置 `managerConfig.config.dataPlane.podCertificateSigner: spiffe.io/spire` 与 `dataPlaneGateway.spiffe.mode: podCertificate`（[Sandbox Gateway](security/sandbox-gateway.md)）。
7. **预热池仅加速全新创建。** <RcWorkspaceWarmPool /> 不会加速 `WarmSuspended` <RcWorkspace /> 的唤醒，且仅作用于单个<KubernetesNamespace>命名空间</KubernetesNamespace>；开启 `spec.dataPlane.enabled: true` 的 Workspace 会回退为冷创建；Kata 上要求 `spec.resources` 完全匹配（[预热池](warm-pools.md)）。

## 升级 runner 镜像 {#upgrade-runner-images}

空白 <RcWorkspace /> 优先使用 `spec.image`，未设置时回退到 `runtime.runnerImage`。基于 <RcWorkspaceEnvironment /> 创建的 Workspace 会沿用对应 <RcEnvironmentRevision /> 锁定的镜像。

- **运行中不中断：** 生效镜像变更后，当前 <KubernetesPod /> 继续运行，并标记 `Outdated=True`（原因 `ImageChangePending`）。
- **重启后生效：** 下次启动时拉起新镜像；当前实际运行的镜像见 `status.runtimeImage`。

```sh
kubectl patch workspace dev --type merge -p '{"spec":{"image":"ghcr.io/nekomeowww/rc/runner:<version>"}}'
rcctl workspace stop dev && rcctl workspace start dev
```

## 构建自定义 Linux 镜像 {#build-a-custom-linux-image}

在 <TechLinux /> 上（`v0.52.2` 及之后），控制器通过只读 <KubernetesImageVolume />（`runtime.rcKubeImage`）向每个 <RcWorkspace /> 与 <RcWorkspaceEnvironment /> Pod 的 `/opt/rc/bin` 注入 <RcKube /> 和 `tini`。环境构建 Pod 还会将 `runtime.envToolsImage`（`pixi`、`proto`、`mise`、CA 证书包）挂载至 `/opt/rc/env-tools`。

由于 rc 自动注入 `rc-kube` 与 `tini`，自定义 Linux 镜像只需满足四项要求：

1. 包含所需工具及供生命周期脚本使用的 POSIX shell。
2. 确保 UID 与 GID `1000` 可访问相关文件。
3. 仅当需要在挂起的 Workspace 上使用 `rcctl logs` 时，在 `PATH` 中提供 `rc-kube`。
4. 在 shell 启动文件中 source `/run/rc/env/profile.sh`，使交互式 `bash` 与 `zsh` 恢复 `PATH`（官方 runner 通过 `/etc/profile.d/zz-rc-env.sh` 与 `/etc/bash.bashrc` 完成，见 [Shell 启动文件](../environments/use.md#shell-startup-files)）。

- **Init 与僵尸进程回收：** `rc-kube run --container=rc-kube` 作为 Linux PID 1 启动时，会自动在注入的 `tini`（或镜像指定的 `$RC_KUBE_INIT`，如 `runner-wayland`）下重新执行自身。<TechWindows /> 与 <TechMacOS /> 镜像仍需内置 `rc-kube`。可用 `bash hack/test-runner-reaping.sh <runner-image>` 验证自定义镜像的进程回收行为。

## 调度运行时 Pod {#place-runtime-pods}

`rcctl workspace create` 与 `rcctl run` 支持 `--node-selector`、`--toleration`、`--priority-class`、`--pod-label` 与 `--pod-annotation`：

```sh
rcctl -n development workspace create dev \
  --image ghcr.io/nekomeowww/rc/runner:<version> \
  --storage-class csi-hostpath-sc \
  --priority-class workspace-standard \
  --pod-label example.com/tenant=team-a \
  --pod-annotation karpenter.sh/do-not-disrupt=true
```

> [!IMPORTANT]
> `rc.ayaka.io` 及其任意子域名下的标签与注解键为系统保留键。修改 `spec.podMetadata` 会就地 patch 运行中的 <KubernetesPod />；修改 `spec.priorityClassName` 则会在活动执行结束后替换空闲 Pod。

<details>
<summary>从 AgentProcess 迁移到 WorkspaceExec</summary>

`WorkspaceExec` 取代了旧版 `AgentProcess` 资源（`rcctl agent`），且不提供历史记录自动迁移。请先导出日志并清理旧 `AgentProcess` 对象，再同步升级 <KubernetesCRD />、控制器与 `rcctl`。

</details>
