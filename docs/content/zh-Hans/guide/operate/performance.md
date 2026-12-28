# 性能

汇总 <RcWorkspace /> 创建、挂起、唤醒与归档恢复的实测耗时基线及关键提速调优项。

以下数据均采集自同一套受控基准环境，附有样本量、离散度（min–max、标准差、P50/P95）与 A/B 对照差值。将其作为对照区间而非 SLA，用于评估自有集群[可观测性指标](observability.md)是否处于合理范围；按[在自己的集群上测量](#how-to-measure-on-your-own-cluster)采集同口径数据。

<details>
<summary>指标定义与测试环境</summary>

### 指标定义 {#metric-definitions}

- **冷创建（Cold create）：** 从创建 `Workspace` 到 `Ready=True` 的总耗时，包含 <KubernetesPVC /> 制备、<KubernetesPod /> 调度、镜像挂载与 `rc-kube` 就绪（`rc_workspace_start_duration_seconds`，`rc_workspace_start_kind="cold"`）。
- **热恢复（Warm resume）：** 唤醒带有已绑定 PVC 的 `WarmSuspended` Workspace 至 `Ready=True` 的耗时（`rc_workspace_start_duration_seconds`，`rc_workspace_start_kind="resume"`）。
- **WarmPool 认领（WarmPool claim）：** 从新建 `Workspace` 到控制器接管 <RcWorkspaceWarmPool /> 预热 Pod 并进入 `Ready=True` 的耗时。
- **空闲挂起（Idle suspend）：** 从触发空闲或手动挂起到运行时 Pod 终止（PVC 保持绑定）的耗时（`rc_workspace_suspend_duration_seconds`）。
- **<TechS3 /> 归档/恢复（S3 archive / restore）：** 异步 S3 快照推送 <KubernetesJob /> 或启动前恢复 Job 的执行耗时。

### 测试条件 {#test-controls}

- **软件版本：** <Kubernetes /> `1.37`、<TechContainerd /> `2.3`、启用 <KubernetesImageVolume /> 的 `rc` `v0.52.2`。
- **镜像缓存：** 除非特别注明，runner、`rc-kube` 与辅助镜像均已在目标<KubernetesNode>节点</KubernetesNode>预热。
- **存储：** 本地 NVMe LVM thin-pool <KubernetesCSI />（<TechKata>Kata</TechKata> CLH 使用 `Block`，<TechGvisor /> 使用 `Filesystem`）。
- **Kata CLH 配置：** `docker.lazy: true`、`overhead_vcpus = 0`、`reclaim_guest_freed_memory = true`、`block_device_cache_direct = true`。

实际表现会随镜像缓存命中率、存储 IOPS、对象存储地域延迟与节点自动扩容排队情况而波动。

</details>


## 参考基线 {#reference-baselines}

### 1. `ImageVolume` 与旧版 `rc-kube-install` 对比（`gVisor`，已缓存镜像，`n = 3` 轮） {#_1-imagevolume-vs-legacy-rc-kube-install-gvisor-cached-image-n-3-rounds}

两组测试在相同节点上使用同一已缓存 runner 镜像连续背靠背执行。

| 操作 | 旧版（`rc-kube-install`） | `ImageVolume`（`v0.52.2`） | 差值 | 加速比 |
| --- | --- | --- | :---: | :---: |
| **冷创建** | mean `9.0s` (min–max `9–9s`, σ `0.0s`) | mean `6.7s` (min–max `6–7s`, σ `0.6s`) | **`-25.6%`** (`-2.3s`) | **`1.34×`** |
| **热恢复** | mean `3.0s` (min–max `3–3s`, σ `0.0s`) | mean `2.7s` (min–max `2–3s`, σ `0.6s`) | **`-10.0%`** (`-0.3s`) | **`1.11×`** |

### 2. 反复挂起与唤醒的稳定性（`v0.52.2`，`n = 3` 个连续周期） {#_2-repeated-suspend-and-wake-stability-v0-52-2-n-3-consecutive-cycles}

每个 <RcWorkspace /> 写入校验文件后连续执行三轮“挂起—唤醒—校验数据持久化”。

| 运行时与技术栈 | 冷创建（`n = 1`） | 热恢复均值（`n = 3`） | 离散程度（min–max, σ） |
| --- | :---: | :---: | :---: |
| **`gVisor`**（`ImageVolume`，`Filesystem`） | `7.0s` | **`2.3s`** | `2–3s`, σ `0.6s` |
| **`Kata CLH`**（`Block` + `ImageVolume` + `docker.lazy` + `overhead_vcpus=0`） | `13.0s` | **`11.3s`** | `11–12s`, σ `0.6s` |

### 3. `WorkspaceWarmPool` 全新创建与冷创建对比 {#_3-workspacewarmpool-fresh-create-vs-cold-create}

| 运行时 | 冷创建 | WarmPool 认领 | 差值 |
| --- | :---: | :---: | :---: |
| **`gVisor`**（`ImageVolume`） | `7.0s` | **`< 1.0s`**（服务端差值 `0s`） | **快 `> 85%`** |
| **`Kata CLH`**（`Block` + <TechDocker>DinD</TechDocker>） | `12.0s` | **`< 1.0s`**（服务端差值 `0s`） | **快 `> 90%`** |

预热池适用范围见[预热池能加速什么](warm-pools.md#what-a-warm-pool-speeds-up)。

### 4. S3 归档与恢复[^env] {#_4-s3-archival-and-restore}

| 工作负载与模式 | 基线/输入 | 实测结果 | 说明 |
| --- | --- | --- | --- |
| **`gVisor` `kopia` 恢复**（`pod` 与 `job` 原生 `runc` 对比） | `40m29s`（`pod` initContainer，数 GB 的 workspace） | **`18m26s`**（`-54.5%`，**快 `2.20×`**） | 原生 `runc` <KubernetesJob /> 避开了逐文件的 Sentry 系统调用开销。 |
| **`Kata CLH` `ext4-block`**（`partclone.ext4` + `zstd`） | 7,566 个文件，143 MB 的 <TechNodejs />/Vite/TS 仓库（压缩后 `74.0 MiB`） | 归档 **`23s`** · 恢复 **`10–12s`** | 100% 通过 SHA-256 校验；耗时随已分配字节数增长，与文件数量无关。 |


## 集群整体分布（混合运行时） {#fleet-distribution-mixed-runtimes}

混合 `gVisor` + `Kata CLH` 生产集群 8.5 小时观测窗口统计（<TechPrometheus /> 直方图）：

| 指标 | 样本数（`n`） | P50 | 均值 | P95 | 成功率 |
| --- | :---: | :---: | :---: | :---: | :---: |
| **热恢复**（`rc_workspace_start_kind="resume"`） | `110` | **`6.72s`** | `10.02s` | `19.17s` | `100%` |
| **冷创建**（`rc_workspace_start_kind="cold"`） | `5` | `N/A`[^fleet-percentiles] | `16.76s` | `N/A`[^fleet-percentiles] | `100%` |
| **空闲挂起**（`rc_workspace_suspend_trigger="idle"`） | `108` | `N/A`[^fleet-percentiles] | **`1.52s`** | `N/A`[^fleet-percentiles] | `100%` |

P50（`6.72s`）与 P95（`19.17s`）之间的差距源于运行时混部差异（`gVisor` 与 `Kata CLH` microVM 启动）以及并发唤醒下的调度与 <KubernetesCSI /> 挂载长尾抖动。


## 提速调优 {#tune-for-speed}

1. **用 <RcWorkspaceWarmPool /> 预热全新创建：** 将全新创建延迟降低 `> 85–90%`（`< 1s`），见[预热池](warm-pools.md)。
2. **启用 `docker.lazy: true` 延迟拉起 `dockerd`：** 将 <TechDocker /> 守护进程启动移出 <TechKata>Kata</TechKata> CLH 关键路径（[Kata Containers](../deploy/runtimes/kata.md#deploy-kata-clh-with-lazy-docker-in-docker)）。
3. **在原生 `runc` 中执行 `gVisor` Kopia 恢复（`archiveRestoreMode: job`、`restoreParallel: 16`）：** 恢复耗时缩短约 `55%`（快 `> 2×`）（[存储归档](storage-archive.md#why-these-settings)）。
4. **在 Kata CLH 上启用裸 `Block`（`virtio-blk`）、`ext4-block` 与 `block_device_cache_direct = true`：** 消除 `virtio-fs` 元数据开销及宿主机/guest 双重页缓存（[存储卷](storage-volumes.md#choose-a-mode)）。
5. **提升 Kata 节点密度（`overhead_vcpus = 0`、`reclaim_guest_freed_memory = true`、`runtime.podLevelResources: true`）：** 降低并发唤醒期间等待<KubernetesNode>节点</KubernetesNode>自动扩容的排队概率（[Kata Containers](../deploy/runtimes/kata.md#install-and-tune-kata-deploy)）。

## 在自己的集群上测量 {#how-to-measure-on-your-own-cluster}

1. 查看单个 <KubernetesPod /> 的 `PodScheduled`、`Initialized` 与 `Ready` 时间戳，拆分调度、<KubernetesCSI /> 挂载与运行时启动耗时：

   ```sh
   POD=$(kubectl get pod -n development -l rc.ayaka.io/workspace=dev -o jsonpath='{.items[0].metadata.name}')
   kubectl get pod -n development "$POD" -o jsonpath='{range .status.conditions[*]}{.type}{"\t"}{.status}{"\t"}{.lastTransitionTime}{"\n"}{end}'
   ```

2. 从 <TechPrometheus /> 直方图 `rc_workspace_start_duration_seconds_bucket` 与 `rc_workspace_suspend_duration_seconds_bucket` 查询集群 P50/P95 分位数（[查询与告警](observability.md#query-and-alert)）。

## 后续步骤 {#next-steps}

- [可观测性](observability.md)：采集支撑上述基线的指标。
- [预热池](warm-pools.md)：实现亚秒级全新创建。
- [存储归档](storage-archive.md)：优化归档与恢复速度。

[^env]: 在上文*指标定义与测试环境*所列的软件、存储和 Kata CLH 设置下测得。
[^fleet-percentiles]: `Cold create` 为 `N/A`，是因为 `n = 5` 样本量过小，无法得出有意义的分位数；`Idle suspend` 为 `N/A`，是因为仅采集了窗口均值。
