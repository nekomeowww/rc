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

This page helps you run <RcWorkspace>Workspaces</RcWorkspace> on Kata Containers with Cloud Hypervisor (Kata CLH), and size its <KubernetesNode>nodes</KubernetesNode>.

<RuntimeHero logo="kata-containers" kind="MicroVM" :badges="['GA (multi-tenant)']" runtime="kata" runtime-class-label="RuntimeClass" runtime-class="`kata*`, for example `kata-clh-runtime-rs`" :items="items" :labels="markLabels" />

Kata starts each <KubernetesPod /> in a lightweight virtual machine with its own guest kernel. rc documents and tunes the Cloud Hypervisor shim of the Rust runtime, `kata-clh-runtime-rs`. A process that breaks out of its container is still inside the VM.

## When to choose it

- Untrusted agents that need <TechDocker /> or `buildx`.
- Workspaces that need full <TechLinux /> kernel compatibility, which <TechGvisor /> does not give.
- Nodes with `/dev/kvm`: bare metal, or cloud instances with nested virtualization.

On <KubernetesNode>nodes</KubernetesNode> without `/dev/kvm`, choose [gVisor](gvisor.md).

## Prerequisites

- A cluster that meets the [Support Matrix](../support-matrix.md).
- Nodes with `/dev/kvm`. See [KVM](../features/kvm.md) to check and label them.
- Kata Containers with the `clh-runtime-rs` shim on those nodes, and a <KubernetesRuntimeClass /> whose name starts with `kata`. The chart can install both (see [Install and tune `kata-deploy`](#install-and-tune-kata-deploy)).
- For `Block` (`virtio-blk`) home and <TechDocker /> volumes: a raw `Block` <KubernetesCSI /> <KubernetesStorageClass />, such as TopoLVM `topolvm-thin`, OpenEBS LVM, or `democratic-csi` iSCSI. See [Storage volumes](../../operate/storage-volumes.md).
- For the data plane, <RcDatad />: <KubernetesPod /> certificates (`PodCertificateRequest`), which need <Kubernetes /> 1.37 or the feature gates in the [Support Matrix](../support-matrix.md#kubernetes-and-cluster-requirements).

## What rc applies

| Capability | Preset value | What it means |
| --- | --- | --- |
| <TechDocker /> | `privileged` | The `dockerd` sidecar is privileged inside the guest VM, not on the host. No unsafe gate is needed. |
| GPU | `vfio` | PCIe passthrough into the microVM. With <KubernetesDRA />, use `driverType: VFIO`. |
| datad identity | `PodCertificate` only | The host SPIRE socket cannot cross `virtio-fs` into the VM. Set `dataPlane.podCertificateSigner`. |
| CPU and memory resize | `rebuild` | A resource change replaces the <KubernetesPod />. |
| Home volume modes | `Filesystem`, `Block` | A `Block` <KubernetesPVC /> reaches the guest as a `virtio-blk` disk. |
| <TechLXCFS /> | not supported | The guest kernel already shows its own `/proc` and `/sys`. Do not set `runtime.lxcfsDir` for these <KubernetesNode>nodes</KubernetesNode>. |

Source: [`pkg/k8s/runtimedef/defaults.go`](../../../../../../pkg/k8s/runtimedef/defaults.go). Every field is explained in the [RuntimeDefinition reference](../../../configuration/runtime-definitions.md#capabilities).

**Block devices.** With `Block`, the files of a home do not cross `virtio-fs`, which is slow for many small files. rc adds an `rc-kube` sidecar that formats, mounts, and holds the device. It is privileged, but inside the guest VM. `Block` homes also allow `ext4-block` archives, whose restore time grows with allocated blocks, not with file count. See [Storage volumes](../../operate/storage-volumes.md#choose-a-mode).

## Deploy Kata CLH with lazy Docker-in-Docker {#deploy-kata-clh-with-lazy-docker-in-docker}

This <TechHelm /> values fragment gives each <RcWorkspace /> a Kata microVM with these settings:

- raw `Block` (`virtio-blk`) home and <TechDocker /> volumes;
- Pod-level resource accounting, so the runtime container and the `dockerd` sidecar share one <KubernetesPod /> cgroup budget;
- lazy `dockerd`: `dockerd` starts only on the first access to the Docker socket, which saves boot time and idle memory.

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

`docker.runtimeClass` is the RuntimeClass for Workspaces that use Docker. When `defaults.workspace.docker.enabled` is `true`, Workspaces use Docker by default and run under that RuntimeClass.

`charts/rc/examples/values-baremetal-kata.yaml` is a complete preset with these settings.

## Install and tune `kata-deploy` {#install-and-tune-kata-deploy}

Use this when your <TechKVM /> <KubernetesNode>nodes</KubernetesNode> do not have Kata Containers yet. The chart can install it for you, together with Node Feature Discovery, which labels KVM nodes with `feature.node.kubernetes.io/kvm: "true"`:

```yaml
node-feature-discovery:
  enabled: true

kata-deploy:
  enabled: true
```

The bundled `kata-deploy` subchart installs only the `clh-runtime-rs` shim, only on nodes with that label, and sets its own Cloud Hypervisor drop-in. See `kata-deploy` in [`charts/rc/values.yaml`](../../../../../../charts/rc/values.yaml), and `charts/rc/examples/values-baremetal-full-stack.yaml` for a full bare-metal release.

<details>
<summary>Install <code>kata-deploy</code> from the upstream chart</summary>

Install `kata-deploy` from the official Kata Containers OCI <TechHelm>Helm chart</TechHelm> with the Cloud Hypervisor runtime-rs shim:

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

Apply a Cloud Hypervisor drop-in tuned for `rc` <RcWorkspace>Workspaces</RcWorkspace>. Put it in your `kata-deploy` Helm values, or in `/opt/kata/share/defaults/kata-containers/config.d/99-rc-tuning.toml` on the KVM nodes:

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

Check the <KubernetesRuntimeClass /> before you deploy:

```sh
kubectl get runtimeclass kata-clh-runtime-rs
```

## Size Kata nodes for `limits.memory` {#size-kata-nodes-for-limits-memory}

> [!IMPORTANT]
> Size Kata <TechKVM /> <KubernetesNode>nodes</KubernetesNode> for `limits.memory`, not `requests.memory`. Under `kata-clh-runtime-rs`, Cloud Hypervisor gives the guest VM memory up to the total memory `limits` of the <KubernetesPod />, including sidecars such as `docker:28-dind`, even when `requests.memory` is lower.

Follow four rules on Kata node pools:

1. Do not schedule Kata <RcWorkspace>Workspaces</RcWorkspace> on instance types whose allocatable memory is smaller than the largest Workspace class's total `limits.memory` (runtime container, `dockerd` sidecar, and overhead).
2. Raise `overhead.podFixed.memory` of the `kata-clh-runtime-rs` <KubernetesRuntimeClass /> above the `130Mi` default of `kata-deploy`. Use `1536Mi`, the value in `charts/rc/values.yaml`. Host-side `virtiofsd`, `cloud-hypervisor`, `kata-shim`, KVM page tables, and the dentry and inode slab share the Pod cgroup with guest `shmem`. At `130Mi`, a full guest page cache makes the host memory cgroup kill `cloud-hypervisor` (`SandboxChanged`, exit code `255`).
3. Keep `reclaim_guest_freed_memory = true` in `kata-deploy`, so memory freed inside the guest goes back to the host.
4. Add up the active memory of all microVMs on a node before you raise memory overcommit.

## Select it for a Workspace

Set the <KubernetesRuntimeClass /> on the <RcWorkspace />, or let `docker.runtimeClass` pick it for Workspaces that enable <TechDocker />:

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

Or with `rcctl`:

```sh
rcctl -n agents workspace create builder --runtime-class kata-clh-runtime-rs --docker
```

A <RcWorkspaceWarmPool /> takes `spec.runtimeClassName` the same way. It can serve a Kata Workspace only when the Workspace `spec.resources` matches the pool template.

To keep Kata <KubernetesPod>Pods</KubernetesPod> on <TechKVM /> <KubernetesNode>nodes</KubernetesNode>, add a <RcRuntimeDefinition /> with a node selector. See the [Kata example](../../../configuration/runtime-definitions.md#kata-kvm-nodes-block-storage-pinned-pods).

## Verify

```sh
rcctl -n agents workspace create smoke-kata --runtime-class kata-clh-runtime-rs --docker

# Guest kernel, virtio-blk device, and lazy Docker startup
rcctl -n agents exec smoke-kata -- sh -c 'uname -r && lsblk && docker info --format "{{.ServerVersion}}"'

# Runtime features lists docker=Privileged
rcctl -n agents workspace get smoke-kata

rcctl -n agents workspace delete smoke-kata
```

`uname -r` shows the guest kernel, which differs from the <KubernetesNode>node</KubernetesNode>'s. `lsblk` lists the `virtio-blk` disks of `Block` volumes.

## Limitations

- Each microVM takes memory up to the <KubernetesPod /> `limits.memory`. See [Size Kata nodes](#size-kata-nodes-for-limits-memory).
- A slower start than <TechGvisor />. In the [reference baselines](../../operate/performance.md#reference-baselines), a warm resume took about 11 s on Kata and about 2 s on gVisor.
- `Filesystem` <KubernetesPVC>PVCs</KubernetesPVC> go through `virtio-fs`, which adds metadata cost for many small files. Prefer `Block`.
- The data plane, <RcDatad />, needs Pod certificates. The `csi` SPIFFE mode does not work.
- With VFIO GPUs, <TechDocker /> inside the <RcWorkspace /> gets no CDI spec. See [GPUs](../features/gpu.md).
- Evidence: the [Support Matrix](../support-matrix.md) marks Kata CLH GA (multi-tenant), and [Performance](../../operate/performance.md) has reference baselines for it. The repository has no automated test on a real Kata <KubernetesNode>node</KubernetesNode>; the verify steps above are a manual smoke test.

## See also

- [Choose a Runtime](README.md)
- [KVM](../features/kvm.md)
- [Docker (DinD)](../features/docker.md)
- [Storage archives](../../operate/storage-archive.md)
- [Isolation](../../operate/security/isolation.md#kata)
