# 可观测性

本页帮助你从 `rc` 收集指标和链路追踪，并针对 <RcWorkspace /> 启动、归档失败、配置重新加载和网关错误设置告警。

`rc` 有两种遥测输出：

| 输出 | 位置 | 内容 |
| --- | --- | --- |
| <TechPrometheus /> 端点（`:8443/metrics`） | `rc-controller-manager` | controller-runtime 指标：`controller_runtime_*`、`workqueue_*` 和进程指标 |
| <TechOpenTelemetry /> SDK（`OTEL_*`） | `rc-controller-manager` 和 `rc-data-plane-gateway` | 领域指标（`rc.workspace.*`、`rc.manager.*`、`rc.datad.*`）、分布式追踪和 <TechGo /> 运行时指标 |

把 `rc` 接入 Prometheus、OpenTelemetry Collector 或 OTLP 后端时，请参考本页。

## 前提条件 {#prerequisites}

你需要一个能抓取集群指标的 <TechPrometheus />，或者一个 <TechOpenTelemetry /> Collector 或 OTLP 端点。这些命令假定 <TechHelm /> release 名为 `rc`、安装在<KubernetesNamespace>命名空间</KubernetesNamespace> `rc-system` 中。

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

当 `--metrics-bind-address` 不为 `0` 时，`rc-controller-manager` 提供 <TechPrometheus /> 指标。二进制文件的默认值是 `0`。<TechHelm /> 和 Kustomize 会在 `:8443` 上启用 HTTPS，并使用 <Kubernetes /> <KubernetesServiceAccount /> 进行认证和授权。在 Helm chart 中，`metrics.enabled` 默认为 `true`，`metrics.serviceMonitor.enabled` 默认为 `false`。

在 Helm values 中启用该端点和 Prometheus Operator 的 `ServiceMonitor`：

```yaml
metrics:
  enabled: true
  serviceMonitor:
    enabled: true
```

<details>
<summary>用于指标和 <code>ServiceMonitor</code> 的 Kustomize patch</summary>

如果使用 Kustomize 部署，请启用 `config/default/manager_metrics_patch.yaml`（`--metrics-bind-address=:8443`）和 `config/prometheus/monitor.yaml`。如果使用 cert-manager，还要包含 `config/prometheus/monitor_tls_patch.yaml`。

</details>

## 导出 OpenTelemetry {#export-opentelemetry}

当 `OTEL_SDK_DISABLED` 不为 `true`，并且设置了以下任意一项时，`rc-controller-manager` 和 `rc-data-plane-gateway` 会通过 `autoexport` 启用 <TechOpenTelemetry />：

- `OTEL_EXPORTER_OTLP_ENDPOINT`
- 某个信号专用的端点（`OTEL_EXPORTER_OTLP_METRICS_ENDPOINT` 或 `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT`）
- 显式指定的导出器（`OTEL_METRICS_EXPORTER` 或 `OTEL_TRACES_EXPORTER`）

用 <TechHelm /> 的 `extraEnv`（密钥类请求头可用 `extraEnvFrom`）为 `rc-controller-manager` 设置 OTLP 导出：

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
> 当 OpenTelemetry Collector 的 <TechPrometheus /> 导出器被抓取指标，或兼容 Prometheus 的后端接收 OTLP 时，以点分隔的指标名和属性名会变为下划线分隔。单调计数器会加上 `_total`，单位为 `s` 的直方图会加上 `_seconds_{bucket,sum,count}`（例如 `rc.workspace.start.duration` 变为 `rc_workspace_start_duration_seconds_bucket`）。

## 关键指标 {#key-metrics}

`internal/metrics/` 和 `internal/managerconfig/` 发出以下指标和属性。每个属性的取值都很少，且从不包含 <RcWorkspace /> 名称或<KubernetesNamespace>命名空间</KubernetesNamespace>。

- **`rc.workspace.*`**（`rc-controller-manager`）：Workspace 数量、启动/挂起/状态时长、CPU/内存/存储容量、活动执行、挂载和密钥。
- **`rc.manager.*`**（`rc-controller-manager`）：`rc-manager-config` 重新加载的结果、generation，以及 `rollouts.*` 求值。
- **`rc.datad.*`**（`rc-data-plane-gateway`）：活动连接和 <TechSSH /> 通道、连接与请求时长、状态码，以及网络 I/O 字节数。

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

以下查询使用[导出 OpenTelemetry](#export-opentelemetry) 中注释所说明的 <TechPrometheus /> 名称。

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

| 告警 | 条件 | 处理 |
| --- | --- | --- |
| **<RcWorkspace /> 启动成功率低** | 启动成功率 `< 0.95` 持续 `10m` | 按 `error_type` 对 `rc_workspace_starts_total{rc_workspace_outcome="failure"}` 分组，并运行 `rcctl doctor`。 |
| **冷启动或恢复延迟升高** | P95 `rc_workspace_start_duration_seconds_bucket` 超出集群基线持续 `15m` | 检查<KubernetesNode>节点</KubernetesNode>制备、镜像缓存命中情况，以及[性能](performance.md)。 |
| **存储或归档失败激增** | `error_type="storage_error"` 的比率 `> 0.05`，或 `controller_runtime_reconcile_errors_total{controller="workspace"}` 持续 `10m` | 检查 `status.storageArchive.state=Failed` 的 Workspace、<TechS3 /> 凭据，以及 Kopia 或 `ext4-block` <KubernetesJob /> 的日志。 |
| **管理器配置重新加载失败** | `rc_manager_config_last_reload_success == 0` 持续 `5m` | 检查 `rc-manager-config` 上的 `ConfigReloadFailed` 事件。生效的配置保持在上一个有效的 generation。 |
| **网关 5xx 或上游错误** | `rate(rc_datad_requests_total{rc_datad_status="5xx"}[5m]) > 0` 或 `rc_datad_outcome="upstream_error"` | 检查 SPIFFE SVID 和 `rc-data-plane-gateway` 的可达性。见 [Sandbox Gateway](security/sandbox-gateway.md)。 |

## 后续步骤 {#next-steps}

- [性能](performance.md)：用于对比指标的参考基线。
- [渐进式发布](../../configuration/rollouts.md)：对比金丝雀组和基线组。
- [Doctor](doctor.md)：诊断出问题的 <RcWorkspace />。
