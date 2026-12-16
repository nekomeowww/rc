# Performance & Tuning

This benchmark guide defines `rc` lifecycle metrics, test controls, reference measurements, and tuning levers. Use these numbers as a baseline to compare your own cluster measurements.

---

## Scope and Metric Definitions

Each benchmark measures one phase of a Linux Workspace lifecycle from the operator or user perspective.

| Phase | Definition | Primary Metric |
| --- | --- | --- |
| **Cold create** | Time from `Workspace` creation to `Ready=True`, including PVC provisioning, Pod scheduling, image mount, and `rc-kube` readiness. | `rc_workspace_start_duration_seconds` (`rc_workspace_start_kind="cold"`) |
| **Warm resume** | Time from waking a `WarmSuspended` Workspace with an existing bound PVC to `Ready=True`. | `rc_workspace_start_duration_seconds` (`rc_workspace_start_kind="resume"`) |
| **WarmPool claim** | Time from fresh `Workspace` creation to `Ready=True` when the controller claims a pre-warmed Pod from a `WorkspaceWarmPool`. | `rc_workspace_start_duration_seconds` (`rc_workspace_start_kind="cold"`) |
| **Idle suspend** | Time from idle or manual suspend trigger until the runtime Pod terminates. The PVC stays bound. | `rc_workspace_suspend_duration_seconds` (`rc_workspace_suspend_trigger`) |
| **S3 archive** | Time for the asynchronous archival Job to snapshot a suspended PVC and upload blocks or objects to S3. | Archive Job duration (`kubectl get jobs`) |
| **S3 restore** | Time to hydrate a new or archived PVC from S3 before the runtime Pod starts. | Restore Job duration or `Initialized` condition delta |

---

## Test Environment and Controls

Reference numbers come from controlled single-region clusters with these fixed settings:

- **Control plane and runtime**: Kubernetes `1.37`, `containerd` `2.3`, and `rc` `v0.52.2` with `ImageVolume` enabled.
- **Image cache**: All `rc` runner, `rc-kube`, and helper images are pre-warmed on the target nodes.
- **Storage**: Local NVMe thin-pool CSI for cloud-hosted nodes, or network iSCSI raw `Block` CSI for bare-metal nodes.
- **Kata CLH configuration**: `docker.lazy: true`, `runtime.podLevelResources: true`, and `kata-deploy` drop-in overrides (`overhead_vcpus = 0`, `reclaim_guest_freed_memory = true`, `block_device_cache_direct = true`).

Your cluster results depend on image cache hit rate, storage IOPS and throughput, object-store region latency, and available node capacity. Cold image pulls, slower network block volumes, or node autoscaling add time directly to these baselines.

---

## Reference Benchmark Scenarios

### Scenario A: Interactive Workspace Lifecycle (Cached Image)

This scenario measures single-Workspace startup and suspend latency when nodes already hold the required container images.

| Runtime / Path | Cold Create | Warm Resume | Suspend |
| --- | :---: | :---: | :---: |
| **`gVisor`** (`ImageVolume`, `Filesystem`) | `~7s` | `~2–3s` | `~1–2s` |
| **`Kata CLH`** (`Block` + `ImageVolume` + `docker.lazy: true` + `overhead_vcpus=0`) | `~11–13s` | `~8–12s` | `~1–2s` |
| **`WorkspaceWarmPool`** (fresh create, `gVisor` or `Kata Block`) | **`< 1s`** | *N/A* | `~1–2s` |

Key behavioral details and latency floor:

- **Remaining latency floor**: After caching images and deferring `dockerd`, startup time is bound by Kubernetes scheduling, CSI volume attach and mount, VPC CNI network setup, and Kata microVM kernel boot.
- **Lazy Docker startup**: With `docker.lazy: true`, `dockerd` inside Kata CLH starts on the first `docker` command instead of during Pod boot.
- **WarmPool scope**: `WorkspaceWarmPool` accelerates fresh creates only. It does not accelerate wakes of existing `WarmSuspended` Workspaces.
- **Asynchronous archival**: On suspend, the runtime Pod exits in `~1–2s` while the PVC stays bound. If S3 archival is enabled, the archive Job runs asynchronously afterward.

### Scenario B: S3 Archival and Restore

This scenario measures cold-tier storage round trips using a reference Node.js workspace containing `~7,500` files (`~140 MB` total).

| Storage & Format | Runtime | Archive Duration | Restore Duration |
| --- | --- | :---: | :---: |
| **`Block` + `ext4-block`** (`partclone.ext4` + `zstd`) | `Kata CLH` | `~23s` | `~10–12s` |
| **`Filesystem` + `kopia`** (`archiveRestoreMode: job`, `restoreParallel: 16`) | `gVisor` | Varies by delta | **>2x faster** than `pod` mode |

Where time is spent:

- **`ext4-block` scales with used bytes**: `partclone.ext4` reads allocated filesystem blocks directly and streams them through `zstd`. Archival and restore duration stay independent of file count.
- **Native `runc` restore avoids Sentry overhead**: For `gVisor` `Filesystem` PVCs, setting `archiveRestoreMode: job` runs Kopia restore in a native `runc` Job instead of inside the gVisor Sentry kernel. Bypassing per-file Sentry syscalls cuts restore time by more than 2x on small-file-heavy repositories.

---

## How to Measure Your Cluster

### 1. Isolate Single-Pod Startup Phases

Inspect the `PodScheduled`, `Initialized`, and `Ready` condition timestamps on a newly created or resumed Workspace Pod. Compare the deltas to separate scheduling, CSI volume mount, and runtime startup:

```sh
POD=$(kubectl get pod -n development -l rc.ayaka.io/workspace=dev -o jsonpath='{.items[0].metadata.name}')
kubectl get pod -n development "$POD" -o jsonpath='{range .status.conditions[*]}{.type}{"\t"}{.status}{"\t"}{.lastTransitionTime}{"\n"}{end}'
```

### 2. Track Fleet Percentiles in Prometheus

Query the OpenTelemetry-exported Prometheus histograms to measure P50 and P95 cold-create, warm-resume, and suspend latency across your fleet:

- `rc_workspace_start_duration_seconds_bucket` (split by `rc_workspace_start_kind`)
- `rc_workspace_suspend_duration_seconds_bucket` (split by `rc_workspace_suspend_trigger`)

See [Observability & Metrics](observability.md#ready-to-paste-promql-queries--alerting-ideas) for copy-and-paste PromQL queries.

---

## Tuning Levers

Apply these levers in order of impact to reduce latency and improve node density:

1. **Enable `WorkspaceWarmPool` with `defaults.rules` auto-claim**: Cuts fresh create latency from `7–13s` to **`< 1s`**. See [Warm Pools](../deployment/features/warm-pools.md).
2. **Set `docker.lazy: true` on Kata CLH**: Defers `dockerd` boot until the first `docker` call and saves several seconds on every cold create and warm resume. See [Runtimes & Isolation](../deployment/features/runtimes.md#1-kata-clh--lazy-docker-in-docker).
3. **Set `archiveRestoreMode: job` and `restoreParallel: 16` for `gVisor` + `kopia`**: Cuts Kopia restore duration by more than 2x on small-file projects by bypassing Sentry syscalls. See [Storage & S3 Archival](../deployment/features/storage-and-archival.md#why-these-settings-matter).
4. **Use raw `Block` (`virtio-blk`), `ext4-block`, and `block_device_cache_direct = true` on Kata CLH**: Removes `virtio-fs` metadata overhead, avoids host and guest double page caching, and keeps archival independent of file count. See [Storage & S3 Archival](../deployment/features/storage-and-archival.md#filesystem-vs-block-virtio-blk-pvcs).
5. **Apply Kata density settings (`overhead_vcpus = 0`, `reclaim_guest_freed_memory = true`, `runtime.podLevelResources: true`)**: Removes idle vCPU overhead, returns freed guest RAM to the host, and increases microVM density per node. See [Runtimes & Isolation](../deployment/features/runtimes.md#installing--tuning-kata-deploy-kata-clh-runtime-rs).
6. **Pre-cache images and configure a regional mirror**: Mirror all 9 `rc` images and set `docker.registryMirror` to prevent multi-second cold image pulls on newly scaled nodes. See [Registries & Upgrades](../deployment/features/registries-and-upgrades.md).
