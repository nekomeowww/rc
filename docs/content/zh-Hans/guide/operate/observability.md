# 可观测性

`rc` 通过两条遥测管道暴露指标与分布式追踪，用于监控 <RcWorkspace /> 启动、归档任务、配置热加载与网关流量：

| 输出管道 | 组件 | 采集内容 |
| --- | --- | --- |
| <TechPrometheus /> 端点（`:8443/metrics`） | `rc-controller-manager` | controller-runtime 指标（`controller_runtime_*`、`workqueue_*`）与进程指标 |
| <TechOpenTelemetry /> SDK（`OTEL_*`） | `rc-controller-manager`、`rc-data-plane-gateway` | 业务指标（`rc.workspace.*`、`rc.manager.*`、`rc.datad.*`）、分布式追踪与 <TechGo /> 运行时指标 |

## 前提条件 {#prerequisites}

集群需具备可抓取指标的 <TechPrometheus />，或可用的 <TechOpenTelemetry /> Collector / OTLP 后端。以下命令默认 <TechHelm /> release 名为 `rc`、位于<KubernetesNamespace>命名空间</KubernetesNamespace> `rc-system`。

<Prerequisites>
<Prerequisite title="指标 Service 已存在" command="kubectl -n rc-system get svc rc-controller-manager-metrics-service">

`metrics.enabled` 为 `true`（默认值）时，Chart 会创建它。

</Prerequisite>
<Prerequisite title="使用 ServiceMonitor：Prometheus Operator 的 CRD" command="kubectl get crd servicemonitors.monitoring.coreos.com" />
<Prerequisite title="使用 OpenTelemetry：已设置 OTLP 端点" command="kubectl -n rc-system get deploy rc-controller-manager -o yaml | grep OTEL_">

输出为空表示未开启 OpenTelemetry 导出。见[导出 OpenTelemetry](#export-opentelemetry)。

</Prerequisite>
</Prerequisites>

## 抓取指标端点 {#scrape-the-metrics-endpoint}

只要 `--metrics-bind-address` 非 `0`，`rc-controller-manager` 即开启 <TechPrometheus /> 指标服务（二进制默认为 `0`）。<TechHelm /> 与 Kustomize 均在 `:8443` 监听 HTTPS，并通过 <Kubernetes /> <KubernetesServiceAccount /> 完成认证与鉴权。Chart 默认 `metrics.enabled: true`、`metrics.serviceMonitor.enabled: false`。

在 Helm values 中同时启用指标端点与 Prometheus Operator `ServiceMonitor`：

```yaml
metrics:
  enabled: true
  serviceMonitor:
    enabled: true
```

<details>
<summary>用于指标与 <code>ServiceMonitor</code> 的 Kustomize patch</summary>

使用 Kustomize 部署时，启用 `config/default/manager_metrics_patch.yaml`（`--metrics-bind-address=:8443`）与 `config/prometheus/monitor.yaml`；若使用 cert-manager，同时引入 `config/prometheus/monitor_tls_patch.yaml`。

</details>

## 导出 OpenTelemetry {#export-opentelemetry}

当 `OTEL_SDK_DISABLED` 不为 `true` 且设置了以下任一环境变量时，`rc-controller-manager` 与 `rc-data-plane-gateway` 通过 `autoexport` 启用 <TechOpenTelemetry />：

- `OTEL_EXPORTER_OTLP_ENDPOINT`
- 单信号端点（`OTEL_EXPORTER_OTLP_METRICS_ENDPOINT` 或 `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT`）
- 显式导出器（`OTEL_METRICS_EXPORTER` 或 `OTEL_TRACES_EXPORTER`）

通过 <TechHelm /> 的 `extraEnv` 为 `rc-controller-manager` 配置 OTLP 导出（敏感认证头请使用 `extraEnvFrom`）：

```yaml
extraEnv:
  - name: OTEL_SERVICE_NAME
    value: rc-controller-manager
  - name: OTEL_EXPORTER_OTLP_ENDPOINT
    value: http://otel-collector.monitoring.svc.cluster.local:4318
  - name: OTEL_EXPORTER_OTLP_PROTOCOL
    value: http/protobuf
```

> [!NOTE]
> 经 OpenTelemetry Collector <TechPrometheus /> 导出器抓取或写入兼容 Prometheus 的 OTLP 后端时，指标与属性名中的点号会转为下划线，单调计数器追加 `_total`，单位为 `s` 的直方图展开为 `_seconds_{bucket,sum,count}`（例如 `rc.workspace.start.duration` → `rc_workspace_start_duration_seconds_bucket`）。

## 关键指标 {#key-metrics}

以下指标由 `internal/metrics/` 与 `internal/managerconfig/` 发出。所有属性均为低基数枚举，绝不包含 <RcWorkspace /> 名称或<KubernetesNamespace>命名空间</KubernetesNamespace>。

- **`rc.workspace.*`**（`rc-controller-manager`）：Workspace 数量、启动/挂起/状态持续时间、CPU/内存/存储配额、活动执行、挂载与密钥统计。
- **`rc.manager.*`**（`rc-controller-manager`）：`rc-manager-config` 热加载结果、生效 generation 及 `rollouts.*` 规则求值计数。
- **`rc.datad.*`**（`rc-data-plane-gateway`）：活跃连接与 <TechSSH /> 通道、连接与请求耗时、状态码、错误分类及网络 I/O 字节数。

<details>
<summary>Workspace 生命周期与容量（<code>rc.workspace.*</code>）</summary>

| OTel 指标名 | 类型（单位） | 关键属性 |
| --- | --- | --- |
| `rc.workspace.count` | ObservableGauge (`{workspace}`) | `rc.workspace.phase` (`pending`, `starting`, `running`, `suspending`, `suspended`, `degraded`, `deleting`, `unknown`), `rc.workspace.mode` (`dedicated`, `shared`) |
| `rc.workspace.reason.count` | ObservableGauge (`{workspace}`) | `rc.workspace.phase`, `rc.workspace.reason` *（归一化的非运行或异常 condition reason 枚举，外加 `other`）* |
| `rc.workspace.degraded.transitions` | Counter (`{transition}`) | `rc.workspace.reason` *（归一化的 degraded reason 枚举，外加 `other`）* |
| `rc.workspace.archive.count` | ObservableGauge (`{workspace}`) | `rc.workspace.archive.state` (`active`, `warm_suspended`, `archiving`, `archived`, `restoring`, `failed`) |
| `rc.workspace.archive.transitions` / `rc.workspace.archive.duration` | Counter / Histogram (`s`) | `rc.workspace.archive.operation` (`archive`, `restore`), `rc.workspace.outcome` (`success`, `failure`) |
| `rc.workspace.starts` | Counter (`{start}`) | `rc.workspace.start.kind` (`cold`, `resume`), `rc.workspace.outcome` (`success`, `failure`), `error.type` *（失败时：`admission_rejected`, `initialization_failed`, `runtime_terminal`, `runtime_pod_conflict`, `storage_error`）* |
| `rc.workspace.start.duration` | Histogram (`s`) | `rc.workspace.start.kind`, `rc.workspace.outcome`, `error.type` *（分桶 `0.5s`–`300s`）* |
| `rc.workspace.suspend.duration` | Histogram (`s`) | `rc.workspace.suspend.trigger` (`manual`, `idle`, `max_run_duration`，分桶 `0.5s`–`120s`) |
| `rc.workspace.state.duration` | Histogram (`s`) | `rc.workspace.state` (`active`, `suspended`，分桶 `60s`–`86400s`) |
| `rc.workspace.resource.cpu.{limit,request}` | ObservableGauge (`{core}`) | `rc.workspace.phase`, `rc.workspace.mode` |
| `rc.workspace.resource.memory.{limit,request}` | ObservableGauge (`By`) | `rc.workspace.phase`, `rc.workspace.mode` |
| `rc.workspace.resource.storage.limit` | ObservableGauge (`By`) | `rc.workspace.phase`, `rc.workspace.mode` |
| `rc.workspace.execution.active` | ObservableGauge (`{execution}`) | `rc.workspace.mode` |
| `rc.workspace.mount.count` / `rc.workspace.secret.count` | ObservableGauge | `rc.workspace.mount.type`, `rc.workspace.mount.read_only` / `rc.workspace.secret.kind` |

</details>

<details>
<summary>管理器配置与 Rollout（<code>rc.manager.*</code>）</summary>

| OTel 指标名 | 类型 | 关键属性 |
| --- | --- | --- |
| `rc.manager.config.reloads` | Counter | `result` (`success`, `error`) |
| `rc.manager.config.last_reload_success` | Gauge | *（无：`1` 表示上次重新加载成功，`0` 表示失败）* |
| `rc.manager.config.last_reload_timestamp_seconds` | Gauge | *（无：上次尝试重新加载的 Unix 时间）* |
| `rc.manager.config.generation` | Gauge | *（无：当前生效配置的 generation）* |
| `rc.manager.rollout.evaluations` | Counter | `flag`, `rule`, `variant` |

</details>

<details>
<summary>Sandbox Gateway（<code>rc.datad.*</code>）</summary>

| OTel 指标名 | 类型（单位） | 关键属性 |
| --- | --- | --- |
| `rc.datad.connection.active` / `rc.datad.ssh.channel.active` | UpDownCounter | `network.protocol.name` (`ssh`, `envd`, `execd`) / `rc.datad.ssh.channel.type` |
| `rc.datad.connections` / `rc.datad.connection.duration` | Counter / Histogram (`s`) | `network.protocol.name`, `rc.datad.outcome`, `rc.datad.auth.method` / `rc.datad.phase` (`handshake`, `upstream_connect`, `session`) |
| `rc.datad.requests` / `rc.datad.request.duration` | Counter / Histogram (`s`) | `network.protocol.name`, `rc.datad.status` (`2xx`–`5xx`, `auth_failed`, `rate_limited`, `ok`, `rejected`, `error`, `other`), `rc.datad.request.type` |
| `rc.datad.errors` | Counter (`{error}`) | `network.protocol.name`, `rc.datad.error.reason` (`auth_failed`, `not_found`, `rate_limited`, `not_ready`, `upstream_connect`, `upstream_error`, `timeout`, `internal`) |
| `rc.datad.io` | Counter (`By`) | `network.protocol.name`, `network.io.direction` (`receive`, `transmit`) |

</details>

## 查询与告警 {#query-and-alert}

以下 PromQL 使用[导出 OpenTelemetry](#export-opentelemetry) 注释所述的 <TechPrometheus /> 命名转换规则。

<details>
<summary>PromQL 查询（启动成功率、P50/P95 延迟、挂起时长、存储错误）</summary>

```promql
# 1. Workspace start success rate (5m)
sum(rate(rc_workspace_starts_total{rc_workspace_outcome="success"}[5m]))
  / sum(rate(rc_workspace_starts_total[5m]))

# 2. P50 and P95 start duration by start kind (cold vs resume, 15m)
histogram_quantile(0.50, sum by (le, rc_workspace_start_kind) (
  rate(rc_workspace_start_duration_seconds_bucket{rc_workspace_outcome="success"}[15m])
))
histogram_quantile(0.95, sum by (le, rc_workspace_start_kind) (
  rate(rc_workspace_start_duration_seconds_bucket{rc_workspace_outcome="success"}[15m])
))

# 3. Average suspend duration by trigger (manual, idle, max_run_duration, 15m)
sum by (rc_workspace_suspend_trigger) (rate(rc_workspace_suspend_duration_seconds_sum[15m]))
  / sum by (rc_workspace_suspend_trigger) (rate(rc_workspace_suspend_duration_seconds_count[15m]))

# 4. Storage / archive-restore failure rate (15m) and controller reconcile errors (5m)
sum(rate(rc_workspace_starts_total{rc_workspace_outcome="failure", error_type="storage_error"}[15m]))
  / clamp_min(sum(rate(rc_workspace_starts_total[15m])), 1e-9)
sum(rate(controller_runtime_reconcile_errors_total{controller="workspace"}[5m]))
```

</details>

| 告警 | 触发条件 | 处置动作 |
| --- | --- | --- |
| **<RcWorkspace /> 启动成功率低** | 启动成功率 `< 0.95` 持续 `10m` | 按 `error_type` 对 `rc_workspace_starts_total{rc_workspace_outcome="failure"}` 分组定位原因，并运行 `rcctl doctor`。 |
| **冷启动或恢复延迟升高** | P95 `rc_workspace_start_duration_seconds_bucket` 超出集群基线持续 `15m` | 排查<KubernetesNode>节点</KubernetesNode>扩容排队、镜像缓存命中率，并对照[性能](performance.md)基线。 |
| **存储或归档失败激增** | `error_type="storage_error"` 比率 `> 0.05` 或 `controller_runtime_reconcile_errors_total{controller="workspace"}` 持续升高 `10m` | 检查 `status.storageArchive.state=Failed` 的 Workspace、<TechS3 /> 凭据及 Kopia / `ext4-block` <KubernetesJob /> 日志。 |
| **管理器配置热加载失败** | `rc_manager_config_last_reload_success == 0` 持续 `5m` | 查看 `rc-manager-config` 的 `ConfigReloadFailed` 事件；线上配置仍停留在上一个有效 generation。 |
| **网关 5xx 或上游错误** | `rate(rc_datad_requests_total{rc_datad_status="5xx"}[5m]) > 0` 或 `rc_datad_outcome="upstream_error"` | 核查 SPIFFE SVID 状态与 `rc-data-plane-gateway` 连通性（[Sandbox Gateway](security/sandbox-gateway.md)）。 |

## 后续步骤 {#next-steps}

- [性能](performance.md)：设定告警阈值所用的延迟参考基线。
- [渐进式发布](../../configuration/rollouts.md)：对比灰度群组与基线群组指标。
- [Doctor](doctor.md)：排查异常 <RcWorkspace />。
