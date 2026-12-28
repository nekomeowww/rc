# Operate

Day-to-day operations for running an rc cluster after [installation](../deploy/installation.md): storage, warm pools, upgrades, telemetry, diagnostics, and custom runner images. Field-by-field settings live in [Configuration](../../configuration/README.md) and [Reference](../../reference/README.md).

## Capabilities {#capabilities}

| Guide | Covers |
| --- | --- |
| [GPUs](../deploy/features/gpu.md) | Whole or shared GPUs via device plugin, HAMi, or <KubernetesDRA />, including inside <TechDocker>Docker-in-Docker</TechDocker> |
| [Storage volumes](storage-volumes.md) | <KubernetesPVC>PVCs</KubernetesPVC> rc creates, `Filesystem` vs `Block` selection, and <KubernetesStorageClass /> requirements |
| [Storage archives](storage-archive.md) | Offloading idle home volumes to <TechS3 /> (`kopia`, `ext4-block`) or <KubernetesCSI /> <KubernetesVolumeSnapshot>VolumeSnapshots</KubernetesVolumeSnapshot>, and restoring on start |
| [Runtimes](../deploy/runtimes/README.md) (under Deploy) | Running <RcWorkspace>Workspaces</RcWorkspace> on <TechRunc />, <TechGvisor />, <TechKata>Kata</TechKata> CLH, or <TechSysbox />, and sizing Kata <KubernetesNode>nodes</KubernetesNode> |
| [Warm pools](warm-pools.md) | Keeping pre-booted <KubernetesPod>Pods</KubernetesPod> and PVCs ready for sub-second fresh Workspace creates |
| [LXCFS](../deploy/features/lxcfs.md) | Exposing per-container CPU and memory in `/proc` for `runc` containers |
| [Registries and upgrades](registries-and-upgrades.md) | Mirroring images to a private registry, upgrading <KubernetesCRD>CRDs</KubernetesCRD> and the controller, and rolling back |

## Day-to-day operations {#day-to-day-operations}

| Guide | Covers |
| --- | --- |
| [Observability](observability.md) | Scraping `:8443/metrics`, exporting <TechOpenTelemetry /> (`OTEL_EXPORTER_OTLP_*`), and alerting on key metrics |
| [Performance](performance.md) | Lifecycle latency baselines and tuning levers |
| [Doctor](doctor.md) | Read-only diagnostics for <KubernetesPVC>PVCs</KubernetesPVC>, stale status, missing <KubernetesPod>Pods</KubernetesPod>, and deletion blockers via `rcctl doctor` |
| [Upgrade runner images](#upgrade-runner-images) | Moving <RcWorkspace>Workspaces</RcWorkspace> to a new <RcRunnerImage>runner image</RcRunnerImage> |
| [Build a custom Linux image](#build-a-custom-linux-image) | Packaging a custom runner image for <TechLinux /> |
| [Place runtime Pods](#place-runtime-pods) | Scheduling Workspace Pods with <KubernetesNode>node</KubernetesNode> selectors, tolerations, priority classes, and Pod metadata |

## Related pages {#related-pages}

| Task | Page |
| --- | --- |
| Edit and hot-reload `rc-manager-config` fields | [`rc-manager-config`](../../configuration/manager-config.md) |
| Roll out runtime, storage, or image changes by cohort or percentage | [Progressive Rollouts](../../configuration/rollouts.md) |
| Deploy `rc-data-plane-gateway` (`execd`, `envd`, <TechSSH />) with SPIFFE mTLS | [Sandbox Gateway and mTLS](security/sandbox-gateway.md) |
| Plan a new cluster or check OS and runtime compatibility | [Deploy](../deploy/README.md), [Support Matrix](../deploy/support-matrix.md) |

## Avoid common traps {#avoid-common-traps}

> [!WARNING]
> Check these constraints before upgrading or sizing nodes. The first two break workload scheduling or node stability.

1. **`ImageVolume` is required.** `rc` `v0.52.2` and later mount <RcKube />, `tini`, and `env-tools` via <KubernetesImageVolume /> with no init-container fallback. Upgrade worker <KubernetesNode>nodes</KubernetesNode> first ([Support Matrix](../deploy/support-matrix.md#kubernetes-and-cluster-requirements)).
2. **<TechKata>Kata</TechKata> memory follows `limits.memory`.** Cloud Hypervisor allocates guest memory up to total <KubernetesPod /> memory `limits` (including the `dockerd` sidecar), not `requests.memory`. Size <TechKVM /> nodes for total `limits.memory`, and keep `reclaim_guest_freed_memory = true` and `runtime.podLevelResources: true` ([Size Kata nodes](../deploy/runtimes/kata.md#size-kata-nodes-for-limits-memory)).
3. **Archive before moving TopoLVM Workspaces.** Node-local `topolvm-thin` <KubernetesPVC>PVCs</KubernetesPVC> stay pinned to one node. Moving a suspended <RcWorkspace /> before archival deadlocks its Pod and archive helper <KubernetesJob>Jobs</KubernetesJob>. Match TopoLVM `deviceTolerations` to tainted node pools ([Run TopoLVM safely](storage-archive.md#run-topolvm-safely)).
4. **Restore <TechGvisor /> archives in a Job with bounded caches.** Route `gvisor` to `archiveRestoreMode: job` (native `runc` Job) to bypass Sentry syscall overhead, set `restoreParallel: 16`, and cap `contentCacheMB`, `metadataCacheMB`, `tmpfsSize`, and `kopia.resources.limits.memory` ([Why these settings](storage-archive.md#why-these-settings)).
5. **Do not set `runtime.lxcfsDir` on Kata-only or gVisor-only clusters.** A missing `/var/lib/lxcfs` causes `FailedMount`. On mixed clusters, clear it for `kata-*` and `gvisor` via `rollouts.lxcfsDir` ([LXCFS](../deploy/features/lxcfs.md)).
6. **Kata with SPIFFE mTLS requires `PodCertificateRequest`.** Host `spire-agent.sock` cannot cross `virtio-fs`. Set both `managerConfig.config.dataPlane.podCertificateSigner: spiffe.io/spire` and `dataPlaneGateway.spiffe.mode: podCertificate` ([Sandbox Gateway](security/sandbox-gateway.md)).
7. **Warm pools accelerate fresh creates only.** A <RcWorkspaceWarmPool /> does not speed up wakes of `WarmSuspended` <RcWorkspace>Workspaces</RcWorkspace>, serves one <KubernetesNamespace>namespace</KubernetesNamespace>, falls back to cold create when `spec.dataPlane.enabled: true`, and requires an exact `spec.resources` match on Kata ([Warm pools](warm-pools.md)).

## Upgrade runner images {#upgrade-runner-images}

Blank <RcWorkspace>Workspaces</RcWorkspace> use `spec.image`, or `runtime.runnerImage` when `spec.image` is unset. Workspaces created from a <RcWorkspaceEnvironment /> retain the image pinned by that <RcEnvironmentRevision>revision</RcEnvironmentRevision>.

- **Running Workspaces stay live:** Changing the effective image leaves the running <KubernetesPod /> untouched and sets `Outdated=True` (`ImageChangePending`).
- **Apply on restart:** The new image takes effect on the next start; `status.runtimeImage` reports the active image.

```sh
kubectl patch workspace dev --type merge -p '{"spec":{"image":"ghcr.io/nekomeowww/rc/runner:<version>"}}'
rcctl workspace stop dev && rcctl workspace start dev
```

## Build a custom Linux image {#build-a-custom-linux-image}

On <TechLinux /> (`v0.52.2` and later), the controller mounts <RcKube /> and `tini` at `/opt/rc/bin` from a read-only <KubernetesImageVolume /> (`runtime.rcKubeImage`) into every <RcWorkspace /> and <RcWorkspaceEnvironment /> Pod. Environment build Pods also mount `runtime.envToolsImage` (`pixi`, `proto`, `mise`, CA bundle) at `/opt/rc/env-tools`.

Because rc injects `rc-kube` and `tini`, a custom Linux image only needs:

1. Your tools and a POSIX shell for lifecycle scripts.
2. Files accessible to UID and GID `1000`.
3. `rc-kube` on `PATH` only if you need `rcctl logs` on suspended Workspaces.
4. Shell startup files that source `/run/rc/env/profile.sh` so interactive `bash` and `zsh` sessions restore `PATH` (the official runner does this in `/etc/profile.d/zz-rc-env.sh` and `/etc/bash.bashrc`; see [Shell startup files](../environments/use.md#shell-startup-files)).

- **Init and process reaping:** When `rc-kube run --container=rc-kube` starts as Linux PID 1, it re-execs under the injected `tini` (or `$RC_KUBE_INIT` if set, as in `runner-wayland`). <TechWindows /> and <TechMacOS /> images still ship `rc-kube` inside the image. Verify reaping on a custom image with `bash hack/test-runner-reaping.sh <runner-image>`.

## Place runtime Pods {#place-runtime-pods}

Pass `--node-selector`, `--toleration`, `--priority-class`, `--pod-label`, and `--pod-annotation` to `rcctl workspace create` and `rcctl run`:

```sh
rcctl -n development workspace create dev \
  --image ghcr.io/nekomeowww/rc/runner:<version> \
  --storage-class csi-hostpath-sc \
  --priority-class workspace-standard \
  --pod-label example.com/tenant=team-a \
  --pod-annotation karpenter.sh/do-not-disrupt=true
```

> [!IMPORTANT]
> Label and annotation keys under `rc.ayaka.io` (or any subdomain) are reserved. Changes to `spec.podMetadata` patch running <KubernetesPod>Pods</KubernetesPod> in place; changes to `spec.priorityClassName` replace an idle Pod once active executions finish.

<details>
<summary>Migrate from AgentProcess to WorkspaceExec</summary>

`WorkspaceExec` replaces the legacy `AgentProcess` resource (`rcctl agent`), with no automatic record migration. Save existing logs, delete old `AgentProcess` records, and upgrade the <KubernetesCRD>CRDs</KubernetesCRD>, controller, and `rcctl` together.

</details>
