# Storage Archives

This page explains how rc archives the home volume of a suspended <RcWorkspace />,
how it restores it on the next start, and how to set it up.

When a Workspace suspends, its <KubernetesPod /> stops but its home <KubernetesPVC /> stays bound. That
costs storage, and with node-local storage (such as TopoLVM on NVMe) it also
keeps the PVC tied to one <KubernetesNode>node</KubernetesNode>. A storage archive goes one step further: after
a grace period, rc copies the home volume to <TechS3 /> or to a <KubernetesCSI /> <KubernetesVolumeSnapshot />,
deletes the PVC, and restores it when the Workspace starts again.

Archiving is optional, and it is <TechLinux /> only.

## Prerequisites {#prerequisites}

The commands are read-only. They assume the <TechHelm /> release `rc` in the
namespace `rc-system`. Check the items for the format you plan to use.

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

## How archiving works

### The lifecycle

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

`status.storageArchive.state` on the <RcWorkspace /> shows the state:
`Active`, `WarmSuspended`, `Archiving`, `Archived`, or `Restoring`.
`status.storageArchive.snapshotID` names the latest verified archive, and
`lastError` holds the latest failure.

Step by step:

1. **Suspend.** The Workspace suspends for any reason: `spec.idleTimeout`,
   `spec.maxRunDuration`, or `rcctl workspace stop`. Its <KubernetesPod /> is deleted. The
   home <KubernetesPVC /> stays.
2. **Warm suspend.** For the <TechS3 /> formats, rc first starts a tiny hold Pod
   (image `storageArchive.holdImage`, `registry.k8s.io/pause` by default) on
   the <KubernetesNode>node</KubernetesNode> of the home PVC, with the annotation
   `karpenter.sh/do-not-disrupt: "true"`. It keeps an autoscaler from removing
   the node while the PVC is still there. A wake during this window is fast:
   the PVC is still bound. The `volume-snapshot` format needs no hold Pod,
   because it is meant for network-attached volumes.
3. **Archive.** When `afterSuspended` has passed (default `1h`), rc archives
   the home volume:
   - `kopia`: a <KubernetesJob /> takes an incremental Kopia snapshot to S3.
   - `ext4-block`: a Job streams the allocated ext4 blocks of the raw device
     to S3, compressed with zstd.
   - `volume-snapshot`: rc creates a <KubernetesCSI /> `VolumeSnapshot` of the home PVC.
4. **Release.** After rc records the archive in status, it deletes the home
   PVC (with a UID precondition, so it never deletes a replacement), the
   ephemeral <TechDocker /> PVC, the hold Pod, and the archive Jobs. The node can
   now scale down.
5. **Restore.** On the next start, rc rebuilds the home PVC before the
   Workspace Pod runs. See [Restore](#restore).

A start at any point cancels a hold Pod or a running archive Job first, so the
Workspace never runs against a half-written archive.

Sources: [`internal/objects/workspaces/workspace/archive.go`](../../../../../internal/objects/workspaces/workspace/archive.go),
[`internal/objects/workspaces/archive/`](../../../../../internal/objects/workspaces/archive/).

### What is archived

| Volume | Archived? | What happens on archive |
| --- | --- | --- |
| Home volume (`/home/agent`) | Yes | Copied to the archive, then the PVC is deleted. |
| Ephemeral Docker volume (`<workspace>-docker-ephemeral`) | No | Deleted. Images and containers in it are lost. |
| Persistent Docker volume (`spec.docker.volume`) | No | Kept as it is. |
| <RcWorktree /> mounts, <RcPrefixEnvironment /> copies | No | Kept as they are. |

The `kopia` format skips caches that can be rebuilt: directories with a
`CACHEDIR.TAG`, and `.cache`, `.npm/_cacache`, `.pnpm-store`,
`.cargo/registry/cache`, and `__pycache__`
([`kopia_push.sh`](../../../../../internal/objects/workspaces/archive/scripts/kopia_push.sh)).
`ext4-block` and `volume-snapshot` copy the whole volume.

### The archive formats

| | `kopia` | `ext4-block` | `volume-snapshot` |
| --- | --- | --- | --- |
| Stores | File-level incremental snapshots | Allocated ext4 blocks, compressed with zstd | CSI `VolumeSnapshot` objects (for example EBS snapshots) |
| Where | S3 | S3 | Your CSI driver's snapshot storage |
| Home volume mode | `Filesystem` or `Block` | `Block` only. A `Filesystem` home falls back to `kopia`. | Either. The restore keeps the source mode. |
| Archive work | A Job runs `kopia snapshot create` | A Job runs `e2fsck`, then `partclone.ext4` piped to `zstd` and `aws s3 cp` | The CSI driver takes the snapshot |
| Restore | `restore-home` init container (`restoreMode: pod`) or a Job (`restoreMode: job`) | Always a Job | A new PVC with the snapshot as `dataSource`. No Jobs. |
| Restore time grows with | Files and bytes | Allocated blocks | Depends on the driver (some load lazily) |
| Encryption | Kopia encrypts with a per-Workspace password derived from `RC_ARCHIVE_REPO_PASSWORD_SECRET` | None in rc. Use bucket encryption (SSE-S3 or KMS). | Your storage backend's |
| Kept per Workspace | Latest 5 snapshots | Latest 5 objects | `keepLatest` (default `2`, `1` to `10`) |
| Best for | `runc` and <TechGvisor /> with `Filesystem` homes | <TechKata>Kata</TechKata> with `Block` homes; many small files | Clouds with network block storage and snapshots |

Sources: [`kopia_push.sh`](../../../../../internal/objects/workspaces/archive/scripts/kopia_push.sh),
[`block_push.sh`](../../../../../internal/objects/workspaces/archive/scripts/block_push.sh),
[`config.go`](../../../../../internal/objects/workspaces/archive/config.go).

### Restore

What happens on start depends on the format of the snapshot in
`status.storageArchive.snapshotID`:

| Snapshot | Restore |
| --- | --- |
| `volume-snapshot` | rc creates the home PVC with the <KubernetesVolumeSnapshot /> as its `dataSource`. With `restoreStorageClassName`, the restored PVC uses that <KubernetesStorageClass />. If provisioning fails (`ProvisioningFailed`) and `fallbackStorageClassName` is set, rc retries with that class. |
| `kopia`, `restoreMode: pod` | The Workspace Pod gets a `restore-home` init container that restores the snapshot into the new PVC before the runtime starts. |
| `kopia`, `restoreMode: job` | A separate `runc` Job restores into the new PVC first. Then the Workspace Pod starts. |
| `ext4-block` | A Job writes the blocks back onto the new `Block` PVC. An `ext4-block` snapshot cannot be restored onto a `Filesystem` PVC. |

The S3 restores use short-lived credentials in a per-Workspace <KubernetesSecret />, which
rc refreshes while the restore runs and deletes when the Workspace is Ready.
A failed restore is retried with backoff (reason `RestoreFailed`).

### Retention and cleanup

- Each archive replaces the previous one as current. Older archives are
  pruned to the count in the "Kept per Workspace" row of
  [The archive formats](#the-archive-formats).
- Deleting a Workspace deletes its archive Pods and Jobs, its VolumeSnapshots,
  its credential Secrets, and, when archiving is on, its whole S3 prefix.
- The S3 prefix of a Workspace is `<clusterName>/<namespace>/<workspace>` by
  default. `spec.storage.archive.prefix` overrides it.

## Turn archiving on

Archiving needs two things: the manager knows where to archive
(`storageArchive` in `rc-manager-config`), and the <RcWorkspace /> opts in.

::: warning Each Workspace must opt in
The `storageArchive` section alone archives nothing. A Workspace is archived
only when it sets `spec.storage.archive.enabled: true`
([`archive.Enabled`](../../../../../internal/objects/workspaces/archive/config.go)).
`rcctl workspace create` has no flag for it, so set it in the manifest or with
`kubectl patch`. A Workspace whose format resolves to `volume-snapshot` also
needs `enabled: true`.
:::

### 1. Configure the manager

S3 with `kopia` (the default format):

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

CSI <KubernetesVolumeSnapshot>VolumeSnapshots</KubernetesVolumeSnapshot> instead:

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

Every field is in the
[`storageArchive` reference](../../reference/manager-config.md#storagearchive).

### 2. Opt in a Workspace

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

Or for an existing Workspace:

```sh
kubectl -n development patch workspace dev --type merge \
  -p '{"spec":{"storage":{"archive":{"enabled":true}}}}'
```

Per-Workspace overrides under `spec.storage.archive`:

| Field | Meaning |
| --- | --- |
| `enabled` | Turns archiving on for this Workspace. |
| `afterSuspended` | Grace period before archiving. `0s` archives right after the suspend. |
| `prefix` | S3 key prefix. Default `<clusterName>/<namespace>/<workspace>`. |
| `s3.bucket`, `s3.region` | Another bucket or region. Setting `s3` also keeps this Workspace on <TechS3 /> when the cluster format is `volume-snapshot`. |
| `volumeSnapshot` | Use CSI VolumeSnapshots for this Workspace, with optional `snapshotClassName`, `keepLatest`, `restoreStorageClassName`, and `fallbackStorageClassName`. |
| `image`, `imagePullPolicy`, `imagePullSecrets` | The Kopia image for this Workspace's archive and restore containers. |
| `env`, `resources`, `restoreParallel` | Tuning for the Kopia containers. `restoreParallel` is `1` to `64`. |

### 3. Route the format and restore mode per runtime

In a cluster that mixes runtimes, choose the format by runtime with
[rollouts](../../configuration/rollouts.md). This example uses `ext4-block`
for <TechKata>Kata</TechKata> `Block` homes and runs <TechGvisor /> Kopia restores in a native <KubernetesJob />:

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

`rollouts.archiveAfterSuspended`, `rollouts.archiveRestoreParallel`, and
`rollouts.archiveKopiaImage` route the other archive settings the same way.

<details>
<summary>Tuning values for large Kopia restores</summary>

Add these fields to the `storageArchive` section of step 1. The rollouts in
the example above already route Kata to `ext4-block` and gVisor restores to a
Job.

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

| Setting | Reason |
| --- | --- |
| `gvisor` to `archiveRestoreMode: job` | With `restoreMode: pod`, the Kopia restore runs as an init container inside the gVisor <KubernetesPod />, and the gVisor Sentry intercepts the syscalls for every small file. `job` runs the restore in a separate native `runc` Job before the gVisor Pod starts. |
| `restoreParallel: 16` | More parallel S3 object fetches during Kopia restores on high-bandwidth <KubernetesNode>nodes</KubernetesNode>. The default is `8`. |
| `contentCacheMB: 64`, `metadataCacheMB: 256`, `tmpfsSize: 1Gi`, `kopia.resources.limits.memory: 2Gi` | Bounded caches and tmpfs stop large restores from running out of memory or filling node tmpfs. |
| `afterSuspended: 24h` | Recently suspended Workspaces stay on local NVMe for a fast wake during the workday. Idle Workspaces archive overnight, so Karpenter or another autoscaler can remove nodes. |

## Secrets and IAM {#secrets-and-iam}

::: danger Never put secrets in rc-manager-config
Inject `RC_ARCHIVE_REPO_PASSWORD_SECRET` and any static <TechS3 /> credentials from a
Kubernetes <KubernetesSecret /> with the <TechHelm /> values `extraEnv` or `extraEnvFrom`.
:::

1. **`RC_ARCHIVE_REPO_PASSWORD_SECRET`**: a high-entropy master secret. rc
   derives each <RcWorkspace>Workspace's</RcWorkspace> Kopia repository password from it. `kopia` needs
   it; `ext4-block` works without it. Store it in a Secret (for example
   `rc-archive-secret` in `rc-system`).
2. **IAM role** (`serviceAccount.annotations` and
   `storageArchive.accessRoleARN`):
   - The controller's IAM role (IRSA or EKS Pod Identity) must be allowed to
     call `sts:AssumeRole` on `storageArchive.accessRoleARN`. rc passes an
     inline session policy scoped to each Workspace's S3 prefix, so each
     archive or restore <KubernetesJob /> can only touch its own prefix.
   - The controller also needs `s3:ListBucket` and `s3:DeleteObject` to delete
     the prefix when a Workspace is deleted.
   - For S3-compatible stores other than AWS (MinIO, R2, Ceph RGW), set
     `storageArchive.endpoint` and give static credentials in
     `RC_ARCHIVE_STATIC_ACCESS_KEY_ID` and
     `RC_ARCHIVE_STATIC_SECRET_ACCESS_KEY`. Set `disableTLS: true` for local
     development only.
3. **S3 bucket**: turn on server-side encryption (SSE-S3 or KMS) and block
   public access. `ext4-block` objects are not encrypted by rc.

## Verify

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

To test without waiting, set `afterSuspended: 0s` on a test <RcWorkspace />.

## Restore CSI snapshot archives safely

This applies to the `volume-snapshot` format.

- Upgrade the <RcWorkspace /> <KubernetesCRD /> and the manager RBAC before you roll out a new
  controller.
- Before you change the <KubernetesRuntimeClass>runtime class</KubernetesRuntimeClass> of an archived Workspace, check
  `status.storageArchive.sourceVolumeMode`. A restore keeps the original volume
  mode, even if the default changed. If the requested mode or runtime conflicts
  with it, choose a compatible runtime, or migrate the data to a new snapshot
  before you wake the Workspace.
- For older archives, the controller reads the bound `VolumeSnapshotContent`
  with cluster-scoped `get` permission and checks the snapshot identity. If it
  cannot verify the binding or the mode, check the snapshot controller and its
  content record before you retry.

The behavior is covered by the
[controller tests](../../../../../internal/controllers/workspaces/workspace/suspend_archive_test.go)
(`TestVolumeSnapshotArchive`) and the
[binding checks](../../../../../internal/models/volumesnapshots/volumesnapshots_test.go).

## Run TopoLVM safely {#run-topolvm-safely}

TopoLVM <KubernetesPVC>PVCs</KubernetesPVC> are node-local: each `topolvm-thin` PVC lives on one <KubernetesNode>node</KubernetesNode>.

- **Match tolerations.** If you taint dedicated device node pools, add
  matching `deviceTolerations` to the `topolvm-node` DaemonSet, so TopoLVM runs
  on every device node before <RcWorkspacePod>Workspace Pods</RcWorkspacePod> arrive.

::: warning Archive before you change placement
Do not change a Workspace's `nodeSelector`, `tolerations`, or
`runtimeClassName` while it is `WarmSuspended` with an unarchived local PVC.
The runtime Pod and the archive helper <KubernetesJob>Jobs</KubernetesJob> then wait for each other forever.
Wait for the Workspace to reach `Archived` before you move it to another node
pool.
:::

With a network-attached `Block` <KubernetesStorageClass /> (such as `democratic-csi` iSCSI,
OpenEBS, or Ceph RBD with CSI cloning), a PVC is not pinned to one node.
Workspaces can move between nodes on wake without an archive, so archiving
becomes optional. Set `defaults.workspace.storage.storageClassName` and
`docker.storageClass` to that class.

## Troubleshooting

| Symptom | Likely cause | Fix |
| --- | --- | --- |
| A suspended <RcWorkspace /> never leaves `WarmSuspended` | `afterSuspended` has not passed, or the Workspace has no `spec.storage.archive.enabled: true`. | Check the Workspace spec and `status.suspendedAt`. |
| No `status.storageArchive` at all | Archiving is not on for this Workspace, or it is not <TechLinux />. | Set `spec.storage.archive.enabled: true`. |
| `lastError` is set and the push <KubernetesJob /> failed | Bad bucket, region, IAM, or a missing `RC_ARCHIVE_REPO_PASSWORD_SECRET`. | Read the Job logs (`kubectl logs job/...`). rc retries with backoff. |
| A start stays in `Restoring` | The restore Job or `restore-home` init container is slow or failing. | Read its logs. On <TechGvisor />, use `archiveRestoreMode: job`. |
| `cannot restore ext4-block archive snapshot onto a Filesystem home PVC` | The format or home volume mode changed after the archive. | Restore with a `Block` home (a runtime that supports `Block`). |
| A `volume-snapshot` restore <KubernetesPVC /> stays `Pending` | The <KubernetesStorageClass /> cannot provision from the snapshot. | Set `fallbackStorageClassName`, or check the <KubernetesCSI>CSI driver's</KubernetesCSI> snapshot support. |

To alert on archive and restore failures, see [Observability](observability.md).
For a cluster-wide check, run [`rcctl doctor`](doctor.md).

## Next steps

- [Storage volumes](storage-volumes.md): `Filesystem` and `Block`, and <KubernetesStorageClass /> requirements.
- [Warm pools](warm-pools.md): pre-provision <KubernetesPVC>PVCs</KubernetesPVC> and <KubernetesPod>Pods</KubernetesPod> for fast creates.
- [`storageArchive` reference](../../reference/manager-config.md#storagearchive): every field.
