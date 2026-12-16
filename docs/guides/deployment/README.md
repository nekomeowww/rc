# Composable Deployment Guides

Compose an `rc` deployment from atomic capabilities instead of picking a monolithic cluster recipe. Answer the 5-question picker, check the pairing/conflict matrix, and merge the matching `managerConfig.config.*` fragments into one Helm values file.

> [!NOTE]
> Linux deployments (`v0.52.2+`) require **Kubernetes `>= 1.35`** and **`containerd >= 2.1`** (or CRI-O with `ImageVolume`). See [Support Matrix](support-matrix.md) and [Installation](../installation.md#prerequisites--compatibility-matrix).

---

## 5-Question Picker

| # | Question | Options | Guide |
| --- | --- | --- | --- |
| **1** | **Isolation & Docker** | `runc` (dev) · `gVisor` (multi-tenant, no DinD) · `Kata CLH` (`kata-clh-runtime-rs`, safe DinD) · Mixed (`Kata` + `gVisor`) | [Runtimes & Isolation](features/runtimes.md) |
| **2** | **Storage CSI** | `csi-hostpath-sc` (Kind) · `Filesystem` CSI (`topolvm`, EBS, Ceph) · Raw `Block` (`virtio-blk`: `topolvm-thin`, OpenEBS LVM, `democratic-csi` iSCSI) | [Storage & S3 Archival](features/storage-and-archival.md) |
| **3** | **S3 Archival** | `off` · `kopia` (`Filesystem` PVCs) · `ext4-block` (`partclone.ext4` + `zstd` for raw `Block` PVCs) | [Storage & S3 Archival](features/storage-and-archival.md) |
| **4** | **Data Plane & SPIFFE** | `off` (`rcctl` only) · `csi` (`spire-agent.sock`, `runc`/`gVisor`) · `podCertificate` (`K8s >= 1.37` or gates, required for `Kata`) | [Sandbox Gateway & SPIFFE mTLS](../operations/sandbox-gateway.md) |
| **5** | **Scale, Registries & OS** | `WorkspaceWarmPool` (`< 1s` creates) · `rollouts` · Private mirror (9 images) + `docker.registryMirror` · GPU / Windows / macOS | [Warm Pools](features/warm-pools.md) · [Rollouts](../operations/rollout.md) · [Registries](features/registries-and-upgrades.md) |

---

## Pairing & Conflict Matrix

| Capability | Pairs well with | Avoid / conflicts with | Why |
| --- | --- | --- | --- |
| **Kata CLH (`kata-clh-runtime-rs`)** | Raw `Block` PVCs, `ext4-block`, `docker.lazy: true`, `podLevelResources: true`, `podCertificate` | `runtime.lxcfsDir`, `spire-agent.sock` (`csi`) | Kata isolates `/proc` & `/sys` (missing host LXCFS causes `FailedMount`), and `virtio-fs` cannot proxy host Unix sockets into a VM. |
| **gVisor (`gvisor`)** | `Filesystem` PVCs, `kopia`, `archiveRestoreMode: job`, `csi` or `podCertificate` | Raw `Block` PVCs, `ext4-block`, `docker.enabled: true`, `runtime.lxcfsDir`, `archiveRestoreMode: pod` | gVisor lacks `virtio-blk`/DinD; `restoreMode: job` avoids Sentry syscall overhead on large restores. |
| **`runc` (default)** | `Filesystem` PVCs, `kopia`, `runtime.lxcfsDir`, `csi` or `podCertificate` | Multi-tenant untrusted workloads, `allowUnsafeDefaultRuntime: true` in shared clusters | `runc` shares the host kernel. |
| **Raw `Block` PVC + `ext4-block`** | `Kata CLH` (`virtio-blk`), `WorkspaceWarmPool`, `block_device_cache_direct = true` | `gVisor`, `kopia`, `WaitForFirstConsumer` StorageClasses | `ext4-block` runs `partclone.ext4` on raw block devices; `kopia` requires mounted filesystems. |
| **`kopia` + `archiveRestoreMode: job`** | `Filesystem` PVCs, `gVisor`, bounded `contentCacheMB` / `metadataCacheMB` / `tmpfsSize` | Raw `Block` PVCs, unbounded memory/tmpfs, moving TopoLVM placement without archiving | Native `runc` Job avoids gVisor overhead; bounded caches prevent OOMs. |
| **`WorkspaceWarmPool`** | Frequent fresh creates (`< 1s`), `Block` or `Filesystem`, DinD, `rollouts` | Expecting faster wakes of `WarmSuspended` Workspaces; `spec.dataPlane.enabled: true` (falls back to cold start) | Pre-warms fresh creates only; per-Workspace SPIFFE IDs cannot be pre-minted before claim. |

---

## Deploying with Helm & OOTB Reference Bundles

Helm deep-merges `-f` files left-to-right, so you can layer atomic fragments from `features/` or start from a pre-assembled reference bundle:

| Reference bundle | Composed capabilities | Best for |
| --- | --- | --- |
| `charts/rc/examples/values-kind.yaml` | `runc`, `csi-hostpath-sc` (`Filesystem`), no S3 archive | Local Kind dev (`make setup-kind`) |
| `charts/rc/examples/values-baremetal-kata.yaml` | `Kata CLH`, `topolvm-thin` raw `Block`, `docker.lazy: true`, `podLevelResources: true`, no `lxcfsDir` | Bare-metal / homelab `/dev/kvm` clusters (TopoLVM or iSCSI Block CSI) |
| `charts/rc/examples/values-eks-production.yaml` | Mixed `Kata CLH` + `gVisor` rollouts, `topolvm-thin` (`Block`/`Filesystem`), S3 archive (`ext4-block`/`kopia` + `job`), `PodCertificateRequest` mTLS, private ECR placeholders | Multi-tenant production cloud clusters (EKS + Karpenter) |

> [!TIP]
> `oci://ghcr.io/nekomeowww/rc/charts/rc` does not expose local file paths for `-f`. Clone this repository or download the `charts/rc/examples/values-*.yaml` file you want before running `helm upgrade --install`:

```sh
helm upgrade --install rc oci://ghcr.io/nekomeowww/rc/charts/rc \
  --namespace rc-system --create-namespace \
  -f charts/rc/examples/values-baremetal-kata.yaml \
  -f my-overrides.yaml
kubectl rollout status deployment/rc-controller-manager -n rc-system
```

For Kustomize deployments, put `managerConfig.config` into the `rc-manager-config` ConfigMap (`apiVersion: config.rc.ayaka.io/v1alpha1`, key `config.yaml`) and inject secrets on `deployment/rc-controller-manager` — see [`config/manager/manager_config.example.yaml`](../../../config/manager/manager_config.example.yaml) and the [`rc-manager-config` Reference](../operations/manager-config.md).

---

## Composable Features (`features/`)

- **[Runtimes & Isolation](features/runtimes.md)** — `runc` vs `gVisor` vs `Kata CLH`, lazy DinD, `kata-deploy` install & tuning, `limits.memory` node sizing, and `lxcfsDir` rules.
- **[Storage & S3 Archival](features/storage-and-archival.md)** — `Filesystem` vs `Block` (`virtio-blk`), TopoLVM & iSCSI/`democratic-csi`, `kopia` vs `ext4-block` S3 archival, and secret injection.
- **[Sandbox Data Plane Gateway & SPIFFE mTLS](../operations/sandbox-gateway.md)** — `rc-data-plane-gateway`, `e2b`/`opensandbox`/SSH, `PodCertificateRequest` (`spiffe.mode: podCertificate`) vs `csi.spiffe.io`.
- **[Warm Pools](features/warm-pools.md)** — `< 1s` fresh creates with `WorkspaceWarmPool` and `defaults.rules` auto-claiming.
- **[Progressive Rollouts](../operations/rollout.md)** — cohort/percentage `rollouts.*`, CEL `when` rules, and canary/rollback workflow.
- **[Registries & Upgrades](features/registries-and-upgrades.md)** — `ImageVolume` prerequisites, private mirror (9 images), `docker.registryMirror`, Helm CRD lifecycle, and rollback checks.
- **[LXCFS (`runc`-only)](features/lxcfs.md)** — container-scoped `/proc` & `/sys` for `runc` nodes (omit on Kata/gVisor-only clusters).

## Platform Targets (`targets/`)

- **[macOS Workspaces](targets/for-macos-cluster.md)** — `spec.os: darwin` on `macOS-vz-kubelet`.
- **[Windows Workspaces](targets/for-windows-11-cluster.md)** — `spec.os: windows` with ConPTY and Job Objects.
- **[Experimental Windows 11 Worker](targets/for-windows-11-worker.md)** — attaching a Windows 11 worker node.

For GPU scheduling and custom Linux runner images, see [Operations & Custom Images](../operations/README.md#gpus). For reference latency envelopes and Prometheus/OpenTelemetry monitoring, see [Performance & Tuning](../operations/performance.md) and [Observability & Metrics](../operations/observability.md).
