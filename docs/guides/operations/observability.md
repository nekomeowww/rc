# Observability & Metrics

`rc` exposes two complementary telemetry surfaces:

1. **Controller-runtime Prometheus endpoint** (`:8443/metrics`) on `rc-controller-manager` for `controller_runtime_*`, `workqueue_*`, and process metrics.
2. **OpenTelemetry SDK (`OTEL_*`)** on `rc-controller-manager` and `rc-data-plane-gateway` for domain metrics (`rc.workspace.*`, `rc.manager.*`, `rc.datad.*`), distributed traces, and Go runtime metrics.

---

## Metrics Endpoint & `ServiceMonitor`

`rc-controller-manager` serves Prometheus metrics when `--metrics-bind-address` is non-zero (default `0` in the binary; `:8443` HTTPS with Kubernetes ServiceAccount authn/authz when enabled via Helm or Kustomize).

Enable the endpoint and Prometheus Operator `ServiceMonitor` in Helm values:

```yaml
metrics:
  enabled: true
  serviceMonitor:
    enabled: true
```

For Kustomize deployments, enable `config/default/manager_metrics_patch.yaml` (`--metrics-bind-address=:8443`) and `config/prometheus/monitor.yaml` (with `config/prometheus/monitor_tls_patch.yaml` when using cert-manager).

---

## OpenTelemetry (`OTEL_EXPORTER_OTLP_*`)

`rc-controller-manager` and `rc-data-plane-gateway` initialize OpenTelemetry via `autoexport` whenever `OTEL_EXPORTER_OTLP_ENDPOINT` (or a signal-specific `OTEL_EXPORTER_OTLP_METRICS_ENDPOINT` / `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT`, or `OTEL_METRICS_EXPORTER` / `OTEL_TRACES_EXPORTER`) is set and `OTEL_SDK_DISABLED` is not `true`.

Configure OTLP export on `rc-controller-manager` via Helm `extraEnv` (or `extraEnvFrom` for secret headers):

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
> When scraped via an OpenTelemetry Collector Prometheus exporter or ingested into a Prometheus-compatible backend via OTLP, dot-separated OTel metric and attribute names translate to underscores, monotonic counters gain `_total`, and unit `s` histograms gain `_seconds_{bucket,sum,count}` (for example, `rc.workspace.start.duration` becomes `rc_workspace_start_duration_seconds_bucket`).

---

## Key Metrics

All metric names and attributes below are emitted by `internal/metrics/` and `internal/managerconfig/`. All attributes are strictly low-cardinality (never workspace names or namespaces).

### Workspace Lifecycle & Capacity (`rc-controller-manager`)

| OTel Metric Name | Type (Unit) | Key Attributes |
| --- | --- | --- |
| `rc.workspace.count` | ObservableGauge (`{workspace}`) | `rc.workspace.phase` (`pending`, `starting`, `running`, `suspending`, `suspended`, `degraded`, `deleting`, `unknown`), `rc.workspace.mode` (`dedicated`, `shared`) |
| `rc.workspace.starts` | Counter (`{start}`) | `rc.workspace.start.kind` (`cold`, `resume`), `rc.workspace.outcome` (`success`, `failure`), `error.type` *(on failure: `admission_rejected`, `initialization_failed`, `runtime_terminal`, `runtime_pod_conflict`, `storage_error`)* |
| `rc.workspace.start.duration` | Histogram (`s`) | `rc.workspace.start.kind`, `rc.workspace.outcome`, `error.type` *(buckets `0.5s`–`300s`)* |
| `rc.workspace.suspend.duration` | Histogram (`s`) | `rc.workspace.suspend.trigger` (`manual`, `idle`, `max_run_duration`; buckets `0.5s`–`120s`) |
| `rc.workspace.state.duration` | Histogram (`s`) | `rc.workspace.state` (`active`, `suspended`; buckets `60s`–`86400s`) |
| `rc.workspace.resource.cpu.{limit,request}` | ObservableGauge (`{core}`) | `rc.workspace.phase`, `rc.workspace.mode` |
| `rc.workspace.resource.memory.{limit,request}` | ObservableGauge (`By`) | `rc.workspace.phase`, `rc.workspace.mode` |
| `rc.workspace.resource.storage.limit` | ObservableGauge (`By`) | `rc.workspace.phase`, `rc.workspace.mode` |
| `rc.workspace.execution.active` | ObservableGauge (`{execution}`) | `rc.workspace.mode` |
| `rc.workspace.mount.count` / `rc.workspace.secret.count` | ObservableGauge | `rc.workspace.mount.type`, `rc.workspace.mount.read_only` / `rc.workspace.secret.kind` |

### Manager Config & Rollouts (`rc-controller-manager`)

| OTel Metric Name | Type | Key Attributes |
| --- | --- | --- |
| `rc.manager.config.reloads` | Counter | `result` (`success`, `error`) |
| `rc.manager.config.last_reload_success` / `generation` | Gauge | *(none — `1` = last reload succeeded, `0` = failed)* |
| `rc.manager.rollout.evaluations` | Counter | `flag`, `rule`, `variant` |

### Data Plane Gateway (`rc-data-plane-gateway`)

| OTel Metric Name | Type (Unit) | Key Attributes |
| --- | --- | --- |
| `rc.datad.connection.active` / `rc.datad.ssh.channel.active` | UpDownCounter | `network.protocol.name` (`ssh`, `envd`, `execd`) / `rc.datad.ssh.channel.type` |
| `rc.datad.connections` / `rc.datad.connection.duration` | Counter / Histogram (`s`) | `network.protocol.name`, `rc.datad.outcome`, `rc.datad.auth.method` / `rc.datad.phase` (`handshake`, `upstream_connect`, `session`) |
| `rc.datad.requests` / `rc.datad.request.duration` | Counter / Histogram (`s`) | `network.protocol.name`, `rc.datad.status` (`2xx`–`5xx`, `other`), `rc.datad.request.type` |
| `rc.datad.io` | Counter (`By`) | `network.protocol.name`, `network.io.direction` (`receive`, `transmit`) |

---

## Ready-to-Paste PromQL Queries & Alerting Ideas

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

| Alert Idea | Trigger Condition | Action |
| --- | --- | --- |
| **Low Workspace Start Success Rate** | Start success rate `< 0.95` for `10m` | Group `rc_workspace_starts_total{rc_workspace_outcome="failure"}` by `error_type` and run `rcctl doctor`. |
| **Elevated Cold / Resume Latency** | P95 `rc_workspace_start_duration_seconds_bucket` exceeds your cluster envelope for `15m` | Check node provisioning, image cache hits, and [Performance & Tuning](performance.md). |
| **Storage / Archive Failure Spike** | `error_type="storage_error"` rate `> 0.05` or `controller_runtime_reconcile_errors_total{controller="workspace"}` sustained for `10m` | Inspect `status.storageArchive.state=Failed` Workspaces, S3 credentials, and Kopia/ext4-block Job logs. |
| **Manager Config Reload Failed** | `rc_manager_config_last_reload_success == 0` for `5m` | Check `ConfigReloadFailed` events on `rc-manager-config`; active config remains on the previous valid generation. |
| **Gateway 5xx / Upstream Errors** | `rate(rc_datad_requests_total{rc_datad_status="5xx"}[5m]) > 0` or `rc_datad_outcome="upstream_error"` | Verify SPIFFE SVIDs and `rc-data-plane-gateway` reachability — see [Sandbox Gateway](sandbox-gateway.md#troubleshooting). |
