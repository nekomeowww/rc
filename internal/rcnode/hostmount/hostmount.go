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

// Package hostmount is rc-node's boundary to the host mount table: the
// fd-based mount operations of pkg/safemount behind small interfaces, so the
// CSI service and the hot-mount reconciler can be tested with
// hostmounttest.Mounter.
package hostmount

import (
	"fmt"
	"os"
	"slices"
	"strings"
)

// Mounter is the fd-based mount surface rc-node needs from pkg/safemount,
// plus the mount table read that tells whether a path is a mount point.
// Every path below a bus root or below a Worktree root is written by the
// tenant, so rc-node only passes absolute path strings to OpenRoot for
// directories that kubelet or rc-node own, and resolves everything else
// relative to an open directory.
type Mounter interface {
	// OpenRoot opens a directory rc-node or kubelet owns.
	OpenRoot(path string) (Dir, error)
	// CloneTree clones the mount tree at src as a detached mount.
	CloneTree(src Dir) (Tree, error)
	// FindHolders lists the processes on the node that still have a file
	// descriptor, working directory, root, or mapping on device, at or below
	// root inside its file system (the whole file system when root is
	// empty).
	FindHolders(device uint64, root string) ([]Holder, error)
	// MountPoints lists the mount points at or below path, from the mount
	// table of rc-node's mount namespace.
	MountPoints(path string) ([]string, error)
}

// Dir is an open directory handle (safemount.Dir). Relative paths are
// resolved beneath it without following symlinks or crossing mount points.
type Dir interface {
	Close() error
	OpenBeneath(rel string) (Dir, error)
	MkdirAllBeneath(rel string, mode os.FileMode, uid, gid int) (Dir, error)
	WriteFileBeneath(rel string, data []byte, mode os.FileMode) error
	Device() (uint64, error)
	PathInFilesystem() (string, error)
	DetachBeneath(rel string) error
	RemoveAllBeneath(rel string) error
}

// Tree is a detached mount from open_tree (safemount.Tree).
type Tree interface {
	Close() error
	SetReadOnly() error
	SetIDMap(userNamespace *os.File) error
	AttachTo(target Dir) error
	// Detach lazily unmounts the attached tree through its handle, wherever
	// its mount point is now.
	Detach() error
}

// Holder is a process that still uses a file system (safemount.Holder).
type Holder struct {
	PID  int
	Comm string
	// Kind is "fd", "cwd", "root", or "map".
	Kind string
}

// IsMountPoint reports whether path is a mount point in the mount table of
// rc-node's mount namespace.
func IsMountPoint(mounts Mounter, path string) (bool, error) {
	points, err := mounts.MountPoints(path)
	if err != nil {
		return false, fmt.Errorf("read mount table: %w", err)
	}

	return slices.Contains(points, path), nil
}

// IsPathComponent reports whether s is a single path component, so it can
// name a directory below one rc-node opened without leaving it.
func IsPathComponent(s string) bool {
	return s != "" && s != "." && s != ".." && !strings.ContainsAny(s, "/\x00")
}
