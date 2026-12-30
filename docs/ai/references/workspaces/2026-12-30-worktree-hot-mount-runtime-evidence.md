# Evidence: hot-mounting Filesystem PVCs into running Pods across runtimes

Date: 2026-12-30. Manual spike on a staging cluster. No repository code was
changed. This note backs
[ADR 0018](../../../adr/0018-hot-mount-worktrees-through-a-node-plugin.md).

## Question

Can a privileged node component, outside the tenant namespace, add a Worktree
PVC to a Workspace Pod that is already running, without `hostPath` in the
Workspace Pod and without privileged Pods in the tenant namespace? The answer
must hold on every runtime rc supports on Linux: `runc`, `runc` with
`hostUsers: false`, Sysbox, gVisor, and Kata.

## Environment

- Kubernetes 1.37, containerd 2.2, Debian 13 workers with a 7.1 kernel and
  util-linux 2.41.
- Kata runtime-rs with Cloud Hypervisor. Its configuration sets
  `shared_fs = "virtio-fs"` and `emptydir_mode = "shared-fs"`, and virtiofsd
  runs with `--announce-submounts --inode-file-handles=prefer`.
- gVisor with directfs (the 9p mount options show `directfs`).
- Sysbox with `hostUsers: false`.
- Host `/` has `shared` propagation, so `/var/lib/kubelet` is shared.
- Worktree sources:
  - round 1: a third-party iSCSI CSI driver, ext4, `ReadWriteOnce`,
    `Filesystem` (the same shape as EBS or TopoLVM);
  - round 2: `rancher.io/local-path`, `ReadWriteOnce`, `Filesystem`.
- No PVC cloning was exercised; the source PVCs were created empty.

## Setup

All Pods were pinned to one worker, `<node>`.

- **Carrier Pod**: `runc`, PSS `restricted` (non-root, `drop: [ALL]`,
  `RuntimeDefault` seccomp), mounts the Worktree PVC and runs `sleep`.
- **Workspace stand-in Pods**: UID 1000, `fsGroup: 1000`, `drop: [ALL]`, one
  per runtime. Each mounts a bus volume at `/bus` (and variants) with
  `mountPropagation: HostToContainer`.
- **Host agent**: a privileged `hostPID` Pod in a scratch namespace. It runs
  commands with `nsenter -t 1 -m` to act in the host mount namespace, the way
  a node plugin would.

The host agent found the carrier's publish path at
`/var/lib/kubelet/pods/<carrier-uid>/volumes/kubernetes.io~csi/<pv>/mount`
(for local-path, the PV `hostPath`), created `<bus>/wt1`, and ran
`mount --bind <source> <bus>/wt1`. The bus host path for an emptyDir is
`/var/lib/kubelet/pods/<pod-uid>/volumes/kubernetes.io~empty-dir/<name>`.

## Results

### Propagation into the running container

| Bus volume | Kata | runc | runc, `hostUsers: false` | Sysbox | gVisor |
| --- | --- | --- | --- | --- | --- |
| disk emptyDir | visible, rw | visible, rw | visible, rw | visible, rw | visible, rw |
| CSI Filesystem PVC (NFS CSI as a stand-in for an inline CSI bus) | visible, rw | not run | not run | not run | not run |
| `hostPath` (today's design) | visible, rw | not run | not run | not run | not run |

- Under Kata each new host mount appears in the guest as its own `virtiofs`
  submount with a distinct `st_dev`.
- Under gVisor the new mount appears as directory content; the sandbox's
  mount table does not list it.

### Read-only parent

With the bus mounted `readOnly: true` in the container:

- Kata: the submount is read-only too. The guest automount inherits the
  parent mount's flags.
- runc: the submount stays writable. A propagated mount keeps its own flags.

So the bus must be writable in the container, and a read-only Worktree mount
must be made read-only on the host submount.

### Ownership under user namespaces

With `hostUsers: false` (runc and Sysbox), the runtime makes the bus mount
`idmapped`, but a submount added later is not:

- Files owned by host UID 1000 show as 65534 in the container.
- Files the container writes land on the host with the shifted UID
  (`<userns base> + 1000`), which other Pods see as an unknown owner.

A host bind created with
`mount --bind -o X-mount.idmap=/proc/<container-pid>/ns/user <source> <target>`
fixed both: the container saw 1000, and its writes landed as host UID 1000.

### Make-before-break on one node

A second carrier for the same `ReadWriteOnce` PVC on the same node became
Ready. Deleting the first carrier removed its pod directory; the CSI
`globalmount` stayed because the second carrier still held it. A writer
process in the Kata Pod, with its working directory inside the hot mount,
kept writing without an error.

### Unmount

- runc: `umount <bus>/wt1` succeeded while the container was idle, and the
  unmount propagated into the container.
- Kata and gVisor: `umount` failed with `target is busy` even with an idle
  container. Under Kata, virtiofsd runs in its own mount namespace, holds a
  slave copy of the submount (`/passthrough/sandbox-<id>-<volume>/wt1`), and
  keeps file descriptors open on it.
- `umount -l` (`MNT_DETACH`) succeeded. Kata and gVisor do not drop their
  view right away: the guest mount table still listed the Kata submount until
  a process in the container accessed the path. After that access, the
  container saw the empty directory below.

The order that released the Worktree file system cleanly under Kata:

1. Lazy unmount on the host.
2. An unprivileged `stat` of the mount point inside the container.
3. On the host, count the virtiofsd file descriptors whose `st_dev` equals
   the Worktree file system. The count went from 1 to 0.

### Kata with Docker

Added on 2026-12-30 after the rc-node implementation landed. Kata
runtime-rs with Cloud Hypervisor, guest kernel 6.18, virtiofsd with
`--cache auto --announce-submounts --inode-file-handles=prefer`, and a
Workspace with `docker.enabled: true` (the Docker sidecar is a restartable
init container that mounts both bus volumes, like the runtime container).

Steps: hot-mount a Worktree at `/workspace/repo`; in the runtime container
run `docker run -d -v /workspace/repo:/src alpine sh -c "ls -R /src; sleep
3600"`; remove the mount; then `docker rm -f` the container.

- The guest gives each container its own virtiofs superblock for the same
  bus share: `/proc/self/mountinfo` lists `/workspace` as `0:58` in the
  Docker sidecar and `0:67` in the runtime container. On the host, virtiofsd
  has one `/passthrough/sandbox-<id>-mount` per bus volume.
- The Docker container's `/src` was a third superblock (`0:85`), the
  automounted submount runc created while it resolved the bind source in a
  copy of the sidecar's mount namespace.
- After the mount was removed the condition was `Busy` (virtiofsd, fd).
  After `docker rm -f` it stayed `Busy`. virtiofsd still held one fd, now
  shown as `/`, to the detached Worktree root; no guest process and no
  container mount table referenced the path.
- Running `/opt/rc/bin/rc-kube revalidate-mount --path=/workspace/repo` in
  the **runtime** container did not change that. Running the same command in
  the **Docker sidecar** closed the virtiofsd fd within 3 seconds, and
  rc-node reported `Released` 4 seconds later.
  `echo 2 > /proc/sys/vm/drop_caches` in the guest also released it.

Why: the mount point is an automount inode (`S_AUTOMOUNT`) in each
container's bus superblock. Every submount created from it shares that
inode's lookup count, so the guest sends `FUSE_FORGET` for the Worktree root
only when the mount point inode is evicted from every superblock
([`fs/fuse/inode.c` L1755-L1765](https://github.com/torvalds/linux/blob/v6.18/fs/fuse/inode.c#L1755-L1765),
[L481-L501](https://github.com/torvalds/linux/blob/v6.18/fs/fuse/inode.c#L481-L501)).
A lookup that finds a different node ID or submount flag invalidates the
dentry
([`fs/fuse/dir.c` L198-L284](https://github.com/torvalds/linux/blob/v6.18/fs/fuse/dir.c#L198-L284),
[`fs/dcache.c` L1643-L1671](https://github.com/torvalds/linux/blob/v6.18/fs/dcache.c#L1643-L1671)),
but only in the superblock of the container that looks it up. An unused
dentry otherwise stays cached until memory pressure, because FUSE drops a
dentry at its last `dput` only when its entry timeout has already passed
([`fs/fuse/dir.c` L302-L305](https://github.com/torvalds/linux/blob/v6.18/fs/fuse/dir.c#L302-L305)).
Without Docker, only the runtime container's superblock ever looked the
mount point up, so revalidating there was enough.

So rc-node revalidates in every running container that mounts the bus.

### Deleting the last carrier while references remain

Round 1 deleted the last carrier after lazy unmounts, but before the guest
had dropped its submounts. During NodeUnstage the kernel logged
`EXT4-fs (<dev>): shut down requested`, `Aborting journal`, and
`device offline error`. The next mount of the same PVC reported
`recovery complete`. The data written before the shutdown was present, but
the file system was shut down uncleanly. The release order above must
complete before the last carrier that holds a PVC goes away.

### Deleting the Workspace Pod while a hot mount remains (data loss)

Round 2 deleted a `runc` Pod and a Kata Pod while `<bus>/wt1` was still
bind-mounted inside their disk emptyDir bus. kubelet's emptyDir teardown
recursed into the bind mount and **deleted every file in the Worktree
source** (9 files before, 0 after). It then failed to remove the mount point
itself, logged
`TearDown failed ... unlinkat .../wt1: device or resource busy`, and the
Pods stayed in `Error` until the mounts were detached by hand.

The same test with a `medium: Memory` emptyDir bus on `runc` (the KubeVirt
pattern) kept all files. A Memory emptyDir is guest tmpfs under Kata (see
`internal/k8s/podspec/container_mount_block.go`), so it cannot carry host
mounts into a Kata guest; that case was not run here.

Conclusion: a bus that kubelet tears down with a recursive delete must never
hold a hot mount when its Pod goes away. A CSI bus volume lets the node plugin
unmount children in `NodeUnpublishVolume` before anything is removed.

### Symlinks planted by the tenant

From the Kata container (UID 1000), `ln -s /etc /bus/evil` and
`ln -s / /bus/rootlink` created real symlinks in the host bus directory.
Following `<bus>/evil` on the host listed the host's `/etc`. A node component
must resolve every bus and source path with fd-based, no-symlink resolution.

### Pod Security admission

Server-side dry runs in a namespace labeled
`pod-security.kubernetes.io/enforce=restricted`:

- The Workspace stand-in with an emptyDir bus and a CSI PVC, both
  `HostToContainer`, and the restricted carrier were admitted.
- The same Workspace stand-in with the `hostPath` bus was rejected
  (`restricted volume types`), as was a privileged `hostPID` helper.

## Not covered

- A real inline (`Ephemeral`) CSI bus volume; the CSI rows used an NFS PVC.
- Whether gVisor releases its file descriptors after a lazy unmount, and
  gVisor without directfs.
- Unmount while a container process keeps a file or its working directory
  open inside the hot mount.
- `ReadWriteOncePod`, TopoLVM, EBS, many mounts per Pod, and timings.
- A host-side read-only submount under Kata.

## Reproduce

1. Pick a worker that has the runtimes under test. Create a scratch namespace,
   a host agent Pod (`privileged: true`, `hostPID: true`, `nodeName: <node>`),
   one carrier Pod with the source PVC, and one stand-in Pod per runtime with
   the bus volumes above.
2. In the host agent run `nsenter -t 1 -m -u -i -n -p -- sh` and bind the
   carrier's publish path into each bus host path.
3. `kubectl exec` into each stand-in and read, write, and list
   `/proc/self/mountinfo`.
4. For the unmount and teardown cases, repeat the steps in the order given
   above and watch `dmesg` and `journalctl -u kubelet`.
5. Use throwaway PVCs only: the teardown case deletes the source data.
