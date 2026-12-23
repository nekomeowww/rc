# Storage & S3 Archival

`rc` uses PersistentVolumeClaims for Workspace home directories, Repository mirrors, Worktree clones, and ephemeral Docker-in-Docker storage. For clusters running node-local NVMe storage (such as TopoLVM), optional S3 archival lets suspended Workspaces release their local PVCs and restore them automatically on wake.

## CSI Prerequisites

Every `StorageClass` used with `rc` must satisfy:

- **`volumeBindingMode: Immediate`**: Workspace home storage must bind before the runtime Pod is created; a `WaitForFirstConsumer` class fails with `StorageReady=False` (`WaitForFirstConsumerUnsupported`).
- **CSI volume cloning** (`dataSource` / `dataSourceRef` of kind `PersistentVolumeClaim`): Required for `Repository` -> `Worktree` checkouts and `WorkspaceEnvironment` -> `Workspace` clones.
- **`volumeMode: Block` (optional, recommended for Kata)**: Enables direct `virtio-blk` attachment and `ext4-block` S3 archiving (e.g. TopoLVM `topolvm-thin`, OpenEBS LVM, democratic-csi iSCSI).

> [!NOTE]
> Local Kind's default `standard` (`local-path`) StorageClass does not support PVC cloning and uses `WaitForFirstConsumer`. Run `make setup-kind` to install `csi-driver-host-path` and create `csi-hostpath-sc` for local dev.

## `Filesystem` vs `Block` (`virtio-blk`) PVCs

- **`Block` (`volumeMode: Block`, Kata CLH `kata-*`)**: Attaches a direct `virtio-blk` device with native `ext4` inside the guest (no `virtio-fs` metadata overhead). Pairs with `ext4-block` (`partclone.ext4` + `zstd`) S3 archival, whose restore time scales with `O(allocated blocks)` independent of inode count (fast for `node_modules`, Cargo, `.git`).
- **`Filesystem` (`volumeMode: Filesystem`, `gvisor` / `runc` / Kind)**: Standard mounted filesystem. Pairs with `kopia` file-level incremental S3 snapshots, whose restore time scales with `O(files + bytes)`.

### CSI snapshot restore modes

Upgrade the Workspace CRD and manager RBAC before rolling out the controller.
For CSI archives, check `status.storageArchive.sourceVolumeMode` before changing
the runtime class. A restore preserves the original mode even when the default
has changed. If the requested mode or runtime conflicts, choose a compatible
runtime or migrate the data to a new snapshot before waking the Workspace.

For older archives the controller reads the bound `VolumeSnapshotContent`
with cluster-scoped `get` permission and checks the snapshot identity. If the
binding or mode cannot be verified, check the snapshot controller and its
content record before retrying. See the [controller regression tests](../../../../internal/controllers/workspaces/workspace/volumesnapshot_archive_test.go)
and [binding checks](../../../../internal/models/volumesnapshots/volumesnapshots_test.go).

### TopoLVM Operational Invariants

- **Align TopoLVM DaemonSet tolerations with tainted device NodePools**: If your cluster taints dedicated device NodePools (for example `devices-kvm` or `devices-gvisor`), add matching `deviceTolerations` to the `topolvm-node` DaemonSet so TopoLVM schedules on every device node before Workspace Pods arrive.

> [!WARNING]
> **Archive before changing placement on TopoLVM.**
> Node-local `topolvm-thin` PVCs are pinned to a specific node. Changing a Workspace's `nodeSelector`, `tolerations`, or `runtimeClassName` while it is `WarmSuspended` with an unarchived local PVC deadlocks both the runtime Pod and inherited archive helper Jobs. Always wait for the Workspace to archive to S3 (or trigger archival) before moving it to a different NodePool.

> [!NOTE]
> **Network-attached Block CSI (`democratic-csi` iSCSI / OpenEBS / Ceph RBD)**: If you use an iSCSI or network-attached raw `Block` StorageClass (such as `democratic-csi` with `volumeBindingMode: Immediate` and CSI cloning), PVCs are not pinned to a single node. Workspaces can move across KVM nodes on wake without archiving first, and S3 archival becomes optional. Set `defaults.workspace.storage.storageClassName` and `docker.storageClass` to your Block StorageClass name instead of `topolvm-thin`.

## S3 Archival (`storageArchive`)

```mermaid
flowchart LR
  Susp["WarmSuspended"] --> Wait["afterSuspended"]
  Wait --> Arch["Archive to S3"]
  Arch --> Del["Delete local PVC"]
  Del --> Wake["Wake"]
  Wake -->|"Kata (Block)"| Ext4["Restore via ext4-block"]
  Wake -->|"gVisor / runc"| Kopia["Restore via kopia (job / pod)"]
```

When `storageArchive` is configured, `rc` waits `afterSuspended` (for example `24h`) after a Workspace suspends, archives its home PVC to S3, deletes the local PVC so the node can scale down, and restores the PVC automatically on the next wake.

### Minimal Diff: Adding Kata `ext4-block` + gVisor `job` Restore

```diff
 rollouts:
   homeVolumeMode:
     default: Filesystem
+    rules:
+      - name: block-kata
+        matchRuntimeClasses: ["kata-*"]
+        value: Block
+  archiveFormat:
+    default: kopia
+    rules:
+      - name: block-kata
+        matchRuntimeClasses: ["kata-*"]
+        value: ext4-block
+  archiveRestoreMode:
+    default: pod
+    rules:
+      - name: gvisor-runc-restore
+        matchRuntimeClasses: ["gvisor"]
+        value: job
```

<details>
<summary>Full S3 archival Helm values (mixed ext4-block + kopia)</summary>

```yaml
# Top-level Helm values (never store secrets inside managerConfig.config)
serviceAccount:
  annotations:
    eks.amazonaws.com/role-arn: arn:aws:iam::123456789012:role/rc-controller-manager

# Inject the Kopia HMAC master secret from a Kubernetes Secret.
# Alternatively use `extraEnvFrom: [{ secretRef: { name: rc-archive-secret } }]`.
extraEnv:
  - name: RC_ARCHIVE_REPO_PASSWORD_SECRET
    valueFrom:
      secretKeyRef:
        name: rc-archive-secret
        key: repo-password-secret

managerConfig:
  config:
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
      blockArchiveImage: ghcr.io/nekomeowww/rc/block-archive:<version>
      holdImage: registry.k8s.io/pause:3.10
      kopia:
        image: kopia/kopia:0.22.3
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
    rollouts:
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
```

</details>

### Why These Settings Matter

- **`gvisor` -> `archiveRestoreMode: job`**: Running Kopia restore as an initContainer inside a gVisor Pod (`restoreMode: pod`) incurs heavy Sentry syscall interception overhead on tens of thousands of small files. Routing `matchRuntimeClasses: ["gvisor"]` to `archiveRestoreMode: job` runs the restore in a standalone native `runc` `batch/v1` Job before the gVisor runtime Pod starts.
- **`restoreParallel: 16`**: Increases parallel S3 object fetches during Kopia restores on high-bandwidth nodes (default is `8`).
- **Bounded Kopia caches and tmpfs**: Setting `contentCacheMB: 64`, `metadataCacheMB: 256`, `tmpfsSize: 1Gi`, and `kopia.resources.limits.memory: 2Gi` prevents large restores from OOM-killing or exhausting node tmpfs.
- **`afterSuspended: 24h`**: Keeps recently suspended Workspaces warm on local NVMe for fast re-wake during a workday while archiving idle Workspaces overnight so Karpenter/autoscalers can reclaim nodes.

### Secret & IAM Requirements

> [!IMPORTANT]
> Secrets are never placed in `rc-manager-config`. Inject `RC_ARCHIVE_REPO_PASSWORD_SECRET` (and any static S3 credentials for non-AWS stores) via Kubernetes `Secret` references in Helm `extraEnv` or `extraEnvFrom`.

1. **`RC_ARCHIVE_REPO_PASSWORD_SECRET`**: High-entropy HMAC master secret used to derive per-Workspace Kopia repository passwords. Store it in a Kubernetes `Secret` (for example `rc-archive-secret` in `rc-system`) and inject via Helm `extraEnv` (`valueFrom.secretKeyRef`) or `extraEnvFrom` (`secretRef`).
2. **IAM role (`serviceAccount.annotations` + `storageArchive.accessRoleARN`)**:
   - The controller's IAM role (IRSA / EKS Pod Identity) must be allowed to call `sts:AssumeRole` on `storageArchive.accessRoleARN` with inline session policies scoped to each Workspace's S3 prefix, plus `s3:ListBucket` / `s3:DeleteObject` for prefix cleanup when a Workspace is deleted.
   - For non-AWS S3-compatible stores (MinIO, R2, Ceph RGW), set `storageArchive.endpoint` (and `disableTLS: true` for local dev only) and provide static credentials via `RC_ARCHIVE_STATIC_ACCESS_KEY_ID` / `RC_ARCHIVE_STATIC_SECRET_ACCESS_KEY` in `extraEnv` / `extraEnvFrom`.
3. **S3 bucket (`my-workspace-archives`)**: Enable server-side encryption (SSE-S3 or KMS) and block public access.

**Next**: Configure [Sandbox Data Plane Gateway & SPIFFE mTLS](../../operations/sandbox-gateway.md) or [Warm Pools](warm-pools.md).
