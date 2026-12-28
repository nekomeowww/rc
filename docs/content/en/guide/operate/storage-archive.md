# Storage Archives

When a <RcWorkspace /> suspends, its <KubernetesPod /> terminates while its home <KubernetesPVC /> stays bound—consuming storage and, on node-local volumes (such as TopoLVM on NVMe), pinning the PVC to one <KubernetesNode>node</KubernetesNode>. Optional <RcStorageArchive>storage archiving</RcStorageArchive> (<TechLinux /> only) copies the home volume to <TechS3 /> or a <KubernetesCSI /> <KubernetesVolumeSnapshot /> after a grace period, deletes the PVC so nodes can scale down, and restores the volume on the next start.

## Prerequisites {#prerequisites}

All checks below are read-only and assume the <TechHelm /> release `rc` in <KubernetesNamespace>namespace</KubernetesNamespace> `rc-system`. Verify the items for your target archive format.

<Prerequisites>
<Prerequisite title="rc is installed" command="kubectl -n rc-system get deploy rc-controller-manager" />
<Prerequisite title="A StorageClass for Workspace homes" command="kubectl get storageclass">

It meets the [StorageClass requirements](storage-volumes.md#storageclass-requirements).

</Prerequisite>
<Prerequisite title="S3 formats: a bucket you can reach" command="aws s3 ls s3://<bucket>/">

For `kopia` and `ext4-block`. An <TechS3 />-compatible bucket, and an IAM role or static credentials; for a store other than AWS S3, add `--endpoint-url`. See [Secrets and IAM](#secrets-and-iam).

</Prerequisite>
<Prerequisite title="S3 formats: the manager gets the archive secrets" command="kubectl -n rc-system get deploy rc-controller-manager -o yaml | grep RC_ARCHIVE_">

`RC_ARCHIVE_REPO_PASSWORD_SECRET` comes from a <KubernetesSecret /> through `extraEnv` or `extraEnvFrom`. `kopia` needs it; `ext4-block` works without it.

</Prerequisite>
<Prerequisite title="volume-snapshot: the snapshot CRDs and a VolumeSnapshotClass" command="kubectl get crd volumesnapshots.snapshot.storage.k8s.io volumesnapshotcontents.snapshot.storage.k8s.io volumesnapshotclasses.snapshot.storage.k8s.io
kubectl get volumesnapshotclass">

The <KubernetesCSI /> snapshot controller must also run, and the class must match your CSI driver.

</Prerequisite>
</Prerequisites>

## How archiving works {#how-archiving-works}

### The lifecycle {#the-lifecycle}

```mermaid
flowchart TD
  A["Active<br/>Pod running, home PVC bound"] -- "suspend:<br/>idle timeout, maxRunDuration,<br/>or rcctl workspace stop" --> W["WarmSuspended<br/>Pod gone, PVC kept"]
  W -- "start before afterSuspended" --> A
  W -- "afterSuspended passed" --> R["Archiving<br/>push Job or VolumeSnapshot"]
  R -- "start during archiving:<br/>archive cancelled" --> A
  R -- "archive verified" --> D["Archived<br/>home PVC deleted"]
  D -- "start" --> S["Restoring<br/>PVC rebuilt from the archive"]
  S --> A
```

`status.storageArchive.state` tracks the phase (`Active`, `WarmSuspended`, `Archiving`, `Archived`, `Restoring`); `snapshotID` records the latest verified archive and `lastError` holds the latest failure.

1. **Suspend:** Triggered by `spec.idleTimeout`, `spec.maxRunDuration`, or `rcctl workspace stop`. The <KubernetesPod /> stops while the home <KubernetesPVC /> remains bound.
2. **Warm suspend:** For <TechS3 /> formats, rc schedules a lightweight hold Pod (`storageArchive.holdImage`, default `registry.k8s.io/pause`) on the PVC's <KubernetesNode>node</KubernetesNode> with `karpenter.sh/do-not-disrupt: "true"` so autoscalers do not evict the node before archival. Waking during this window reuses the bound PVC immediately. `volume-snapshot` skips the hold Pod because it targets network-attached volumes.
3. **Archive:** After `afterSuspended` (default `1h`), rc snapshots the home volume:
   - `kopia`: a <KubernetesJob /> pushes an incremental Kopia snapshot to S3.
   - `ext4-block`: a Job streams zstd-compressed allocated ext4 blocks from the raw device to S3.
   - `volume-snapshot`: rc creates a <KubernetesCSI /> `VolumeSnapshot` of the home PVC.
4. **Release:** Once the verified archive is recorded in status, rc deletes the home PVC (using a UID precondition so a replacement PVC is never deleted), the ephemeral <TechDocker /> PVC, the hold Pod, and archive Jobs. The node is then free to scale down.
5. **Restore:** On the next start, rc rebuilds the home PVC before starting the Workspace Pod ([Restore](#restore)).

Starting a Workspace at any stage cancels the hold Pod or in-flight archive Job first, preventing runs against a partial archive.

Sources: [`internal/objects/workspaces/workspace/archive.go`](../../../../../internal/objects/workspaces/workspace/archive.go), [`internal/objects/workspaces/archive/`](../../../../../internal/objects/workspaces/archive/).

### What is archived {#what-is-archived}

| Volume | Archived? | Behavior on archive |
| --- | --- | --- |
| Home volume (`/home/agent`) | Yes | Copied to archive, then PVC deleted. |
| Ephemeral Docker volume (`<workspace>-docker-ephemeral`) | No | Deleted; cached images and containers are dropped. |
| Persistent Docker volume (`spec.docker.volume`) | No | Kept unchanged. |
| <RcWorktree /> mounts, <RcPrefixEnvironment /> copies | No | Kept unchanged. |

- **`kopia` cache exclusions:** Skips directories containing `CACHEDIR.TAG`, plus `.cache`, `.npm/_cacache`, `.pnpm-store`, `.cargo/registry/cache`, and `__pycache__` ([`kopia_push.sh`](../../../../../internal/objects/workspaces/archive/scripts/kopia_push.sh)).
- **Full-volume formats:** `ext4-block` and `volume-snapshot` archive the entire volume without exclusions.

### The archive formats {#the-archive-formats}

| | `kopia` | `ext4-block` | `volume-snapshot` |
| --- | --- | --- | --- |
| Stores | File-level incremental snapshots | zstd-compressed allocated ext4 blocks | CSI `VolumeSnapshot` objects (e.g., EBS snapshots) |
| Backend | S3 | S3 | CSI driver's snapshot store |
| Home volume mode | `Filesystem` or `Block` | `Block` only (`Filesystem` falls back to `kopia`) | Either (restore preserves source mode) |
| Archive mechanism | Job runs `kopia snapshot create` | Job runs `e2fsck`, then `partclone.ext4` piped to `zstd` and `aws s3 cp` | CSI driver snapshot |
| Restore mechanism | `restore-home` init container (`restoreMode: pod`) or Job (`restoreMode: job`) | Always a Job | New PVC with snapshot `dataSource` (no Jobs) |
| Restore time scales with | Files and bytes | Allocated blocks | Driver behavior (some lazy-load) |
| Encryption | Kopia per-Workspace password derived from `RC_ARCHIVE_REPO_PASSWORD_SECRET` | None in rc—enforce bucket encryption (SSE-S3 or KMS) | Storage backend encryption |
| Retention per Workspace | Latest 5 snapshots | Latest 5 objects | `keepLatest` (default `2`, range `1`–`10`) |
| Best for | `runc` and <TechGvisor /> with `Filesystem` homes | <TechKata>Kata</TechKata> with `Block` homes and small-file trees | Cloud network block storage with native snapshots |

Sources: [`kopia_push.sh`](../../../../../internal/objects/workspaces/archive/scripts/kopia_push.sh), [`block_push.sh`](../../../../../internal/objects/workspaces/archive/scripts/block_push.sh), [`config.go`](../../../../../internal/objects/workspaces/archive/config.go).

### Restore {#restore}

Restore behavior follows the format recorded in `status.storageArchive.snapshotID`:

| Snapshot | Restore path |
| --- | --- |
| `volume-snapshot` | Creates the home PVC with the <KubernetesVolumeSnapshot /> as `dataSource`. Uses `restoreStorageClassName` when set; on `ProvisioningFailed`, retries with `fallbackStorageClassName` if configured. |
| `kopia`, `restoreMode: pod` | Adds a `restore-home` init container to the Workspace Pod to populate the new PVC before the runtime starts. |
| `kopia`, `restoreMode: job` | Runs a native `runc` Job to populate the new PVC, then starts the Workspace Pod. |
| `ext4-block` | Runs a Job to stream blocks onto a new `Block` PVC. Cannot restore onto a `Filesystem` PVC. |

S3 restores use short-lived credentials stored in a per-Workspace <KubernetesSecret />, refreshed while the restore runs and deleted once the Workspace reaches `Ready`. Failed restores retry with backoff (`RestoreFailed`).

### Retention and cleanup {#retention-and-cleanup}

- **Pruning:** Each verified archive becomes current and prunes older entries down to the retention count in [The archive formats](#the-archive-formats).
- **Workspace deletion:** Deletes archive Pods and Jobs, VolumeSnapshots, temporary credential Secrets, and (when archiving is enabled) the Workspace's S3 prefix.
- **S3 prefix:** Defaults to `<clusterName>/<namespace>/<workspace>`; override per Workspace with `spec.storage.archive.prefix`.

## Turn archiving on {#turn-archiving-on}

Archiving requires both manager configuration (`storageArchive` in `rc-manager-config`) and per-<RcWorkspace /> opt-in.

::: warning Each Workspace must opt in
Configuring `storageArchive` alone archives nothing. A Workspace archives only when `spec.storage.archive.enabled: true` is set ([`archive.Enabled`](../../../../../internal/objects/workspaces/archive/config.go)), including for `volume-snapshot`. `rcctl workspace create` has no archive flag—set it in the manifest or via `kubectl patch`.
:::

### 1. Configure the manager {#_1-configure-the-manager}

S3 with `kopia` (default format):

```yaml
# Helm values. Never put secrets inside managerConfig.config.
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
    storageArchive:
      clusterName: my-cluster
      bucket: my-workspace-archives
      region: us-east-1
      accessRoleARN: arn:aws:iam::123456789012:role/rc-archive-access
      afterSuspended: 24h
      format: kopia
      restoreMode: pod
```

CSI <KubernetesVolumeSnapshot>VolumeSnapshots</KubernetesVolumeSnapshot>:

```yaml
managerConfig:
  config:
    storageArchive:
      afterSuspended: 1h
      format: volume-snapshot
      volumeSnapshot:
        snapshotClassName: ebs-snapshots   # empty uses the cluster default class
        keepLatest: 2
        # restoreStorageClassName: gp3-restore
        # fallbackStorageClassName: gp3
```

Full schema: [`storageArchive` reference](../../reference/manager-config.md#storagearchive).

### 2. Opt in a Workspace {#_2-opt-in-a-workspace}

```yaml
apiVersion: workspaces.rc.ayaka.io/v1alpha1
kind: Workspace
metadata:
  name: dev
  namespace: development
spec:
  idleTimeout: 2h
  storage:
    size: 50Gi
    archive:
      enabled: true
      afterSuspended: 30m        # optional, overrides the manager default
```

Or patch an existing Workspace:

```sh
kubectl -n development patch workspace dev --type merge \
  -p '{"spec":{"storage":{"archive":{"enabled":true}}}}'
```

Per-Workspace overrides under `spec.storage.archive`:

| Field | Meaning |
| --- | --- |
| `enabled` | Enables archiving for this Workspace. |
| `afterSuspended` | Grace period before archival; `0s` archives immediately on suspend. |
| `prefix` | S3 key prefix (default `<clusterName>/<namespace>/<workspace>`). |
| `s3.bucket`, `s3.region` | Alternate bucket or region. Setting `s3` also keeps the Workspace on <TechS3 /> when the cluster default is `volume-snapshot`. |
| `volumeSnapshot` | Selects CSI VolumeSnapshots for this Workspace (`snapshotClassName`, `keepLatest`, `restoreStorageClassName`, `fallbackStorageClassName`). |
| `image`, `imagePullPolicy`, `imagePullSecrets` | Kopia image overrides for archive/restore containers. |
| `env`, `resources`, `restoreParallel` | Kopia container tuning (`restoreParallel` range: `1`–`64`). |

### 3. Route the format and restore mode per runtime {#_3-route-the-format-and-restore-mode-per-runtime}

On mixed-runtime clusters, route formats and restore modes through [rollouts](../../configuration/rollouts.md). The snippet below uses `ext4-block` for <TechKata>Kata</TechKata> `Block` homes and runs <TechGvisor /> Kopia restores in native `runc` <KubernetesJob>Jobs</KubernetesJob>:

```yaml
managerConfig:
  config:
    rollouts:
      homeVolumeMode:
        default: Filesystem
        rules:
          - name: block-kata
            matchRuntimeClasses: ["kata-*"]
            value: Block
      archiveFormat:
        default: kopia
        rules:
          - name: block-kata
            matchRuntimeClasses: ["kata-*"]
            value: ext4-block
      archiveRestoreMode:
        default: pod
        rules:
          - name: gvisor-runc-restore
            matchRuntimeClasses: ["gvisor"]
            value: job
```

`rollouts.archiveAfterSuspended`, `rollouts.archiveRestoreParallel`, and `rollouts.archiveKopiaImage` route the remaining archive settings the same way.

<details>
<summary>Tuning values for large Kopia restores</summary>

Add these fields to `storageArchive` in step 1. The rollouts above already route Kata to `ext4-block` and gVisor restores to a Job.

```yaml
managerConfig:
  config:
    storageArchive:
      sessionDuration: 1h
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
```

</details>

### Why these settings {#why-these-settings}

| Setting | Rationale |
| --- | --- |
| `gvisor` → `archiveRestoreMode: job` | `restoreMode: pod` runs Kopia as an init container inside the gVisor <KubernetesPod />, routing every small-file syscall through Sentry. `job` runs the restore in a native `runc` Job before the gVisor Pod starts. |
| `restoreParallel: 16` | Increases concurrent S3 fetches on high-bandwidth <KubernetesNode>nodes</KubernetesNode> (default `8`). |
| `contentCacheMB: 64`, `metadataCacheMB: 256`, `tmpfsSize: 1Gi`, `kopia.resources.limits.memory: 2Gi` | Caps cache and tmpfs usage so large restores do not OOM or exhaust node tmpfs. |
| `afterSuspended: 24h` | Keeps daytime suspends on local NVMe for fast wakes, then archives overnight so Karpenter or another autoscaler can reclaim nodes. |

## Secrets and IAM {#secrets-and-iam}

::: danger Never put secrets in rc-manager-config
Inject `RC_ARCHIVE_REPO_PASSWORD_SECRET` and any static <TechS3 /> credentials from a <Kubernetes /> <KubernetesSecret /> using <TechHelm /> `extraEnv` or `extraEnvFrom`.
:::

1. **`RC_ARCHIVE_REPO_PASSWORD_SECRET`:** High-entropy master secret stored in a Secret (for example `rc-archive-secret` in `rc-system`). rc derives each <RcWorkspace>Workspace's</RcWorkspace> Kopia repository password from it. Required for `kopia`; unused by `ext4-block`.
2. **IAM role** (`serviceAccount.annotations` and `storageArchive.accessRoleARN`):
   - **Scoped STS sessions:** The controller's IAM role (IRSA or EKS Pod Identity) must be permitted to call `sts:AssumeRole` on `storageArchive.accessRoleARN`. rc attaches an inline session policy restricting each archive or restore <KubernetesJob /> to its own Workspace S3 prefix.
   - **Prefix deletion:** The controller also requires `s3:ListBucket` and `s3:DeleteObject` to clean up prefixes on Workspace deletion.
   - **Non-AWS S3 stores** (MinIO, R2, Ceph RGW): Set `storageArchive.endpoint` and inject `RC_ARCHIVE_STATIC_ACCESS_KEY_ID` and `RC_ARCHIVE_STATIC_SECRET_ACCESS_KEY`. Restrict `disableTLS: true` to local development.
3. **S3 bucket hardening:** Enable server-side encryption (SSE-S3 or KMS) and block public access. `ext4-block` objects are not encrypted by rc.

## Verify {#verify}

```sh
# Suspend, then watch the state move through WarmSuspended, Archiving, Archived
rcctl -n development workspace stop dev
kubectl -n development get workspace dev -w \
  -o custom-columns=NAME:.metadata.name,ARCHIVE:.status.storageArchive.state,SNAPSHOT:.status.storageArchive.snapshotID

# While archiving: the hold Pod and the push Job
kubectl -n development get pods,jobs -l workspaces.rc.ayaka.io/workspace=dev

# After Archived: the home PVC is gone
kubectl -n development get pvc

# Start again and watch Restoring, then Active
rcctl -n development workspace start dev
```

Set `afterSuspended: 0s` on a test <RcWorkspace /> to skip the grace window.

## Restore CSI snapshot archives safely {#restore-csi-snapshot-archives-safely}

Operational safeguards for the `volume-snapshot` format:

- **Upgrade order:** Apply the updated <RcWorkspace /> <KubernetesCRD /> and manager RBAC before rolling out a new controller.
- **Volume mode compatibility:** Before changing the <KubernetesRuntimeClass /> of an archived Workspace, check `status.storageArchive.sourceVolumeMode`. Restores preserve the original mode even when cluster defaults change; if the target runtime conflicts with it, pick a compatible runtime or migrate the data to a new snapshot before waking.
- **Binding verification:** For older archives, the controller reads the bound `VolumeSnapshotContent` using cluster-scoped `get` permission to verify snapshot identity. If verification fails, inspect the snapshot controller and `VolumeSnapshotContent` before retrying.

Coverage: [`suspend_archive_test.go`](../../../../../internal/controllers/workspaces/workspace/suspend_archive_test.go) (`TestVolumeSnapshotArchive`), [`volumesnapshots_test.go`](../../../../../internal/models/volumesnapshots/volumesnapshots_test.go).

## Run TopoLVM safely {#run-topolvm-safely}

TopoLVM <KubernetesPVC>PVCs</KubernetesPVC> (`topolvm-thin`) are node-local and stay bound to a single <KubernetesNode>node</KubernetesNode>.

- **Match tolerations:** For tainted dedicated device node pools, add matching `deviceTolerations` to the `topolvm-node` DaemonSet so TopoLVM runs on every device node before <RcWorkspacePod>Workspace Pods</RcWorkspacePod> schedule.

::: warning Archive before you change placement
Never change `nodeSelector`, `tolerations`, or `runtimeClassName` while a Workspace is `WarmSuspended` with an unarchived local PVC—the runtime Pod and archive helper <KubernetesJob>Jobs</KubernetesJob> will wait on each other indefinitely. Wait until `status.storageArchive.state` reaches `Archived` before moving the Workspace to another node pool.
:::

With a network-attached `Block` <KubernetesStorageClass /> (such as `democratic-csi` iSCSI, OpenEBS, or Ceph RBD with CSI cloning), PVCs are not pinned to a node and Workspaces can reschedule on wake without archiving. Point `defaults.workspace.storage.storageClassName` and `docker.storageClass` to that class if you want archiving to remain optional.

## Troubleshooting {#troubleshooting}

| Symptom | Likely cause | Fix |
| --- | --- | --- |
| Suspended <RcWorkspace /> stays in `WarmSuspended` | `afterSuspended` has not elapsed, or `spec.storage.archive.enabled: true` is missing. | Check Workspace spec and `status.suspendedAt`. |
| `status.storageArchive` is absent | Archiving is disabled on the Workspace, or the Workspace is not <TechLinux />. | Set `spec.storage.archive.enabled: true`. |
| `lastError` set and push <KubernetesJob /> failed | Invalid bucket, region, IAM policy, or missing `RC_ARCHIVE_REPO_PASSWORD_SECRET`. | Inspect Job logs (`kubectl logs job/...`); rc retries with backoff. |
| Start stalls in `Restoring` | Restore Job or `restore-home` init container is slow or failing. | Inspect container logs; on <TechGvisor />, switch to `archiveRestoreMode: job`. |
| `cannot restore ext4-block archive snapshot onto a Filesystem home PVC` | Archive format or home volume mode changed after archival. | Restore with a `Block` home on a runtime that supports `Block`. |
| `volume-snapshot` restore <KubernetesPVC /> stays `Pending` | <KubernetesStorageClass /> cannot provision from the snapshot. | Set `fallbackStorageClassName`, or verify <KubernetesCSI>CSI driver</KubernetesCSI> snapshot support. |

Alerting rules live in [Observability](observability.md); run [`rcctl doctor`](doctor.md) for a cluster-wide audit.

## Next steps {#next-steps}

- [Storage volumes](storage-volumes.md): `Filesystem` vs `Block` and <KubernetesStorageClass /> requirements.
- [Warm pools](warm-pools.md): pre-warm <KubernetesPVC>PVCs</KubernetesPVC> and <KubernetesPod>Pods</KubernetesPod> for sub-second creates.
- [`storageArchive` reference](../../reference/manager-config.md#storagearchive): complete field reference.
