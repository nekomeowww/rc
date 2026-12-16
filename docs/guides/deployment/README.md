# Composable Deployment Guides

Rather than choosing a single monolithic cluster recipe, compose an `rc` deployment from atomic capabilities that match your infrastructure and security requirements.

Start with the 5-question scoping checklist below, check the compatibility matrix for pairing and conflict rules, and merge the matching atomic `managerConfig.config.*` fragments into a single Helm values file (or `rc-manager-config` ConfigMap).

> [!NOTE]
> All `rc` (`v0.52.2+`) Linux deployments require **Kubernetes `>= 1.35`** and **`containerd >= 2.1`** (or CRI-O with `ImageVolume` support) for `ImageVolume` binary injection. See [Installation](../installation.md#prerequisites--compatibility-matrix) for the full prerequisite matrix.

---

## 5-Question Scoping Checklist

Answer these five questions (or ask the operator/user before generating a Helm values file):

| # | Question | Options | Guide |
| --- | --- | --- | --- |
| **1** | **Isolation & Docker**: What workload isolation do you need, and do Workspaces run Docker-in-Docker (`spec.docker.enabled`)? | `runc` (trusted dev / local Kind) · `gVisor` (lightweight multi-tenant sandboxes, no DinD) · `Kata CLH` (`kata-clh-runtime-rs` KVM microVMs, safe DinD) · Mixed (`Kata` + `gVisor`) | [Runtimes & Isolation](features/runtimes.md) |
| **2** | **Storage backend**: What CSI driver backs Workspace home and Docker volumes, and does it support raw `Block` PVCs? | `csi-hostpath-sc` (Kind dev only) · `Filesystem` CSI (`topolvm`, EBS, Ceph, iSCSI) · `Block` (`virtio-blk`) CSI (`topolvm-thin`, OpenEBS LVM, democratic-csi iSCSI) | [Storage & S3 Archival](features/storage-and-archival.md) |
| **3** | **Scale-to-zero S3 archival**: Do suspended Workspaces need to release node-local PVCs to object storage and restore on wake? | `off` (keep PVCs attached) · `kopia` (file-level incremental for `Filesystem` PVCs) · `ext4-block` (`partclone.ext4` + `zstd` for raw `Block` PVCs) | [Storage & S3 Archival](features/storage-and-archival.md) |
| **4** | **Sandbox Data Plane & SPIFFE mTLS**: Will external SDKs (`e2b` / `opensandbox`) or orchestrators connect to Workspaces over mTLS? | `off` (`rcctl` / K8s API only) · `spire-agent.sock` (`csi.spiffe.io`, `runc` / `gVisor`) · `PodCertificateRequest` + `ClusterTrustBundle` (`K8s >= 1.37` or feature gates, required for `Kata`) | [Sandbox Data Plane Gateway & SPIFFE mTLS](../operations/sandbox-gateway.md) |
| **5** | **Cold-create speed, private registries & multi-OS**: Do you need `< 1s` fresh creates, private registry mirroring, progressive rollouts, or GPU / Windows / macOS? | `WorkspaceWarmPool` · `rollouts` (per-runtime / canary) · Private registry mirror (9 images) + `docker.registryMirror` · GPU / Windows / macOS | [Warm Pools](features/warm-pools.md) · [Progressive Rollouts](../operations/rollout.md) · [Registries & Upgrades](features/registries-and-upgrades.md) |

---

## Compatibility & Pairing Matrix

Check this table before combining capabilities. **Pairs well** indicates recommended combinations; **Conflicts** indicates invalid or broken combinations.

| Capability | Pairs well with | Conflicts / avoid with | Why |
| --- | --- | --- | --- |
| **Kata CLH (`kata-clh-runtime-rs`)** | `Block` PVCs (`virtio-blk`), `ext4-block` archive, `docker.lazy: true`, `runtime.podLevelResources: true`, `PodCertificateRequest` | `runtime.lxcfsDir`, `spire-agent.sock` (`csi.spiffe.io`) | Kata microVMs already isolate `/proc` and `/sys` (missing host LXCFS causes `FailedMount`), and `virtio-fs` cannot proxy host Unix domain sockets (`spire-agent.sock`) into a guest. |
| **gVisor (`gvisor`)** | `Filesystem` PVCs, `kopia` archive, `archiveRestoreMode: job`, `PodCertificateRequest` or `spire-agent.sock` | `Block` PVCs, `ext4-block` archive, `docker.enabled: true`, `runtime.lxcfsDir`, `archiveRestoreMode: pod` on large homes | gVisor does not attach raw `virtio-blk` volumes or run DinD; running Kopia inside gVisor (`restoreMode: pod`) adds heavy Sentry syscall overhead compared to a native `runc` Job (`restoreMode: job`). |
| **`runc` (default runtime)** | `Filesystem` PVCs, `kopia` archive, `runtime.lxcfsDir`, `spire-agent.sock` or `PodCertificateRequest`, in-place `WorkspaceWarmPool` resize | Multi-tenant untrusted workloads, `docker.allowUnsafeDefaultRuntime: true` in shared clusters | `runc` shares the host kernel; privileged DinD on `runc` is unsafe outside single-tenant dev clusters. |
| **Raw `Block` PVC (`volumeMode: Block`)** | `Kata CLH` (`virtio-blk`), `ext4-block` archive, `WorkspaceWarmPool`, `block_device_cache_direct = true` | `gVisor`, `kopia` archive format, `WaitForFirstConsumer` StorageClasses | `Block` volumes expose a raw block device mounted directly via `virtio-blk` inside Kata; `kopia` operates on mounted filesystems, not raw block devices. |
| **`ext4-block` S3 archive** | Raw `Block` PVCs (`homeVolumeMode: Block`), `Kata CLH`, `storageArchive.blockArchiveImage` | `Filesystem` PVCs, `gVisor` | `ext4-block` runs `partclone.ext4` + `zstd` directly against raw `Block` PVCs; use `kopia` for `Filesystem` PVCs. |
| **`kopia` S3 archive** | `Filesystem` PVCs, `gVisor` (with `archiveRestoreMode: job`), `runc`, bounded `contentCacheMB` / `metadataCacheMB` / `tmpfsSize` | Raw `Block` PVCs, unbounded memory/tmpfs limits | Kopia archives mounted filesystem trees and requires bounded cache/tmpfs limits to avoid OOM-kills on large restores. |
| **`archiveRestoreMode: job`** | `gVisor` (native `runc` restore before Sandbox Pod start), mixed clusters via `rollouts.archiveRestoreMode` | Changing TopoLVM node placement while suspended without archiving first | Runs restore in a standalone native `runc` `batch/v1` Job instead of an initContainer inside the gVisor Pod. |
| **`runtime.lxcfsDir`** | `runc` nodes running the LXCFS daemon | Kata-only or gVisor-only clusters (omit it, or clear via `rollouts.lxcfsDir` on mixed clusters) | `rc` mounts LXCFS files via `hostPath` `File`; nodes without `/var/lib/lxcfs` fail with `FailedMount`. |
| **`spire-agent.sock` (`csi.spiffe.io`)** | `runc`, `gVisor` | `Kata CLH` | Host Unix domain sockets cannot cross `virtio-fs` into a Kata guest VM. |
| **`PodCertificateRequest` (`dataPlane.podCertificateSigner`)** | `Kata CLH`, `gVisor`, `runc` on `K8s >= 1.37` (or with `PodCertificateRequest` + `ClusterTrustBundle` feature gates) | Clusters without `PodCertificateRequest` / `ClusterTrustBundle` support | Kubelet projects short-lived X.509-SVID files directly into Pods with no host socket dependency. |
| **`WorkspaceWarmPool`** | Frequent fresh Workspace creates (`< 1s`), `Block` or `Filesystem` PVCs, `docker.enabled: true`, `rollouts` | Expecting faster wakes of already-created `WarmSuspended` Workspaces; `spec.dataPlane.enabled: true` (falls back to cold start); mismatched Kata `resources` | Warm pools accelerate **fresh creates** only; per-Workspace SPIFFE IDs cannot be pre-minted before claim, and Kata microVM `limits` cannot resize in place. |

---

## How to Compose a Helm Values File

Each atomic guide provides a self-contained YAML fragment under `managerConfig.config.*` (and top-level Helm keys such as `image`, `serviceAccount`, `extraEnv`, or `dataPlaneGateway`). Because Helm deep-merges multiple `-f` files left-to-right, you can compose a cluster configuration cleanly on top of the chart defaults (`charts/rc/values.yaml`):

```yaml
# my-cluster-values.yaml — composed from atomic fragments:
#   1. Runtimes: Kata CLH + lazy DinD + podLevelResources (no lxcfsDir)
#   2. Storage & Archival: TopoLVM Block PVCs + ext4-block S3 archive (24h delay)
#   3. Data Plane: SPIFFE mTLS via PodCertificateRequest
#   4. Registries: Private ECR mirror

image:
  repository: 123456789012.dkr.ecr.us-east-1.amazonaws.com/rc/controller
  tag: "<version>"

serviceAccount:
  annotations:
    eks.amazonaws.com/role-arn: arn:aws:iam::123456789012:role/rc-controller-manager

extraEnv:
  - name: RC_ARCHIVE_REPO_PASSWORD_SECRET
    valueFrom:
      secretKeyRef:
        name: rc-archive-secret
        key: repo-password-secret

managerConfig:
  config:
    runtime:
      runnerImage: 123456789012.dkr.ecr.us-east-1.amazonaws.com/rc/runner:<version>
      rcKubeImage: 123456789012.dkr.ecr.us-east-1.amazonaws.com/rc/rc-kube:<version>
      envToolsImage: 123456789012.dkr.ecr.us-east-1.amazonaws.com/rc/env-tools:<version>
      podLevelResources: true
    docker:
      runtimeClass: kata-clh-runtime-rs
      dindImage: 123456789012.dkr.ecr.us-east-1.amazonaws.com/rc/docker:28-dind
      storageClass: topolvm-thin
      storageVolumeMode: block
      defaultStorage: 20Gi
      lazy: true
    storageArchive:
      clusterName: my-cluster
      bucket: my-workspace-archives
      region: us-east-1
      accessRoleARN: arn:aws:iam::123456789012:role/rc-archive-access
      afterSuspended: 24h
      format: ext4-block
      blockArchiveImage: 123456789012.dkr.ecr.us-east-1.amazonaws.com/rc/block-archive:<version>
      holdImage: 123456789012.dkr.ecr.us-east-1.amazonaws.com/rc/pause:3.10
    dataPlane:
      gatewaySPIFFEID: spiffe://my-cluster.example.com/ns/rc-system/sa/rc-data-plane-gateway
      podCertificateSigner: spiffe.io/spire
    defaults:
      workspace:
        runtimeClassName: kata-clh-runtime-rs
        storage:
          storageClassName: topolvm-thin
          volumeMode: Block
        docker:
          enabled: true

dataPlaneGateway:
  spiffe:
    trustDomain: my-cluster.example.com
```

Deploy with the OCI Helm chart (by default `crds.enabled: true` and `crds.keep: true` manage CRDs safely on install/upgrade; see [Registries & Upgrades](features/registries-and-upgrades.md#helm-crd-lifecycle)):

```sh
helm upgrade --install rc oci://ghcr.io/nekomeowww/rc/charts/rc \
  --namespace rc-system --create-namespace \
  -f my-cluster-values.yaml
kubectl rollout status deployment/rc-controller-manager -n rc-system
```

> [!TIP]
> If you deploy with Kustomize instead of Helm, place the `managerConfig.config` contents into the `rc-manager-config` ConfigMap (`data["config.yaml"]`) with `apiVersion: config.rc.ayaka.io/v1alpha1`, and inject secrets directly onto `deployment/rc-controller-manager`. See [`config/manager/manager_config.example.yaml`](../../../config/manager/manager_config.example.yaml).

---

## Pre-Assembled OOTB Reference Bundles

The `charts/rc` Helm chart also ships three pre-assembled reference bundles built from these same atomic fragments. Use one directly or layer your own `-f my-overrides.yaml` on top:

| Reference bundle | Composed capabilities | Best for |
| --- | --- | --- |
| `charts/rc/examples/values-kind.yaml` | `runc`, `csi-hostpath-sc` (`Filesystem`), no S3 archive, lightweight controller limits | Local Kind development (`make setup-kind`), evaluating `rcctl` and `WorkspaceEnvironment` specs |
| `charts/rc/examples/values-baremetal-kata.yaml` | `Kata CLH` (`kata-clh-runtime-rs`), `topolvm-thin` raw `Block` (`virtio-blk`) PVCs, `docker.lazy: true`, `runtime.podLevelResources: true`, no `lxcfsDir` | Dedicated bare-metal / homelab servers with `/dev/kvm` and NVMe TopoLVM or iSCSI block CSI |
| `charts/rc/examples/values-eks-production.yaml` | Mixed `Kata CLH` + `gVisor` rollouts, `topolvm-thin` (`Block` for Kata, `Filesystem` for gVisor), S3 archive (`ext4-block` for Kata, `kopia` + `archiveRestoreMode: job` for gVisor), `PodCertificateRequest` SPIFFE mTLS, private ECR placeholders | Multi-tenant production cloud clusters (e.g. AWS EKS + Karpenter) |

---

## Composable Features (`features/`)

Atomic capability and tuning guides that map directly to `managerConfig.config.*` Helm fragments:

| Feature | What it covers | Guide |
| --- | --- | --- |
| **Runtimes & Isolation** | `runc` vs `gVisor` vs `Kata CLH`, lazy Docker-in-Docker, `podLevelResources`, `kata-deploy` tuning, Kata `limits.memory` node sizing, and `lxcfsDir` rules | [Runtimes & Isolation](features/runtimes.md) |
| **Storage & S3 Archival** | `Filesystem` vs `Block` (`virtio-blk`) PVCs, CSI prerequisites, TopoLVM placement invariants, `kopia` vs `ext4-block` S3 archiving, `gVisor` native `runc` restore Jobs, and secret injection | [Storage & S3 Archival](features/storage-and-archival.md) |
| **Data Plane & SPIFFE mTLS** | Enabling `e2b` / `opensandbox` SDK access, `rc-data-plane-gateway`, why `spire-agent.sock` fails on Kata, and configuring `PodCertificateRequest` + `ClusterTrustBundle` | [Sandbox Data Plane Gateway & SPIFFE mTLS](../operations/sandbox-gateway.md) |
| **Warm Pools** | Sub-second fresh creates with `WorkspaceWarmPool` (capabilities, constraints, and `defaults.rules` auto-claiming) | [Warm Pools](features/warm-pools.md) |
| **Progressive Rollouts** | Cohort and percentage rollouts with `rollouts.*`, CEL `when` rules, and canary/rollback workflow | [Progressive Rollouts](../operations/rollout.md) |
| **Registries & Upgrades** | `ImageVolume` prerequisites, private registry mirroring (all 9 images), `docker.registryMirror`, Helm CRD lifecycle (`crds.enabled` / `crds.keep`), and upgrade/rollback verification | [Registries & Upgrades](features/registries-and-upgrades.md) |
| **LXCFS (`runc`-only)** | Optional container-scoped `/proc` and `/sys` metrics (CPU, memory, uptime, load) for `runc` Linux Workspaces — omit on Kata/gVisor-only clusters | [LXCFS for Linux Workspaces](features/lxcfs.md) |

---

## Platform Targets (`targets/`)

OS and worker-node setup guides beyond standard Linux clusters:

| Target | What it covers | Guide |
| --- | --- | --- |
| **macOS cluster (`spec.os: darwin`)** | Run macOS Workspaces on `macOS-vz-kubelet` VM Pods | [macOS Workspaces](targets/for-macos-cluster.md) |
| **Windows 11 cluster (`spec.os: windows`)** | Run Windows Workspaces with ConPTY, Job Objects, and Windows runner images | [Windows Workspaces](targets/for-windows-11-cluster.md) |
| **Windows 11 worker node (experimental)** | Attach a Windows 11 worker node to a Kubernetes cluster | [Experimental Windows 11 Worker](targets/for-windows-11-worker.md) |

For GPU scheduling and custom Linux runner images, see [Operations & Custom Images](../operations/README.md#gpus).
