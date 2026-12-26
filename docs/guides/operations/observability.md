# Observability & Metrics

`rc` exposes two telemetry surfaces:

1. **Controller-runtime Prometheus endpoint** (`:8443/metrics`) on `rc-controller-manager` for `controller_runtime_*`, `workqueue_*`, and process metrics.
2. **OpenTelemetry SDK (`OTEL_*`)** on `rc-controller-manager` and `rc-data-plane-gateway` for domain metrics (`rc.workspace.*`, `rc.manager.*`, `rc.datad.*`), distributed traces, and Go runtime metrics.

---

## Metrics Endpoint & `ServiceMonitor`

`rc-controller-manager` serves Prometheus metrics when `--metrics-bind-address` is non-zero. The binary defaults to `0`. Helm and Kustomize enable `:8443` HTTPS with Kubernetes ServiceAccount authentication and authorization.

Enable the endpoint and Prometheus Operator `ServiceMonitor` in your Helm values:

```yaml
metrics:
  enabled: true
  serviceMonitor:
    enabled: true
```

<details>
<summary>Kustomize patches for metrics and <code>ServiceMonitor</code></summary>

If you deploy with Kustomize, enable `config/default/manager_metrics_patch.yaml` (`--metrics-bind-address=:8443`) and `config/prometheus/monitor.yaml`. If you use cert-manager, also include `config/prometheus/monitor_tls_patch.yaml`.

</details>

---

## OpenTelemetry (`OTEL_EXPORTER_OTLP_*`)

> [!NOTE]
> `rc-controller-manager` and `rc-data-plane-gateway` enable OpenTelemetry via `autoexport` when `OTEL_SDK_DISABLED` is not `true` and at least one of the following is set:
> - `OTEL_EXPORTER_OTLP_ENDPOINT`
> - A signal-specific endpoint (`OTEL_EXPORTER_OTLP_METRICS_ENDPOINT` or `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT`)
> - An explicit exporter (`OTEL_METRICS_EXPORTER` or `OTEL_TRACES_EXPORTER`)

Configure OTLP export on `rc-controller-manager` with Helm `extraEnv` (or `extraEnvFrom` for secret headers):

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
> When an OpenTelemetry Collector Prometheus exporter scrapes metrics, or when a Prometheus-compatible backend ingests OTLP, dot-separated metric and attribute names change to underscores. Monotonic counters gain `_total`, and histograms with unit `s` gain `_seconds_{bucket,sum,count}` (for example, `rc.workspace.start.duration` becomes `rc_workspace_start_duration_seconds_bucket`).

---

## Key Metrics

`internal/metrics/` and `internal/managerconfig/` emit all metrics and attributes listed below. Every attribute stays low-cardinality and never includes workspace names or namespaces.

- **`rc.workspace.*`** (`rc-controller-manager`): Workspace counts, start/suspend/state durations, CPU/memory/storage capacity, active executions, mounts, and secrets.
- **`rc.manager.*`** (`rc-controller-manager`): `rc-manager-config` reload outcomes, generation, and `rollouts.*` evaluations.
- **`rc.datad.*`** (`rc-data-plane-gateway`): Active connections/SSH channels, connection and request durations, status codes, and network I/O bytes.

<details>
<summary>Workspace Lifecycle &amp; Capacity (<code>rc.workspace.*</code>)</summary>

| OTel Metric Name | Type (Unit) | Key Attributes |
| --- | --- | --- |
| `rc.workspace.count` | ObservableGauge (`{workspace}`) | `rc.workspace.phase` (`pending`, `starting`, `running`, `suspending`, `suspended`, `degraded`, `deleting`, `unknown`), `rc.workspace.mode` (`dedicated`, `shared`) |
| `rc.workspace.reason.count` | ObservableGauge (`{workspace}`) | `rc.workspace.phase`, `rc.workspace.reason` *(normalized non-running/abnormal condition reason enum + `other`)* |
| `rc.workspace.degraded.transitions` | Counter (`{transition}`) | `rc.workspace.reason` *(normalized degraded reason enum + `other`)* |
| `rc.workspace.archive.count` | ObservableGauge (`{workspace}`) | `rc.workspace.archive.state` (`active`, `warm_suspended`, `archiving`, `archived`, `restoring`, `failed`) |
| `rc.workspace.archive.transitions` / `rc.workspace.archive.duration` | Counter / Histogram (`s`) | `rc.workspace.archive.operation` (`archive`, `restore`), `rc.workspace.outcome` (`success`, `failure`) |
| `rc.workspace.starts` | Counter (`{start}`) | `rc.workspace.start.kind` (`cold`, `resume`), `rc.workspace.outcome` (`success`, `failure`), `error.type` *(on failure: `admission_rejected`, `initialization_failed`, `runtime_terminal`, `runtime_pod_conflict`, `storage_error`)* |
| `rc.workspace.start.duration` | Histogram (`s`) | `rc.workspace.start.kind`, `rc.workspace.outcome`, `error.type` *(buckets `0.5s`–`300s`)* |
| `rc.workspace.suspend.duration` | Histogram (`s`) | `rc.workspace.suspend.trigger` (`manual`, `idle`, `max_run_duration`, buckets `0.5s`–`120s`) |
| `rc.workspace.state.duration` | Histogram (`s`) | `rc.workspace.state` (`active`, `suspended`, buckets `60s`–`86400s`) |
| `rc.workspace.resource.cpu.{limit,request}` | ObservableGauge (`{core}`) | `rc.workspace.phase`, `rc.workspace.mode` |
| `rc.workspace.resource.memory.{limit,request}` | ObservableGauge (`By`) | `rc.workspace.phase`, `rc.workspace.mode` |
| `rc.workspace.resource.storage.limit` | ObservableGauge (`By`) | `rc.workspace.phase`, `rc.workspace.mode` |
| `rc.workspace.execution.active` | ObservableGauge (`{execution}`) | `rc.workspace.mode` |
| `rc.workspace.mount.count` / `rc.workspace.secret.count` | ObservableGauge | `rc.workspace.mount.type`, `rc.workspace.mount.read_only` / `rc.workspace.secret.kind` |

</details>

<details>
<summary>Manager Config &amp; Rollouts (<code>rc.manager.*</code>)</summary>

| OTel Metric Name | Type | Key Attributes |
| --- | --- | --- |
| `rc.manager.config.reloads` | Counter | `result` (`success`, `error`) |
| `rc.manager.config.last_reload_success` / `generation` | Gauge | *(none: `1` = last reload succeeded, `0` = failed)* |
| `rc.manager.rollout.evaluations` | Counter | `flag`, `rule`, `variant` |

</details>

<details>
<summary>Data Plane Gateway (<code>rc.datad.*</code>)</summary>

| OTel Metric Name | Type (Unit) | Key Attributes |
| --- | --- | --- |
| `rc.datad.connection.active` / `rc.datad.ssh.channel.active` | UpDownCounter | `network.protocol.name` (`ssh`, `envd`, `execd`) / `rc.datad.ssh.channel.type` |
| `rc.datad.connections` / `rc.datad.connection.duration` | Counter / Histogram (`s`) | `network.protocol.name`, `rc.datad.outcome`, `rc.datad.auth.method` / `rc.datad.phase` (`handshake`, `upstream_connect`, `session`) |
| `rc.datad.requests` / `rc.datad.request.duration` | Counter / Histogram (`s`) | `network.protocol.name`, `rc.datad.status` (`2xx`–`5xx`, `auth_failed`, `rate_limited`, `ok`, `rejected`, `error`, `other`), `rc.datad.request.type` |
| `rc.datad.errors` | Counter (`{error}`) | `network.protocol.name`, `rc.datad.error.reason` (`auth_failed`, `not_found`, `rate_limited`, `not_ready`, `upstream_connect`, `upstream_error`, `timeout`, `internal`) |
| `rc.datad.io` | Counter (`By`) | `network.protocol.name`, `network.io.direction` (`receive`, `transmit`) |

</details>

---

## Ready-to-Paste PromQL Queries & Alerting Ideas

<details>
<summary>PromQL queries (start success rate, P50/P95 latency, suspend duration, storage errors)</summary>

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

| Alert Idea | Trigger Condition | Action |
| --- | --- | --- |
| **Low Workspace Start Success Rate** | Start success rate `< 0.95` for `10m` | Group `rc_workspace_starts_total{rc_workspace_outcome="failure"}` by `error_type` and run `rcctl doctor`. |
| **Elevated Cold / Resume Latency** | P95 `rc_workspace_start_duration_seconds_bucket` exceeds your cluster baseline for `15m` | Check node provisioning, image cache hits, and [Performance & Benchmarks](performance.md). |
| **Storage / Archive Failure Spike** | `error_type="storage_error"` rate `> 0.05` or `controller_runtime_reconcile_errors_total{controller="workspace"}` sustained for `10m` | Inspect `status.storageArchive.state=Failed` Workspaces, S3 credentials, and Kopia or `ext4-block` Job logs. |
| **Manager Config Reload Failed** | `rc_manager_config_last_reload_success == 0` for `5m` | Check `ConfigReloadFailed` events on `rc-manager-config`. The active config stays on the previous valid generation. |
| **Gateway 5xx / Upstream Errors** | `rate(rc_datad_requests_total{rc_datad_status="5xx"}[5m]) > 0` or `rc_datad_outcome="upstream_error"` | Verify SPIFFE SVIDs and `rc-data-plane-gateway` reachability. See [Sandbox Gateway](sandbox-gateway.md#troubleshooting). |
