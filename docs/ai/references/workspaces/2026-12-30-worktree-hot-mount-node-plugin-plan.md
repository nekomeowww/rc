# Plan: Worktree hot mounts through rc-node

Date: 2026-12-30. Implements
[ADR 0018](../../../adr/0018-hot-mount-worktrees-through-a-node-plugin.md),
backed by the
[runtime evidence](2026-12-30-worktree-hot-mount-runtime-evidence.md).
The owner approved the ADR and asked for the whole chain with no
compatibility for the helper-Pod design: an upgrade replaces Workspace Pods
in one step.

## Shared contract

`internal/common/hotmount` is the only wire contract between rc-manager,
rc-node, and rc-kube. Change it only together with every consumer.

- CSI driver `hotmounts.workspaces.rc.ayaka.io`, Ephemeral only,
  `podInfoOnMount: true`.
- Bus volumes `hot-worktrees` at `/workspace` (role `workspace`) and
  `hot-worktree-roots` at `/mnt/rc/worktrees` (role `roots`), volume
  attributes `role`, `uid`, `gid`, `HostToContainer` propagation.
- Desired mounts: JSON annotation `workspaces.rc.ayaka.io/hot-mounts` on the
  Workspace runtime Pod (`hotmount.Encode` / `hotmount.Decode`).
- Per-mount status: one Pod condition per mount on the Workspace runtime Pod,
  type `Mount.ConditionType()`, reasons `Attaching`, `Attached`, `Busy`,
  `Released`, `Failed`.
- Carrier Pods: label `workspaces.rc.ayaka.io/hot-mount-carrier=true`, run
  `rc-kube carrier --release-file=/run/rc/hot-mount/release`, control volume
  `hot-mount-control` (Memory emptyDir) at `/run/rc/hot-mount`.
- Revalidation: rc-node runs `rc-kube revalidate-mount --path=<abs path>`
  through CRI `ExecSync` in every running container that mounts the bus
  volume: the runtime container and the Docker sidecar.

## Slices

Each slice runs in its own worktree from the branch that adds the contract.

### A. `pkg/safemount`: fd-based mount primitives

Linux implementation, stubs that return `errors.ErrUnsupported` elsewhere.
No imports from `internal/`. API that slice B codes against:

```go
type Dir struct{ /* O_PATH directory handle */ }

func OpenRoot(path string) (*Dir, error)
func (d *Dir) Close() error
func (d *Dir) OpenBeneath(rel string) (*Dir, error)
func (d *Dir) MkdirAllBeneath(rel string, mode os.FileMode, uid, gid int) (*Dir, error)
func (d *Dir) WriteFileBeneath(rel string, data []byte, mode os.FileMode) error
func (d *Dir) IsMountPoint() (bool, error)
func (d *Dir) Device() (uint64, error)
func (d *Dir) PathInFilesystem() (string, error)
func (d *Dir) DetachBeneath(rel string) error
func (d *Dir) RemoveAllBeneath(rel string) error

type Tree struct{ /* detached mount from open_tree */ }

func CloneTree(src *Dir) (*Tree, error)
func (t *Tree) Close() error
func (t *Tree) SetReadOnly() error
func (t *Tree) SetIDMap(userNamespace *os.File) error
func (t *Tree) AttachTo(target *Dir) error

type Holder struct {
	PID  int
	Comm string
	Kind string // "fd", "cwd", "root", or "map"
}

func FindHolders(device uint64, opts ...Option) ([]Holder, error)
func WithProcRoot(path string) Option
func WithinTree(root string) Option
```

- `FindHolders` matches by `st_dev`, which several directory-backed volumes
  (hostpath, local-path, NFS sub directories) share. `WithinTree` keeps only
  files at or below a volume root inside the file system, which
  `PathInFilesystem` reads from the mount ID and the mount root in
  `mountinfo`. A file it cannot place still counts as held.

- Resolution uses `openat2` with
  `RESOLVE_BENEATH|RESOLVE_NO_SYMLINKS|RESOLVE_NO_MAGICLINKS|RESOLVE_NO_XDEV`
  and fails on a symlink.
- `RemoveAllBeneath` never crosses a mount point and returns an error that
  `errors.Is(err, ErrMountPoint)` when it meets one.
- Tests run in a new user and mount namespace when the process is not root,
  and skip when that is not permitted.

### B. `rc-node`: the node plugin

`cmd/rc-node` and `internal/rcnode/...`, a new zone `rcnode` in
`test/arch/boundaries_test.go` (allow `common`, `rcnode`, `public`) and a
binary rule for `cmd/rc-node`.

- CSI Identity and Node services (no Controller service). `NodePublishVolume`
  creates `<state-dir>/buses/<pod-uid>/<role>`, bind-mounts it at the
  target, and owns it with the `uid` and `gid` attributes.
  `NodeUnpublishVolume` detaches every child mount, removes the directory with
  `RemoveAllBeneath`, and returns an error instead of deleting through a busy
  mount.
- A Pod informer limited to `spec.nodeName`: Workspace Pods with a bus and
  carrier Pods.
- Reconcile per Workspace Pod: attach, keep, and detach mounts from the
  desired annotation (ADR 0018 "Mounting" and "Unmounting"); write the mount
  conditions with a `pods/status` patch; remove conditions of mounts no
  longer desired.
- Carrier release: write the release file for a terminating carrier once its
  claims are unused by any bus on the node or published by another running
  carrier.
- CRI client: `ContainerStatus` for the runtime container PID (user namespace
  for idmapped mounts) and `ExecSync` for revalidation.
- Mount records persisted under `<state-dir>` before each mount, reloaded on
  start.
- Flags: `--node-name` (default from `NODE_NAME`), `--csi-endpoint`,
  `--kubelet-dir` (default `/var/lib/kubelet`), `--state-dir` (default
  `/var/lib/rc/node`), `--cri-endpoint` (default
  `unix:///run/containerd/containerd.sock`), `--health-listen`.

### C. Manager: carriers and the bus

- `internal/k8s/podspec`: replace `HotMountRoot` and its `hostPath` volumes
  with the two bus volumes on every Linux Workspace Pod, including
  WorkspaceWarmPool Pods, whose runtime supports hot mounts while the
  manager config switch `runtime.hotMounts` (flag `--enable-hot-mounts`) is
  on. The switch defaults to off, because kubelet cannot start a Pod with
  the bus on a node without rc-node; the Helm chart sets it from
  `rcNode.enabled`, and `config/default` turns it on next to `config/rc-node`.
  With it off, Worktree mounts are static Pod volumes and `MountsReady` says
  so. `WarmRuntimeHash` keys on it, so a flip recycles idle warm Pods; it is
  not part of the Resolved Runtime fingerprint, so a flip does not replace
  running Pods that mount no Worktree.
- Carrier planning and Pod building replace the helper and cleanup Pods
  (`internal/objects/workspaces/hot_mount.go`, `internal/models/hotmountpods`).
  One carrier per Workspace for `ReadWriteOnce` and `ReadWriteMany` claims;
  one carrier per `ReadWriteOncePod` claim; make-before-break replacement.
- `HotMounter.Sync` writes the desired annotation, keeps carriers, and reads
  the mount conditions; unmount sets `Detach` only while processes are idle,
  and drops a claim from the carriers after `Released`.
- `MountsPhase` reports from the mount conditions.
- Remove the helper and cleanup Pods, their metadata entries, the
  `HotMountImage` uses that only served them, and the legacy tests.
- Runtime capability: a hot-mount toggle in `pkg/k8s/runtimedef` presets.
- Docs: `isolation.md`, `storage-volumes.md`, `docs/design/workspace-runtime.md`.

### D. rc-kube, packaging, and e2e

- `rc-kube carrier` and `rc-kube revalidate-mount`.
- Build `rc-node` into the rc-kube image.
- Helm chart and `config/` kustomize: the rc-node DaemonSet (privileged,
  `hostPID`, `/var/lib/kubelet` with `Bidirectional` propagation, the CRI
  socket, the state directory), node-driver-registrar, the CSIDriver object,
  and RBAC (Pods `get`, `list`, `watch`; `pods/status` `patch`; events).
- A Kind e2e spec that hot-mounts a Worktree into a running Workspace and
  removes it.

## Integration

Merge A, then C and D, then B. Verify with `make lint`, `make test`,
`make test-integration`, the Kind e2e lane, and a manual run on a Kata node.
