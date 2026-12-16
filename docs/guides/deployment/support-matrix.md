# Support Matrix

Compatibility baseline for Kubernetes versions, OS and isolation runtimes, and storage and archival pairings in `rc`.

- ✅: supported.
- ⚠️: partial or conditional support (see cell or footnote).
- ❌: not supported.
- 🚧: not yet supported on this platform.

## Kubernetes & Cluster Prerequisites

- **Linux Workspaces (`v0.52.2+`, `ImageVolume`)**: Kubernetes `>= 1.35` and `containerd >= 2.1` (or CRI-O with `ImageVolume`). `rc-kube`, `tini`, and `env-tools` mount read-only via `ImageVolume` with no initContainer fallback. See [Installation](../installation.md#prerequisites).
- **Kata CLH + Data Plane mTLS (`PodCertificateRequest`)**: Kubernetes `>= 1.37` (or earlier Kubernetes with `PodCertificateRequest`, `PodCertificates`, and `ClusterTrustBundle` feature gates) plus a SPIRE signer (`spiffe.io/spire`). See [Sandbox Gateway](../operations/sandbox-gateway.md#choosing-a-spiffe-identity-transport).
- **CSI Storage Driver**: Dynamic provisioning, `volumeBindingMode: Immediate`, and CSI PVC cloning (`dataSource` / `VolumeSnapshot`). `WaitForFirstConsumer` is not supported. See [Storage & S3 Archival](features/storage-and-archival.md#csi-prerequisites).
- **S3 Archival (`storageArchive`, optional)**: Any S3-compatible object store (AWS S3 with IRSA/Pod Identity, MinIO, Cloudflare R2, or Ceph RGW).

## OS & Isolation Runtime Matrix

| Capability | Linux (`runc`) | Linux (`gVisor`) | Linux (`Kata CLH`) | macOS (`vz`) | Windows 11 |
| --- | :---: | :---: | :---: | :---: | :---: |
| **Maturity** | **GA** *(dev)* | **GA** *(multi-tenant)* | **GA** *(multi-tenant)* | **Beta** | **Experimental** |
| **Multi-tenant isolation** | ❌ | ✅ | ✅ | ⚠️ *(single-tenant VM)* | ❌ |
| **Docker-in-Docker (DinD)** | ⚠️[^runc-dind] | ❌ | ✅[^kata-dind] | ❌ | ❌ |
| **Block home PVC** | ❌ | ❌ | ✅ *(`virtio-blk`)* | ❌ | ❌ |
| **`ext4-block` archive** | ❌ | ❌ | ✅ | ❌ | ❌ |
| **Kopia archive** | ✅ | ✅[^gvisor-kopia] | ✅ | ❌ | ❌ |
| **Data Plane mTLS** | ✅ *(`csi` / `pcr`)* | ✅ *(`csi` / `pcr`)* | ⚠️ *(`pcr` only)*[^kata-pcr] | 🚧 | 🚧 |
| **`WorkspaceWarmPool`** | ✅[^warmpool-dp] | ✅[^warmpool-dp] | ⚠️[^warmpool-kata] | 🚧 | 🚧 |
| **LXCFS resource view** | ✅ | ❌[^lxcfs] | ❌[^lxcfs] | ❌ | ❌ |

For per-OS Workspace capabilities (terminal, GUI, AUV, Worktree mounts), see [Platform support](../../../README.md#platform-support). For runtime setup and node sizing, see [Runtimes & Isolation](features/runtimes.md), [macOS Workspaces](targets/for-macos-cluster.md), and [Windows Workspaces](targets/for-windows-11-cluster.md).

## Storage & Archival Matrix

| Capability | `Filesystem` + `kopia` (`pod`) | `Filesystem` + `kopia` (`job`) | `Block` + `ext4-block` |
| --- | :---: | :---: | :---: |
| **PVC `volumeMode`** | `Filesystem` | `Filesystem` | `Block` |
| **Linux + `runc`** | ✅ | ✅ | ❌ |
| **Linux + `gVisor`** | ⚠️[^gvisor-kopia] | ✅ *(recommended)* | ❌ |
| **Linux + `Kata CLH`** | ⚠️[^kata-kopia] | ⚠️[^kata-kopia] | ✅ *(recommended)*[^kata-block] |
| **Requires raw `Block` CSI** | ❌ | ❌ | ✅ |
| **Small-file count insensitive** | ❌ | ❌ | ✅ |

> [!TIP]
> Mixed clusters can run `Kata CLH` (`Block` + `ext4-block`) and `gVisor` (`Filesystem` + `kopia` with `archiveRestoreMode: job`) side by side using `rollouts.*` rules. See [Storage & S3 Archival](features/storage-and-archival.md) and [Performance & Tuning](../operations/performance.md).

[^runc-dind]: Requires a privileged container on `runc` and is not safe for untrusted multi-tenant workloads.
[^kata-dind]: Enable `docker.lazy: true` to defer `dockerd` startup until first use.
[^gvisor-kopia]: Use `archiveRestoreMode: job` with `restoreParallel: 16` on `gVisor`. In-Pod Kopia restore runs inside gVisor Sentry and is over 2x slower.
[^kata-pcr]: Host `spire-agent.sock` cannot cross `virtio-fs`, so `Kata CLH` requires `PodCertificateRequest` (`spiffe.mode: podCertificate`).
[^warmpool-dp]: Workspaces with `spec.dataPlane.enabled: true` fall back to cold creation instead of claiming from a `WorkspaceWarmPool`, because per-Workspace SPIFFE IDs cannot be pre-minted before claim.
[^warmpool-kata]: `WorkspaceWarmPool` works on `Kata CLH` when the Workspace `spec.resources` matches the pool template. Also subject to the Data Plane fallback above.
[^lxcfs]: `runtime.lxcfsDir` applies to `runc` nodes only. Omit it on `Kata CLH` and `gVisor` nodes to avoid `FailedMount` errors.
[^kata-kopia]: Supported, but `Filesystem` PVCs on `Kata CLH` run over `virtio-fs` and incur metadata overhead on small-file workloads; prefer `Block` (`virtio-blk`) + `ext4-block`.
[^kata-block]: Requires a raw `Block` CSI (`topolvm-thin`, OpenEBS LVM, or `democratic-csi` iSCSI) and `block_device_cache_direct = true` in the Kata drop-in config.
