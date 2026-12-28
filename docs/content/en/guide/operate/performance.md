# Performance

Reference lifecycle timings and tuning levers for <RcWorkspace /> create, suspend, wake, and archive/restore operations.

All measurements below come from a single controlled benchmark environment and include sample size, spread (min–max, standard deviation, P50/P95), and A/B deltas. Treat them as reference bands rather than SLAs when calibrating your own [observability metrics](observability.md); use [How to measure on your own cluster](#how-to-measure-on-your-own-cluster) to collect comparable numbers.

<details>
<summary>Metric definitions and test setup</summary>

### Metric Definitions {#metric-definitions}

- **Cold create:** Time from `Workspace` creation to `Ready=True`, including <KubernetesPVC /> provisioning, <KubernetesPod /> scheduling, image mount, and `rc-kube` readiness (`rc_workspace_start_duration_seconds`, `rc_workspace_start_kind="cold"`).
- **Warm resume:** Time from waking a `WarmSuspended` Workspace with an existing bound PVC to `Ready=True` (`rc_workspace_start_duration_seconds`, `rc_workspace_start_kind="resume"`).
- **WarmPool claim:** Time from fresh `Workspace` creation to `Ready=True` when adopting a pre-warmed Pod from a <RcWorkspaceWarmPool />.
- **Idle suspend:** Time from an idle or manual suspend trigger until the runtime Pod terminates while the PVC stays bound (`rc_workspace_suspend_duration_seconds`).
- **<TechS3 /> archive / restore:** Duration of the asynchronous S3 snapshot push <KubernetesJob /> or pre-start restore Job.

### Test Controls {#test-controls}

- **Software:** <Kubernetes /> `1.37`, <TechContainerd /> `2.3`, and `rc` `v0.52.2` with <KubernetesImageVolume /> enabled.
- **Image cache:** Runner, `rc-kube`, and helper images pre-warmed on target <KubernetesNode>nodes</KubernetesNode> unless noted.
- **Storage:** Local NVMe LVM thin-pool <KubernetesCSI /> (`Block` for <TechKata>Kata</TechKata> CLH, `Filesystem` for <TechGvisor />).
- **Kata CLH settings:** `docker.lazy: true`, `overhead_vcpus = 0`, `reclaim_guest_freed_memory = true`, `block_device_cache_direct = true`.

Measured timings vary with image cache hit rate, storage IOPS, object-store region latency, and node autoscaling queues.

</details>


## Reference baselines {#reference-baselines}

### 1. `ImageVolume` vs Legacy `rc-kube-install` (`gVisor`, cached image, `n = 3` rounds) {#_1-imagevolume-vs-legacy-rc-kube-install-gvisor-cached-image-n-3-rounds}

Both arms ran back-to-back on the same nodes with the same cached runner image.

| Operation | Legacy (`rc-kube-install`) | `ImageVolume` (`v0.52.2`) | Delta | Speedup |
| --- | --- | --- | :---: | :---: |
| **Cold create** | mean `9.0s` (min–max `9–9s`, σ `0.0s`) | mean `6.7s` (min–max `6–7s`, σ `0.6s`) | **`-25.6%`** (`-2.3s`) | **`1.34×`** |
| **Warm resume** | mean `3.0s` (min–max `3–3s`, σ `0.0s`) | mean `2.7s` (min–max `2–3s`, σ `0.6s`) | **`-10.0%`** (`-0.3s`) | **`1.11×`** |

### 2. Repeated Suspend and Wake Stability (`v0.52.2`, `n = 3` consecutive cycles) {#_2-repeated-suspend-and-wake-stability-v0-52-2-n-3-consecutive-cycles}

Each <RcWorkspace /> wrote a sentinel file, suspended, resumed, and verified persistence across three consecutive cycles.

| Runtime & Stack | Cold Create (`n = 1`) | Warm Resume Mean (`n = 3`) | Spread (min–max, σ) |
| --- | :---: | :---: | :---: |
| **`gVisor`** (`ImageVolume`, `Filesystem`) | `7.0s` | **`2.3s`** | `2–3s`, σ `0.6s` |
| **`Kata CLH`** (`Block` + `ImageVolume` + `docker.lazy` + `overhead_vcpus=0`) | `13.0s` | **`11.3s`** | `11–12s`, σ `0.6s` |

### 3. `WorkspaceWarmPool` Fresh Create vs Cold Create {#_3-workspacewarmpool-fresh-create-vs-cold-create}

| Runtime | Cold Create | WarmPool Claim | Delta |
| --- | :---: | :---: | :---: |
| **`gVisor`** (`ImageVolume`) | `7.0s` | **`< 1.0s`** (`0s` server-side delta) | **`> 85%` faster** |
| **`Kata CLH`** (`Block` + <TechDocker>DinD</TechDocker>) | `12.0s` | **`< 1.0s`** (`0s` server-side delta) | **`> 90%` faster** |

Supported warm pool scenarios: [What a warm pool speeds up](warm-pools.md#what-a-warm-pool-speeds-up).

### 4. S3 Archival and Restore[^env] {#_4-s3-archival-and-restore}

| Workload & Mode | Baseline / Input | Measured Result | Notes |
| --- | --- | --- | --- |
| **`gVisor` `kopia` restore** (`pod` vs `job` native `runc`) | `40m29s` (`pod` initContainer, multi-GB workspace) | **`18m26s`** (`-54.5%`, **`2.20×` faster**) | Native `runc` <KubernetesJob /> avoids per-file Sentry syscall overhead. |
| **`Kata CLH` `ext4-block`** (`partclone.ext4` + `zstd`) | 7,566 files, 143 MB <TechNodejs />/Vite/TS repo (`74.0 MiB` compressed) | Archive **`23s`** · Restore **`10–12s`** | 100% SHA-256 verified; scales with allocated bytes, not file count. |


## Fleet distribution (mixed runtimes) {#fleet-distribution-mixed-runtimes}

Captured over an 8.5-hour production observation window on a mixed `gVisor` + `Kata CLH` cluster (<TechPrometheus /> histograms):

| Metric | Sample Size (`n`) | P50 | Mean | P95 | Success Rate |
| --- | :---: | :---: | :---: | :---: | :---: |
| **Warm resume** (`rc_workspace_start_kind="resume"`) | `110` | **`6.72s`** | `10.02s` | `19.17s` | `100%` |
| **Cold create** (`rc_workspace_start_kind="cold"`) | `5` | `N/A`[^fleet-percentiles] | `16.76s` | `N/A`[^fleet-percentiles] | `100%` |
| **Idle suspend** (`rc_workspace_suspend_trigger="idle"`) | `108` | `N/A`[^fleet-percentiles] | **`1.52s`** | `N/A`[^fleet-percentiles] | `100%` |

The spread between P50 (`6.72s`) and P95 (`19.17s`) reflects runtime mix (`gVisor` vs `Kata CLH` microVM boot) plus tail scheduling and <KubernetesCSI /> attach variance under concurrent wakes.


## Tune for speed {#tune-for-speed}

1. **Pre-warm fresh creates with <RcWorkspaceWarmPool />:** Cuts fresh create latency by `> 85–90%` (`< 1s`). See [Warm pools](warm-pools.md).
2. **Defer `dockerd` with `docker.lazy: true`:** Removes <TechDocker /> daemon boot from the <TechKata>Kata</TechKata> CLH critical path ([Kata Containers](../deploy/runtimes/kata.md#deploy-kata-clh-with-lazy-docker-in-docker)).
3. **Run `gVisor` Kopia restores in native `runc` (`archiveRestoreMode: job`, `restoreParallel: 16`):** Cuts restore duration by `~55%` (`> 2×` faster) ([Storage archives](storage-archive.md#why-these-settings)).
4. **Use raw `Block` (`virtio-blk`), `ext4-block`, and `block_device_cache_direct = true` on Kata CLH:** Removes `virtio-fs` metadata cost and host/guest double page caching ([Storage volumes](storage-volumes.md#choose-a-mode)).
5. **Increase Kata node density (`overhead_vcpus = 0`, `reclaim_guest_freed_memory = true`, `runtime.podLevelResources: true`):** Reduces <KubernetesNode>node</KubernetesNode> autoscaling queues during concurrent wakes ([Kata Containers](../deploy/runtimes/kata.md#install-and-tune-kata-deploy)).

## How to measure on your own cluster {#how-to-measure-on-your-own-cluster}

1. Inspect `PodScheduled`, `Initialized`, and `Ready` timestamps on a single <KubernetesPod /> to isolate scheduling, <KubernetesCSI /> attach, and runtime boot latency:

   ```sh
   POD=$(kubectl get pod -n development -l rc.ayaka.io/workspace=dev -o jsonpath='{.items[0].metadata.name}')
   kubectl get pod -n development "$POD" -o jsonpath='{range .status.conditions[*]}{.type}{"\t"}{.status}{"\t"}{.lastTransitionTime}{"\n"}{end}'
   ```

2. Query fleet P50 and P95 percentiles from <TechPrometheus /> histograms `rc_workspace_start_duration_seconds_bucket` and `rc_workspace_suspend_duration_seconds_bucket` ([Query and alert](observability.md#query-and-alert)).

## Next steps {#next-steps}

- [Observability](observability.md): collect the metrics behind these baselines.
- [Warm pools](warm-pools.md): sub-second fresh creates.
- [Storage archives](storage-archive.md): faster archive and restore paths.

[^env]: Measured under the software, storage, and Kata CLH settings in *Metric definitions and test setup* above.
[^fleet-percentiles]: `N/A` for `Cold create` because `n = 5` is too small for meaningful percentiles, and for `Idle suspend` because only the window mean was captured.
