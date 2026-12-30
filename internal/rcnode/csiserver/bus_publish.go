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

package csiserver

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/nekomeowww/rc/internal/rcnode/hostmount"
	"github.com/nekomeowww/rc/internal/rcnode/nodestate"
	"github.com/nekomeowww/rc/pkg/safemount"
)

func (s *nodeServer) publish(bus publishBus, target string) error {
	err := os.MkdirAll(s.busesDir, 0o700)
	if err != nil {
		return fmt.Errorf("create bus directories: %w", err)
	}

	busesRoot, err := s.mounts.OpenRoot(s.busesDir)
	if err != nil {
		return fmt.Errorf("open bus directories: %w", err)
	}
	defer func() { _ = busesRoot.Close() }()

	podDir, err := busesRoot.MkdirAllBeneath(bus.podUID, 0o700, 0, 0)
	if err != nil {
		return fmt.Errorf("create bus directory of Pod %s: %w", bus.podUID, err)
	}
	defer func() { _ = podDir.Close() }()

	roleDir, err := podDir.MkdirAllBeneath(bus.role, 0o755, bus.uid, bus.gid)
	if err != nil {
		return fmt.Errorf("create %s bus directory of Pod %s: %w", bus.role, bus.podUID, err)
	}
	defer func() { _ = roleDir.Close() }()

	// NOTICE: the target path belongs to kubelet, which creates its parent;
	// the CSI driver creates the target directory itself.
	err = os.MkdirAll(target, 0o750)
	if err != nil {
		return fmt.Errorf("create target directory: %w", err)
	}

	targetDir, err := s.mounts.OpenRoot(target)
	if err != nil {
		return fmt.Errorf("open target directory: %w", err)
	}
	defer func() { _ = targetDir.Close() }()

	tree, err := s.mounts.CloneTree(roleDir)
	if err != nil {
		return fmt.Errorf("clone bus directory: %w", err)
	}
	defer func() { _ = tree.Close() }()

	err = tree.AttachTo(targetDir)
	if err != nil {
		return fmt.Errorf("attach bus directory at target: %w", err)
	}

	return nil
}

// detachBus detaches every mount below target, deepest first, then target
// itself, and fails when any of them is still in the mount table.
func detachBus(mounts hostmount.Mounter, target string) error {
	points, err := mounts.MountPoints(target)
	if err != nil {
		return fmt.Errorf("read mount table: %w", err)
	}

	children := slices.DeleteFunc(slices.Clone(points), func(p string) bool { return p == target })
	if len(children) > 0 {
		err = detachChildren(mounts, target, children)
		if err != nil {
			return err
		}
	}

	if slices.Contains(points, target) {
		parent, err := mounts.OpenRoot(filepath.Dir(target))
		if err != nil {
			return fmt.Errorf("open target parent: %w", err)
		}

		err = parent.DetachBeneath(filepath.Base(target))
		_ = parent.Close()

		if err != nil && !errors.Is(err, safemount.ErrNotMountPoint) {
			return fmt.Errorf("detach bus volume: %w", err)
		}
	}

	remaining, err := mounts.MountPoints(target)
	if err != nil {
		return fmt.Errorf("read mount table: %w", err)
	}

	if len(remaining) > 0 {
		return errors.New("mounts remain below the bus volume: " + strings.Join(remaining, ", "))
	}

	return nil
}

func detachChildren(mounts hostmount.Mounter, target string, children []string) error {
	// Deepest first, so a parent mount is never detached under a child.
	slices.SortFunc(children, func(a, b string) int {
		return strings.Count(b, "/") - strings.Count(a, "/")
	})

	root, err := mounts.OpenRoot(target)
	if err != nil {
		return fmt.Errorf("open bus volume: %w", err)
	}
	defer func() { _ = root.Close() }()

	for _, child := range children {
		rel, err := filepath.Rel(target, child)
		if err != nil {
			return fmt.Errorf("resolve mount %s below the bus volume: %w", child, err)
		}

		err = root.DetachBeneath(rel)
		if err != nil && !errors.Is(err, safemount.ErrNotMountPoint) {
			return fmt.Errorf("detach mount %s: %w", rel, err)
		}
	}

	return nil
}

func (s *nodeServer) removeBusDirectory(volume nodestate.PublishedVolume) error {
	buses, err := s.mounts.OpenRoot(s.busesDir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}

		return fmt.Errorf("open bus directories: %w", err)
	}
	defer func() { _ = buses.Close() }()

	err = buses.RemoveAllBeneath(path.Join(volume.PodUID, volume.Role))
	if err != nil {
		return fmt.Errorf("remove %s bus directory of Pod %s: %w", volume.Role, volume.PodUID, err)
	}

	// The Pod directory goes once both of its buses are gone; a remaining
	// bus keeps it.
	_ = os.Remove(filepath.Join(s.busesDir, volume.PodUID))

	return nil
}
