---
status: proposed
date: 2026-12-30
---

# ADR 0018: Hot-mount Worktrees through a node plugin

A Linux Workspace can mount a Worktree while its processes keep running. Today
each hot mount is a privileged `runc` helper Pod in the Workspace namespace.
The helper bind-mounts the Worktree PVC into a `hostPath` that the Workspace
Pod mounts with `HostToContainer` propagation
(`internal/objects/workspaces/hot_mount.go`). This design has these problems:

- Pods grow as `1 + N`. Busy nodes hit `maxPods` or run out of Pod IPs. The
  `-clean` Pod is pinned to the same node, fails with `OutOfpods`, and keeps
  the Worktree holder forever.
- Mounts converge one at a time. Readiness is a 2-second exec probe, and
  `MountsPhase.Observe` cannot report a single mount.
- Every Linux Workspace Pod mounts `hostPath`, so the namespace fails Pod
  Security `baseline` and `restricted`. `/workspace` becomes `root:root 0755`.
  A Pod claimed from a WorkspaceWarmPool has no hot-mount path, because the
  path is keyed by the Workspace UID.
- Any principal that can create Pods in the namespace can create privileged
  Pods, including the Workspace itself. This breaks the isolation that Kata
  and gVisor provide.

Two constraints stay:

- Hot mounts do not restart the Workspace Pod and do not checkpoint its
  processes.
- One Worktree is one `Filesystem` PVC, cloned by CSI, including
  `ReadWriteOnce` block-backed classes. The static `Block` path for Home,
  Docker, and Environment volumes does not change.

Kubernetes cannot add a volume to a running Pod, and only kubelet stages and
publishes a PVC, and only for a Pod that references it. So some Pod in the
Workspace namespace must reference each hot-mounted PVC. The decision below
keeps that Pod and moves everything privileged out of the namespace.

## Decision

### Three parts

| Part | Where | Privilege | Job |
| --- | --- | --- | --- |
| Hot-mount bus | Two inline CSI volumes of the rc node plugin in the Workspace Pod: one at `/workspace` and one at `/mnt/rc/worktrees`, both `HostToContainer` | none | Receives the hot mounts |
| Carrier Pod | Workspace namespace, on the Workspace Pod's node | PSS `restricted` | References the hot-mounted PVCs so kubelet stages them |
| `rc-node` | DaemonSet in the rc system namespace, new `cmd/rc-node` binary shipped in the rc-kube image | privileged | Mounts, unmounts, recovers, and reports |

The CSI driver name is proposed as `hotmounts.rc.ayaka.io`, with
`volumeLifecycleModes: [Ephemeral]` and `podInfoOnMount: true`. The bus is
keyed by the Pod UID, not the Workspace UID, so every Linux Workspace Pod gets
it, including WorkspaceWarmPool Pods, when its runtime supports hot mounts
and the manager config switch `runtime.hotMounts` is on. kubelet cannot start
a Pod with the bus on a node without `rc-node`, so the switch defaults to off
and the Helm chart sets it from `rcNode.enabled`; `rc-node` must then run on
every node that runs Linux Workspaces. With the switch off, Worktree mounts
are static Pod volumes.

### The bus is a CSI volume, not an emptyDir

kubelet tears down a disk emptyDir with a recursive delete. If a hot mount is
still inside, kubelet deletes the Worktree's files, then fails on the mount
point and keeps retrying. A Memory emptyDir is safe on `runc`, but under Kata
it is guest tmpfs and cannot receive host mounts. With a CSI bus,
`NodeUnpublishVolume` belongs to `rc-node`. It unmounts every child first,
removes directories without crossing mount points, and returns an error rather
than deleting anything when a child stays busy. kubelet then retries
([evidence](../ai/references/workspaces/2026-12-30-worktree-hot-mount-runtime-evidence.md#deleting-the-workspace-pod-while-a-hot-mount-remains-data-loss)).

`NodePublishVolume` creates a directory owned by `rc-node`, bind-mounts it at
the target, and gives it the Workspace UID and GID from the volume attributes.
So `/workspace` is writable by the Workspace user again, while each mount
point inside it is created by `rc-node`.

### One carrier per Workspace, replaced make-before-break

A carrier holds the full set of hot-mounted PVCs. When the set changes, the
controller creates a carrier for the new set; kubelet stages all of its
volumes in parallel. The controller deletes an older carrier only after the
new carrier is Running and `rc-node` has moved every mount it served to the
new carrier. A carrier counts as current when its PVC volumes match the
desired set exactly; other injected volumes are not counted.

A `ReadWriteOncePod` PVC cannot be held by two Pods, so it gets its own
carrier. That carrier is never replaced; unmounting the PVC removes it.

The carrier Pod spec follows KubeVirt's attachment Pod:

- non-root, read-only root file system, `drop: [ALL]`, `RuntimeDefault`
  seccomp;
- small fixed resources;
- tolerations for unschedulable and pressure taints, plus the Workspace Pod's
  tolerations and image pull secrets;
- node affinity to the Workspace Pod's node;
- an owner reference to the Workspace Pod.

The steady state is two Pods per Workspace, and three while a carrier is
being replaced.

### Desired state and status

- The controller writes the desired hot mounts as an annotation on the
  Workspace Pod; annotations change without a new Pod. An entry names the
  mount path, the carrier and volume, the sub path, and whether the mount is
  read-only.
- `rc-node` reports each mount as its own Pod condition on the Workspace Pod,
  keyed by the mount's identity (`internal/common/hotmount`). The reason is
  `Attaching`, `Attached`, `Busy`, `Released`, or `Failed`. kubelet keeps
  conditions it does not own.
- `MountsPhase` reads those conditions from the cache. No exec probe remains.
- A carrier that is being deleted keeps running until `rc-node` releases it
  (see below), so a new carrier replaces an old one without a readiness
  gate: the controller deletes the old carrier as soon as the new one is
  Running.

### Carrier release

kubelet unstages a volume once no Pod on the node publishes it. If a hot mount
still references the file system at that moment, the file system is shut
down uncleanly. Neither the order in which kubelet tears down the Workspace
Pod's bus and a carrier, nor the garbage collection of carriers, prevents
this. So a carrier does not exit on SIGTERM. It exits when a release file
appears in its control volume, or when its long termination grace period
ends. `rc-node` writes the release file for a terminating carrier once every
claim it publishes is either used by no hot mount on the node or published
by another running carrier.
- `rc-node` records each mount target on the node before it mounts, so it can
  rebuild its state after a restart.

### Mounting

`rc-node` treats every path below the bus and below a Worktree root as written
by the tenant. Under Kata, virtiofsd creates the tenant's symlinks on the host
as real symlinks. So `rc-node`:

1. resolves paths with `openat2` and
   `RESOLVE_BENEATH | RESOLVE_NO_SYMLINKS | RESOLVE_NO_MAGICLINKS | RESOLVE_NO_XDEV`,
   and fails the mount on a symlink;
2. creates missing mount point directories with `mkdirat` relative to the
   parent directory's file descriptor;
3. clones the source with `open_tree(OPEN_TREE_CLONE)`, using the sub path
   for linked Worktrees made by older controllers;
4. sets attributes on the clone with `mount_setattr`:
   - `MOUNT_ATTR_RDONLY` for a read-only mount;
   - `MOUNT_ATTR_IDMAP` with the Workspace container's user namespace when
     the Pod uses `hostUsers: false` (Sysbox, or `runc` with user
     namespaces);
5. attaches it with `move_mount` to the mount point's file descriptor.

The bus is always writable in the container. Under Kata, a read-only parent
would make every hot mount read-only.

### Unmounting

Unmounting still requires idle Workspace processes, as today. When the
processes are idle:

1. `rc-node` detaches the mount on the host with `MNT_DETACH`.
2. `rc-node` runs `rc-kube revalidate-mount` in every running Workspace
   container that mounts the bus (the runtime container and the Docker
   sidecar), which reads the mount point. This makes Kata and gVisor drop
   their view of the mount. Under Kata each container has its own guest view
   of the bus, so one container's read does not drop another's.
3. `rc-node` checks that no process on the node still has a file descriptor,
   working directory, or root on that file system. These processes include
   virtiofsd, the gVisor gofer, and container processes.
4. Only then does the next carrier leave the PVC out.

If any of these processes still uses the file system, the mount stays held.
The Workspace reports `HotUnmountBlocked`. Releasing the last carrier of a PVC
while the guest still uses it shuts the file system down uncleanly.

### Runtimes

A new hot-mount capability in RuntimeDefinition presets records support, so an
operator can turn hot mounts off for one runtime (`runtime.hotMounts` turns
them off for the cluster):

| Runtime | Hot mounts | Extra work in `rc-node` |
| --- | --- | --- |
| `runc` | yes | none |
| `runc` with `hostUsers: false`, Sysbox | yes | idmapped mount; a source file system without idmapped mount support fails with a reported reason |
| gVisor | yes, with directfs | the unmount order above |
| Kata | yes, needs virtiofsd `--announce-submounts` and shared-fs volumes | the unmount order above |
| Windows, macOS | no | static Worktree mounts, as today |

### Volume modes

- Only `Filesystem` Worktree PVCs are hot-mounted. A `Block` Worktree would
  make the host kernel parse a file system the tenant controls, and Kata
  cannot hot-add a block device to a running guest through Kubernetes.
  `PlanClone` already rejects `Block` sources.
- `ReadWriteOnce` and `ReadWriteMany` PVCs share the Workspace carrier.
  `ReadWriteOncePod` PVCs get a carrier each.
- On a runtime with hot mounts, Worktrees declared when the Workspace is
  created are hot-mounted too, after the runtime Pod starts. Static Pod
  volumes remain only where hot mounts are off: Windows and macOS, a runtime
  whose RuntimeDefinition turns them off, or `runtime.hotMounts: false`.

### Cutover

The change replaces the helper Pods, the cleanup Pods, `HotMountRoot`, and
their labels and annotations in one step; no code path keeps the old design.
An upgrade replaces running Linux Workspace Pods, which drops their old hot
mounts, and the operator removes leftover helper Pods and
`/var/lib/rc/hot-mounts` directories on the nodes.

### rc-kube parts

The carrier runs the rc-kube image with the `carrier` subcommand, which only
waits for a termination signal. `rc-node` asks each Workspace container that mounts the bus to
revalidate a detached mount point by running the injected rc-kube with the
`revalidate-mount` subcommand through CRI `ExecSync`; it uses CRI
`ContainerStatus` to find the container process whose user namespace an
idmapped mount needs.

## Consequences

- The Workspace namespace no longer needs privileged Pods or `hostPath`. The
  Workspace Pod and the carrier pass Pod Security `restricted`.
- Pods per Workspace are constant instead of `1 + N`. Adding several Worktrees
  at once costs one carrier. Pod IPs are still used, because a PVC must be
  referenced from its own namespace and the namespace cannot use host
  networking.
- rc ships and operates a CSI node plugin. Clusters must allow inline CSI
  volumes of that driver. `rc-node` needs `patch` on `pods/status`, and RBAC
  cannot limit that to one node.
- The host kernel must support `openat2`, `open_tree`, `move_mount`, and
  `mount_setattr` (Linux 5.12 or later for idmapped mounts).
- A CSI driver that publishes the volumes of one Pod one at a time makes a new
  carrier slow when it holds many PVCs.

## Alternatives considered

- **Keep one helper per mount and fix it.** This keeps privileged Pods in the
  tenant namespace and keeps `1 + N` Pods.
- **Disk emptyDir as the bus.** kubelet's teardown deletes Worktree data when
  a hot mount remains (evidence above).
- **Join the container's mount namespace and inject the mount** (LXC and
  Incus). This works for `runc`, but under Kata the namespace is inside the
  guest.
- **Kata direct-assigned volumes.** They apply when a container is created,
  not to a running container, and they carry block devices.
- **A copy-on-write Worktree pool** (reflink or snapshots inside one volume).
  This needs no mounts, but a Worktree stops being its own PVC, which breaks
  [ADR 0006](0006-workspace-worktree-ownership.md) ownership and moving a
  Worktree between nodes. It may come later as a separate storage backend.

## References

- KubeVirt hotplug, read at commit `8b7cfeb4bc1634d428411b9d2f43b67f37c7d246`:
  - [launcher bus volume](https://github.com/kubevirt/kubevirt/blob/8b7cfeb4bc1634d428411b9d2f43b67f37c7d246/pkg/virt-controller/services/rendervolumes.go#L549-L564)
  - [attachment Pod spec](https://github.com/kubevirt/kubevirt/blob/8b7cfeb4bc1634d428411b9d2f43b67f37c7d246/pkg/virt-controller/services/template.go#L1112-L1248)
  - [active and old attachment Pods](https://github.com/kubevirt/kubevirt/blob/8b7cfeb4bc1634d428411b9d2f43b67f37c7d246/pkg/virt-controller/watch/vmi/volume-hotplug.go#L52-L183)
  - [fd-based bind mount in the host namespace](https://github.com/kubevirt/kubevirt/blob/8b7cfeb4bc1634d428411b9d2f43b67f37c7d246/cmd/virt-chroot/main.go#L89-L130)
  - [safepath](https://github.com/kubevirt/kubevirt/blob/8b7cfeb4bc1634d428411b9d2f43b67f37c7d246/pkg/safepath/safepath.go#L22-L137)
- [JuiceFS CSI mount point recovery](https://juicefs.com/docs/csi/recover-failed-mountpoint/)
- [Kata direct-assigned block devices](https://github.com/kata-containers/kata-containers/blob/3.16.0/docs/design/direct-blk-device-assignment.md)
- [Evidence note](../ai/references/workspaces/2026-12-30-worktree-hot-mount-runtime-evidence.md)
