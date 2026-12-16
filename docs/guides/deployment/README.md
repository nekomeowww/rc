# Deployment Guide

You compose `rc` from independent capabilities instead of one fixed cluster template. Answer the five questions below to select the features you need, then combine the matching Helm values or start from a pre-assembled preset.

> [!NOTE]
> Linux deployments (`v0.52.2+`) require **Kubernetes `>= 1.35`** and **`containerd >= 2.1`** for `ImageVolume`. See the [Support Matrix](support-matrix.md) and [Registries & Upgrades](features/registries-and-upgrades.md#imagevolume-prerequisites-v0522).

## Choose Your Building Blocks

```mermaid
flowchart TD
  Start["New rc deployment"] --> Q1{"Untrusted code or DinD?"}
  Q1 -->|"Trusted dev / Kind"| Runc["runc + Filesystem PVC"]
  Q1 -->|"Untrusted, no Docker"| GVisor["gVisor + Filesystem PVC + kopia"]
  Q1 -->|"Untrusted + Docker / buildx"| Kata["Kata CLH + Block PVC + ext4-block + docker.lazy"]
  Runc -->|"CSI / PCR"| Q2{"Need E2B / OpenSandbox / SSH?"}
  GVisor -->|"CSI / PCR"| Q2
  Kata -->|"PCR only (K8s >= 1.37)"| Q2
  Q2 -->|"Yes"| DP["Enable Data Plane + SPIFFE mTLS"]
  Q2 -->|"No"| RCCTL["Connect via rcctl"]
```

### 1. Will Workspaces run untrusted code or Docker-in-Docker?

- **Trusted development repositories (local Kind or single-user cluster)**
  Start with default `runc` and `charts/rc/examples/values-kind.yaml`.
- **Untrusted AI agents, no Docker needed**
  Use **`gVisor`** with `Filesystem` PVCs for syscall isolation and `~2-3s` warm resumes. See [Runtimes & Isolation](features/runtimes.md).
- **Untrusted AI agents that require Docker or `buildx`**
  Use **`Kata CLH`** (`kata-clh-runtime-rs`) with raw **`Block`** PVCs (`virtio-blk`) and `docker.lazy: true`. See [Runtimes & Isolation](features/runtimes.md) and `charts/rc/examples/values-baremetal-kata.yaml`.
- **Both lightweight sandboxes and Docker sandboxes**
  Run **`gVisor`** and **`Kata CLH`** side by side, and route storage and archival per runtime with [Progressive Rollouts](../operations/rollout.md) (`charts/rc/examples/values-eks-production.yaml`).

> [!TIP]
> Skip `runtime.lxcfsDir` unless you run `runc` nodes with host LXCFS installed; see [LXCFS (`runc`-only)](features/lxcfs.md).

### 2. Do you want idle Workspaces to scale to zero into S3?

- **No (keep PVCs on cluster storage)**
  Leave `storageArchive` unset. Idle Workspaces still suspend compute (Pods terminate) while keeping their PVC bound.
- **Yes, with `Filesystem` PVCs (`runc` or `gVisor`)**
  Enable **`kopia`** S3 archival (with `archiveRestoreMode: job` on `gVisor`); see [Storage & S3 Archival](features/storage-and-archival.md).
- **Yes, with raw `Block` PVCs (`Kata CLH`)**
  Enable **`ext4-block`** (`partclone.ext4` and `zstd`) for fast block-level S3 snapshots and restores. See [Storage & S3 Archival](features/storage-and-archival.md).

### 3. How will developers and agents connect to Workspaces?

- **Only through `rcctl` (Kubernetes API)**
  Skip the gateway and go to [Connect with `rcctl`](../connect/rcctl.md).
- **Through E2B, OpenSandbox SDKs, or SSH**
  Deploy **`rc-data-plane-gateway`** (`dataPlaneGateway.enabled: true`) with SPIFFE mTLS. See [Sandbox Gateway & SPIFFE mTLS](../operations/sandbox-gateway.md):
  - `runc` and `gVisor` nodes support both `spiffe.mode: csi` and `spiffe.mode: podCertificate`.
  - **`Kata CLH`** requires **`PodCertificateRequest`** (`spiffe.mode: podCertificate`, Kubernetes `>= 1.37` or feature gates) because `virtio-fs` cannot forward host Unix sockets into a VM.

### 4. Do you need sub-second (`< 1s`) fresh Workspace creation?

- **Starts of 2-12s are fast enough**
  Skip warm pools. See [Performance & Tuning](../operations/performance.md) for reference baselines.
- **Yes (frequent fresh sandboxes in a shared namespace)**
  Add a **`WorkspaceWarmPool`** (supports `Filesystem` and `Block` PVCs, fresh creates only; Data Plane Workspaces fall back to cold creation). See [Warm Pools](features/warm-pools.md).

### 5. Are you in a private registry or adding macOS / Windows nodes?

- **Private or air-gapped registry (such as ECR or Harbor)**
  Mirror all 9 release images (including `rc-kube` and `block-archive`) and optionally set `docker.registryMirror` for DinD builds. See [Registries & Upgrades](features/registries-and-upgrades.md).
- **macOS or Windows Workspaces**
  Attach dedicated platform nodes using the target guides:
  - [macOS Workspaces](targets/for-macos-cluster.md) (`spec.os: darwin`)
  - [Windows Workspaces](targets/for-windows-11-cluster.md) (`spec.os: windows`) and [Windows 11 Worker Setup](targets/for-windows-11-worker.md)

## Pre-Assembled Helm Presets

Helm deep-merges `-f` files left to right. Start from the closest preset and layer your cluster overrides on top:

- **Local Kind**: `charts/rc/examples/values-kind.yaml`
- **Bare-metal / Homelab Kata + Block CSI**: `charts/rc/examples/values-baremetal-kata.yaml`
- **Bare-metal Full Stack (single-release umbrella: NFD + Kata + SPIRE + PCR + optional CSI)**: `charts/rc/examples/values-baremetal-full-stack.yaml`
- **Multi-tenant Cloud (EKS + Kata/gVisor + S3 + PCR)**: `charts/rc/examples/values-eks-production.yaml`

```sh
# Clone the repo or download the preset file you want, then install from GHCR OCI:
helm upgrade --install rc oci://ghcr.io/nekomeowww/rc/charts/rc \
  --namespace rc-system --create-namespace \
  -f charts/rc/examples/values-baremetal-kata.yaml \
  -f my-overrides.yaml
kubectl rollout status deployment/rc-controller-manager -n rc-system
```

If you deploy with Kustomize, see [Installation](../installation.md) and the [`rc-manager-config` Reference](../operations/manager-config.md).
