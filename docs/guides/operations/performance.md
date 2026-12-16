# Performance & Tuning

Reference latency envelopes, ranked tuning levers, and measurement commands for `rc` clusters.

> [!NOTE]
> The numbers below are **reference latency envelopes** measured with pre-cached container images on NVMe/SSD CSI storage (such as managed cloud Kubernetes with a local NVMe LVM thin-pool or bare-metal Kubernetes with local NVMe / iSCSI raw Block volumes). Cold image pulls, slower network block storage, or cross-region S3 buckets will add to these ranges.

---

## Reference Latency Envelopes

### Workspace Lifecycle (Cached Images, NVMe/SSD CSI)

| Runtime & Configuration | Cold Create | Warm Resume | Notes |
| --- | --- | --- | --- |
| **`gVisor`** (`ImageVolume`, `Filesystem`) | `~7s` | `~2–3s` | Sentry sandbox startup + `ImageVolume` mount. |
| **`Kata CLH`** (`Block` + `ImageVolume` + `docker.lazy: true` + `overhead_vcpus=0`) | `~11–13s` | `~8–12s` | Cloud Hypervisor microVM boot + `virtio-blk` attach; `dockerd` starts lazily on first `docker` call. |
| **`WorkspaceWarmPool`** (fresh create, `gVisor` or `Kata Block`) | **`< 1s`** | *N/A* | Pre-warms **fresh creates** only; does not accelerate wakes of existing `WarmSuspended` Workspaces. |
| **Idle / manual suspend** *(all Linux runtimes)* | — | `~1–2s` | Graceful process drain + Pod teardown. PVC stays bound; S3 archival runs asynchronously afterward if enabled. |

### S3 Archival & Restore (~7,500-File / ~140 MB Node Project)

| Archival Mode | Archive | Restore | Notes |
| --- | --- | --- | --- |
| **`Block` + `ext4-block`** (`Kata CLH`) | `~23s` | `~10–12s` | `partclone.ext4` + `zstd` streams used ext4 blocks directly; latency scales with used bytes rather than file count. |
| **`Filesystem` + `kopia` (`archiveRestoreMode: job`)** (`gVisor`) | *varies by delta* | **>2x faster** than `pod` mode | Routing `gvisor` restores to a native `runc` Job (`restoreParallel: 16`) avoids Sentry per-file syscall overhead on large trees. |

---

## Tuning Levers Ranked by Impact

| Rank | Lever | Impact | Guide |
| --- | --- | --- | --- |
| **1** | **`WorkspaceWarmPool` + `defaults.rules` auto-claim** | Cuts fresh create latency from `7–13s` to **`< 1s`** | [Warm Pools](../deployment/features/warm-pools.md) |
| **2** | **`docker.lazy: true`** (Kata CLH) | Defers `dockerd` boot until the first `docker` command, saving several seconds on every cold create and resume | [Runtimes & Isolation](../deployment/features/runtimes.md#1-kata-clh--lazy-docker-in-docker) |
| **3** | **`archiveRestoreMode: job` + `restoreParallel: 16`** (`gVisor` + `kopia`) | Cuts Kopia restore time by **>2x** on small-file-heavy projects by bypassing gVisor Sentry syscalls | [Storage & S3 Archival](../deployment/features/storage-and-archival.md#why-these-settings-matter) |
| **4** | **Raw `Block` (`virtio-blk`) + `ext4-block` + `block_device_cache_direct = true`** (Kata CLH) | Removes `virtio-fs` metadata overhead, prevents host/guest double page caching, and keeps archival independent of file count | [Storage & S3 Archival](../deployment/features/storage-and-archival.md#filesystem-vs-block-virtio-blk-pvcs) |
| **5** | **Kata tuning (`overhead_vcpus = 0`, `reclaim_guest_freed_memory = true`, `runtime.podLevelResources: true`)** | Eliminates idle vCPU tax, returns freed guest RAM to the host, and improves microVM node density | [Runtimes & Isolation](../deployment/features/runtimes.md#installing--tuning-kata-deploy-kata-clh-runtime-rs) |
| **6** | **Pre-cached images & regional mirror** (9 `rc` images + `docker.registryMirror`) | Prevents multi-second cold image pulls on freshly scaled nodes | [Registries & Upgrades](../deployment/features/registries-and-upgrades.md) |

---

## Measuring Your Own Cluster

Inspect `PodScheduled -> Initialized -> Ready` timestamps on a newly created or resumed Workspace Pod to isolate scheduling, image/volume setup, and runtime startup:

```sh
POD=$(kubectl get pod -n development -l rc.ayaka.io/workspace=dev -o jsonpath='{.items[0].metadata.name}')
kubectl get pod -n development "$POD" -o jsonpath='{range .status.conditions[*]}{.type}{"\t"}{.status}{"\t"}{.lastTransitionTime}{"\n"}{end}'
```

For fleet-wide P50/P95 cold-create, resume, and suspend latency over time, query the `rc_workspace_start_duration_seconds_bucket` and `rc_workspace_suspend_duration_seconds_bucket` histograms — see [Observability & Metrics](observability.md#ready-to-paste-promql-queries--alerting-ideas).
