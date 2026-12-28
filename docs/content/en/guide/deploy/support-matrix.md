<script setup>
import Mark from '../../../../.vitepress/components/shared/Mark.vue'
</script>

# Support Matrix

This page helps you check which <Kubernetes /> versions, operating systems, isolation runtimes, and storage layouts `rc` supports, and which of them work together.

Use it before you install `rc`, before you add a runtime or a <KubernetesNode>node</KubernetesNode> type, and before you upgrade nodes. Other pages link here for the version minimums.

The tables use these words:

| Word | Meaning |
| --- | --- |
| <Mark mark="yes">Yes</Mark> | Supported. |
| <Mark mark="partial">Partial</Mark> | Supported with a condition. The note says which. |
| <Mark mark="no">No</Mark> | Not supported. |
| <Mark mark="no">Not yet</Mark> | Not supported on this platform yet. |

## Kubernetes and cluster requirements

| Requirement | Applies to | Minimum |
| --- | --- | --- |
| `ImageVolume` (KEP-4639) | Every <TechLinux /> <KubernetesNode>node</KubernetesNode> that runs <RcWorkspace>Workspaces</RcWorkspace>, for `rc` `v0.52.2` and later | <Kubernetes /> `1.35` and `containerd` `2.1`, or CRI-O with `ImageVolume` support |
| `PodCertificateRequest` | <TechKata>Kata</TechKata> CLH Workspaces with datad mTLS | Kubernetes `1.37`, or an earlier version with the `PodCertificateRequest`, `PodCertificates`, and `ClusterTrustBundle` feature gates, plus a SPIRE signer (`spiffe.io/spire`) |
| <KubernetesCSI>CSI storage driver</KubernetesCSI> | All Workspaces | Dynamic provisioning, `volumeBindingMode: Immediate`, and CSI <KubernetesPVC /> cloning (`dataSource` or `VolumeSnapshot`). `WaitForFirstConsumer` is not supported. |
| <TechS3 /> object store | Only if you enable `storageArchive` | Any S3-compatible store, for example AWS S3 with IRSA or Pod Identity, MinIO, Cloudflare R2, or Ceph RGW |

`rc` mounts `rc-kube`, `tini`, and `env-tools` read-only into <KubernetesPod>Pods</KubernetesPod> with `ImageVolume`. There is no init container fallback. On a node without `ImageVolume` support, Pods stay in `ContainerCreating`, and kubelet reports errors about an unsupported `image` volume source or a `subPath` on an <KubernetesImageVolume>image volume</KubernetesImageVolume>. Upgrade kubelet and `containerd` on every Linux node before you upgrade `rc` to `v0.52.2` or later.

For storage details, see [StorageClass requirements](../operate/storage-volumes.md#storageclass-requirements). For the gateway setup, see [Sandbox Gateway](../operate/security/sandbox-gateway.md).

## Operating systems and isolation runtimes

| Capability | Linux `runc` | Linux `gVisor` | Linux `Kata CLH` | macOS (`vz`) | Windows 11 |
| --- | :---: | :---: | :---: | :---: | :---: |
| **Maturity** | GA (development) | GA (multi-tenant) | GA (multi-tenant) | Beta | Experimental |
| **Multi-tenant isolation** | <Mark mark="no">No</Mark> | <Mark mark="yes">Yes</Mark> | <Mark mark="yes">Yes</Mark> | <Mark mark="partial">Partial (single-tenant VM)</Mark> | <Mark mark="no">No</Mark> |
| **<TechDocker>Docker-in-Docker</TechDocker>** | <Mark mark="partial">Partial</Mark>[^runc-dind] | <Mark mark="no">No</Mark> | <Mark mark="yes">Yes</Mark>[^kata-dind] | <Mark mark="no">No</Mark> | <Mark mark="no">No</Mark> |
| **`Block` home PVC** | <Mark mark="no">No</Mark> | <Mark mark="no">No</Mark> | <Mark mark="yes">Yes (`virtio-blk`)</Mark> | <Mark mark="no">No</Mark> | <Mark mark="no">No</Mark> |
| **`ext4-block` archive** | <Mark mark="no">No</Mark> | <Mark mark="no">No</Mark> | <Mark mark="yes">Yes</Mark> | <Mark mark="no">No</Mark> | <Mark mark="no">No</Mark> |
| **`kopia` archive** | <Mark mark="yes">Yes</Mark> | <Mark mark="yes">Yes</Mark>[^gvisor-kopia] | <Mark mark="yes">Yes</Mark> | <Mark mark="no">No</Mark> | <Mark mark="no">No</Mark> |
| **datad mTLS** | <Mark mark="yes">Yes (`csi` or `podCertificate`)</Mark> | <Mark mark="yes">Yes (`csi` or `podCertificate`)</Mark> | <Mark mark="yes">Yes, with configuration (`podCertificate`)</Mark>[^kata-pcr] | <Mark mark="no">Not yet</Mark> | <Mark mark="no">Not yet</Mark> |
| **`WorkspaceWarmPool`** | <Mark mark="yes">Yes</Mark>[^warmpool-dp] | <Mark mark="yes">Yes</Mark>[^warmpool-dp] | <Mark mark="partial">Partial</Mark>[^warmpool-kata] | <Mark mark="no">Not yet</Mark> | <Mark mark="no">Not yet</Mark> |
| **<TechLXCFS /> resource view** | <Mark mark="yes">Yes</Mark> | <Mark mark="partial">Own view</Mark>[^lxcfs] | <Mark mark="partial">Own view</Mark>[^lxcfs] | <Mark mark="no">No</Mark> | <Mark mark="no">No</Mark> |

For what each runtime isolates, see [Isolation](../operate/security/isolation.md). For per-OS <RcWorkspace /> features (terminal, GUI, AUV, <RcWorktree /> mounts), see [Platform support](../../../../../README.md#platform-support). For setup, see [Choose a Runtime](runtimes/README.md), [macOS Workspaces](targets/for-macos-cluster.md), and [Windows Workspaces](targets/for-windows-11-cluster.md).

## Storage and archival

| Capability | `Filesystem` + `kopia` (`pod` restore) | `Filesystem` + `kopia` (`job` restore) | `Block` + `ext4-block` |
| --- | :---: | :---: | :---: |
| **<KubernetesPVC /> `volumeMode`** | `Filesystem` | `Filesystem` | `Block` |
| **<TechLinux /> `runc`** | <Mark mark="yes">Yes</Mark> | <Mark mark="yes">Yes</Mark> | <Mark mark="no">No</Mark> |
| **Linux `gVisor`** | <Mark mark="partial">Partial</Mark>[^gvisor-kopia] | <Mark mark="yes">Yes (recommended)</Mark> | <Mark mark="no">No</Mark> |
| **Linux `Kata CLH`** | <Mark mark="partial">Partial</Mark>[^kata-kopia] | <Mark mark="partial">Partial</Mark>[^kata-kopia] | <Mark mark="yes">Yes (recommended)</Mark>[^kata-block] |
| **Needs a raw `Block` <KubernetesCSI>CSI driver</KubernetesCSI>** | No | No | Yes |
| **Restore time does not depend on file count** | <Mark mark="no">No</Mark> | <Mark mark="no">No</Mark> | <Mark mark="yes">Yes</Mark> |

> [!TIP]
> One cluster can run `Kata CLH` (`Block` + `ext4-block`) and `gVisor` (`Filesystem` + `kopia` with `archiveRestoreMode: job`) side by side. Route the settings per runtime with `rollouts.*` rules. See [Storage archives](../operate/storage-archive.md) and [Progressive Rollouts](../../configuration/rollouts.md).

[^runc-dind]: Needs a privileged container on `runc`. It is not safe for untrusted multi-tenant workloads.
[^kata-dind]: Set `docker.lazy: true` to start `dockerd` only when a process first uses <TechDocker />.
[^gvisor-kopia]: On `gVisor`, use `archiveRestoreMode: job` with `restoreParallel: 16`. A Kopia restore inside the <KubernetesPod /> runs in the <TechGvisor /> Sentry and is more than 2x slower.
[^kata-pcr]: Requires configuration: set `spiffe.mode: podCertificate`. The host `spire-agent.sock` cannot cross `virtio-fs`, so `Kata CLH` needs `PodCertificateRequest` instead of the `csi` mode.
[^warmpool-dp]: A <RcWorkspace /> with `spec.dataPlane.enabled: true` does a cold create instead of claiming a warm Pod, because its SPIFFE ID cannot exist before the claim.
[^warmpool-kata]: Works on `Kata CLH` when the Workspace `spec.resources` matches the pool template. The datad rule above also applies.
[^lxcfs]: `gVisor` and `Kata CLH` already show a sandbox-scoped `/proc` and `/sys`, so they need no LXCFS. `runtime.lxcfsDir` applies to `runc` <KubernetesNode>nodes</KubernetesNode> only. Do not set it for `Kata CLH` and `gVisor` nodes, or Pods fail with `FailedMount`.
[^kata-kopia]: Supported, but a `Filesystem` PVC on `Kata CLH` goes through `virtio-fs`, which adds metadata cost on small-file workloads. Prefer `Block` (`virtio-blk`) with `ext4-block`.
[^kata-block]: Needs a raw `Block` CSI driver (`topolvm-thin`, OpenEBS LVM, or `democratic-csi` iSCSI) and `block_device_cache_direct = true` in the <TechKata>Kata</TechKata> drop-in configuration.

## Next steps

- [Installation](installation.md): install `rc`.
- [Deployment Guide](README.md): choose a combination.
- [Registries and upgrades](../operate/registries-and-upgrades.md): upgrade `rc` safely.
