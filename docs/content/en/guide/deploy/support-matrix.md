<script setup>
import Mark from '../../../../.vitepress/components/shared/Mark.vue'
</script>

# Support Matrix

Minimum <Kubernetes />, container runtime, and storage requirements for `rc`, together with OS, isolation runtime, and archival compatibility. Check this matrix before installing `rc`, introducing a new runtime or <KubernetesNode>node</KubernetesNode> pool, or upgrading nodes.

| Status | Meaning |
| --- | --- |
| <Mark mark="yes">Yes</Mark> | Supported. |
| <Mark mark="partial">Partial</Mark> | Supported with a condition (see footnote). |
| <Mark mark="no">No</Mark> | Not supported. |
| <Mark mark="no">Not yet</Mark> | Not yet supported on this platform. |

## Kubernetes and cluster requirements {#kubernetes-and-cluster-requirements}

| Requirement | Scope | Minimum |
| --- | --- | --- |
| `ImageVolume` (KEP-4639) | Every <TechLinux /> <KubernetesNode>node</KubernetesNode> running <RcWorkspace>Workspaces</RcWorkspace> (`rc` `v0.52.2`+) | <Kubernetes /> `1.35` and <TechContainerd /> `2.1`, or CRI-O with `ImageVolume` support |
| `PodCertificateRequest` | <TechKata>Kata</TechKata> CLH Workspaces with <RcDatad /> mTLS | Kubernetes `1.37`, or an earlier release with the `PodCertificateRequest`, `PodCertificates`, and `ClusterTrustBundle` feature gates plus a SPIRE signer (`spiffe.io/spire`) |
| <KubernetesCSI>CSI storage driver</KubernetesCSI> | All Workspaces | Dynamic provisioning, `volumeBindingMode: Immediate`, and CSI <KubernetesPVC /> cloning (`dataSource` or `VolumeSnapshot`); `WaitForFirstConsumer` is unsupported |
| <TechS3 /> object store | Only when `storageArchive` is enabled | Any S3-compatible store (e.g., AWS S3 with IRSA or Pod Identity, MinIO, Cloudflare R2, or Ceph RGW) |

`rc` mounts <RcKube />, `tini`, and `env-tools` read-only into <KubernetesPod>Pods</KubernetesPod> via <KubernetesImageVolume /> with no init-container fallback. On nodes without `ImageVolume` support, Pods remain stuck in `ContainerCreating` and kubelet reports an unsupported `image` volume source or `subPath` on an image volume. Upgrade kubelet and `containerd` on every Linux node before upgrading `rc` to `v0.52.2` or later.

Related guides: [StorageClass requirements](../operate/storage-volumes.md#storageclass-requirements) and [Sandbox Gateway](../operate/security/sandbox-gateway.md).

## Operating systems and isolation runtimes {#operating-systems-and-isolation-runtimes}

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

Related guides: [Isolation](../operate/security/isolation.md) (security boundaries), [Platform support](../../../../../README.md#platform-support) (per-OS <RcWorkspace /> features such as terminal, GUI, AUV, and <RcWorktree /> mounts), [Choose a Runtime](runtimes/README.md), [macOS Workspaces](targets/for-macos-cluster.md), and [Windows Workspaces](targets/for-windows-11-cluster.md).

## Storage and archival {#storage-and-archival}

| Capability | `Filesystem` + `kopia` (`pod` restore) | `Filesystem` + `kopia` (`job` restore) | `Block` + `ext4-block` |
| --- | :---: | :---: | :---: |
| **<KubernetesPVC /> `volumeMode`** | `Filesystem` | `Filesystem` | `Block` |
| **<TechLinux /> `runc`** | <Mark mark="yes">Yes</Mark> | <Mark mark="yes">Yes</Mark> | <Mark mark="no">No</Mark> |
| **Linux `gVisor`** | <Mark mark="partial">Partial</Mark>[^gvisor-kopia] | <Mark mark="yes">Yes (recommended)</Mark> | <Mark mark="no">No</Mark> |
| **Linux `Kata CLH`** | <Mark mark="partial">Partial</Mark>[^kata-kopia] | <Mark mark="partial">Partial</Mark>[^kata-kopia] | <Mark mark="yes">Yes (recommended)</Mark>[^kata-block] |
| **Needs a raw `Block` <KubernetesCSI>CSI driver</KubernetesCSI>** | No | No | Yes |
| **Restore time independent of file count** | <Mark mark="no">No</Mark> | <Mark mark="no">No</Mark> | <Mark mark="yes">Yes</Mark> |

> [!TIP]
> One cluster can run `Kata CLH` (`Block` + `ext4-block`) and `gVisor` (`Filesystem` + `kopia` with `archiveRestoreMode: job`) side by side by routing settings per runtime with `rollouts.*` rules. See [Storage archives](../operate/storage-archive.md) and [Progressive Rollouts](../../configuration/rollouts.md).

[^runc-dind]: Requires a privileged container on `runc`. Unsafe for untrusted multi-tenant workloads.
[^kata-dind]: Set `docker.lazy: true` to defer `dockerd` startup until first <TechDocker /> use.
[^gvisor-kopia]: On `gVisor`, use `archiveRestoreMode: job` with `restoreParallel: 16`. In-Pod Kopia restores run inside the <TechGvisor /> Sentry and are more than 2x slower.
[^kata-pcr]: Requires `spiffe.mode: podCertificate`. The host `spire-agent.sock` cannot cross `virtio-fs`, so `Kata CLH` requires `PodCertificateRequest` instead of `csi` mode.
[^warmpool-dp]: A <RcWorkspace /> with `spec.dataPlane.enabled: true` falls back to a cold create instead of claiming a warm Pod, because its SPIFFE ID cannot be issued before claim.
[^warmpool-kata]: Supported on `Kata CLH` when Workspace `spec.resources` matches the pool template. The datad rule above also applies.
[^lxcfs]: `gVisor` and `Kata CLH` already expose a sandbox-scoped `/proc` and `/sys` and need no LXCFS. `runtime.lxcfsDir` applies to `runc` <KubernetesNode>nodes</KubernetesNode> only; setting it on `Kata CLH` or `gVisor` nodes causes `FailedMount`.
[^kata-kopia]: Supported, but `Filesystem` PVCs on `Kata CLH` traverse `virtio-fs`, adding metadata overhead on small-file workloads. Prefer `Block` (`virtio-blk`) with `ext4-block`.
[^kata-block]: Requires a raw `Block` CSI driver (`topolvm-thin`, OpenEBS LVM, or `democratic-csi` iSCSI) and `block_device_cache_direct = true` in the <TechKata>Kata</TechKata> drop-in configuration.

## Next steps {#next-steps}

- [Installation](installation.md): install `rc`.
- [Deployment Guide](README.md): choose a deployment combination.
- [Registries and upgrades](../operate/registries-and-upgrades.md): plan image mirroring and upgrades.
