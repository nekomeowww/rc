//go:build linux

/*
Copyright 2026.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package safemount

import (
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

// Tree is a detached mount made by CloneTree. Closing a Tree that was never
// attached unmounts it; closing an attached Tree leaves the mount in place.
type Tree struct {
	fd int
}

// CloneTree makes a detached bind mount of src, like mount --bind without a
// target. The clone is not recursive: mounts below src are not part of it.
// When src is a directory inside a mount and not its root, the clone shows
// only that directory, like a bind mount of a sub path.
//
// Source: https://github.com/torvalds/linux/blob/v6.12/include/uapi/linux/mount.h#L64-L65
// Reference: https://man7.org/linux/man-pages/man2/open_tree.2.html
// NOTICE: open_tree needs Linux 5.2 and CAP_SYS_ADMIN in the user namespace
// that owns the caller's mount namespace.
func CloneTree(src *Dir) (*Tree, error) {
	fd, err := unix.OpenTree(src.fd, "", unix.OPEN_TREE_CLONE|unix.OPEN_TREE_CLOEXEC|unix.AT_EMPTY_PATH)
	if err != nil {
		return nil, fmt.Errorf("open_tree clone: %w", err)
	}

	return &Tree{fd: fd}, nil
}

// Close releases the Tree. A Tree that was never attached is unmounted once
// no handle refers to it; an attached Tree stays mounted. Closing a Tree
// twice is a no-op.
func (t *Tree) Close() error {
	if t.fd < 0 {
		return nil
	}

	err := unix.Close(t.fd)
	t.fd = -1
	if err != nil {
		return fmt.Errorf("close mount handle: %w", err)
	}

	return nil
}

// SetReadOnly makes the mount read-only. The file system and other mounts of
// it stay writable.
//
// Source: https://github.com/torvalds/linux/blob/v6.12/include/uapi/linux/mount.h#L116
// Reference: https://man7.org/linux/man-pages/man2/mount_setattr.2.html
// NOTICE: mount_setattr needs Linux 5.12.
func (t *Tree) SetReadOnly() error {
	attr := &unix.MountAttr{Attr_set: unix.MOUNT_ATTR_RDONLY}
	err := unix.MountSetattr(t.fd, "", unix.AT_EMPTY_PATH, attr)
	if err != nil {
		return fmt.Errorf("mount_setattr read-only: %w", err)
	}

	return nil
}

// SetIDMap idmaps the mount with the ID mappings of userNamespace, an open
// /proc/<pid>/ns/user file: a file owned by ID n on disk shows as the host
// ID that n maps to in userNamespace. Call it before AttachTo.
//
// Source: https://github.com/torvalds/linux/blob/v6.12/include/uapi/linux/mount.h#L125-L136
// Reference: https://man7.org/linux/man-pages/man2/mount_setattr.2.html
// NOTICE: idmapped mounts need Linux 5.12, a file system that supports them
// (ext4 and xfs since 5.12, btrfs since 5.15, tmpfs since 6.3), a mount that
// was never attached, and CAP_SYS_ADMIN in the user namespace that owns the
// file system. Otherwise the kernel returns EINVAL or EPERM.
func (t *Tree) SetIDMap(userNamespace *os.File) error {
	conn, err := userNamespace.SyscallConn()
	if err != nil {
		return fmt.Errorf("mount_setattr idmap: %w", err)
	}

	var setErr error

	err = conn.Control(func(fd uintptr) {
		attr := &unix.MountAttr{
			Attr_set:  unix.MOUNT_ATTR_IDMAP,
			Userns_fd: uint64(fd),
		}
		setErr = unix.MountSetattr(t.fd, "", unix.AT_EMPTY_PATH, attr)
	})
	if err == nil {
		err = setErr
	}
	if err != nil {
		return fmt.Errorf("mount_setattr idmap: %w", err)
	}

	return nil
}

// AttachTo mounts the Tree on the directory target. Like any new mount, it
// propagates to the peers and slaves of the mount that holds target.
//
// Source: https://github.com/torvalds/linux/blob/v6.12/include/uapi/linux/mount.h#L72-L75
// Reference: https://man7.org/linux/man-pages/man2/move_mount.2.html
// NOTICE: move_mount needs Linux 5.2. Both ends are file descriptors, so no
// path is resolved again after the handles were opened.
func (t *Tree) AttachTo(target *Dir) error {
	err := unix.MoveMount(t.fd, "", target.fd, "", unix.MOVE_MOUNT_F_EMPTY_PATH|unix.MOVE_MOUNT_T_EMPTY_PATH)
	if err != nil {
		return fmt.Errorf("move_mount: %w", err)
	}

	return nil
}

// Detach lazily unmounts (MNT_DETACH) an attached Tree through its handle,
// wherever its mount point is now. A tenant that renames the target
// directory before or during AttachTo moves the mount with it; Detach still
// finds the mount, because it never resolves the target path.
//
// NOTICE: like DetachBeneath, it passes /proc/self/fd/<fd> to umount2. The
// kernel resolves that magic link to the mount the handle pins, which after
// move_mount is the attached mount, not by name.
func (t *Tree) Detach() error {
	err := unix.Unmount(procSelfFD(t.fd), unix.MNT_DETACH)
	if err != nil {
		return fmt.Errorf("detach mount: %w", err)
	}

	return nil
}
