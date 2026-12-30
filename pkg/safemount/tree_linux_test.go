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
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

// attachClone clones src, lets configure change the clone, and attaches it on
// a new directory below a bus directory, as rc-node does.
func attachClone(t *testing.T, src *Dir, configure func(*Tree) error) string {
	t.Helper()

	bus := t.TempDir()
	target, err := openRoot(t, bus).MkdirAllBeneath("wt1", 0o755, -1, -1)
	require.NoError(t, err)

	defer func() { _ = target.Close() }()

	tree, err := CloneTree(src)
	require.NoError(t, err)

	defer func() { _ = tree.Close() }()

	if configure != nil {
		err := configure(tree)
		if err != nil {
			t.Skip("kernel refused to configure the clone: " + err.Error())
		}
	}

	require.NoError(t, tree.AttachTo(target))

	mounted := filepath.Join(bus, "wt1")
	t.Cleanup(func() { _ = unix.Unmount(mounted, unix.MNT_DETACH) })

	return mounted
}

func TestCloneTree(t *testing.T) {
	t.Parallel()

	t.Run("attaches a writable clone", func(t *testing.T) {
		t.Parallel()

		src := t.TempDir()
		mountTmpfs(t, src)
		require.NoError(t, os.WriteFile(filepath.Join(src, "file"), []byte("data"), 0o600))

		mounted := attachClone(t, openRoot(t, src), nil)

		assert.True(t, isMounted(t, mounted))
		data, err := os.ReadFile(filepath.Join(mounted, "file"))
		require.NoError(t, err)
		assert.Equal(t, "data", string(data))

		require.NoError(t, os.WriteFile(filepath.Join(mounted, "new"), []byte("new"), 0o600))
		data, err = os.ReadFile(filepath.Join(src, "new"))
		require.NoError(t, err)
		assert.Equal(t, "new", string(data))
	})

	t.Run("attaches a read-only clone", func(t *testing.T) {
		t.Parallel()

		src := t.TempDir()
		mountTmpfs(t, src)
		require.NoError(t, os.WriteFile(filepath.Join(src, "file"), []byte("data"), 0o600))

		mounted := attachClone(t, openRoot(t, src), func(tree *Tree) error {
			require.NoError(t, tree.SetReadOnly())

			return nil
		})

		_, err := os.ReadFile(filepath.Join(mounted, "file"))
		require.NoError(t, err)
		err = os.WriteFile(filepath.Join(mounted, "new"), []byte("new"), 0o600)
		require.ErrorIs(t, err, unix.EROFS)
		require.NoError(t, os.WriteFile(filepath.Join(src, "new"), []byte("new"), 0o600))
	})

	t.Run("clones a sub path", func(t *testing.T) {
		t.Parallel()

		src := t.TempDir()
		mountTmpfs(t, src)
		require.NoError(t, os.MkdirAll(filepath.Join(src, "worktrees", "linked"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(src, "worktrees", "linked", "file"), []byte("x"), 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(src, "other"), []byte("x"), 0o600))

		linked, err := openRoot(t, src).OpenBeneath("worktrees/linked")
		require.NoError(t, err)

		defer func() { _ = linked.Close() }()

		mounted := attachClone(t, linked, nil)

		_, err = os.Stat(filepath.Join(mounted, "file"))
		require.NoError(t, err)
		_, err = os.Stat(filepath.Join(mounted, "other"))
		require.ErrorIs(t, err, fs.ErrNotExist)
	})

	t.Run("idmaps the clone", func(t *testing.T) {
		t.Parallel()
		requireMounts(t)
		if !realRoot() {
			t.Skip("idmapped mounts need root in the initial user namespace")
		}

		const hostID = 100000

		src := t.TempDir()
		mountTmpfs(t, src)
		require.NoError(t, os.WriteFile(filepath.Join(src, "file"), []byte("x"), 0o600))

		userNamespace := openUserNamespace(t, hostID)
		mounted := attachClone(t, openRoot(t, src), func(tree *Tree) error {
			return tree.SetIDMap(userNamespace)
		})

		info, err := os.Stat(filepath.Join(mounted, "file"))
		require.NoError(t, err)
		assert.Equal(t, uint32(hostID), info.Sys().(*syscall.Stat_t).Uid)
	})
}

func TestTreeClose(t *testing.T) {
	t.Parallel()
	requireMounts(t)

	src := t.TempDir()
	mountTmpfs(t, src)

	tree, err := CloneTree(openRoot(t, src))
	require.NoError(t, err)
	require.NoError(t, tree.Close())
	require.NoError(t, tree.Close())
	require.ErrorIs(t, tree.AttachTo(openRoot(t, t.TempDir())), unix.EBADF)
}

func TestTreeDetach(t *testing.T) {
	t.Parallel()

	t.Run("detaches an attached clone", func(t *testing.T) {
		t.Parallel()
		requireMounts(t)

		src := t.TempDir()
		mountTmpfs(t, src)
		target := t.TempDir()

		tree, err := CloneTree(openRoot(t, src))
		require.NoError(t, err)
		t.Cleanup(func() { _ = tree.Close() })
		require.NoError(t, tree.AttachTo(openRoot(t, target)))
		require.True(t, isMounted(t, target))

		require.NoError(t, tree.Detach())
		assert.False(t, isMounted(t, target))
	})

	t.Run("detaches a clone whose target was renamed before the attach", func(t *testing.T) {
		t.Parallel()
		requireMounts(t)

		src := t.TempDir()
		mountTmpfs(t, src)
		bus := t.TempDir()
		require.NoError(t, os.Mkdir(filepath.Join(bus, "planned"), 0o755))

		target := openRoot(t, filepath.Join(bus, "planned"))
		// The tenant renames the mount point after rc-node opened it.
		require.NoError(t, os.Rename(filepath.Join(bus, "planned"), filepath.Join(bus, "moved")))

		tree, err := CloneTree(openRoot(t, src))
		require.NoError(t, err)
		t.Cleanup(func() { _ = tree.Close() })
		require.NoError(t, tree.AttachTo(target))
		t.Cleanup(func() { _ = unix.Unmount(filepath.Join(bus, "moved"), unix.MNT_DETACH) })

		require.True(t, isMounted(t, filepath.Join(bus, "moved")), "the mount follows the renamed directory")

		require.NoError(t, tree.Detach())
		assert.False(t, isMounted(t, filepath.Join(bus, "moved")))
	})
}

// openUserNamespace starts a process in a new user namespace that maps IDs 0
// to 65535 to hostID and up, and opens its namespace file.
func openUserNamespace(t *testing.T, hostID int) *os.File {
	t.Helper()

	cmd := exec.Command("sleep", "60")
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Cloneflags: syscall.CLONE_NEWUSER,
		UidMappings: []syscall.SysProcIDMap{{
			ContainerID: 0,
			HostID:      hostID,
			Size:        65536,
		}},
		GidMappings: []syscall.SysProcIDMap{{
			ContainerID: 0,
			HostID:      hostID,
			Size:        65536,
		}},
	}
	err := cmd.Start()
	if err != nil {
		t.Skip("could not create a user namespace: " + err.Error())
	}

	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})

	file, err := os.Open("/proc/" + strconv.Itoa(cmd.Process.Pid) + "/ns/user")
	require.NoError(t, err)
	t.Cleanup(func() { _ = file.Close() })

	return file
}
