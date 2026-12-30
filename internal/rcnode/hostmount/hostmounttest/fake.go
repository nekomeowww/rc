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

// Package hostmounttest provides an in-memory hostmount.Mounter for the
// tests of rc-node's packages.
package hostmounttest

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/nekomeowww/rc/internal/rcnode/hostmount"
	"github.com/nekomeowww/rc/pkg/safemount"
)

// Device is the device of every directory the fake opens.
const Device = uint64(42)

// Mount is a mount the fake attached.
type Mount struct {
	Source   string
	ReadOnly bool
	IDMap    string
}

// Mkdir is the owner a directory was created with.
type Mkdir struct {
	UID int
	GID int
}

// Mounter models mount points, attaches, and holders in memory. Tests set
// the Fail* and MoveBeforeAttach maps and Holders before the call under
// test, and read the other fields after it.
type Mounter struct {
	mu sync.Mutex
	// Points are the mount points of the fake mount table.
	Points   map[string]bool
	Attached map[string]Mount
	Attaches int
	Mkdirs   map[string]Mkdir
	Files    map[string][]byte
	Removed  []string
	Detached []string
	Holders  map[uint64][]hostmount.Holder
	// HolderTrees are the trees FindHolders was asked about.
	HolderTrees []string
	// FailBeneath fails OpenBeneath of the path, like a planted symlink.
	FailBeneath map[string]error
	// FailDetach fails DetachBeneath of the path.
	FailDetach map[string]error
	// FailAttach fails AttachTo at the path.
	FailAttach map[string]error
	// MoveBeforeAttach renames a mount point to another path between its
	// creation and AttachTo, like a tenant that owns the bus.
	MoveBeforeAttach map[string]string
}

var _ hostmount.Mounter = (*Mounter)(nil)

// New returns a fake whose mount table holds points.
func New(points ...string) *Mounter {
	m := &Mounter{
		Points:           make(map[string]bool),
		Attached:         make(map[string]Mount),
		Mkdirs:           make(map[string]Mkdir),
		Files:            make(map[string][]byte),
		Holders:          make(map[uint64][]hostmount.Holder),
		FailBeneath:      make(map[string]error),
		FailDetach:       make(map[string]error),
		FailAttach:       make(map[string]error),
		MoveBeforeAttach: make(map[string]string),
	}
	for _, p := range points {
		m.Points[p] = true
	}

	return m
}

func (m *Mounter) OpenRoot(path string) (hostmount.Dir, error) {
	return &dir{m: m, path: path}, nil
}

func (m *Mounter) CloneTree(src hostmount.Dir) (hostmount.Tree, error) {
	return &tree{m: m, source: src.(*dir).path}, nil
}

func (m *Mounter) FindHolders(device uint64, root string) ([]hostmount.Holder, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.HolderTrees = append(m.HolderTrees, root)

	return m.Holders[device], nil
}

func (m *Mounter) MountPoints(path string) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	var points []string

	for p := range m.Points {
		if p == path || strings.HasPrefix(p, path+"/") {
			points = append(points, p)
		}
	}

	slices.Sort(points)

	return points, nil
}

// IsMounted reports whether path is in the fake mount table.
func (m *Mounter) IsMounted(path string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()

	return m.Points[path]
}

// Mount adds path to the fake mount table, like a mount made outside
// rc-node.
func (m *Mounter) Mount(path string) {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.Points[path] = true
}

// Unmount removes path from the fake mount table, like kubelet
// unpublishing a volume.
func (m *Mounter) Unmount(path string) {
	m.mu.Lock()
	defer m.mu.Unlock()

	delete(m.Points, path)
}

type dir struct {
	m    *Mounter
	path string
}

func (d *dir) Close() error {
	return nil
}

func (d *dir) OpenBeneath(rel string) (hostmount.Dir, error) {
	full := filepath.Join(d.path, rel)

	err := d.m.FailBeneath[full]
	if err != nil {
		return nil, err
	}

	return &dir{m: d.m, path: full}, nil
}

func (d *dir) MkdirAllBeneath(rel string, _ os.FileMode, uid, gid int) (hostmount.Dir, error) {
	full := filepath.Join(d.path, rel)

	d.m.mu.Lock()
	d.m.Mkdirs[full] = Mkdir{UID: uid, GID: gid}
	d.m.mu.Unlock()

	return &dir{m: d.m, path: full}, nil
}

func (d *dir) WriteFileBeneath(rel string, data []byte, _ os.FileMode) error {
	d.m.mu.Lock()
	defer d.m.mu.Unlock()

	d.m.Files[filepath.Join(d.path, rel)] = data

	return nil
}

func (d *dir) Device() (uint64, error) {
	return Device, nil
}

// PathInFilesystem returns the path of the directory, so every fake volume
// is its own tree of the one fake device.
func (d *dir) PathInFilesystem() (string, error) {
	return d.path, nil
}

func (d *dir) DetachBeneath(rel string) error {
	full := filepath.Join(d.path, rel)

	d.m.mu.Lock()
	defer d.m.mu.Unlock()

	err := d.m.FailDetach[full]
	if err != nil {
		return err
	}

	if !d.m.Points[full] {
		return safemount.ErrNotMountPoint
	}

	// A lazy detach takes the whole tree below the mount point.
	for p := range d.m.Points {
		if p == full || strings.HasPrefix(p, full+"/") {
			delete(d.m.Points, p)
			delete(d.m.Attached, p)
		}
	}

	d.m.Detached = append(d.m.Detached, full)

	return nil
}

func (d *dir) RemoveAllBeneath(rel string) error {
	full := filepath.Join(d.path, rel)

	d.m.mu.Lock()
	defer d.m.mu.Unlock()

	for p := range d.m.Points {
		if p == full || strings.HasPrefix(p, full+"/") {
			return safemount.ErrMountPoint
		}
	}

	d.m.Removed = append(d.m.Removed, full)

	return nil
}

type tree struct {
	m        *Mounter
	source   string
	readOnly bool
	idmap    string
	// attachedAt is where AttachTo put the mount.
	attachedAt string
}

func (t *tree) Close() error {
	return nil
}

func (t *tree) SetReadOnly() error {
	t.readOnly = true

	return nil
}

func (t *tree) SetIDMap(userNamespace *os.File) error {
	t.idmap = userNamespace.Name()

	return nil
}

func (t *tree) AttachTo(target hostmount.Dir) error {
	path := target.(*dir).path

	t.m.mu.Lock()
	defer t.m.mu.Unlock()

	err := t.m.FailAttach[path]
	if err != nil {
		return err
	}

	if moved, ok := t.m.MoveBeforeAttach[path]; ok {
		path = moved
	}

	t.attachedAt = path
	t.m.Points[path] = true
	t.m.Attached[path] = Mount{Source: t.source, ReadOnly: t.readOnly, IDMap: t.idmap}
	t.m.Attaches++

	return nil
}

func (t *tree) Detach() error {
	t.m.mu.Lock()
	defer t.m.mu.Unlock()

	delete(t.m.Points, t.attachedAt)
	delete(t.m.Attached, t.attachedAt)
	t.m.Detached = append(t.m.Detached, t.attachedAt)

	return nil
}
