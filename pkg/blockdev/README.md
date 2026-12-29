# blockdev

`pkg/blockdev` formats, mounts, resizes, and unmounts `ext4` filesystems on raw Block PVCs (such as `virtio-blk` devices inside Kata Containers microVMs).

```go
import "github.com/nekomeowww/rc/pkg/blockdev"
```

## Key functions

| Symbol | Purpose |
| --- | --- |
| `PrepareExt4(ctx, Ext4Options)` | Ensures a block device has an `ext4` filesystem, mounts it at `MountPath`, grows the filesystem if the underlying volume expanded, and optionally `chown`s the mount point when `UID`/`GID >= 0` and `ReadOnly` is false. |
| `FormatExt4(ctx, devicePath)` | Formats a raw block device as `ext4`. |
| `IsExt4MountPoint(mountPath)` | Checks whether `mountPath` is already mounted as `ext4`. |
| `UnmountExt4(mountPath, timeout)` | Cleanly unmounts an `ext4` mount point within a bounded timeout (`DefaultUnmountTimeout = 15s`). |

## Usage

```go
err := blockdev.PrepareExt4(ctx, blockdev.Ext4Options{
    DevicePath: "/dev/rc-home",
    MountPath:  "/home/dev",
    UID:        1000,
    GID:        1000,
})
```

## Boundaries

- `pkg/blockdev` handles raw block filesystem operations only and has no Kubernetes or `internal/` imports.
- Pod-side invocation (`rc-kube mount-block`, `rc-kube format-block`) lives in `internal/rckube/blockmount` and `cmd/rc-kube/`.
- Full API reference: `go doc -all ./pkg/blockdev`.
