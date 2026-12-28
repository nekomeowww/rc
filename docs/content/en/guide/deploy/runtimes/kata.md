<script setup>
import RuntimeHero from '../../../../../.vitepress/components/runtimes/RuntimeHero.vue'

// Each line names a row of the matrix on "Choose a Runtime"; its mark comes from
// `.vitepress/components/runtimes/capabilities.ts`, so this page and the matrix agree.
const items = [
  { id: 'untrusted', text: 'Untrusted code: a guest kernel per Pod' },
  { id: 'docker', text: 'Docker inside the guest (privileged)' },
  { id: 'gpu', text: 'GPUs through VFIO passthrough' },
  { id: 'block', text: '`Block` volumes as `virtio-blk` disks' },
  { id: 'lxcfs', text: 'No LXCFS: the guest shows its own `/proc`' },
  { id: 'dataPlane', text: 'datad mTLS with `PodCertificate` only' },
  { id: 'resize', text: 'No in-place resize: a change replaces the Pod', mark: 'partial' },
  { id: 'noKvm', text: 'Needs `/dev/kvm` on the node', mark: 'partial' },
  { id: 'warmPool', text: 'Warm pools when `spec.resources` matches the pool' },
]

const markLabels = { yes: 'Supported:', no: 'Not supported:', partial: 'With a condition:', unknown: 'Not stated by rc:' }
</script>

# Kata Containers

Kata Containers runs each <KubernetesPod /> in a lightweight <TechKVM /> microVM with its own guest kernel. `rc` tunes and documents the Rust Cloud Hypervisor shim (`kata-clh-runtime-rs`), containing container breakouts inside the guest VM.

<RuntimeHero logo="kata-containers" kind="MicroVM" :badges="['GA (multi-tenant)']" runtime="kata" runtime-class-label="RuntimeClass" runtime-class="`kata*`, for example `kata-clh-runtime-rs`" :items="items" :labels="markLabels" />

## When to choose it {#when-to-choose-it}

- Untrusted agents that require <TechDocker /> or `buildx`.
- Any <RcWorkspace>Workspaces</RcWorkspace> needing full <TechLinux /> kernel compatibility beyond what <TechGvisor /> implements.
- Cluster <KubernetesNode>nodes</KubernetesNode> with `/dev/kvm` (bare metal or cloud instances supporting nested virtualization).

On nodes without `/dev/kvm`, use [gVisor](gvisor.md).

## Prerequisites {#prerequisites}

- A cluster meeting the [Support Matrix](../support-matrix.md).
- Nodes exposing `/dev/kvm` ([KVM](../features/kvm.md) covers checking and labeling).
- Kata Containers with the `clh-runtime-rs` shim and a <KubernetesRuntimeClass /> prefixed with `kata` (both can be installed by the chart; see [Install and tune `kata-deploy`](#install-and-tune-kata-deploy)).
- For `Block` (`virtio-blk`) home and <TechDocker /> volumes: a raw `Block` <KubernetesCSI /> <KubernetesStorageClass /> such as TopoLVM `topolvm-thin`, OpenEBS LVM, or `democratic-csi` iSCSI ([Storage volumes](../../operate/storage-volumes.md)).
- For <RcDatad /> mTLS: <KubernetesPod /> certificates (`PodCertificateRequest`), requiring <Kubernetes /> 1.37 or the feature gates listed in the [Support Matrix](../support-matrix.md#kubernetes-and-cluster-requirements).

## What rc applies {#what-rc-applies}

| Capability | Preset value | Effect |
| --- | --- | --- |
| <TechDocker /> | `privileged` | `dockerd` sidecar is privileged inside the guest VM only; no unsafe gate required |
| GPU | `vfio` | PCIe passthrough into the microVM; with <KubernetesDRA />, set `driverType: VFIO` |
| <RcDatad /> identity | `PodCertificate` only | Host SPIRE socket cannot cross `virtio-fs`; configure `dataPlane.podCertificateSigner` |
| CPU and memory resize | `rebuild` | Resource changes replace the <KubernetesPod /> |
| Home volume modes | `Filesystem`, `Block` | `Block` <KubernetesPVC>PVCs</KubernetesPVC> attach to the guest as `virtio-blk` disks |
| <TechLXCFS /> | not supported | Guest kernel exposes its own `/proc` and `/sys`; leave `runtime.lxcfsDir` unset for these <KubernetesNode>nodes</KubernetesNode> |

Source: [`pkg/k8s/runtimedef/defaults.go`](../../../../../../pkg/k8s/runtimedef/defaults.go); field descriptions: [RuntimeDefinition capabilities](../../../configuration/runtime-definitions.md#capabilities).

**Block devices:** `Block` mode keeps home I/O off `virtio-fs` (which penalizes small-file workloads). `rc` injects a privileged <RcKube /> sidecar — confined to the guest VM — to format, mount, and hold the block device. `Block` homes also unlock `ext4-block` archives, whose restore time scales with allocated blocks rather than file count ([Storage volumes](../../operate/storage-volumes.md#choose-a-mode)).

## Deploy Kata CLH with lazy Docker-in-Docker {#deploy-kata-clh-with-lazy-docker-in-docker}

The <TechHelm /> snippet below pairs Kata microVMs with raw `Block` (`virtio-blk`) volumes, shared <KubernetesPod />-level cgroup accounting across the runtime container and `dockerd` sidecar, and lazy `dockerd` startup (starting on first Docker socket access to cut boot latency and idle memory):

```yaml
managerConfig:
  config:
    runtime:
      # Accounts for the runtime container and the dockerd sidecar at the Pod cgroup boundary.
      podLevelResources: true
      # Do not set lxcfsDir: Kata microVMs already show a guest-scoped /proc and /sys.
    docker:
      runtimeClass: kata-clh-runtime-rs
      dindImage: docker:28-dind
      storageClass: topolvm-thin
      storageVolumeMode: block
      defaultStorage: 20Gi
      lazy: true
    defaults:
      workspace:
        runtimeClassName: kata-clh-runtime-rs
        storage:
          storageClassName: topolvm-thin
          volumeMode: Block
        docker:
          enabled: true
```

`docker.runtimeClass` targets Workspaces that enable <TechDocker />; setting `defaults.workspace.docker.enabled: true` applies it by default. A complete preset ships in `charts/rc/examples/values-baremetal-kata.yaml`.

## Install and tune `kata-deploy` {#install-and-tune-kata-deploy}

When <TechKVM /> <KubernetesNode>nodes</KubernetesNode> do not yet have Kata Containers installed, enable the bundled subcharts alongside Node Feature Discovery (which labels KVM nodes `feature.node.kubernetes.io/kvm: "true"`):

```yaml
node-feature-discovery:
  enabled: true

kata-deploy:
  enabled: true
```

The bundled `kata-deploy` subchart installs only `clh-runtime-rs` on KVM-labeled nodes and applies the tuned Cloud Hypervisor drop-in automatically. See `kata-deploy` in [`charts/rc/values.yaml`](../../../../../../charts/rc/values.yaml) and the full bare-metal preset in `charts/rc/examples/values-baremetal-full-stack.yaml`.

<details>
<summary>Install <code>kata-deploy</code> from the upstream chart</summary>

Install `kata-deploy` from the official Kata Containers OCI <TechHelm>Helm chart</TechHelm> with the Cloud Hypervisor `runtime-rs` shim:

```sh
helm upgrade --install kata-deploy \
  oci://ghcr.io/kata-containers/kata-deploy-charts/kata-deploy \
  --namespace kube-system \
  --set shims.clh-runtime-rs.enabled=true \
  --set shims.clh-runtime-rs.supportedArches="{amd64,arm64}" \
  --set shims.clh-runtime-rs.runtimeClass.overhead.memory=1536Mi \
  --set runtimeClasses.enabled=true \
  --set runtimeClasses.createDefault=false
```

Apply the `rc`-tuned Cloud Hypervisor drop-in via `kata-deploy` Helm values or at `/opt/kata/share/defaults/kata-containers/config.d/99-rc-tuning.toml` on KVM nodes:

```toml
[hypervisor.clh]
# Return freed guest pages to the host, so memory freed after a build
# or while idle does not stay pinned inside the microVM.
reclaim_guest_freed_memory = true

# Do not reserve an extra idle vCPU per microVM; rely on Pod CPU limits.
overhead_vcpus = 0

# Bypass the host page cache for raw Block (virtio-blk) PVCs, so the host
# and the guest do not both cache the same pages.
block_device_cache_direct = true

# Tune virtio-fs submount propagation, worker threads, and file handles for
# shared mounts (hot Worktrees, ImageVolume, ConfigMaps, Secrets).
# Cap thread-pool-size at 8 to bound host-side virtiofsd memory inside the Pod cgroup.
virtio_fs_extra_args = ["--announce-submounts", "--thread-pool-size=8", "--inode-file-handles=prefer"]
```

</details>

Verify the <KubernetesRuntimeClass /> before deploying Workspaces:

```sh
kubectl get runtimeclass kata-clh-runtime-rs
```

## Size Kata nodes for `limits.memory` {#size-kata-nodes-for-limits-memory}

> [!IMPORTANT]
> Size Kata <TechKVM /> <KubernetesNode>nodes</KubernetesNode> for `limits.memory`, not `requests.memory`. Under `kata-clh-runtime-rs`, Cloud Hypervisor sizes guest RAM up to the total <KubernetesPod /> memory `limits` (including sidecars such as `docker:28-dind`), regardless of lower `requests.memory`.

Apply four sizing rules to Kata node pools:

1. **Fit peak Workspace limits:** Never schedule Kata <RcWorkspace>Workspaces</RcWorkspace> on instance types whose allocatable memory is below the largest Workspace class's combined `limits.memory` (runtime container + `dockerd` sidecar + RuntimeClass overhead).
2. **Raise `overhead.podFixed.memory` to `1536Mi`:** Do not leave `kata-clh-runtime-rs` at the `130Mi` `kata-deploy` default (`charts/rc/values.yaml` sets `1536Mi`). Host-side `virtiofsd`, `cloud-hypervisor`, `kata-shim`, KVM page tables, and dentry/inode slab share the Pod cgroup with guest `shmem`; at `130Mi`, a full guest page cache triggers host cgroup OOM kills of `cloud-hypervisor` (`SandboxChanged`, exit code `255`).
3. **Keep memory reclaim enabled:** Leave `reclaim_guest_freed_memory = true` in `kata-deploy` so freed guest pages return to the host.
4. **Budget overcommit against active RAM:** Sum the active memory footprint of concurrent microVMs on a node before raising memory overcommit.

## Select it for a Workspace {#select-it-for-a-workspace}

Set `spec.runtimeClassName` explicitly, or rely on `docker.runtimeClass` for Workspaces with <TechDocker /> enabled:

```yaml
apiVersion: workspaces.rc.ayaka.io/v1alpha1
kind: Workspace
metadata:
  name: builder
  namespace: agents
spec:
  image: ghcr.io/nekomeowww/rc/runner:latest
  runtimeClassName: kata-clh-runtime-rs
  docker:
    enabled: true
  storage:
    size: 40Gi
    volumeMode: Block
```

Or with <Rcctl />:

```sh
rcctl -n agents workspace create builder --runtime-class kata-clh-runtime-rs --docker
```

A <RcWorkspaceWarmPool /> uses `spec.runtimeClassName` the same way, serving a Kata Workspace only when Workspace `spec.resources` matches the pool template.

To pin Kata <KubernetesPod>Pods</KubernetesPod> to <TechKVM /> <KubernetesNode>nodes</KubernetesNode>, add a <RcRuntimeDefinition /> with a node selector ([Kata example](../../../configuration/runtime-definitions.md#kata-kvm-nodes-block-storage-pinned-pods)).

## Verify {#verify}

```sh
rcctl -n agents workspace create smoke-kata --runtime-class kata-clh-runtime-rs --docker

# Guest kernel, virtio-blk device, and lazy Docker startup
rcctl -n agents exec smoke-kata -- sh -c 'uname -r && lsblk && docker info --format "{{.ServerVersion}}"'

# Runtime features lists docker=Privileged
rcctl -n agents workspace get smoke-kata

rcctl -n agents workspace delete smoke-kata
```

Confirm `uname -r` returns the guest kernel (distinct from the <KubernetesNode>node</KubernetesNode> kernel) and `lsblk` lists the `virtio-blk` disks for `Block` volumes.

## Limitations {#limitations}

- **Memory sizing:** Each microVM allocates up to total <KubernetesPod /> `limits.memory` ([Size Kata nodes](#size-kata-nodes-for-limits-memory)).
- **Startup latency:** Slower than <TechGvisor /> (~11 s warm resume on Kata vs. ~2 s on gVisor in the [reference baselines](../../operate/performance.md#reference-baselines)).
- **`virtio-fs` metadata cost:** `Filesystem` <KubernetesPVC>PVCs</KubernetesPVC> traverse `virtio-fs` and slow down small-file workloads; prefer `Block`.
- **SPIFFE transport:** <RcDatad /> requires `PodCertificate` mode; `csi` mode does not work.
- **VFIO GPUs + Docker:** Nested <TechDocker /> receives no CDI spec with VFIO GPUs ([GPUs](../features/gpu.md)).
- **Verification scope:** Marked GA (multi-tenant) in the [Support Matrix](../support-matrix.md) with reference baselines in [Performance](../../operate/performance.md); the repository has no automated CI tests on live Kata <KubernetesNode>nodes</KubernetesNode> — run the smoke test above after rollout.

## See also {#see-also}

- [Choose a Runtime](README.md)
- [KVM](../features/kvm.md)
- [Docker (DinD)](../features/docker.md)
- [Storage archives](../../operate/storage-archive.md)
- [Isolation](../../operate/security/isolation.md#kata)
