# Cluster Deployment Recipes

End-to-end, out-of-the-box (OOTB) deployment playbooks for three standard `rc` environments:

1. [Recipe 1: Local Kind Cluster](#recipe-1-local-kind-cluster) — zero-to-ready in 5 minutes with CSI hostpath cloning.
2. [Recipe 2: Bare-Metal / Homelab (`kubeadm` + iSCSI/TopoLVM + Kata CLH)](#recipe-2-bare-metal--homelab-kubeadm--iscsitopolvm--kata-clh) — KVM microVMs, raw `Block` (`virtio-blk`) PVCs, lazy Docker, and sub-second `WorkspaceWarmPool`.
3. [Recipe 3: Managed Cloud / AWS EKS (Karpenter + Kata CLH + gVisor + TopoLVM + S3 Archive + PodCertificateRequest)](#recipe-3-managed-cloud--aws-eks-karpenter--kata-clh--gvisor--topolvm--s3-archive--podcertificaterequest) — multi-runtime production cluster with S3 archiving, private ECR mirroring, and SPIFFE mTLS.

All recipes assume Kubernetes `>= 1.35` and `containerd >= 2.1` for `ImageVolume` (`v0.52.2+`). See [Installation](installation.md#prerequisites--compatibility-matrix) for the full compatibility matrix.

---

## Recipe 1: Local Kind Cluster

Best for local development, evaluating `rcctl`, and testing `WorkspaceEnvironment` specs.

### 1. Create the Kind cluster with CSI hostpath cloning

The default Kind `standard` (`local-path`) StorageClass does not support PVC cloning and uses `WaitForFirstConsumer`. Use `make setup-kind` to bootstrap a Kind cluster with `csi-driver-host-path` and the `csi-hostpath-sc` StorageClass (`volumeBindingMode: Immediate` + cloning enabled):

```sh
git clone https://github.com/nekomeowww/rc.git
cd rc
make setup-kind KIND_CLUSTER=rc-dev
kubectl config use-context kind-rc-dev
```

Verify the StorageClass is ready:

```sh
kubectl get storageclass csi-hostpath-sc
```

### 2. Install `rc` with the Kind OOTB preset

Apply CRDs and install the Helm chart using `charts/rc/examples/values-kind.yaml`:

```sh
kubectl apply --server-side -f config/crd/bases/
helm upgrade --install rc charts/rc \
  --namespace rc-system --create-namespace \
  -f charts/rc/examples/values-kind.yaml
kubectl rollout status deployment/rc-controller-manager -n rc-system
```

(If you prefer Kustomize without Helm, run `kubectl apply --server-side -f https://github.com/nekomeowww/rc/releases/download/v0.52.2/install.yaml`.)

### 3. Smoke test with `rcctl`

```sh
kubectl create namespace development --dry-run=client -o yaml | kubectl apply -f -

# 1. Create a smoke Workspace
rcctl -n development workspace create smoke \
  --image ghcr.io/nekomeowww/rc/runner:0.52.2 \
  --storage-class csi-hostpath-sc

# 2. Run a supervised command and verify ImageVolume-injected rc-kube
rcctl -n development exec smoke -- sh -c 'uname -a && /opt/rc/bin/rc-kube --version'

# 3. Mirror a Git repository and branch a CSI-cloned Worktree
rcctl -n development repo clone https://github.com/nekomeowww/rc.git \
  --name rc --storage-class csi-hostpath-sc
rcctl -n development worktree add --repo rc --name rc-dev --branch feat/smoke
rcctl -n development workspace mount worktree rc-dev --workspace smoke --path rc

# 4. Inspect cluster health
rcctl -n development doctor

# 5. Clean up
rcctl -n development workspace delete smoke
rcctl -n development worktree delete rc-dev
rcctl -n development repo delete rc
```

---

## Recipe 2: Bare-Metal / Homelab (`kubeadm` + iSCSI/TopoLVM + Kata CLH)

Best for dedicated bare-metal Linux servers with `/dev/kvm`, fast NVMe storage (TopoLVM or iSCSI/LVM CSI with `volumeMode: Block`), and Kata Containers using Cloud Hypervisor (`kata-clh-runtime-rs`).

### 1. Prerequisites

- Linux worker nodes with hardware virtualization (`/dev/kvm`) and `containerd >= 2.1`.
- Kubernetes `>= 1.35` (or `>= 1.37` / `PodCertificateRequest` + `ClusterTrustBundle` feature gates if enabling Data Plane SPIFFE mTLS inside Kata microVMs).
- A CSI `StorageClass` supporting **`volumeBindingMode: Immediate`**, **CSI volume cloning**, and **`volumeMode: Block`** (for example `topolvm-thin` or an iSCSI block class).

### 2. Tune `kata-deploy` for Cloud Hypervisor (`kata-clh-runtime-rs`)

When installing or upgrading `kata-deploy` via Helm, apply a Cloud Hypervisor configuration drop-in tuned for `rc` Workspaces:

```toml
# /opt/kata/share/defaults/kata-containers/config.d/99-rc-tuning.toml
# (applied via kata-deploy Helm values under shims.clh.config or drop-in config)
[hypervisor.clh]
# Return freed guest pages back to the host via virtio-mem / ballooning.
reclaim_guest_freed_memory = true
# Avoid reserving an extra idle vCPU per microVM; rely on Pod CPU limits.
overhead_vcpus = 0
# Bypass host page cache for raw Block (virtio-blk) PVCs to prevent double caching.
block_device_cache_direct = true
# Tune virtio-fs cache and thread pool for shared mounts (ImageVolume, ConfigMaps, Secrets).
virtio_fs_extra_args = ["--thread-pool-size=4", "--inode-file-handles=mandatory"]
```

Ensure the `kata-clh-runtime-rs` `RuntimeClass` exists in the cluster:

```sh
kubectl get runtimeclass kata-clh-runtime-rs
```

### 3. Configure `rc-manager-config` (OOTB preset)

The bare-metal Kata preset sets raw `Block` (`virtio-blk`) for both Home and Docker PVCs, enables lazy Docker-in-Docker startup (`docker.lazy: true`), enables Kubernetes pod-level resource accounting (`runtime.podLevelResources: true`), and omits `lxcfsDir` (Kata microVMs already present guest-scoped `/proc` and `/sys`):

```yaml
apiVersion: v1
kind: ConfigMap
metadata:
  name: rc-manager-config
  namespace: rc-system
data:
  config.yaml: |
    apiVersion: config.rc.ayaka.io/v1alpha1
    runtime:
      runnerImage: ghcr.io/nekomeowww/rc/runner:0.52.2
      rcKubeImage: ghcr.io/nekomeowww/rc/rc-kube:0.52.2
      envToolsImage: ghcr.io/nekomeowww/rc/env-tools:0.52.2
      podLevelResources: true
      # Intentionally omitted: Kata microVMs do not use host LXCFS.
    lifecycle:
      workspaceStartTimeout: 1h
      temporaryWorkspaceStartTimeout: 15m
      temporaryWorkspaceCleanupDelay: 5m
    docker:
      runtimeClass: kata-clh-runtime-rs
      dindImage: docker:28-dind
      storageClass: topolvm-thin
      storageVolumeMode: block
      defaultStorage: 20Gi
      lazy: true
      # Optional: local pull-through registry mirror to accelerate DinD pulls.
      # registryMirror: http://registry-mirror.rc-system.svc.cluster.local:5000
    defaults:
      workspace:
        runtimeClassName: kata-clh-runtime-rs
        storage:
          storageClassName: topolvm-thin
          volumeMode: Block
        docker:
          enabled: true
```

Deploy with Helm using the bare-metal preset:

```sh
kubectl apply --server-side -f config/crd/bases/
helm upgrade --install rc charts/rc \
  --namespace rc-system --create-namespace \
  -f charts/rc/examples/values-baremetal-kata.yaml
kubectl rollout status deployment/rc-controller-manager -n rc-system
```

### 4. Optional: sub-second fresh creates with `WorkspaceWarmPool`

To adopt pre-booted Kata microVMs and pre-formatted `Block` PVCs in `< 1s`, create a `WorkspaceWarmPool` in each target namespace:

```yaml
apiVersion: workspaces.rc.ayaka.io/v1alpha1
kind: WorkspaceWarmPool
metadata:
  name: default-kata
  namespace: development
spec:
  replicas: 2
  image: ghcr.io/nekomeowww/rc/runner:0.52.2
  runtimeClassName: kata-clh-runtime-rs
  storage:
    storageClassName: topolvm-thin
    volumeMode: Block
    size: 20Gi
  resources:
    requests:
      cpu: "1"
      memory: 2Gi
    limits:
      cpu: "4"
      memory: 8Gi
  docker:
    enabled: true
```

To make new Workspaces in `development` claim from this pool automatically when `spec.warmPoolRef` is omitted, add `warmPoolRef` under `defaults.workspace` (or a `defaults.rules` entry matching `matchNamespaces: ["development"]`):

```yaml
defaults:
  rules:
    - name: dev-warm-pool
      matchNamespaces: ["development"]
      workspace:
        warmPoolRef:
          name: default-kata
```

> [!NOTE]
> See [WorkspaceWarmPool limitations](operations.md#workspacewarmpool-capabilities--limitations) in the Operations guide for exact Kata resource matching, namespace scope, and `dataPlane` behavior.

### 5. Note on Kata + Data Plane (SPIFFE mTLS)

If you enable `spec.dataPlane.enabled: true` on Kata Workspaces, **do not** rely on the host `csi.spiffe.io` socket mount: Unix domain sockets (`spire-agent.sock`) cannot be connected across `virtio-fs` into a Kata guest. Instead:

1. Run Kubernetes `>= 1.37` (or enable `PodCertificateRequest` and `ClusterTrustBundle` feature gates) with a SPIRE `PodCertificateRequest` signer.
2. Set `dataPlane.podCertificateSigner: spiffe.io/spire` in `rc-manager-config`.

### 6. Verify

```sh
kubectl create namespace development --dry-run=client -o yaml | kubectl apply -f -

rcctl -n development workspace create kata-smoke
rcctl -n development exec kata-smoke -- sh -c 'df -h /home && lsblk && docker info --format "{{.ServerVersion}}"'
rcctl -n development workspace delete kata-smoke
```

---

## Recipe 3: Managed Cloud / AWS EKS (Karpenter + Kata CLH + gVisor + TopoLVM + S3 Archive + PodCertificateRequest)

Best for multi-tenant production clusters on AWS EKS running mixed isolation tiers (**Kata CLH** on bare-metal/KVM nodes for full Docker/kernel workloads and **gVisor** on standard EC2 instances for lightweight sandboxes), backed by **Karpenter**, **TopoLVM** NVMe instance-store volumes, **S3 cold archiving** (`ext4-block` + Kopia), and **SPIFFE mTLS** via `PodCertificateRequest`.

### 1. Node sizing & TopoLVM invariants

Before deploying `rc`, verify these two infrastructure invariants:

1. **Size Kata KVM nodes for `limits.memory`, not `requests.memory`**: Under `kata-clh-runtime-rs`, Cloud Hypervisor allocates guest VM RAM up to the Pod's total memory `limits` (including the `docker:28-dind` sidecar). Never schedule Kata Workspaces onto instance families whose allocatable RAM is smaller than the largest Workspace class's total `limits.memory`, keep `reclaim_guest_freed_memory = true` enabled in `kata-deploy`, and account for concurrent active memory before raising memory overcommit.
2. **Align TopoLVM DaemonSet tolerations with tainted device NodePools**: If your Karpenter `NodePool`s taint dedicated nodes (for example `devices-kvm` or `devices-gvisor`), add matching tolerations to the TopoLVM node DaemonSet (`deviceTolerations`) so `topolvm-node` runs on every device node before Pods schedule.

### 2. Configure Helm overrides (`my-cluster-overrides.yaml`)

Layer a cluster-specific Helm values file (`my-cluster-overrides.yaml`) on top of `charts/rc/examples/values-eks-production.yaml`. Together they:

- Route `kata-*` Workspaces to raw `Block` PVCs (`virtio-blk`) and fast `ext4-block` (`partclone.ext4` + `zstd`) S3 archiving.
- Route `gvisor` Workspaces to `archiveRestoreMode: job`, running Kopia restores in a native `runc` Job instead of inside the gVisor Pod (avoiding gVisor syscall/FUSE overhead on large restores).
- Bound Kopia cache and tmpfs usage (`contentCacheMB: 64`, `metadataCacheMB: 256`, `tmpfsSize: 1Gi`) and raise `restoreParallel: 16`.
- Use `dataPlane.podCertificateSigner: spiffe.io/spire` and `spiffe://my-cluster.example.com/ns/rc-system/sa/rc-data-plane-gateway` so both Kata and gVisor Pods receive SPIFFE X.509-SVIDs natively.
- Omit `lxcfsDir` because no `runc` Workspace nodes exist (avoiding `FailedMount` on Kata/gVisor nodes).

```yaml
# my-cluster-overrides.yaml (passed to `helm upgrade --install -f ...`)
image:
  repository: 123456789012.dkr.ecr.us-east-1.amazonaws.com/rc/controller
  tag: "0.52.2"

serviceAccount:
  annotations:
    eks.amazonaws.com/role-arn: arn:aws:iam::123456789012:role/rc-controller-manager

# Inject secret archive credentials from a Kubernetes Secret (never in managerConfig.config).
# Alternatively, use `extraEnvFrom: [{ secretRef: { name: rc-archive-secret } }]`.
extraEnv:
  - name: RC_ARCHIVE_REPO_PASSWORD_SECRET
    valueFrom:
      secretKeyRef:
        name: rc-archive-secret
        key: repo-password-secret

managerConfig:
  config:
    runtime:
      runnerImage: 123456789012.dkr.ecr.us-east-1.amazonaws.com/rc/runner:0.52.2
      rcKubeImage: 123456789012.dkr.ecr.us-east-1.amazonaws.com/rc/rc-kube:0.52.2
      envToolsImage: 123456789012.dkr.ecr.us-east-1.amazonaws.com/rc/env-tools:0.52.2
      podLevelResources: true
      # Omit lxcfsDir on Kata/gVisor-only clusters to prevent FailedMount.
    lifecycle:
      workspaceStartTimeout: 1h
      temporaryWorkspaceStartTimeout: 15m
      temporaryWorkspaceCleanupDelay: 5m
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
      sessionDuration: 1h
      format: kopia
      restoreMode: pod
      restoreParallel: 16
      blockArchiveImage: 123456789012.dkr.ecr.us-east-1.amazonaws.com/rc/block-archive:0.52.2
      holdImage: 123456789012.dkr.ecr.us-east-1.amazonaws.com/rc/pause:3.10
      kopia:
        image: 123456789012.dkr.ecr.us-east-1.amazonaws.com/rc/kopia:0.22.3
        contentCacheMB: 64
        metadataCacheMB: 256
        tmpfsSize: 1Gi
        resources:
          requests:
            cpu: 250m
            memory: 512Mi
          limits:
            cpu: "2"
            memory: 2Gi
    dataPlane:
      gatewaySPIFFEID: spiffe://my-cluster.example.com/ns/rc-system/sa/rc-data-plane-gateway
      podCertificateSigner: spiffe.io/spire
    defaults:
      workspace:
        storage:
          storageClassName: topolvm-thin
          volumeMode: Filesystem
    rollouts:
      homeVolumeMode:
        default: Filesystem
        rules:
          - name: kata-virtio-blk
            matchRuntimeClasses: ["kata-*"]
            value: Block
      dockerStorageVolumeMode:
        default: filesystem
        rules:
          - name: kata-docker-block
            matchRuntimeClasses: ["kata-*"]
            value: block
      archiveFormat:
        default: kopia
        rules:
          - name: kata-ext4-block
            matchRuntimeClasses: ["kata-*"]
            value: ext4-block
      archiveRestoreMode:
        default: pod
        rules:
          - name: gvisor-native-runc-restore
            matchRuntimeClasses: ["gvisor"]
            value: job
      features:
        dockerLazy:
          default: true

dataPlaneGateway:
  spiffe:
    trustDomain: my-cluster.example.com
```

> [!NOTE]
> The `charts/rc` Helm chart renders `managerConfig.config` into the `rc-manager-config` `ConfigMap` (`data["config.yaml"]`) with `apiVersion: config.rc.ayaka.io/v1alpha1` automatically. If you deploy with Kustomize instead of Helm, place the block under `managerConfig.config` into `rc-manager-config` (see [`config/manager/manager_config.example.yaml`](../../config/manager/manager_config.example.yaml)) and add `RC_ARCHIVE_REPO_PASSWORD_SECRET` to the `rc-controller-manager` Deployment directly.

### 3. Secret credentials & IAM setup

Secrets are never placed in `rc-manager-config`. Provide them via a Kubernetes Secret injected into `rc-controller-manager` and EKS Pod Identity / IRSA:

- **`RC_ARCHIVE_REPO_PASSWORD_SECRET`**: High-entropy HMAC master secret used to derive per-Workspace Kopia repository passwords. Store in a Kubernetes `Secret` (for example `rc-archive-secret` in `rc-system`) and inject via `extraEnv` (`valueFrom.secretKeyRef`) or `extraEnvFrom` (`secretRef`) in `my-cluster-overrides.yaml`.
- **IAM role for `rc-controller-manager`**: Permitted to call `sts:AssumeRole` on `storageArchive.accessRoleARN` (`arn:aws:iam::123456789012:role/rc-archive-access`) with inline session policies scoped to each Workspace's S3 prefix, plus `s3:ListBucket` / `s3:DeleteObject` for prefix cleanup on Workspace deletion.
- **S3 bucket `my-workspace-archives`**: Enable server-side encryption (SSE-S3 or KMS) and block public access.

### 4. Deploy with Helm

```sh
kubectl apply --server-side -f config/crd/bases/
helm upgrade --install rc charts/rc \
  --namespace rc-system --create-namespace \
  -f charts/rc/examples/values-eks-production.yaml \
  -f my-cluster-overrides.yaml
kubectl rollout status deployment/rc-controller-manager -n rc-system
```

### 5. Private ECR image mirroring checklist

Mirror all **9** images into your private ECR registry (`123456789012.dkr.ecr.us-east-1.amazonaws.com`) so Karpenter nodes never hit public registry rate limits during scale-out:

| # | Upstream image | Role | Manager config field |
| --- | --- | --- | --- |
| 1 | `ghcr.io/nekomeowww/rc/controller:0.52.2` | Controller manager + Data Plane Gateway | Helm `image.repository` / Deployment image |
| 2 | `ghcr.io/nekomeowww/rc/rc-kube:0.52.2` | Injected `rc-kube` + `tini` (`ImageVolume`) | `runtime.rcKubeImage` |
| 3 | `ghcr.io/nekomeowww/rc/env-tools:0.52.2` | `WorkspaceEnvironment` build tools (`ImageVolume`) | `runtime.envToolsImage` |
| 4 | `ghcr.io/nekomeowww/rc/block-archive:0.52.2` | `ext4-block` (`partclone.ext4` + `zstd`) archiver | `storageArchive.blockArchiveImage` |
| 5 | `ghcr.io/nekomeowww/rc/runner:0.52.2` | Default Linux Workspace runner | `runtime.runnerImage` |
| 6 | `ghcr.io/nekomeowww/rc/runner-wayland:0.52.2` | Headless Wayland GUI + Computer Use runner (optional) | `Workspace.spec.image` |
| 7 | `docker.io/library/docker:28-dind` | Docker-in-Docker sidecar | `docker.dindImage` |
| 8 | `docker.io/kopia/kopia:0.22.3` | Kopia file-level archive/restore Jobs | `storageArchive.kopia.image` |
| 9 | `registry.k8s.io/pause:3.10` | Holds node-local PVC during archive Jobs | `storageArchive.holdImage` |

### 6. Verify both runtimes and S3 archiving

```sh
kubectl create namespace smoke-test --dry-run=client -o yaml | kubectl apply -f -

# 1. Verify Kata CLH Workspace (Block PVC + ext4-block rollout + lazy Docker)
kubectl apply -f - <<'EOF'
apiVersion: workspaces.rc.ayaka.io/v1alpha1
kind: Workspace
metadata:
  name: smoke-kata
  namespace: smoke-test
spec:
  runtimeClassName: kata-clh-runtime-rs
  docker:
    enabled: true
  dataPlane:
    enabled: true
EOF
kubectl -n smoke-test wait workspace/smoke-kata --for=condition=Ready --timeout=5m
rcctl -n smoke-test exec smoke-kata -- sh -c 'uname -r && lsblk && docker info --format "{{.ServerVersion}}"'

# 2. Verify gVisor Workspace (Filesystem PVC + native runc restore rollout)
kubectl apply -f - <<'EOF'
apiVersion: workspaces.rc.ayaka.io/v1alpha1
kind: Workspace
metadata:
  name: smoke-gvisor
  namespace: smoke-test
spec:
  runtimeClassName: gvisor
  dataPlane:
    enabled: true
EOF
kubectl -n smoke-test wait workspace/smoke-gvisor --for=condition=Ready --timeout=5m
rcctl -n smoke-test exec smoke-gvisor -- sh -c 'uname -a && /opt/rc/bin/rc-kube --version'

# 3. Clean up
kubectl -n smoke-test delete workspace smoke-kata smoke-gvisor
```
