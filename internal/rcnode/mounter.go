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

package rcnode

import (
	"os"
)

// mounter is the fd-based mount surface rc-node needs from pkg/safemount,
// plus the mount table read that tells whether a path is a mount point.
// Every path below a bus root or below a Worktree root is written by the
// tenant, so rc-node only passes absolute path strings to OpenRoot for
// directories that kubelet or rc-node own, and resolves everything else
// relative to an open directory.
type mounter interface {
	// OpenRoot opens a directory rc-node or kubelet owns.
	OpenRoot(path string) (dirHandle, error)
	// CloneTree clones the mount tree at src as a detached mount.
	CloneTree(src dirHandle) (treeHandle, error)
	// FindHolders lists the processes on the node that still have a file
	// descriptor, working directory, root, or mapping on device, at or below
	// root inside its file system (the whole file system when root is
	// empty).
	FindHolders(device uint64, root string) ([]holder, error)
	// MountPoints lists the mount points at or below path, from the mount
	// table of rc-node's mount namespace.
	MountPoints(path string) ([]string, error)
}

// dirHandle is an open directory handle (safemount.Dir). Relative paths are
// resolved beneath it without following symlinks or crossing mount points.
type dirHandle interface {
	Close() error
	OpenBeneath(rel string) (dirHandle, error)
	MkdirAllBeneath(rel string, mode os.FileMode, uid, gid int) (dirHandle, error)
	WriteFileBeneath(rel string, data []byte, mode os.FileMode) error
	Device() (uint64, error)
	PathInFilesystem() (string, error)
	DetachBeneath(rel string) error
	RemoveAllBeneath(rel string) error
}

// treeHandle is a detached mount from open_tree (safemount.Tree).
type treeHandle interface {
	Close() error
	SetReadOnly() error
	SetIDMap(userNamespace *os.File) error
	AttachTo(target dirHandle) error
	// Detach lazily unmounts the attached tree through its handle, wherever
	// its mount point is now.
	Detach() error
}

// holder is a process that still uses a file system (safemount.Holder).
type holder struct {
	PID  int
	Comm string
	// Kind is "fd", "cwd", "root", or "map".
	Kind string
}
