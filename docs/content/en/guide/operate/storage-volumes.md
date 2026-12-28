# Storage Volumes: Filesystem and Block

This page explains which volumes rc creates, how it chooses between the
`Filesystem` and `Block` volume modes, and what your <KubernetesStorageClass>StorageClasses</KubernetesStorageClass> must
support.

A <Kubernetes /> <KubernetesPVC>PersistentVolumeClaim</KubernetesPVC> (PVC) has a volume mode:

- **`Filesystem`** (the Kubernetes default): the kubelet mounts a ready
  filesystem into the container. Under a VM runtime such as <TechKata>Kata</TechKata>, the
  filesystem reaches the guest through `virtio-fs`.
- **`Block`**: the container gets a raw block device and must put a
  filesystem on it itself. rc formats it as ext4 and mounts it inside the <KubernetesPod />.
  Under Kata, the device reaches the guest as a `virtio-blk` disk, and the
  guest kernel runs ext4 natively.

## Which volumes rc creates

| Volume | Owner | Mode | How the mode is chosen |
| --- | --- | --- | --- |
| <RcWorkspace /> home (`/home/agent`) | Workspace | `Filesystem` or `Block` | See [How rc picks the home volume mode](#how-rc-picks-the-home-volume-mode). |
| <TechDocker /> data, ephemeral (`/var/lib/docker`) | Workspace | `Filesystem` or `Block` | `docker.storageVolumeMode` (`filesystem` or `block`), per runtime with `rollouts.dockerStorageVolumeMode`. Used only when `docker.storageClass` is set. |
| Docker data, persistent (`spec.docker.volume`) | Workspace | `Filesystem` | Always `Filesystem` today. See the note below. |
| Docker data, no <KubernetesStorageClass /> | Workspace | none | A memory-backed `emptyDir` of `docker.defaultStorage`. It counts against the <KubernetesPod>Pod's</KubernetesPod> memory. |
| <RcWorkspaceEnvironment /> <RcEnvironmentRevision>revision</RcEnvironmentRevision> volumes | WorkspaceEnvironment | `Filesystem` or `Block` | `rcctl env create --volume-mode`, `spec.storage.volumeMode`, or `defaults.env.storage.volumeMode`. |
| Workspace copy of a <RcPrefixEnvironment /> | Workspace | Same as the source revision | A <KubernetesCSIVolumeClone>CSI clone</KubernetesCSIVolumeClone> keeps the source mode. |
| <RcRepository /> mirror | Repository | `Filesystem` | Always `Filesystem`. |
| <RcWorktree /> checkout | Worktree | `Filesystem` | Always `Filesystem`, cloned from the Repository <KubernetesPVC />. |

::: warning Persistent Docker volumes ignore `volumeMode`
`spec.docker.volume` has the type `PersistentStorageSpec`, which has a
`volumeMode` field, but the controller creates the persistent Docker PVC
without it
([`dockerpvcs.NewPersistent`](../../../../../internal/models/dockerpvcs/dockerpvcs.go)),
so it is always `Filesystem`. Use the ephemeral Docker volume
(`docker.storageClass` with `docker.storageVolumeMode: block`) when you need a
`Block` Docker disk.
:::

Docker volume lifetimes:

- The ephemeral Docker PVC (`<workspace>-docker-ephemeral`) is deleted when
  the Workspace suspends. When the Workspace has storage archiving on, it is
  kept while the Workspace is warm-suspended and deleted once the archive
  finishes. See [Storage archives](storage-archive.md).
- The persistent Docker PVC (`<workspace>-docker`) stays across suspension and
  restarts, and is deleted with the Workspace.

## How rc picks the home volume mode

The controller resolves the mode of a new home <KubernetesPVC /> in this order. The first
one that is set wins:

1. `spec.storage.volumeMode` on the <RcWorkspace /> (`rcctl workspace create
   --volume-mode`).
2. A matching rule of `rollouts.homeVolumeMode`, then its `default`.
3. `defaults.workspace.storage.volumeMode` in `rc-manager-config`.
4. `Filesystem`.

Then two checks apply:

- **An existing source wins.** When the home already exists, or is restored
  from an archive, or is cloned from a <RcHomeEnvironment />, it keeps that
  source's mode. An explicit `spec.storage.volumeMode` that disagrees blocks
  the Workspace with reason `IncompatibleRuntimeCapabilities`.
- **The runtime must support the mode.** Each <KubernetesRuntimeClass /> has a list of
  supported modes (its <RcRuntimeDefinition />). When the mode came from a default
  and the runtime does not support it, rc falls back to a supported mode.
  When you asked for it explicitly, the Workspace is blocked with reason
  `IncompatibleRuntimeCapabilities`.

Built-in volume support per runtime, from
[`pkg/k8s/runtimedef/defaults.go`](../../../../../pkg/k8s/runtimedef/defaults.go):

| RuntimeClass name starts with | Supported modes |
| --- | --- |
| `kata` | `Filesystem`, `Block` |
| `gvisor` or `runsc` | `Filesystem` |
| `sysbox` | `Filesystem` |
| anything else (for example `runc`, or no RuntimeClass) | `Filesystem`, `Block` |

A [RuntimeDefinition](../../configuration/runtime-definitions.md) can change
this list for a RuntimeClass (`capabilities.storage.volume.modes`).

The volume mode of a PVC cannot change after it is created. A rollout of
`homeVolumeMode` affects only new homes.

### How a `Block` volume is mounted

For each `Block` PVC, the <KubernetesPod /> gets a native sidecar container that runs
`rc-kube mount-block`
([`container_mount_block.go`](../../../../../internal/k8s/podspec/container_mount_block.go),
[`pkg/blockdev`](../../../../../pkg/blockdev/)):

```mermaid
sequenceDiagram
  participant K as kubelet
  participant S as mount-home sidecar (privileged)
  participant R as rc-kube container
  K->>S: attach raw device /dev/rc-block-home
  S->>S: format as ext4 if blank
  S->>S: grow ext4 if the device is larger
  S->>S: mount ext4 under a memory-backed bridge directory
  S-->>K: write the ready file (startup probe passes)
  K->>R: start, with the bridge mounted (HostToContainer)
  Note over S,R: The sidecar holds the mount until the Pod stops
```

- The sidecar formats a blank device, grows the filesystem when the PVC was
  expanded, mounts it, and keeps it mounted until the Pod stops.
- The mount reaches the other containers through a memory-backed `emptyDir`
  with `Bidirectional` mount propagation. Under <TechKata>Kata</TechKata>, memory-backed volumes
  live in the guest's tmpfs, where mount propagation works.
- Docker uses the same pattern with its own sidecar, `mount-docker-data`.

::: warning The mount sidecar is privileged
Formatting and mounting a block device needs root and `privileged: true`.
Under Kata, that privilege stays inside the microVM. Under `runc`, the
sidecar is a privileged container on the host. Use `Block` with `runc` only
on trusted clusters. See [Isolation](security/isolation.md#block-volume-sidecar).
:::

## StorageClass requirements

| Requirement | Needed for | Notes |
| --- | --- | --- |
| A <KubernetesCSI>CSI driver</KubernetesCSI> | Everything | rc creates every volume as a <KubernetesPVC />. |
| <KubernetesCSIVolumeClone>CSI volume cloning</KubernetesCSIVolumeClone> (`dataSource` of kind `PersistentVolumeClaim`) | <RcWorktree>Worktrees</RcWorktree>, <RcWorkspaceEnvironment>WorkspaceEnvironments</RcWorkspaceEnvironment>, and <RcPrefixEnvironment>Prefix environment</RcPrefixEnvironment> copies | `rcctl env create` refuses a default <KubernetesStorageClass /> that no CSI driver provisions. |
| `volumeMode: Block` support | `Block` homes, Environments, and <TechDocker /> disks | Examples: TopoLVM `topolvm-thin`, OpenEBS LVM, `democratic-csi` iSCSI, Ceph RBD. |
| `allowVolumeExpansion: true` | Growing a home after creation | A larger `spec.storage.size` expands the PVC online. A size cannot shrink. |
| A VolumeSnapshotClass | The `volume-snapshot` archive format | See [Storage archives](storage-archive.md). |

**Binding mode.** Both binding modes work for <RcWorkspace /> homes:

- With `volumeBindingMode: Immediate`, the <KubernetesPVC /> binds first and the <KubernetesPod />
  follows.
- With `WaitForFirstConsumer`, the home PVC binds when the Workspace Pod is
  scheduled.
- With a <KubernetesNode>node</KubernetesNode>-local `WaitForFirstConsumer` class (provisioner `topolvm.io`,
  `rancher.io/local-path`, `local.csi.openebs.io`, or `openebs.io/local`), a
  clone must land on the node of its source PVC. rc pins the Workspace Pod to
  the node of the <RcWorkspaceEnvironment>Environment</RcWorkspaceEnvironment> it clones. Two cloned Environments on different
  nodes block the Workspace with reason `EnvironmentNodeConflict`.

Sources: [`pkg/k8s/volumeclaim/binding.go`](../../../../../pkg/k8s/volumeclaim/binding.go),
[`storage_home.go`](../../../../../internal/controllers/workspaces/workspace/storage_home.go).

::: tip Kind
The `standard` (`local-path`) <KubernetesStorageClass /> of Kind cannot clone volumes. For
local development, `make setup-kind` installs `csi-driver-host-path` and
creates `csi-hostpath-sc`. See
[Try locally with Kind](../deploy/installation.md#try-locally-with-kind).
:::

## Choose a mode

| | `Filesystem` | `Block` |
| --- | --- | --- |
| Runtimes | All | <TechKata>Kata</TechKata>, `runc` (built-in presets) |
| Under Kata | Files cross `virtio-fs`, which is slow for many small files | A `virtio-blk` disk with native ext4, no `virtio-fs` metadata cost |
| Many small files (`node_modules`, `.git`, Cargo) | Slower under Kata | Fast |
| Extra <KubernetesPod /> parts | None | A privileged `mount-block` sidecar per volume |
| Archive formats | `kopia`, `volume-snapshot` | `ext4-block`, `kopia`, `volume-snapshot` |
| Archive and restore time grows with | Number of files and bytes (`kopia`) | Allocated blocks (`ext4-block`) |
| <RcWorkspaceWarmPool>Warm pools</RcWorkspaceWarmPool> | Yes | Yes |

Pick by runtime:

- **<TechGvisor /> or <TechSysbox />:** `Filesystem`. These runtimes do not support `Block`.
- **<TechKata>Kata</TechKata>:** `Block` for the home and for <TechDocker />. It avoids `virtio-fs` and
  enables `ext4-block` archives. The `values-baremetal-kata.yaml` preset does
  this.
- **`runc`:** `Filesystem`, unless you need `ext4-block` archives and trust
  the cluster with a privileged sidecar.

## Configure the mode

Per runtime, for a cluster that mixes runtimes:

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
      dockerStorageVolumeMode:
        default: filesystem
        rules:
          - name: block-kata
            matchRuntimeClasses: ["kata-*"]
            value: block
    docker:
      storageClass: topolvm-thin
```

For one <RcWorkspace />:

```sh
rcctl -n development workspace create dev \
  --runtime-class kata-clh-runtime-rs \
  --storage-class topolvm-thin \
  --volume-mode Block
```

For one <RcWorkspaceEnvironment>Environment</RcWorkspaceEnvironment>:

```sh
rcctl -n development env create dev --storage-class topolvm-thin --volume-mode Block
```

Note the different spellings: home and Environment modes are `Filesystem` and
`Block`, while `docker.storageVolumeMode` takes `filesystem` and `block`.

## Verify

```sh
kubectl -n development get workspace dev -o jsonpath='{.status.homeVolumeClaimName}{"\n"}'
kubectl -n development get pvc -o custom-columns=NAME:.metadata.name,MODE:.spec.volumeMode,CLASS:.spec.storageClassName,STATUS:.status.phase
rcctl -n development exec dev -- df -hT /home/agent
```

For a `Block` home, `df -hT` shows `ext4` on `/home/agent`, and the <KubernetesPod /> has a
`mount-home` init container with `restartPolicy: Always` (a native sidecar).

## Troubleshooting

| Symptom | Likely cause | Fix |
| --- | --- | --- |
| `IncompatibleRuntimeCapabilities`: `Requested volumeMode=... conflicts with home PVC volumeMode=...` | The home exists, is restored, or is cloned with the other mode. | Drop `spec.storage.volumeMode`, or create a new <RcWorkspace />. |
| `IncompatibleRuntimeCapabilities`: `RuntimeClass ... does not support volumeMode=Block` | You asked for `Block` on <TechGvisor /> or <TechSysbox />. | Use `Filesystem`, or a runtime that supports `Block`. |
| `EnvironmentNodeConflict` | Two cloned <RcWorkspaceEnvironment>Environments</RcWorkspaceEnvironment> sit on <KubernetesNode>node</KubernetesNode>-local storage on different nodes. | Rebuild one Environment on the other node, or use network storage. |
| The home <KubernetesPVC /> stays `Pending` | The <KubernetesStorageClass /> cannot provision, or (with `Immediate`) cannot clone. | Check `kubectl describe pvc` and the <KubernetesCSI>CSI driver</KubernetesCSI> logs. Run `rcctl doctor`. |
| The <KubernetesPod /> waits on the `mount-home` startup probe | The device could not be formatted or mounted, for example it holds another filesystem. | Read the sidecar logs: `kubectl logs POD -c mount-home`. |
| <TechDocker /> fills the Pod's memory | No `docker.storageClass`, so `/var/lib/docker` is a memory-backed `emptyDir`. | Set `docker.storageClass`, or `spec.docker.volume`. |

## Next steps

- [Storage archives](storage-archive.md): release idle home volumes to <TechS3 /> or <KubernetesCSI /> snapshots.
- [Choose a Runtime](../deploy/runtimes/README.md): <TechKata>Kata</TechKata>, <TechGvisor />, <TechSysbox />, and `runc`.
- [Progressive Rollouts](../../configuration/rollouts.md): roll out a mode change by runtime or percentage.
