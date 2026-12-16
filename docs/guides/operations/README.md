# Operations & Custom Images

This hub covers day-2 platform operations for `rc` clusters:

| Guide | What it covers |
| --- | --- |
| **[Sandbox Data Plane Gateway & SPIFFE mTLS](sandbox-gateway.md)** | Deploying `rc-data-plane-gateway` (`execd:44772`, `envd:49983`, `ssh:2222`), SPIFFE mTLS (`spire-agent.sock` vs `PodCertificateRequest` for Kata), Helm `dataPlaneGateway.*`, and troubleshooting |
| **[Progressive Rollouts](rollout.md)** | Cohort and percentage rollouts (`rollouts.*`), CEL `when` rules, inspecting `workspaces.rc.ayaka.io/rollouts`, canary & rollback workflow, and `WorkspaceWarmPool` interaction |
| **[Doctor](../../doctor.md)** | Read-only `rcctl doctor` diagnostics for PVC requests, stale statuses, missing runtime Pods, and deletion blockers |
| **[Composable Deployment Guides](../deployment/README.md)** | Atomic Helm/config modules for runtimes, storage & S3 archival, warm pools, private registries, and OS targets |

The sections below provide the `rc-manager-config` (`config.rc.ayaka.io/v1alpha1`) reference, operational pitfalls summary, Prometheus/OpenTelemetry metrics, Workspace image upgrades, custom Linux images with `ImageVolume`-injected `rc-kube`, Pod scheduling, and GPUs.

---

## `rc-manager-config` Reference (`config.rc.ayaka.io/v1alpha1`)

`rc-controller-manager` watches a `ConfigMap` in `POD_NAMESPACE` (default name `rc-manager-config`, key `config.yaml`, configurable via `--configmap-name` / `--configmap-key`) and hot-reloads changes without restarting the controller.

- **Precedence**: `built-in defaults < rc-manager-config < explicit CLI flags / legacy env vars`. Remove overlapping CLI flags from the controller Deployment when managing settings via `rc-manager-config`.
- **Strict decoding**: Unknown YAML keys are rejected so typos cannot silently fall back to defaults. Failed reloads keep the previous valid snapshot and emit a `ConfigReloadFailed` Warning event on the ConfigMap; successful reloads emit `ConfigReloaded`.
- **Non-disruptive updates**: Changes to fields that affect newly created Pods update `RuntimeConfigHash` and mark existing running Workspaces `Outdated=True` without evicting them.
- **No secrets in ConfigMap**: Secret credentials (such as `RC_ARCHIVE_REPO_PASSWORD_SECRET`, `RC_ARCHIVE_STATIC_ACCESS_KEY_ID`, and `RC_ARCHIVE_STATIC_SECRET_ACCESS_KEY`) are never stored in `rc-manager-config`; inject them via Kubernetes Secrets and environment variables.

See [`config/manager/manager_config.example.yaml`](../../../config/manager/manager_config.example.yaml) for a complete, validated example.

### `runtime`

| Field | Type | Default | Description |
| --- | --- | --- | --- |
| `runnerImage` | `string` | `ghcr.io/nekomeowww/rc/runner:latest` | Default Linux Workspace runner image when `Workspace.spec.image` is empty. |
| `windowsRunnerImage` | `string` | `""` | Default Windows Workspace runner image. |
| `darwinRunnerImage` | `string` | `""` | Default macOS (`darwin`) Workspace runner image. |
| `darwinWorkspaceRoot` | `string` | `""` | Absolute host root path on macOS worker nodes. |
| `lxcfsDir` | `string` | `""` | Absolute host directory serving LXCFS (for example `/var/lib/lxcfs`). Empty disables LXCFS mounts. |
| `rcKubeImage` | `string` | `ghcr.io/nekomeowww/rc/rc-kube:<version>` | Image mounted via `ImageVolume` to inject `rc-kube` and `tini` into Linux Pods. |
| `envToolsImage` | `string` | `ghcr.io/nekomeowww/rc/env-tools:<version>` | Image mounted via `ImageVolume` at `/opt/rc/env-tools` in `WorkspaceEnvironment` build Pods. |
| `podLevelResources` | `*bool` | `false` | Enables Kubernetes pod-level resource accounting (`spec.resources` on Workspace Pods). Recommended on Kata CLH clusters. |

### `lifecycle`

| Field | Type | Default | Description |
| --- | --- | --- | --- |
| `workspaceStartTimeout` | `duration` | `1h` | Minimum idle grace period before a starting Workspace becomes Ready. |
| `temporaryWorkspaceStartTimeout` | `duration` | `15m` | Maximum time a temporary Workspace (`rcctl run`) may remain without executions before cleanup. |
| `temporaryWorkspaceCleanupDelay` | `duration` | `5m` | Post-completion grace period before a temporary Workspace is deleted. |

### `docker`

| Field | Type | Default | Description |
| --- | --- | --- | --- |
| `runtimeClass` | `string` | `""` | `RuntimeClassName` required when Docker-in-Docker (`spec.docker.enabled: true`) is enabled (for example `kata-clh-runtime-rs`). |
| `allowUnsafeDefaultRuntime` | `*bool` | `false` | Permits privileged DinD on the default `runc` runtime when `runtimeClass` is empty. Do not enable in multi-tenant clusters. |
| `dindImage` | `string` | `docker:28-dind` | Docker-in-Docker sidecar image. |
| `nodeSelector` | `map[string]string` | `{}` | Additional nodeSelector applied to Pods with Docker enabled. |
| `tolerations` | `[]Toleration` | `[]` | Additional tolerations applied to Pods with Docker enabled. |
| `storageClass` | `string` | `""` | StorageClass for the ephemeral DinD `/var/lib/docker` PVC (falls back to Workspace home StorageClass when empty). |
| `storageVolumeMode` | `string` | `filesystem` | Volume mode for Docker PVC: `filesystem` or `block` (recommended for Kata `virtio-blk`). |
| `defaultStorage` | `quantity` | `20Gi` | Default size of the Docker PVC. |
| `registryMirror` | `string` | `""` | Pull-through registry mirror URL passed to `dockerd`. |
| `lazy` | `*bool` | `false` | Delays `dockerd` startup until the first Docker socket access inside the Workspace, saving memory and boot time. |

### `needy`

| Field | Type | Default | Description |
| --- | --- | --- | --- |
| `image` | `string` | `""` | Container image for Needy executor Workspaces and Actors. |
| `kvmResource` | `string` | `""` | Extended resource name for `/dev/kvm` device plugin (if used). |
| `kvmNodeSelector` | `map[string]string` | `{}` | Node selector for KVM-backed Needy Pods. |
| `kvmTolerations` | `[]Toleration` | `[]` | Tolerations for KVM-backed Needy Pods. |
| `daemonKvm` | `*bool` | `false` | Enables KVM acceleration on Needy daemons. |
| `daemonStorageClass` | `string` | `""` | StorageClass for Needy daemon volumes. |
| `gatewayBlockCIDRs` | `[]string` | `["10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16"]` | CIDR ranges blocked from Needy gateway egress. |
| `networkPolicies` | `*bool` | `false` | Enables controller-managed NetworkPolicies for Needy Pods. |

### `storageArchive`

Configures S3/object-store archiving of suspended Workspace home PVCs (so node-local TopoLVM volumes can be released while suspended and restored on wake).

| Field | Type | Default | Description |
| --- | --- | --- | --- |
| `clusterName` | `string` | `""` | Cluster identifier used in S3 object key prefixes. |
| `bucket` | `string` | `""` | S3 bucket name for home volume archives. |
| `region` | `string` | `""` | AWS region for the archive bucket. |
| `endpoint` | `string` | `""` | Custom S3-compatible endpoint URL (optional; leave empty for AWS S3). |
| `disableTLS` | `*bool` | `false` | Disables TLS for local/dev S3-compatible endpoints. |
| `accessRoleARN` | `string` | `""` | AWS IAM Role ARN assumed via STS to mint per-Workspace prefix-scoped credentials. |
| `afterSuspended` | `duration` | `1h` (runtime default when archiving enabled) | Delay after a Workspace suspends before archiving its home PVC. |
| `sessionDuration` | `duration` | `1h` | AWS STS `AssumeRole` session lifetime (`15m` to `12h`, whole seconds). |
| `format` | `string` | `kopia` | Archive format: `kopia` (file-level incremental) or `ext4-block` (`partclone.ext4` + `zstd` for raw `Block` PVCs). |
| `restoreMode` | `string` | `pod` | Where home restore runs on wake: `pod` (initContainer on the waking runtime Pod) or `job` (standalone native `runc` `batch/v1` Job before Pod creation). |
| `restoreParallel` | `*int` | `8` | Parallelism passed to Kopia restore. |
| `blockArchiveImage` | `string` | `ghcr.io/nekomeowww/rc/block-archive:<version>` | Image used for `ext4-block` archive and restore Jobs. |
| `holdImage` | `string` | `registry.k8s.io/pause:3.10` | Lightweight pause image used to hold node-local PVCs while archive Jobs run. |
| `kopia.image` | `string` | `kopia/kopia:0.22.3` | Kopia image for file-level archive/restore. Replaces deprecated `kopiaImage`. |
| `kopia.resources` | `ResourceRequirements` | req `100m`/`256Mi`, lim `2`/`2Gi` | CPU/memory requests and limits for Kopia archive/restore containers. Replaces deprecated `kopiaResources`. |
| `kopia.contentCacheMB` | `*int` | `64` | Kopia content cache limit in MiB. |
| `kopia.metadataCacheMB` | `*int` | `128` | Kopia metadata cache limit in MiB. |
| `kopia.tmpfsSize` | `quantity` | `1Gi` | Size limit of the tmpfs `emptyDir` mounted for Kopia cache/temp files. |
| `kopia.extraArgs` | `[]string` | `[]` | Extra CLI arguments appended to Kopia commands. |
| `kopia.extraEnvs` | `[]EnvVar` | `[]` | Extra environment variables injected into Kopia containers. |

### `gpu`

| Field | Type | Default | Description |
| --- | --- | --- | --- |
| `resource` | `string` | `nvidia.com/gpu` | Extended resource name for `spec.gpu.count`. |
| `memoryResource` | `string` | `nvidia.com/gpumem` | Extended resource name for `spec.gpu.memory` (MiB, rounded up). |
| `coresResource` | `string` | `nvidia.com/gpucores` | Extended resource name for `spec.gpu.cores` (percentage). |

### `dataPlane`

| Field | Type | Default | Description |
| --- | --- | --- | --- |
| `gatewaySPIFFEID` | `string` | `""` | SPIFFE ID of the Data Plane Gateway authorized to connect to Workspace Pods over mTLS. |
| `spiffeSocketDir` | `string` | `""` | Host/CSI SPIFFE workload API socket directory when using `csi.spiffe.io` (non-Kata runtimes). |
| `podCertificateSigner` | `string` | `""` | Kubernetes `PodCertificateRequest` signer name (for example `spiffe.io/spire`). Required for Kata microVMs + Data Plane mTLS. |

### `defaults`

Declares resource-shaped cluster defaults applied when fields are omitted on a `Workspace` or `WorkspaceEnvironment`, plus ordered conditional `rules` that overlay defaults for matching cohorts:

- `defaults.workspace`: `image`, `runtimeClassName`, `storage.storageClassName`, `storage.volumeMode` (`Filesystem` | `Block`), `docker.enabled` (requires `docker.runtimeClass` or `docker.allowUnsafeDefaultRuntime`), `warmPoolRef.name`.
- `defaults.env`: `storage.storageClassName`, `storage.volumeMode`.
- `defaults.rules[]`: embeds the shared rule matcher (`name`, `matchNamespaces`, `matchRuntimeClasses`, `matchLabels`, `matchAnnotations`, `when`, `percentage`, `bucketBy`) plus `workspace` and/or `env` overlays. All matching rules merge in order.

### `rollouts`

Cohort-targeted and percentage-based progressive rollout flags (`homeVolumeMode`, `runnerImage`, `rcKubeImage`, `lxcfsDir`, `dockerDinDImage`, `dockerStorageVolumeMode`, `archiveKopiaImage`, `archiveRestoreMode`, `archiveFormat`, `archiveRestoreParallel`, `archiveAfterSuspended`, and `features.dockerLazy`), each with an optional `default` and ordered `rules[]` where the **first matching rule wins**.

See [Progressive Rollouts](rollout.md) for the complete flag table, rule matcher schema (`matchRuntimeClasses`, `matchNamespaces`, `matchLabels`, `matchAnnotations`, CEL `when`, `percentage` / `bucketBy`), Pod attribution (`workspaces.rc.ayaka.io/rollouts`), and canary/rollback runbook.

---

## Operational Pitfalls Summary

Each topic below is covered in full with atomic config fragments in [Composable Deployment Guides](../deployment/README.md) and the dedicated operations guides:

1. **`ImageVolume` (`v0.52.2+`) requires `K8s >= 1.35` and `containerd >= 2.1`**: `rc-kube`, `tini`, and `env-tools` are mounted unconditionally via `ImageVolume` (no initContainer fallback). Upgrade worker nodes before upgrading `rc`. See [Registries, `ImageVolume` & Upgrades](../deployment/features/registries-and-upgrades.md#imagevolume-prerequisites-v0522).
2. **Kata CLH memory sizing follows `limits.memory`, not `requests.memory`**: Cloud Hypervisor allocates guest VM RAM up to total Pod memory `limits` (including `docker:28-dind`). Size KVM nodes for total `limits.memory`, enable `reclaim_guest_freed_memory = true`, `overhead_vcpus = 0`, `block_device_cache_direct = true`, and `runtime.podLevelResources: true`. See [Runtimes & Isolation](../deployment/features/runtimes.md#kata-limitsmemory-node-sizing-rule).
3. **TopoLVM pool switches must archive before moving placement**: Node-local `topolvm-thin` PVCs are pinned to a node; changing `nodeSelector`, `tolerations`, or `runtimeClassName` while suspended without archiving deadlocks both runtime Pods and archive helper Jobs. Keep TopoLVM `deviceTolerations` aligned with tainted NodePools. See [Storage & S3 Archival](../deployment/features/storage-and-archival.md#topolvm-operational-invariants).
4. **gVisor restores (`archiveRestoreMode: job`) & bounded Kopia caches**: Route `gvisor` to `archiveRestoreMode: job` (native `runc` restore Job) to avoid Sentry syscall overhead, set `restoreParallel: 16`, and bound `contentCacheMB`, `metadataCacheMB`, `tmpfsSize`, and `kopia.resources.limits.memory`. See [Storage & S3 Archival](../deployment/features/storage-and-archival.md#why-these-settings-matter).
5. **Omit `runtime.lxcfsDir` on Kata/gVisor-only clusters**: Missing `/var/lib/lxcfs` on nodes causes `FailedMount`. On mixed clusters, clear it for `kata-*` and `gvisor` via `rollouts.lxcfsDir`. See [Runtimes & Isolation](../deployment/features/runtimes.md#3-runc-with-lxcfs-and-mixed-runc--katagvisor).
6. **Kata + SPIFFE mTLS requires `PodCertificateRequest`**: Host `spire-agent.sock` cannot cross `virtio-fs` into a Kata guest. Use `K8s >= 1.37` (or feature gates) with `dataPlane.podCertificateSigner: spiffe.io/spire`. See [Sandbox Data Plane Gateway & SPIFFE mTLS](sandbox-gateway.md#why-spire-agentsock-fails-on-kata-clh).
7. **`WorkspaceWarmPool` scope & limits**: Accelerates **fresh creates** (`< 1s`), not wakes of existing `WarmSuspended` Workspaces; namespace-scoped; `spec.dataPlane.enabled: true` falls back to cold creation; Kata requires exact `spec.resources` match. See [Warm Pools](../deployment/features/warm-pools.md).

---

## Upgrade, Rollback & Observability

For the full Helm CRD lifecycle (`crds.enabled: true`, `crds.keep: true`), backup, upgrade, runtime smoke verification, and rollback steps, see [Registries, `ImageVolume` & Upgrades](../deployment/features/registries-and-upgrades.md#upgrade-verification--rollback).

### Key Prometheus / OpenTelemetry metrics

Monitor these metrics during upgrades and day-2 operations (OTel dot names map to `_` in Prometheus exporters):

| Metric | Type | What to watch |
| --- | --- | --- |
| `rc.workspace.count` | Gauge | Active Workspaces by `rc.workspace.phase` (`Running`, `Suspended`, `Archived`, etc.). |
| `rc.workspace.starts` | Counter | Workspace starts by `rc.workspace.start.kind` and `rc.workspace.outcome` (watch for spikes in error outcomes). |
| `rc.workspace.start.duration` | Histogram | Cold boot, warm-pool claim, and archive-restore wake latency. |
| `rc.workspace.suspend.duration` | Histogram | Suspend and archive push latency by `rc.workspace.suspend.trigger`. |
| `rc.workspace.state.duration` | Histogram | Time spent in transitional states (`rc.workspace.state`). |
| `rc.manager.rollout.evaluations` | Counter | Progressive rollout decisions by `flag`, `rule`, and `variant`. |
| `rc.datad.requests` / `rc.datad.request.duration` | Counter / Histogram | Data Plane Gateway request volume, latency, and `rc.datad.status` / `rc.datad.outcome`. |
| `rc.datad.connection.active` | UpDownCounter | Live Data Plane WebSocket/HTTP/SSH sessions through the Gateway. |

---

## Image upgrades

A blank Workspace uses `spec.image`, or the controller's `runtime.runnerImage` when `spec.image` is empty.

- When the effective image changes while a Workspace is running, the Pod keeps its current image and reports `Outdated=True` with reason `ImageChangePending`.
- `status.runtimeImage` reports the image of the current or last runtime Pod.
- The Workspace switches to the new image on its next start.
- A Workspace created from a `WorkspaceEnvironment` retains its Environment revision's image.

```sh
kubectl patch workspace dev --type merge -p '{"spec":{"image":"ghcr.io/nekomeowww/rc/runner:<version>"}}'
rcctl workspace stop dev
rcctl workspace start dev
```

See [ADR 0011: Workspace image upgrades](../../adr/0011-workspace-image-upgrades.md).

## Custom Linux images & `rc-kube` injection

On Linux, `rc` (`v0.52.2+`) injects matching `rc-kube` and `tini` binaries into every `Workspace` and `WorkspaceEnvironment` Pod via a read-only Kubernetes `ImageVolume` (KEP-4639) referencing `runtime.rcKubeImage` (default `ghcr.io/nekomeowww/rc/rc-kube:<release>`). Both binaries are mounted at `/opt/rc/bin`, and the container starts `/opt/rc/bin/rc-kube`.

If your cluster pulls through a private mirror, mirror `ghcr.io/nekomeowww/rc/rc-kube` and point `runtime.rcKubeImage` at the mirror.

Linux `WorkspaceEnvironment` build Pods, which replay `spec.envSpec`, also mount `runtime.envToolsImage` (default `ghcr.io/nekomeowww/rc/env-tools:<release>`) read-only at `/opt/rc/env-tools` as an `ImageVolume`. It holds `pixi`, `proto`, `mise`, and a CA bundle. Mirror it the same way.

Because `rc-kube` and `tini` are injected automatically, a custom Linux image only needs:

1. The tools and runtimes your Workspace requires, plus a POSIX shell for lifecycle scripts.
2. Files accessible to UID/GID `1000` (the runtime user).
3. `rc-kube` on `PATH` only if you want `rcctl logs` to inspect a **suspended** Workspace (the log-reader helper Pod uses the Workspace image).
4. For shell hooks and login-shell `PATH` recovery in interactive `bash` or `zsh`, startup files that source `/run/rc/env/profile.sh`, as the rc runner image does in `/etc/profile.d/zz-rc-env.sh` and `/etc/bash.bashrc`. Environment edit sessions need nothing from the image. See [Workspace Environments](../environments.md#activation-and-switching-per-shell).

### Init systems and process reaping

- When `rc-kube serve` starts as Linux PID 1, it re-executes itself under the injected `tini` to reap orphaned descendants while preserving direct command exit statuses.
- Images that ship their own init system can set `RC_KUBE_INIT` to an executable; `rc-kube serve` then runs `$RC_KUBE_INIT <rc-kube path> serve <arguments>` instead of `tini` (as `runner-wayland` does).
- Processes started by `rc-kube` receive `/opt/rc/bin` first on `PATH`. Login shells that reset `PATH` can invoke `/opt/rc/bin/rc-kube` directly.
- Windows and macOS images still bundle their own `rc-kube`.

Verify orphan cleanup, exit status propagation, and supervisor shutdown in an isolated container with:

```sh
bash hack/test-runner-reaping.sh <runner-image>
```

See [ADR 0010: Inject `rc-kube` from the controller](../../adr/0010-inject-rc-kube-from-the-controller.md).

## Scheduling & runtime Pod metadata

`workspace create` and `run` control Pod placement and metadata with `--node-selector`, `--toleration`, `--priority-class`, `--pod-label`, and `--pod-annotation`:

```sh
rcctl -n development workspace create dev \
  --image ghcr.io/nekomeowww/rc/runner:<version> \
  --storage-class csi-hostpath-sc \
  --priority-class workspace-standard \
  --pod-label example.com/tenant=team-a \
  --pod-annotation karpenter.sh/do-not-disrupt=true
```

- Labels and annotations apply only to the Workspace runtime Pod and are visible in `rcctl workspace get`.
- Keys under `rc.ayaka.io` (or any subdomain) are reserved by `rc` and rejected.
- Updating `spec.podMetadata` patches a running Pod in place.
- Updating `spec.priorityClassName` replaces an idle runtime Pod and waits while executions are active.

## GPUs

`rcctl workspace create`, `run`, and `exec` take `--gpu COUNT`, `--gpu-vram QUANTITY`, and `--gpu-cores PERCENT`. They write `spec.gpu`, and the controller turns each field into an extended resource on the runtime container, in both requests and limits:

| `spec.gpu` field | `rc-manager-config` field | Legacy flag (`env`) | Default |
| --- | --- | --- | --- |
| `count` | `gpu.resource` | `--gpu-resource` (`RC_GPU_RESOURCE`) | `nvidia.com/gpu` |
| `memory`, in whole MiB, rounded up | `gpu.memoryResource` | `--gpu-memory-resource` (`RC_GPU_MEMORY_RESOURCE`) | `nvidia.com/gpumem` |
| `cores`, a percentage of each GPU | `gpu.coresResource` | `--gpu-cores-resource` (`RC_GPU_CORES_RESOURCE`) | `nvidia.com/gpucores` |

The defaults are the names [HAMi](https://github.com/Project-HAMi/HAMi) registers. A HAMi install with its own `nvidia.resourceCountName`, `nvidia.resourceMemoryName`, and `nvidia.resourceCoreName`, for example `gpu.example.com/gpu`, needs the same names in `gpu.*`, or GPU Workspaces stay Pending. `--gpu-resource NAME=QUANTITY` on `rcctl` still adds any other extended resource as is.

When no node can run a runtime Pod, for example because no node advertises a requested resource, the Workspace reports `Ready=False`, reason `Unschedulable`, with the scheduler's message. `rcctl workspace create` and `workspace mount` print that message once as a warning and keep waiting, because an autoscaling cluster reports every new Pod this way until a node joins; if the wait ends (for example on Ctrl-C) while the Pod is still unschedulable, the error carries the message. The Pod stays Pending and starts once a node fits it.

## Container-aware `/proc` and `/sys` (LXCFS)

To show each `runc` Linux Workspace its own memory limit, CPU count, uptime, and load average rather than the host node's values, run LXCFS on `runc` Linux nodes and set `runtime.lxcfsDir` (or `rollouts.lxcfsDir` on mixed clusters). See the [LXCFS guide](../deployment/features/lxcfs.md).

## Diagnostics

Use read-only `rcctl doctor` to audit PVC requests, stale statuses, missing runtime Pods, and deletion blockers across a namespace or the entire cluster. See [Doctor](../../doctor.md).

## Upgrading from `AgentProcess` to `WorkspaceExec`

The execution API is `workspaces.rc.ayaka.io/v1alpha1`, kind `WorkspaceExec` (replacing the legacy `AgentProcess` resource and `rcctl agent` command group). Existing `AgentProcess` records are not automatically migrated:

1. Save any needed logs, then stop and delete old process records with the previous CLI/controller.
2. Upgrade CRDs, controller, and `rcctl` together.
3. Do not relabel completed executions as new `WorkspaceExec` resources — creating a `WorkspaceExec` requests a new command execution.
