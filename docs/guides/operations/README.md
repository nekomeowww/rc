# Operations & Custom Images

Day-2 operations hub for `rc` clusters:

| Guide | What it covers |
| --- | --- |
| **[`rc-manager-config` Reference](manager-config.md)** | Full `config.rc.ayaka.io/v1alpha1` schema (`runtime`, `lifecycle`, `docker`, `needy`, `storageArchive`, `gpu`, `dataPlane`, `defaults`, `rollouts`), hot-reload semantics, and strict decoding |
| **[Sandbox Data Plane Gateway & SPIFFE mTLS](sandbox-gateway.md)** | Deploying `rc-data-plane-gateway` (`execd:44772`, `envd:49983`, `ssh:2222`), `PodCertificateRequest` vs `csi.spiffe.io`, Helm `dataPlaneGateway.*`, and troubleshooting |
| **[Progressive Rollouts](rollout.md)** | Cohort/percentage `rollouts.*`, CEL `when` rules, `workspaces.rc.ayaka.io/rollouts` attribution, canary & rollback workflow |
| **[Doctor](../../doctor.md)** | Read-only `rcctl doctor` checks for PVCs, stale statuses, missing Pods, and deletion blockers |
| **[Composable Deployment Guides](../deployment/README.md)** | Atomic Helm/config modules for runtimes, storage & S3 archival, warm pools, registries, and OS targets |

---

## Operational Pitfalls Summary

1. **`ImageVolume` (`v0.52.2+`) requires `K8s >= 1.35` and `containerd >= 2.1`**: `rc-kube`, `tini`, and `env-tools` are mounted unconditionally via `ImageVolume` (no initContainer fallback). Upgrade worker nodes first. ([Registries & Upgrades](../deployment/features/registries-and-upgrades.md#imagevolume-prerequisites-v0522))
2. **Kata CLH memory sizing follows `limits.memory`, not `requests.memory`**: Cloud Hypervisor allocates guest VM RAM up to total Pod memory `limits` (including `docker:28-dind`). Size KVM nodes for total `limits.memory` and keep `reclaim_guest_freed_memory = true` and `runtime.podLevelResources: true`. ([Runtimes & Isolation](../deployment/features/runtimes.md#kata-limitsmemory-node-sizing-rule))
3. **TopoLVM pool switches must archive before moving placement**: Node-local `topolvm-thin` PVCs are pinned to a node; moving placement while suspended without archiving deadlocks Pods and archive helper Jobs. Align TopoLVM `deviceTolerations` with tainted NodePools. ([Storage & S3 Archival](../deployment/features/storage-and-archival.md#topolvm-operational-invariants))
4. **gVisor restores (`archiveRestoreMode: job`) & bounded Kopia caches**: Route `gvisor` to `archiveRestoreMode: job` (native `runc` Job) to avoid Sentry syscall overhead, set `restoreParallel: 16`, and bound `contentCacheMB`, `metadataCacheMB`, `tmpfsSize`, and `kopia.resources.limits.memory`. ([Storage & S3 Archival](../deployment/features/storage-and-archival.md#why-these-settings-matter))
5. **Omit `runtime.lxcfsDir` on Kata/gVisor-only clusters**: Missing `/var/lib/lxcfs` causes `FailedMount`. Clear it for `kata-*` and `gvisor` via `rollouts.lxcfsDir` on mixed clusters. ([Runtimes & Isolation](../deployment/features/runtimes.md#3-runc-with-lxcfs-and-mixed-runc--katagvisor))
6. **Kata + SPIFFE mTLS requires `PodCertificateRequest`**: Host `spire-agent.sock` cannot cross `virtio-fs`. Set both `managerConfig.config.dataPlane.podCertificateSigner: spiffe.io/spire` and `dataPlaneGateway.spiffe.mode: podCertificate`. ([Sandbox Gateway](sandbox-gateway.md#why-spire-agentsock-fails-on-kata-clh))
7. **`WorkspaceWarmPool` scope & limits**: Accelerates **fresh creates** (`< 1s`), not wakes of existing `WarmSuspended` Workspaces; namespace-scoped; `spec.dataPlane.enabled: true` falls back to cold creation; Kata requires exact `spec.resources` match. ([Warm Pools](../deployment/features/warm-pools.md))

---

## Upgrade, Rollback & Observability

For Helm CRD lifecycle (`crds.enabled: true`, `crds.keep: true`), backup, upgrade, smoke checks, and rollback steps, see [Registries & Upgrades](../deployment/features/registries-and-upgrades.md#upgrade-verification--rollback).

### Key Prometheus / OpenTelemetry metrics

Monitor these metrics during upgrades and day-2 operations (OTel dot names map to `_` in Prometheus exporters):

| Metric | Type | What to watch |
| --- | --- | --- |
| `rc.workspace.count` | Gauge | Active Workspaces by `rc.workspace.phase` (`Running`, `Suspended`, `Archived`, etc.). |
| `rc.workspace.starts` | Counter | Workspace starts by `rc.workspace.start.kind` and `rc.workspace.outcome`. |
| `rc.workspace.start.duration` | Histogram | Cold boot, warm-pool claim, and archive-restore wake latency. |
| `rc.workspace.suspend.duration` | Histogram | Suspend and archive push latency by `rc.workspace.suspend.trigger`. |
| `rc.workspace.state.duration` | Histogram | Time spent in transitional states (`rc.workspace.state`). |
| `rc.manager.rollout.evaluations` | Counter | Progressive rollout decisions by `flag`, `rule`, and `variant`. |
| `rc.datad.requests` / `rc.datad.request.duration` | Counter / Histogram | Data Plane Gateway request volume, latency, and `rc.datad.status` / `rc.datad.outcome`. |
| `rc.datad.connection.active` | UpDownCounter | Live Data Plane WebSocket/HTTP/SSH sessions through the Gateway. |

---

## Image upgrades

A blank Workspace uses `spec.image`, or `runtime.runnerImage` when `spec.image` is empty. When the effective image changes while running, the Pod keeps its current image and reports `Outdated=True` (`ImageChangePending`), switching on next start (`status.runtimeImage` tracks the active image). Workspaces created from a `WorkspaceEnvironment` retain that revision's image.

```sh
kubectl patch workspace dev --type merge -p '{"spec":{"image":"ghcr.io/nekomeowww/rc/runner:<version>"}}'
rcctl workspace stop dev && rcctl workspace start dev
```

See [ADR 0011: Workspace image upgrades](../../adr/0011-workspace-image-upgrades.md).

## Custom Linux images & `rc-kube` injection

On Linux (`v0.52.2+`), the controller injects `rc-kube` and `tini` into every `Workspace` and `WorkspaceEnvironment` Pod at `/opt/rc/bin` via a read-only `ImageVolume` (`runtime.rcKubeImage`). `WorkspaceEnvironment` build Pods also mount `runtime.envToolsImage` (`pixi`, `proto`, `mise`, CA bundle) at `/opt/rc/env-tools`.

Because `rc-kube` and `tini` are injected automatically, a custom Linux image only needs:

1. Your required tools and a POSIX shell for lifecycle scripts.
2. Files accessible to UID/GID `1000`.
3. `rc-kube` on `PATH` only if you need `rcctl logs` on **suspended** Workspaces.
4. Startup files sourcing `/run/rc/env/profile.sh` (like `/etc/profile.d/zz-rc-env.sh` and `/etc/bash.bashrc` in the official runner) for interactive `bash`/`zsh` `PATH` recovery. See [Workspace Environments](../environments.md#activation-and-switching-per-shell).

**Init systems & reaping**: When `rc-kube serve` starts as Linux PID 1, it re-execs under injected `tini` (or `$RC_KUBE_INIT` if set, as in `runner-wayland`). Windows and macOS images still bundle `rc-kube`. Verify custom images with `bash hack/test-runner-reaping.sh <runner-image>`. See [ADR 0010](../../adr/0010-inject-rc-kube-from-the-controller.md).

## Scheduling & runtime Pod metadata

`workspace create` and `run` accept `--node-selector`, `--toleration`, `--priority-class`, `--pod-label`, and `--pod-annotation`:

```sh
rcctl -n development workspace create dev \
  --image ghcr.io/nekomeowww/rc/runner:<version> \
  --storage-class csi-hostpath-sc \
  --priority-class workspace-standard \
  --pod-label example.com/tenant=team-a \
  --pod-annotation karpenter.sh/do-not-disrupt=true
```

Keys under `rc.ayaka.io` (or any subdomain) are reserved. Updating `spec.podMetadata` patches running Pods in place; updating `spec.priorityClassName` replaces an idle Pod after active executions finish.

## GPUs

`rcctl workspace create`, `run`, and `exec` accept `--gpu COUNT`, `--gpu-vram QUANTITY`, and `--gpu-cores PERCENT`, mapping `spec.gpu` to extended resources in both requests and limits:

| `spec.gpu` field | `rc-manager-config` field | Default ([HAMi](https://github.com/Project-HAMi/HAMi)) |
| --- | --- | --- |
| `count` | `gpu.resource` | `nvidia.com/gpu` |
| `memory` (whole MiB, rounded up) | `gpu.memoryResource` | `nvidia.com/gpumem` |
| `cores` (percentage per GPU) | `gpu.coresResource` | `nvidia.com/gpucores` |

Match `gpu.*` to your device plugin / HAMi resource names, or GPU Workspaces stay Pending (`Ready=False`, reason `Unschedulable`). Use `--gpu-resource NAME=QUANTITY` for any additional extended resource.

## Upgrading from `AgentProcess` to `WorkspaceExec`

`WorkspaceExec` replaces the legacy `AgentProcess` resource (`rcctl agent`). Existing records are not migrated: save logs and delete old `AgentProcess` records before upgrading CRDs, controller, and `rcctl` together.
