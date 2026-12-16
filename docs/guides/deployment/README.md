# Deployment Guide

`rc` is designed to be composed from a few independent capabilities rather than one rigid cluster template. Walk through the five questions below to decide what you need, then combine the matching Helm values (or start from one of the pre-assembled presets).

> [!NOTE]
> Linux deployments (`v0.52.2+`) require **Kubernetes `>= 1.35`** and **`containerd >= 2.1`** (for `ImageVolume`). See the full [Support Matrix](support-matrix.md) for OS, runtime, storage, and version compatibility.

---

## Choose Your Building Blocks

```mermaid
flowchart TD
  Start["New rc deployment"] --> Q1{"Untrusted code or DinD?"}
  Q1 -->|"Trusted dev / Kind"| Runc["runc + Filesystem PVC"]
  Q1 -->|"Untrusted, no Docker"| GVisor["gVisor + Filesystem PVC + kopia (job restore)"]
  Q1 -->|"Untrusted + Docker / buildx"| Kata["Kata CLH + Block PVC + ext4-block + docker.lazy"]
  Kata --> Q2{"Need E2B / OpenSandbox / SSH?"}
  Q2 -->|"Yes"| PCR["Enable Data Plane + PodCertificateRequest (K8s >= 1.37)"]
  Q2 -->|"No"| RCCTL["Connect via rcctl"]
```

### 1. Will Workspaces run untrusted code or Docker-in-Docker?

- **Just my own dev repos (local Kind or single-user cluster)**
  Start with default `runc` and `charts/rc/examples/values-kind.yaml`.
- **Untrusted AI agents, no Docker needed**
  Use **`gVisor`** paired with `Filesystem` PVCs — fast ~2–3s warm wakes and syscall isolation. See [Runtimes & Isolation](features/runtimes.md).
- **Untrusted AI agents that need Docker / `buildx`**
  Use **`Kata CLH`** (`kata-clh-runtime-rs`) paired with raw **`Block`** PVCs (`virtio-blk`) and `docker.lazy: true`. See [Runtimes & Isolation](features/runtimes.md) and `charts/rc/examples/values-baremetal-kata.yaml`.
- **Both lightweight sandboxes and heavy Docker sandboxes**
  Run **`gVisor` + `Kata CLH`** side by side and route storage/archival per runtime with [Progressive Rollouts](../operations/rollout.md) (`charts/rc/examples/values-eks-production.yaml`).

> [!TIP]
> Skip `runtime.lxcfsDir` unless you run `runc` nodes with host LXCFS installed — Kata and gVisor already isolate `/proc` and `/sys`, and mounting missing host LXCFS paths causes `FailedMount`. See [LXCFS (`runc`-only)](features/lxcfs.md).

---

### 2. Do you want idle Workspaces to scale to zero into S3?

- **No — keep PVCs on cluster storage**
  Leave `storageArchive` unset. Idle Workspaces still suspend compute (Pods terminate) while retaining their PVC.
- **Yes, with `Filesystem` PVCs (`runc` / `gVisor`)**
  Enable **`kopia`** S3 archival with `afterSuspended: 24h`, bounded cache/tmpfs, and **`archiveRestoreMode: job`** for `gVisor` (so restores run in native `runc` instead of inside Sentry). See [Storage & S3 Archival](features/storage-and-archival.md).
- **Yes, with raw `Block` PVCs (`Kata CLH`)**
  Enable **`ext4-block`** (`partclone.ext4` + `zstd`) for fast block-level S3 snapshots and restores. See [Storage & S3 Archival](features/storage-and-archival.md).

---

### 3. How will developers and agents connect to Workspaces?

- **Only via `rcctl` (Kubernetes API)**
  No gateway needed. Jump straight to [Connect with `rcctl`](../connect/rcctl.md).
- **Via E2B, OpenSandbox SDKs, or SSH**
  Deploy **`rc-data-plane-gateway`** (`dataPlaneGateway.enabled: true`) with SPIFFE mTLS. See [Sandbox Gateway & SPIFFE mTLS](../operations/sandbox-gateway.md):
  - On `runc` / `gVisor` nodes: host `spire-agent.sock` (`spiffe.mode: csi`) works.
  - On **`Kata CLH`** nodes: `virtio-fs` cannot forward host Unix sockets into a VM — you **must** use **`PodCertificateRequest`** (`spiffe.mode: podCertificate`, requires Kubernetes `>= 1.37` or feature gates).

---

### 4. Do you need sub-second (`< 1s`) fresh Workspace creation?

- **2–12s starts are fast enough**
  Skip warm pools. See [Performance & Benchmarks](../operations/performance.md) for reference timings.
- **Yes — frequent fresh sandboxes in a shared namespace**
  Add a **`WorkspaceWarmPool`** (supports both `Filesystem` and `Block` PVCs). Note that warm pools accelerate *fresh creates* only (not wakes of existing `WarmSuspended` Workspaces) and currently fall back to cold start when `spec.dataPlane.enabled: true`. See [Warm Pools](features/warm-pools.md).

---

### 5. Are you in a private registry or adding macOS / Windows nodes?

- **Private / air-gapped registry (ECR, Harbor, etc.)**
  Mirror all 9 release images (including `rc-kube` and `block-archive`) and optionally set `docker.registryMirror` for DinD builds. See [Registries & Upgrades](features/registries-and-upgrades.md).
- **macOS or Windows Workspaces**
  Attach dedicated platform nodes using the target guides:
  - [macOS Workspaces](targets/for-macos-cluster.md) (`spec.os: darwin`)
  - [Windows Workspaces](targets/for-windows-11-cluster.md) (`spec.os: windows`) & [Windows 11 Worker Setup](targets/for-windows-11-worker.md)

---

## Pre-Assembled OOTB Helm Presets

Helm deep-merges `-f` files left to right, so you can start from the closest preset and layer only your cluster-specific overrides:

- **Local Kind**: `charts/rc/examples/values-kind.yaml`
- **Bare-metal / Homelab Kata + Block CSI**: `charts/rc/examples/values-baremetal-kata.yaml`
- **Multi-tenant Cloud (EKS + Kata/gVisor + S3 + PCR)**: `charts/rc/examples/values-eks-production.yaml`

```sh
# Clone the repo or download the preset file you want, then install from GHCR OCI:
helm upgrade --install rc oci://ghcr.io/nekomeowww/rc/charts/rc \
  --namespace rc-system --create-namespace \
  -f charts/rc/examples/values-baremetal-kata.yaml \
  -f my-overrides.yaml
kubectl rollout status deployment/rc-controller-manager -n rc-system
```

For Kustomize deployments, see [Installation](../installation.md) and the [`rc-manager-config` Reference](../operations/manager-config.md).
