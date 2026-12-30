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

// Package safemount resolves, creates, mounts, unmounts, and removes paths
// that an untrusted tenant can change while the caller works on them.
//
// A Dir is an O_PATH handle on a directory. Every *Beneath method resolves its
// relative path from that handle with openat2 and never follows a symlink,
// never leaves the Dir, and never crosses a mount point, so a symlink or a
// bind mount planted by the tenant cannot redirect the operation to a path the
// tenant does not own. A Tree is a detached copy of a mount made by
// open_tree, which the caller configures and then attaches to a Dir.
// FindHolders lists the processes that still use a file system.
//
// The package works only on Linux; on other systems every function returns
// an error that wraps errors.ErrUnsupported.
//
// Kernel requirements: openat2 needs Linux 5.6, open_tree and move_mount
// Linux 5.2, mount_setattr Linux 5.12, and STATX_ATTR_MOUNT_ROOT Linux 5.8.
// Idmapped mounts also need a file system that supports them (ext4 and xfs
// since 5.12, tmpfs since 6.3).
//
// Reference: https://man7.org/linux/man-pages/man2/openat2.2.html
// Reference: https://man7.org/linux/man-pages/man2/open_tree.2.html
// Reference: https://man7.org/linux/man-pages/man2/move_mount.2.html
// Reference: https://man7.org/linux/man-pages/man2/mount_setattr.2.html
// Reference: https://man7.org/linux/man-pages/man2/statx.2.html
package safemount

import "errors"

var (
	// ErrSymlink reports that a path component is a symlink. The *Beneath
	// methods never follow symlinks.
	ErrSymlink = errors.New("path component is a symlink")
	// ErrMountPoint reports that a path crosses a mount point. OpenBeneath,
	// MkdirAllBeneath, and WriteFileBeneath return it when a component is a
	// mount point, and RemoveAllBeneath returns it instead of deleting files
	// through a mount.
	ErrMountPoint = errors.New("path crosses a mount point")
	// ErrNotMountPoint reports that DetachBeneath found no mount at the path.
	ErrNotMountPoint = errors.New("path is not a mount point")
)

// Holder is a process that uses a file system.
type Holder struct {
	PID  int
	Comm string
	// Kind is how the process uses the file system: "fd" for an open file
	// descriptor, "cwd" for its working directory, "root" for its root
	// directory, or "map" for a memory-mapped file.
	Kind string
}

// Option configures FindHolders.
type Option func(*options)

type options struct {
	procRoot string
	// tree is the path inside the file system that WithinTree limits
	// holders to; empty means the whole file system.
	tree string
}

// WithProcRoot reads processes from the procfs mounted at path instead of
// /proc.
func WithProcRoot(path string) Option {
	return func(o *options) {
		o.procRoot = path
	}
}

// WithinTree limits FindHolders to files at or below root, a path inside the
// file system as Dir.PathInFilesystem returns it. Volumes that are
// directories of one shared file system (hostpath, local-path, NFS sub
// directories) need it, because they share st_dev. A file whose path inside
// the file system cannot be read still counts as held.
func WithinTree(root string) Option {
	return func(o *options) {
		o.tree = root
	}
}
