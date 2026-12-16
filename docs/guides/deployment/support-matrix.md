# Support Matrix

Authoritative compatibility baseline for Kubernetes versions, container runtimes, OS/isolation backends, and storage/archival pairings in `rc`.

---

## Kubernetes & Container Runtime Requirements

| Capability | Minimum Requirement | Notes |
| --- | --- | --- |
| **Linux Workspaces (`v0.52.2+`, `ImageVolume`)** | **Kubernetes `>= 1.35`** and **`containerd >= 2.1`** (or CRI-O with `ImageVolume`) | `rc-kube`, `tini`, and `env-tools` are mounted unconditionally via read-only `ImageVolume` (no initContainer fallback). See [Installation](../installation.md#prerequisites--compatibility-matrix). |
| **Kata CLH + Data Plane mTLS (`PodCertificateRequest`)** | **Kubernetes `>= 1.37`** (or earlier K8s with `PodCertificateRequest`, `PodCertificates`, and `ClusterTrustBundle` feature gates) + SPIRE signer (`spiffe.io/spire`) | Required for `Kata CLH` because host `spire-agent.sock` cannot cross `virtio-fs`. Also works on `gVisor` and `runc`. See [Sandbox Gateway](../operations/sandbox-gateway.md#choosing-a-spiffe-identity-transport). |
| **CSI Storage Driver** | Dynamic provisioning, **`volumeBindingMode: Immediate`**, and **CSI PVC cloning** (`dataSource` / `VolumeSnapshot`) | `WaitForFirstConsumer` is not supported (the controller reconciles PVCs before scheduling Pods). Cloning is required for `WorkspaceEnvironment` and `WorkspaceWarmPool`. See [Storage & S3 Archival](features/storage-and-archival.md#csi-prerequisites). |
| **S3 Archival (`storageArchive`)** | S3-compatible object storage (AWS S3 with IRSA/Pod Identity, MinIO, Cloudflare R2, or Ceph RGW) | Optional. Required only when archiving suspended Workspaces to object storage. |

---

## OS & Isolation Runtime Matrix

| OS & Isolation Runtime | DinD | Block Home PVC | `ext4-block` Archive | Data Plane mTLS | `WorkspaceWarmPool` | Maturity |
| --- | --- | --- | --- | --- | --- | --- |
| **Linux + `runc`** *(default)* | Privileged only *(not multi-tenant)* | No (`Filesystem`) | No (`kopia`) | Yes (`csi` or `podCertificate`) | Yes | **GA** *(dev / trusted)* |
| **Linux + `gVisor`** (`gvisor`) | No | No (`Filesystem`) | No (`kopia` + `job` restore) | Yes (`csi` or `podCertificate`) | Yes | **GA** *(multi-tenant, non-DinD)* |
| **Linux + `Kata CLH`** (`kata-clh-runtime-rs`) | Yes (`docker.lazy: true` recommended) | Yes (`virtio-blk`) | Yes (`partclone.ext4` + `zstd`) | Yes (`podCertificate` only) | Yes *(exact `spec.resources` match)* | **GA** *(multi-tenant, DinD)* |
| **macOS (`vz`)** (`spec.os: darwin`) | No | No | No | No (`rcctl` only) | No | **Beta** (`macOS-vz-kubelet`) |
| **Windows 11** (`spec.os: windows`) | No | No | No | No (`rcctl` only) | No | **Experimental** *(ConPTY + Job Objects)* |

> [!IMPORTANT]
> - **Data Plane + Warm Pools**: Workspaces with `spec.dataPlane.enabled: true` fall back to cold creation instead of claiming from a `WorkspaceWarmPool`, because per-Workspace SPIFFE IDs cannot be pre-minted before claim.
> - **LXCFS**: `runtime.lxcfsDir` applies to `runc` nodes only. Omit it on `Kata CLH` and `gVisor` nodes to avoid `FailedMount` errors.

For runtime setup and node sizing rules, see [Runtimes & Isolation](features/runtimes.md), [macOS Workspaces](targets/for-macos-cluster.md), and [Windows Workspaces](targets/for-windows-11-cluster.md).

---

## Storage & Archival Matrix

| Storage & Archival Mode | PVC `volumeMode` | Recommended Runtime Pairings | Restore Path | Key Requirements & Notes |
| --- | --- | --- | --- | --- |
| **`Filesystem` + `kopia`** | `Filesystem` | `Linux + runc` | In-Pod (`archiveRestoreMode: pod`) | Works with any standard CSI (`topolvm`, EBS, Ceph, `csi-hostpath-sc`). Bound `contentCacheMB`, `metadataCacheMB`, and `tmpfsSize`. |
| **`Filesystem` + `kopia` (`job` restore)** | `Filesystem` | **`Linux + gVisor`** *(recommended)*, `Linux + runc` | Native `runc` Job (`archiveRestoreMode: job`) | Runs Kopia restore in a native `runc` Job (`restoreParallel: 16`), avoiding gVisor Sentry syscall overhead and cutting restore latency by >2x. |
| **`Block` + `ext4-block`** | `Block` | **`Linux + Kata CLH`** (`virtio-blk`) | Raw block Job (`partclone.ext4` + `zstd`) | Requires a raw `Block` CSI (`topolvm-thin`, OpenEBS LVM, `democratic-csi` iSCSI) and `block_device_cache_direct = true`. Archive/restore speed is insensitive to small-file count. |

> [!TIP]
> Mixed clusters can run `Kata CLH` (`Block` + `ext4-block`) and `gVisor` (`Filesystem` + `kopia` with `archiveRestoreMode: job`) side by side using `rollouts.*` rules. See [Storage & S3 Archival](features/storage-and-archival.md) and [Performance & Tuning](../operations/performance.md).
