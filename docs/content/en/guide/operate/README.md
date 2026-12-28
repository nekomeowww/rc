# Operate

This page is the map of the Operate section: the guides for running an rc
cluster day to day, after the [installation](../deploy/installation.md).

Each guide explains one capability: what it does, how to turn it on, how to
check it works, and how to fix it. Field-by-field settings live in the
[configuration](../../configuration/README.md) and
[reference](../../reference/README.md) pages.

## Capabilities

| Guide | Use it to |
| --- | --- |
| [GPUs](../deploy/features/gpu.md) | Give <RcWorkspace>Workspaces</RcWorkspace> whole or shared GPUs with a device plugin, HAMi, or <KubernetesDRA />, and use them inside <TechDocker>Docker-in-Docker</TechDocker> |
| [Storage volumes](storage-volumes.md) | Understand which <KubernetesPVC>PVCs</KubernetesPVC> rc creates, choose `Filesystem` or `Block`, and check <KubernetesStorageClass /> requirements |
| [Storage archives](storage-archive.md) | Release idle home volumes to <TechS3 /> (`kopia`, `ext4-block`) or <KubernetesCSI /> <KubernetesVolumeSnapshot>VolumeSnapshots</KubernetesVolumeSnapshot>, and restore them on start |
| [Runtimes](../deploy/runtimes/README.md) (under Deploy) | Run Workspaces on `runc`, <TechGvisor />, <TechKata>Kata</TechKata> CLH, or <TechSysbox />, and size Kata <KubernetesNode>nodes</KubernetesNode> |
| [Warm pools](warm-pools.md) | Keep pre-started <KubernetesPod>Pods</KubernetesPod> and PVCs ready for fresh Workspaces in under a second |
| [LXCFS](../deploy/features/lxcfs.md) | Show each `runc` container its own CPU and memory in `/proc` |
| [Registries and upgrades](registries-and-upgrades.md) | Mirror images to a private registry, upgrade <KubernetesCRD>CRDs</KubernetesCRD> and the controller, and roll back |

## Day-to-day operations

| Guide | Use it to |
| --- | --- |
| [Observability](observability.md) | Scrape `:8443/metrics`, export <TechOpenTelemetry /> (`OTEL_EXPORTER_OTLP_*`), and alert on metrics |
| [Performance](performance.md) | Check latency baselines and tuning levers |
| [Doctor](doctor.md) | Diagnose <KubernetesPVC>PVCs</KubernetesPVC>, stale status, missing <KubernetesPod>Pods</KubernetesPod>, and deletion blockers with `rcctl doctor` |
| [Upgrade runner images](#upgrade-runner-images) | Move <RcWorkspace>Workspaces</RcWorkspace> to a new <RcRunnerImage>runner image</RcRunnerImage> |
| [Build a custom Linux image](#build-a-custom-linux-image) | Make your own runner image |
| [Place runtime Pods](#place-runtime-pods) | Schedule Workspace Pods with <KubernetesNode>node</KubernetesNode> selectors, tolerations, priority classes, and Pod metadata |

## Related pages

| Task | Page |
| --- | --- |
| Change `rc-manager-config` fields and hot-reload them | [`rc-manager-config`](../../configuration/manager-config.md) |
| Roll out runtime, storage, or image changes by cohort or percentage | [Progressive Rollouts](../../configuration/rollouts.md) |
| Deploy `rc-data-plane-gateway` (`execd`, `envd`, <TechSSH />) with SPIFFE mTLS | [Sandbox Gateway and mTLS](security/sandbox-gateway.md) |
| Plan a new cluster or check OS and runtime compatibility | [Deploy](../deploy/README.md), [Support Matrix](../deploy/support-matrix.md) |

## Avoid common traps

> [!WARNING]
> Check these before you upgrade or size nodes. The first two break a cluster.

1. **`ImageVolume` is required.** `rc` `v0.52.2` and later mount `rc-kube`, `tini`, and `env-tools` with `ImageVolume` and have no init container fallback. Upgrade worker <KubernetesNode>nodes</KubernetesNode> first. See the [Support Matrix](../deploy/support-matrix.md#kubernetes-and-cluster-requirements).
2. **<TechKata>Kata</TechKata> memory follows `limits.memory`.** Cloud Hypervisor gives the guest memory up to the total <KubernetesPod /> memory `limits` (including the `dockerd` sidecar), not `requests.memory`. Size <TechKVM /> nodes for total `limits.memory`, and keep `reclaim_guest_freed_memory = true` and `runtime.podLevelResources: true`. See [Size Kata nodes](../deploy/runtimes/kata.md#size-kata-nodes-for-limits-memory).
3. **Archive before you move TopoLVM Workspaces.** Node-local `topolvm-thin` <KubernetesPVC>PVCs</KubernetesPVC> stay on one node. Moving a suspended <RcWorkspace /> without archival blocks its Pod and the archive helper <KubernetesJob>Jobs</KubernetesJob>. Match TopoLVM `deviceTolerations` to tainted node pools. See [Run TopoLVM safely](storage-archive.md#run-topolvm-safely).
4. **Restore <TechGvisor /> archives in a Job, with bounded caches.** Route `gvisor` to `archiveRestoreMode: job` (a native `runc` Job) to avoid Sentry syscall cost, set `restoreParallel: 16`, and bound `contentCacheMB`, `metadataCacheMB`, `tmpfsSize`, and `kopia.resources.limits.memory`. See [Why these settings](storage-archive.md#why-these-settings).
5. **Do not set `runtime.lxcfsDir` on Kata or gVisor only clusters.** A missing `/var/lib/lxcfs` causes `FailedMount`. On mixed clusters, clear it for `kata-*` and `gvisor` with `rollouts.lxcfsDir`. See [LXCFS](../deploy/features/lxcfs.md).
6. **Kata with SPIFFE mTLS needs `PodCertificateRequest`.** The host `spire-agent.sock` cannot cross `virtio-fs`. Set both `managerConfig.config.dataPlane.podCertificateSigner: spiffe.io/spire` and `dataPlaneGateway.spiffe.mode: podCertificate`. See [Sandbox Gateway](security/sandbox-gateway.md).
7. **Warm pools speed up fresh creates only.** A `WorkspaceWarmPool` does not speed up wakes of `WarmSuspended` <RcWorkspace>Workspaces</RcWorkspace>, serves one namespace, makes `spec.dataPlane.enabled: true` Workspaces create cold, and needs an exact `spec.resources` match on Kata. See [Warm pools](warm-pools.md).

## Upgrade runner images

A blank <RcWorkspace /> uses `spec.image`, or `runtime.runnerImage` when `spec.image` is empty. When the effective image changes while the Workspace runs, the <KubernetesPod /> keeps its current image and reports `Outdated=True` with reason `ImageChangePending`. The new image applies on the next start. `status.runtimeImage` shows the image in use. Workspaces created from a `WorkspaceEnvironment` keep the image of that <RcEnvironmentRevision>revision</RcEnvironmentRevision>.

```sh
kubectl patch workspace dev --type merge -p '{"spec":{"image":"ghcr.io/nekomeowww/rc/runner:<version>"}}'
rcctl workspace stop dev && rcctl workspace start dev
```

## Build a custom Linux image

On <TechLinux /> (`v0.52.2` and later), the controller mounts `rc-kube` and `tini` into every `Workspace` and `WorkspaceEnvironment` Pod at `/opt/rc/bin`, from a read-only `ImageVolume` (`runtime.rcKubeImage`). `WorkspaceEnvironment` build Pods also mount `runtime.envToolsImage` (`pixi`, `proto`, `mise`, CA bundle) at `/opt/rc/env-tools`.

Because `rc` injects `rc-kube` and `tini`, a custom Linux image needs only:

1. Your tools and a POSIX shell for lifecycle scripts.
2. Files that UID and GID `1000` can access.
3. `rc-kube` on `PATH`, only if you need `rcctl logs` on suspended Workspaces.
4. Startup files that source `/run/rc/env/profile.sh`, so interactive `bash` and `zsh` get their `PATH` back. The official runner does this in `/etc/profile.d/zz-rc-env.sh` and `/etc/bash.bashrc`. See [Shell startup files](../environments/use.md#shell-startup-files).

**Init and process reaping.** When `rc-kube run --container=rc-kube` starts as Linux PID 1, it re-executes itself under the injected `tini`, or under `$RC_KUBE_INIT` if the image sets it (as `runner-wayland` does). <TechWindows /> and <TechMacOS /> images still include `rc-kube` themselves. Test a custom image with `bash hack/test-runner-reaping.sh <runner-image>`.

## Place runtime Pods

`rcctl workspace create` and `rcctl run` accept `--node-selector`, `--toleration`, `--priority-class`, `--pod-label`, and `--pod-annotation`:

```sh
rcctl -n development workspace create dev \
  --image ghcr.io/nekomeowww/rc/runner:<version> \
  --storage-class csi-hostpath-sc \
  --priority-class workspace-standard \
  --pod-label example.com/tenant=team-a \
  --pod-annotation karpenter.sh/do-not-disrupt=true
```

> [!IMPORTANT]
> Label and annotation keys under `rc.ayaka.io` (or any subdomain of it) are reserved. A change to `spec.podMetadata` patches running <KubernetesPod>Pods</KubernetesPod> in place. A change to `spec.priorityClassName` replaces an idle Pod after active executions finish.

<details>
<summary>Migrate from AgentProcess to WorkspaceExec</summary>

`WorkspaceExec` replaces the old `AgentProcess` resource (`rcctl agent`). `rc` does not migrate old records. Save their logs and delete the `AgentProcess` records, then upgrade the <KubernetesCRD>CRDs</KubernetesCRD>, the controller, and `rcctl` together.

</details>
