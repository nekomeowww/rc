# Storage Volumes: Filesystem and Block

rc provisions every persistent volume as a <Kubernetes /> <KubernetesPVC>PersistentVolumeClaim</KubernetesPVC> (PVC) in either `Filesystem` or `Block` volume mode:

- **`Filesystem`** (<Kubernetes /> default): kubelet mounts a formatted filesystem into the container. Under VM runtimes such as <TechKata>Kata</TechKata>, files cross `virtio-fs`.
- **`Block`**: the container receives a raw block device, which rc formats as ext4 and mounts inside the <KubernetesPod />. Under Kata, the device attaches as a `virtio-blk` disk running native guest ext4.

## Which volumes rc creates {#which-volumes-rc-creates}

| Volume | Owner | Mode | Mode resolution |
| --- | --- | --- | --- |
| <RcWorkspace /> home (`/home/agent`) | Workspace | `Filesystem` or `Block` | See [How rc picks the home volume mode](#how-rc-picks-the-home-volume-mode). |
| <TechDocker /> data, ephemeral (`/var/lib/docker`) | Workspace | `Filesystem` or `Block` | `docker.storageVolumeMode` (`filesystem` or `block`), or per-runtime via `rollouts.dockerStorageVolumeMode`. Active only when `docker.storageClass` is set. |
| Docker data, persistent (`spec.docker.volume`) | Workspace | `Filesystem` | Always `Filesystem` (see warning below). |
| Docker data, no <KubernetesStorageClass /> | Workspace | none | Memory-backed `emptyDir` sized by `docker.defaultStorage`; counts against <KubernetesPod /> memory. |
| <RcWorkspaceEnvironment /> <RcEnvironmentRevision>revision</RcEnvironmentRevision> volumes | WorkspaceEnvironment | `Filesystem` or `Block` | `rcctl env create --volume-mode`, `spec.storage.volumeMode`, or `defaults.env.storage.volumeMode`. |
| Workspace copy of a <RcPrefixEnvironment /> | Workspace | Matches source revision | <KubernetesCSIVolumeClone>CSI clone</KubernetesCSIVolumeClone> preserves the source mode. |
| <RcRepository /> mirror | Repository | `Filesystem` | Always `Filesystem`. |
| <RcWorktree /> checkout | Worktree | `Filesystem` | Always `Filesystem`, cloned from the Repository <KubernetesPVC />. |

::: warning Persistent Docker volumes ignore `volumeMode`
Although `spec.docker.volume` uses `PersistentStorageSpec` (which includes `volumeMode`), the controller creates the persistent Docker PVC without setting `volumeMode` ([`dockerpvcs.NewPersistent`](../../../../../internal/models/dockerpvcs/dockerpvcs.go)), so it is always `Filesystem`. Use an ephemeral Docker volume (`docker.storageClass` with `docker.storageVolumeMode: block`) when you need a `Block` Docker disk.
:::

Docker volume lifetimes:

- **Ephemeral (`<workspace>-docker-ephemeral`):** Deleted when the Workspace suspends. With storage archiving enabled, it stays bound during warm suspension and is deleted once archival completes ([Storage archives](storage-archive.md)).
- **Persistent (`<workspace>-docker`):** Retained across suspends and restarts; deleted only with the Workspace.

## How rc picks the home volume mode {#how-rc-picks-the-home-volume-mode}

For a new home <KubernetesPVC />, the controller evaluates sources in order (first set wins):

1. `spec.storage.volumeMode` on the <RcWorkspace /> (`rcctl workspace create --volume-mode`).
2. First matching rule in `rollouts.homeVolumeMode`, then its `default`.
3. `defaults.workspace.storage.volumeMode` in `rc-manager-config`.
4. `Filesystem`.

Two constraints apply after selection:

- **Existing sources are immutable:** An existing home PVC, restored archive, or cloned <RcHomeEnvironment /> keeps its original mode. A conflicting explicit `spec.storage.volumeMode` blocks the Workspace with `IncompatibleRuntimeCapabilities`.
- **Runtime capability check:** Each <KubernetesRuntimeClass /> exposes supported modes via its <RcRuntimeDefinition />. Default-derived unsupported modes fall back to a supported mode; explicit requests fail with `IncompatibleRuntimeCapabilities`.

Built-in presets ([`pkg/k8s/runtimedef/defaults.go`](../../../../../pkg/k8s/runtimedef/defaults.go)):

| RuntimeClass prefix | Supported modes |
| --- | --- |
| `kata` | `Filesystem`, `Block` |
| `gvisor` or `runsc` | `Filesystem` |
| `sysbox` | `Filesystem` |
| any other (for example `runc`, or unset) | `Filesystem`, `Block` |

A [RuntimeDefinition](../../configuration/runtime-definitions.md) can override this list via `capabilities.storage.volume.modes`. A PVC's volume mode cannot change after creation, so `homeVolumeMode` rollouts apply only to new homes.

### How a `Block` volume is mounted {#how-a-block-volume-is-mounted}

Each `Block` PVC adds a native sidecar running `rc-kube mount-block` ([`container_mount_block.go`](../../../../../internal/k8s/podspec/container_mount_block.go), [`pkg/blockdev`](../../../../../pkg/blockdev/)):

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

- **Lifecycle:** The sidecar formats blank devices, resizes ext4 after PVC expansion, mounts the filesystem, and holds the mount until the <KubernetesPod /> stops.
- **Propagation:** The mount propagates into sibling containers via a memory-backed `emptyDir` with `Bidirectional` mount propagation (in guest tmpfs under <TechKata>Kata</TechKata>).
- **Docker parity:** `Block` Docker volumes use the same mechanism with a `mount-docker-data` sidecar.

::: warning The mount sidecar is privileged
Formatting and mounting a raw block device requires root and `privileged: true`. Under Kata, that privilege stays confined inside the microVM. Under `runc`, the sidecar is a privileged host container—use `Block` with `runc` only on trusted clusters ([Isolation](security/isolation.md#block-volume-sidecar)).
:::

## StorageClass requirements {#storageclass-requirements}

| Requirement | Needed for | Notes |
| --- | --- | --- |
| <KubernetesCSI>CSI driver</KubernetesCSI> | All volumes | rc creates every volume as a <KubernetesPVC />. |
| <KubernetesCSIVolumeClone>CSI volume cloning</KubernetesCSIVolumeClone> (`dataSource` kind `PersistentVolumeClaim`) | <RcWorktree>Worktrees</RcWorktree>, <RcWorkspaceEnvironment>WorkspaceEnvironments</RcWorkspaceEnvironment>, <RcPrefixEnvironment>Prefix environment</RcPrefixEnvironment> copies | `rcctl env create` rejects a default <KubernetesStorageClass /> not backed by a CSI driver. |
| `volumeMode: Block` support | `Block` homes, Environments, and <TechDocker /> disks | Examples: TopoLVM `topolvm-thin`, OpenEBS LVM, `democratic-csi` iSCSI, Ceph RBD. |
| `allowVolumeExpansion: true` | Online home growth | Increasing `spec.storage.size` expands the PVC online; shrinking is unsupported. |
| `VolumeSnapshotClass` | `volume-snapshot` archive format | See [Storage archives](storage-archive.md). |

**Binding modes** for <RcWorkspace /> homes:

- **`Immediate`:** The <KubernetesPVC /> binds before <KubernetesPod /> scheduling.
- **`WaitForFirstConsumer`:** The home PVC binds when the Workspace Pod schedules.
- **Node-local `WaitForFirstConsumer`** (`topolvm.io`, `rancher.io/local-path`, `local.csi.openebs.io`, `openebs.io/local`): Clones must schedule onto the source PVC's <KubernetesNode>node</KubernetesNode>. rc pins the Workspace Pod to the cloned <RcWorkspaceEnvironment>Environment's</RcWorkspaceEnvironment> node; cloning two Environments on different nodes blocks the Workspace with `EnvironmentNodeConflict`.

Sources: [`pkg/k8s/volumeclaim/binding.go`](../../../../../pkg/k8s/volumeclaim/binding.go), [`storage_home.go`](../../../../../internal/controllers/workspaces/workspace/storage_home.go).

::: tip Kind
Kind's default `standard` (`local-path`) <KubernetesStorageClass /> does not support cloning. For local development, `make setup-kind` installs `csi-driver-host-path` and creates `csi-hostpath-sc` ([Try locally with Kind](../deploy/installation.md#try-locally-with-kind)).
:::

## Choose a mode {#choose-a-mode}

| | `Filesystem` | `Block` |
| --- | --- | --- |
| Runtimes | All | <TechKata>Kata</TechKata>, `runc` (built-in presets) |
| Under Kata | Files cross `virtio-fs` (high overhead for small files) | `virtio-blk` disk with native ext4, no `virtio-fs` metadata cost |
| Small-file workloads (`node_modules`, `.git`, Cargo) | Slower under Kata | Fast |
| Extra <KubernetesPod /> containers | None | One privileged `mount-block` sidecar per volume |
| Archive formats | `kopia`, `volume-snapshot` | `ext4-block`, `kopia`, `volume-snapshot` |
| Archive/restore scaling | File count and bytes (`kopia`) | Allocated blocks (`ext4-block`) |
| <RcWorkspaceWarmPool>Warm pools</RcWorkspaceWarmPool> | Supported | Supported |

Recommended defaults by runtime:

- **<TechGvisor /> / <TechSysbox />:** `Filesystem` (`Block` is unsupported).
- **<TechKata>Kata</TechKata>:** `Block` for both home and <TechDocker /> to avoid `virtio-fs` overhead and unlock `ext4-block` archives (the `values-baremetal-kata.yaml` preset default).
- **<TechRunc />:** `Filesystem`, unless you require `ext4-block` archives and trust the cluster with a privileged sidecar.

## Configure the mode {#configure-the-mode}

Route modes per runtime on mixed clusters via `rollouts`:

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

Override for a single <RcWorkspace /> or <RcWorkspaceEnvironment>Environment</RcWorkspaceEnvironment>:

```sh
rcctl -n development workspace create dev \
  --runtime-class kata-clh-runtime-rs \
  --storage-class topolvm-thin \
  --volume-mode Block
```

```sh
rcctl -n development env create dev --storage-class topolvm-thin --volume-mode Block
```

Note the casing difference: home and Environment specs accept `Filesystem` / `Block`, while `docker.storageVolumeMode` accepts `filesystem` / `block`.

## Verify {#verify}

```sh
kubectl -n development get workspace dev -o jsonpath='{.status.homeVolumeClaimName}{"\n"}'
kubectl -n development get pvc -o custom-columns=NAME:.metadata.name,MODE:.spec.volumeMode,CLASS:.spec.storageClassName,STATUS:.status.phase
rcctl -n development exec dev -- df -hT /home/agent
```

On a `Block` home, `df -hT` reports `ext4` on `/home/agent`, and the <KubernetesPod /> includes a `mount-home` init container with `restartPolicy: Always` (native sidecar).

## Troubleshooting {#troubleshooting}

| Symptom | Likely cause | Fix |
| --- | --- | --- |
| `IncompatibleRuntimeCapabilities`: `Requested volumeMode=... conflicts with home PVC volumeMode=...` | Existing, restored, or cloned home uses the other mode. | Omit `spec.storage.volumeMode`, or create a new <RcWorkspace />. |
| `IncompatibleRuntimeCapabilities`: `RuntimeClass ... does not support volumeMode=Block` | `Block` requested on <TechGvisor /> or <TechSysbox />. | Switch to `Filesystem`, or choose a runtime supporting `Block`. |
| `EnvironmentNodeConflict` | Two cloned <RcWorkspaceEnvironment>Environments</RcWorkspaceEnvironment> reside on <KubernetesNode>node</KubernetesNode>-local storage on different nodes. | Rebuild one Environment on the matching node, or move to network storage. |
| Home <KubernetesPVC /> stays `Pending` | <KubernetesStorageClass /> cannot provision, or (under `Immediate`) cannot clone. | Check `kubectl describe pvc` and <KubernetesCSI>CSI driver</KubernetesCSI> logs; run `rcctl doctor`. |
| <KubernetesPod /> stalls on `mount-home` startup probe | Block device failed formatting or mounting (for example, non-ext4 filesystem present). | Inspect sidecar logs: `kubectl logs POD -c mount-home`. |
| <TechDocker /> exhausts Pod memory | `docker.storageClass` is unset, so `/var/lib/docker` falls back to memory-backed `emptyDir`. | Configure `docker.storageClass` or `spec.docker.volume`. |

## Next steps {#next-steps}

- [Storage archives](storage-archive.md): offload idle home volumes to <TechS3 /> or <KubernetesCSI /> snapshots.
- [Choose a Runtime](../deploy/runtimes/README.md): compare <TechKata>Kata</TechKata>, <TechGvisor />, <TechSysbox />, and `runc`.
- [Progressive Rollouts](../../configuration/rollouts.md): roll out volume mode changes by runtime or percentage.
