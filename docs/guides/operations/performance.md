# Performance & Benchmarks

This page reports measured `rc` lifecycle timings with sample counts, spread (min–max, standard deviation, P50/P95), and controlled A/B percentage deltas.

<details>
<summary>Metric definitions and test environment controls</summary>

### Metric Definitions

- **Cold create**: Time from `Workspace` creation to `Ready=True`, including PVC provisioning, Pod scheduling, image mount, and `rc-kube` readiness (`rc_workspace_start_duration_seconds`, `rc_workspace_start_kind="cold"`).
- **Warm resume**: Time from waking a `WarmSuspended` Workspace with an existing bound PVC to `Ready=True` (`rc_workspace_start_duration_seconds`, `rc_workspace_start_kind="resume"`).
- **WarmPool claim**: Time from fresh `Workspace` creation to `Ready=True` when the controller adopts a pre-warmed Pod from a `WorkspaceWarmPool`.
- **Idle suspend**: Time from an idle or manual suspend trigger until the runtime Pod terminates while the PVC stays bound (`rc_workspace_suspend_duration_seconds`).
- **S3 archive / restore**: Duration of the asynchronous S3 snapshot push Job or pre-start restore Job.

### Test Controls

- **Software**: Kubernetes `1.37`, `containerd` `2.3`, and `rc` `v0.52.2` with `ImageVolume` enabled.
- **Image cache**: Runner, `rc-kube`, and helper images are pre-warmed on target nodes unless noted.
- **Storage**: Local NVMe LVM thin-pool CSI (`Block` for Kata CLH, `Filesystem` for gVisor).
- **Kata CLH settings**: `docker.lazy: true`, `overhead_vcpus = 0`, `reclaim_guest_freed_memory = true`, `block_device_cache_direct = true`.

Results vary with image cache hit rate, storage IOPS, object-store region latency, and node autoscaling.

</details>

---

## Controlled A/B Comparisons

### 1. `ImageVolume` vs Legacy `rc-kube-install` (`gVisor`, cached image, `n = 3` rounds)

Both arms ran back-to-back on the same nodes with the same cached runner image.

| Operation | Legacy (`rc-kube-install`) | `ImageVolume` (`v0.52.2`) | Delta | Speedup |
| --- | --- | --- | :---: | :---: |
| **Cold create** | mean `9.0s` (min–max `9–9s`, σ `0.0s`) | mean `6.7s` (min–max `6–7s`, σ `0.6s`) | **`-25.6%`** (`-2.3s`) | **`1.34×`** |
| **Warm resume** | mean `3.0s` (min–max `3–3s`, σ `0.0s`) | mean `2.7s` (min–max `2–3s`, σ `0.6s`) | **`-10.0%`** (`-0.3s`) | **`1.11×`** |

### 2. Repeated Suspend and Wake Stability (`v0.52.2`, `n = 3` consecutive cycles)

Each Workspace wrote a sentinel file, suspended, resumed, and verified persistence across three consecutive cycles.

| Runtime & Stack | Cold Create (`n = 1`) | Warm Resume Mean (`n = 3`) | Spread (min–max, σ) |
| --- | :---: | :---: | :---: |
| **`gVisor`** (`ImageVolume`, `Filesystem`) | `7.0s` | **`2.3s`** | `2–3s`, σ `0.6s` |
| **`Kata CLH`** (`Block` + `ImageVolume` + `docker.lazy` + `overhead_vcpus=0`) | `13.0s` | **`11.3s`** | `11–12s`, σ `0.6s` |

### 3. `WorkspaceWarmPool` Fresh Create vs Cold Create

| Runtime | Cold Create | WarmPool Claim | Delta |
| --- | :---: | :---: | :---: |
| **`gVisor`** (`ImageVolume`) | `7.0s` | **`< 1.0s`** (`0s` server-side delta) | **`> 85%` faster** |
| **`Kata CLH`** (`Block` + DinD) | `12.0s` | **`< 1.0s`** (`0s` server-side delta) | **`> 90%` faster** |

> [!IMPORTANT]
> `WorkspaceWarmPool` accelerates fresh creates only. It does not accelerate wakes of existing `WarmSuspended` Workspaces.

### 4. S3 Archival and Restore[^env]

| Workload & Mode | Baseline / Input | Measured Result | Notes |
| --- | --- | --- | --- |
| **`gVisor` `kopia` restore** (`pod` vs `job` native `runc`) | `40m29s` (`pod` initContainer, multi-GB workspace) | **`18m26s`** (`-54.5%`, **`2.20×` faster**) | Native `runc` Job avoids per-file Sentry syscall overhead. |
| **`Kata CLH` `ext4-block`** (`partclone.ext4` + `zstd`) | 7,566 files, 143 MB Node.js/Vite/TS repo (`74.0 MiB` compressed) | Archive **`23s`** · Restore **`10–12s`** | 100% SHA-256 verified; scales with allocated bytes, not file count. |

---

## Fleet Telemetry Distribution (Mixed Runtimes)

Over an 8.5-hour production observation window on a mixed `gVisor` + `Kata CLH` cluster (Prometheus histograms):

| Metric | Sample Size (`n`) | P50 | Mean | P95 | Success Rate |
| --- | :---: | :---: | :---: | :---: | :---: |
| **Warm resume** (`rc_workspace_start_kind="resume"`) | `110` | **`6.72s`** | `10.02s` | `19.17s` | `100%` |
| **Cold create** (`rc_workspace_start_kind="cold"`) | `5` | `N/A`[^fleet-percentiles] | `16.76s` | `N/A`[^fleet-percentiles] | `100%` |
| **Idle suspend** (`rc_workspace_suspend_trigger="idle"`) | `108` | `N/A`[^fleet-percentiles] | **`1.52s`** | `N/A`[^fleet-percentiles] | `100%` |

The gap between P50 (`6.72s`) and P95 (`19.17s`) reflects runtime mix (`gVisor` vs `Kata CLH` microVM boot) plus tail scheduling and CSI attach variance under concurrent wakes.

---

## Tuning Levers

1. **Pre-warm fresh creates with `WorkspaceWarmPool`**: Reduces fresh create latency by `> 85–90%` (`< 1s`). See [Warm Pools](../deployment/features/warm-pools.md).
2. **Defer `dockerd` with `docker.lazy: true`**: Removes Docker daemon startup from the Kata CLH critical path. See [Runtimes & Isolation](../deployment/features/runtimes.md#1-kata-clh--lazy-docker-in-docker).
3. **Run `gVisor` Kopia restores in native `runc` (`archiveRestoreMode: job`, `restoreParallel: 16`)**: Cuts restore time by `~55%` (`> 2×` faster). See [Storage & S3 Archival](../deployment/features/storage-and-archival.md#why-these-settings-matter).
4. **Use raw `Block` (`virtio-blk`), `ext4-block`, and `block_device_cache_direct = true` on Kata CLH**: Eliminates `virtio-fs` metadata overhead and host/guest double page caching. See [Storage & S3 Archival](../deployment/features/storage-and-archival.md#filesystem-vs-block-virtio-blk-pvcs).
5. **Increase Kata node density (`overhead_vcpus = 0`, `reclaim_guest_freed_memory = true`, `runtime.podLevelResources: true`)**: Reduces node autoscaling queues during concurrent wakes. See [Runtimes & Isolation](../deployment/features/runtimes.md#installing--tuning-kata-deploy-kata-clh-runtime-rs).

<details>
<summary>How to measure and reproduce on your own cluster</summary>

1. Inspect `PodScheduled`, `Initialized`, and `Ready` timestamps on one Pod to isolate scheduling, CSI attach, and runtime boot:

   ```sh
   POD=$(kubectl get pod -n development -l rc.ayaka.io/workspace=dev -o jsonpath='{.items[0].metadata.name}')
   kubectl get pod -n development "$POD" -o jsonpath='{range .status.conditions[*]}{.type}{"\t"}{.status}{"\t"}{.lastTransitionTime}{"\n"}{end}'
   ```

2. Query fleet P50 and P95 percentiles from Prometheus histograms `rc_workspace_start_duration_seconds_bucket` and `rc_workspace_suspend_duration_seconds_bucket`. See [Observability & Metrics](observability.md#ready-to-paste-promql-queries--alerting-ideas).

</details>

[^env]: Measured under the software, storage, and Kata CLH controls in *Metric definitions and test environment controls* above.
[^fleet-percentiles]: `N/A` for `Cold create` because `n = 5` is too small for meaningful percentiles, and for `Idle suspend` because only the window mean was captured.
