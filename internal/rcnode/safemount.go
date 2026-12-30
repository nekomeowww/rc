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
	"fmt"
	"os"

	"github.com/moby/sys/mountinfo"

	"github.com/nekomeowww/rc/pkg/safemount"
)

func newMounter() mounter {
	return safeMounter{}
}

// safeMounter is the production mounter: pkg/safemount for every mount
// operation, and the mount table of rc-node's mount namespace. On systems
// other than Linux every safemount operation fails with
// errors.ErrUnsupported.
type safeMounter struct{}

func (safeMounter) OpenRoot(path string) (dirHandle, error) {
	opened, err := safemount.OpenRoot(path)
	if err != nil {
		return nil, err
	}

	return safeDir{dir: opened}, nil
}

func (safeMounter) CloneTree(src dirHandle) (treeHandle, error) {
	cloned, err := safemount.CloneTree(src.(safeDir).dir)
	if err != nil {
		return nil, err
	}

	return safeTree{tree: cloned}, nil
}

func (safeMounter) FindHolders(device uint64, root string) ([]holder, error) {
	var opts []safemount.Option
	if root != "" {
		opts = append(opts, safemount.WithinTree(root))
	}

	found, err := safemount.FindHolders(device, opts...)
	if err != nil {
		return nil, err
	}

	// NOTICE: FindHolders counts the calling process too; rc-node closes its
	// own handles on a source before it detaches, so its own entries are
	// not holders of the guest view.
	self := os.Getpid()
	holders := make([]holder, 0, len(found))

	for _, h := range found {
		if h.PID != self {
			holders = append(holders, holder{PID: h.PID, Comm: h.Comm, Kind: h.Kind})
		}
	}

	return holders, nil
}

func (safeMounter) MountPoints(path string) ([]string, error) {
	return mountPointsBelow(path)
}

type safeDir struct {
	dir *safemount.Dir
}

func (d safeDir) Close() error {
	return d.dir.Close()
}

func (d safeDir) OpenBeneath(rel string) (dirHandle, error) {
	opened, err := d.dir.OpenBeneath(rel)
	if err != nil {
		return nil, err
	}

	return safeDir{dir: opened}, nil
}

func (d safeDir) MkdirAllBeneath(rel string, mode os.FileMode, uid, gid int) (dirHandle, error) {
	created, err := d.dir.MkdirAllBeneath(rel, mode, uid, gid)
	if err != nil {
		return nil, err
	}

	return safeDir{dir: created}, nil
}

func (d safeDir) WriteFileBeneath(rel string, data []byte, mode os.FileMode) error {
	return d.dir.WriteFileBeneath(rel, data, mode)
}

func (d safeDir) Device() (uint64, error) {
	return d.dir.Device()
}

func (d safeDir) PathInFilesystem() (string, error) {
	return d.dir.PathInFilesystem()
}

func (d safeDir) DetachBeneath(rel string) error {
	return d.dir.DetachBeneath(rel)
}

func (d safeDir) RemoveAllBeneath(rel string) error {
	return d.dir.RemoveAllBeneath(rel)
}

type safeTree struct {
	tree *safemount.Tree
}

func (t safeTree) Close() error {
	return t.tree.Close()
}

func (t safeTree) SetReadOnly() error {
	return t.tree.SetReadOnly()
}

func (t safeTree) SetIDMap(userNamespace *os.File) error {
	return t.tree.SetIDMap(userNamespace)
}

func (t safeTree) AttachTo(target dirHandle) error {
	return t.tree.AttachTo(target.(safeDir).dir)
}

func (t safeTree) Detach() error {
	return t.tree.Detach()
}

// mountPointsBelow reads the mount table of rc-node's mount namespace.
func mountPointsBelow(path string) ([]string, error) {
	mounts, err := mountinfo.GetMounts(mountinfo.PrefixFilter(path))
	if err != nil {
		return nil, fmt.Errorf("read mount table: %w", err)
	}

	points := make([]string, 0, len(mounts))
	for _, m := range mounts {
		points = append(points, m.Mountpoint)
	}

	return points, nil
}
