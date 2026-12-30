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
	"path/filepath"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

func TestOpenRoot(t *testing.T) {
	t.Parallel()

	t.Run("opens a directory", func(t *testing.T) {
		t.Parallel()

		dir, err := OpenRoot(t.TempDir())
		require.NoError(t, err)
		require.NoError(t, dir.Close())
		require.NoError(t, dir.Close())
	})

	t.Run("rejects a relative path", func(t *testing.T) {
		t.Parallel()

		_, err := OpenRoot("relative/dir")
		require.ErrorIs(t, err, fs.ErrInvalid)
	})

	t.Run("fails on a missing directory", func(t *testing.T) {
		t.Parallel()

		_, err := OpenRoot(filepath.Join(t.TempDir(), "missing"))
		require.ErrorIs(t, err, fs.ErrNotExist)
	})
}

func TestOpenBeneath(t *testing.T) {
	t.Parallel()

	t.Run("opens a nested directory", func(t *testing.T) {
		t.Parallel()

		base := t.TempDir()
		require.NoError(t, os.MkdirAll(filepath.Join(base, "a", "b"), 0o755))

		dir, err := openRoot(t, base).OpenBeneath("a/b")
		require.NoError(t, err)

		defer func() { _ = dir.Close() }()

		device, err := dir.Device()
		require.NoError(t, err)
		assert.Equal(t, deviceOf(t, base), device)
	})

	t.Run("rejects paths that leave the directory", func(t *testing.T) {
		t.Parallel()

		root := openRoot(t, t.TempDir())
		for _, rel := range []string{"", "/etc", "..", "a/../b", "a/.."} {
			_, err := root.OpenBeneath(rel)
			require.ErrorIs(t, err, fs.ErrInvalid, "rel %q", rel)
		}
	})

	t.Run("rejects a planted symlink to outside", func(t *testing.T) {
		t.Parallel()

		base := t.TempDir()
		outside := t.TempDir()
		require.NoError(t, os.Mkdir(filepath.Join(outside, "sub"), 0o755))
		require.NoError(t, os.Symlink(outside, filepath.Join(base, "link")))

		root := openRoot(t, base)
		_, err := root.OpenBeneath("link")
		require.ErrorIs(t, err, ErrSymlink)
		_, err = root.OpenBeneath("link/sub")
		require.ErrorIs(t, err, ErrSymlink)
	})

	t.Run("rejects a mount point", func(t *testing.T) {
		t.Parallel()

		base := t.TempDir()
		mnt := filepath.Join(base, "mnt")
		require.NoError(t, os.Mkdir(mnt, 0o755))
		mountTmpfs(t, mnt)
		require.NoError(t, os.Mkdir(filepath.Join(mnt, "sub"), 0o755))

		root := openRoot(t, base)
		_, err := root.OpenBeneath("mnt")
		require.ErrorIs(t, err, ErrMountPoint)
		_, err = root.OpenBeneath("mnt/sub")
		require.ErrorIs(t, err, ErrMountPoint)
	})
}

func TestMkdirAllBeneath(t *testing.T) {
	t.Parallel()

	t.Run("creates missing directories with the owner", func(t *testing.T) {
		t.Parallel()

		uid, gid := os.Geteuid(), os.Getegid()
		if realRoot() {
			uid, gid = 1234, 2345
		}

		base := t.TempDir()
		require.NoError(t, os.Mkdir(filepath.Join(base, "a"), 0o755))

		dir, err := openRoot(t, base).MkdirAllBeneath("a/b/c", 0o750, uid, gid)
		require.NoError(t, err)
		require.NoError(t, dir.Close())

		for rel, owner := range map[string]int{
			"a":     os.Geteuid(),
			"a/b":   uid,
			"a/b/c": uid,
		} {
			info, err := os.Stat(filepath.Join(base, rel))
			require.NoError(t, err)
			assert.True(t, info.IsDir(), rel)
			st := info.Sys().(*syscall.Stat_t)
			assert.Equal(t, owner, int(st.Uid), rel)
		}

		info, err := os.Stat(filepath.Join(base, "a/b/c"))
		require.NoError(t, err)
		assert.Equal(t, fs.FileMode(0o750), info.Mode().Perm())
		assert.Equal(t, gid, int(info.Sys().(*syscall.Stat_t).Gid))
	})

	t.Run("returns the directory itself for a dot", func(t *testing.T) {
		t.Parallel()

		base := t.TempDir()
		dir, err := openRoot(t, base).MkdirAllBeneath(".", 0o755, -1, -1)
		require.NoError(t, err)

		defer func() { _ = dir.Close() }()

		device, err := dir.Device()
		require.NoError(t, err)
		assert.Equal(t, deviceOf(t, base), device)
	})

	t.Run("rejects a planted symlink to outside", func(t *testing.T) {
		t.Parallel()

		base := t.TempDir()
		outside := t.TempDir()
		require.NoError(t, os.Symlink(outside, filepath.Join(base, "link")))

		_, err := openRoot(t, base).MkdirAllBeneath("link/x/y", 0o755, -1, -1)
		require.ErrorIs(t, err, ErrSymlink)
		assertEmpty(t, outside)
	})

	t.Run("never creates outside while a component is swapped for a symlink", func(t *testing.T) {
		t.Parallel()

		base := t.TempDir()
		outside := t.TempDir()
		swapped := filepath.Join(base, "a")
		root := openRoot(t, base)

		stop := make(chan struct{})

		var wg sync.WaitGroup
		wg.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
				}

				_ = os.RemoveAll(swapped)
				_ = os.Symlink(outside, swapped)
				_ = os.Remove(swapped)
				_ = os.Mkdir(swapped, 0o755)
			}
		})

		deadline := time.Now().Add(500 * time.Millisecond)
		for time.Now().Before(deadline) {
			dir, err := root.MkdirAllBeneath("a/b/c", 0o755, -1, -1)
			if err == nil {
				_ = dir.Close()
			}
		}

		close(stop)
		wg.Wait()
		assertEmpty(t, outside)
	})
}

func TestWriteFileBeneath(t *testing.T) {
	t.Parallel()

	t.Run("creates and truncates a file", func(t *testing.T) {
		t.Parallel()

		base := t.TempDir()
		require.NoError(t, os.Mkdir(filepath.Join(base, "run"), 0o755))
		root := openRoot(t, base)

		require.NoError(t, root.WriteFileBeneath("run/release", []byte("hello"), 0o640))
		require.NoError(t, root.WriteFileBeneath("run/release", []byte("hi"), 0o640))

		data, err := os.ReadFile(filepath.Join(base, "run/release"))
		require.NoError(t, err)
		assert.Equal(t, "hi", string(data))

		info, err := os.Stat(filepath.Join(base, "run/release"))
		require.NoError(t, err)
		assert.Equal(t, fs.FileMode(0o640), info.Mode().Perm())
	})

	t.Run("rejects a planted symlink to outside", func(t *testing.T) {
		t.Parallel()

		base := t.TempDir()
		outside := t.TempDir()
		target := filepath.Join(outside, "target")
		require.NoError(t, os.WriteFile(target, []byte("keep"), 0o600))
		require.NoError(t, os.Symlink(target, filepath.Join(base, "file")))
		require.NoError(t, os.Symlink(outside, filepath.Join(base, "dir")))

		root := openRoot(t, base)
		require.ErrorIs(t, root.WriteFileBeneath("file", []byte("x"), 0o600), ErrSymlink)
		require.ErrorIs(t, root.WriteFileBeneath("dir/target", []byte("x"), 0o600), ErrSymlink)

		data, err := os.ReadFile(target)
		require.NoError(t, err)
		assert.Equal(t, "keep", string(data))
	})

	t.Run("rejects a planted FIFO without blocking", func(t *testing.T) {
		t.Parallel()

		base := t.TempDir()
		require.NoError(t, unix.Mkfifo(filepath.Join(base, "fifo"), 0o600))

		err := openRoot(t, base).WriteFileBeneath("fifo", []byte("x"), 0o600)
		require.Error(t, err)
	})
}

func TestIsMountPoint(t *testing.T) {
	t.Parallel()

	t.Run("reports a plain directory", func(t *testing.T) {
		t.Parallel()

		assert.False(t, isMounted(t, t.TempDir()))
	})

	t.Run("reports a mount root", func(t *testing.T) {
		t.Parallel()

		mnt := t.TempDir()
		mountTmpfs(t, mnt)

		assert.True(t, isMounted(t, mnt))
	})
}

func TestDevice(t *testing.T) {
	t.Parallel()

	base := t.TempDir()
	device, err := openRoot(t, base).Device()
	require.NoError(t, err)
	assert.Equal(t, deviceOf(t, base), device)
}

func TestDetachBeneath(t *testing.T) {
	t.Parallel()

	t.Run("lazily detaches a mount", func(t *testing.T) {
		t.Parallel()

		base := t.TempDir()
		mnt := filepath.Join(base, "bus", "wt1")
		require.NoError(t, os.MkdirAll(mnt, 0o755))
		mountTmpfs(t, mnt)
		require.NoError(t, os.WriteFile(filepath.Join(mnt, "file"), []byte("data"), 0o600))

		held, err := os.Open(filepath.Join(mnt, "file"))
		require.NoError(t, err)

		defer func() { _ = held.Close() }()

		require.NoError(t, openRoot(t, base).DetachBeneath("bus/wt1"))

		assert.False(t, isMounted(t, mnt))
		assert.Equal(t, deviceOf(t, base), deviceOf(t, mnt))
		_, err = os.Stat(filepath.Join(mnt, "file"))
		require.ErrorIs(t, err, fs.ErrNotExist)

		data := make([]byte, 4)
		_, err = held.Read(data)
		require.NoError(t, err)
		assert.Equal(t, "data", string(data))
	})

	t.Run("detaches only the top of stacked mounts", func(t *testing.T) {
		t.Parallel()

		base := t.TempDir()
		mnt := filepath.Join(base, "wt1")
		require.NoError(t, os.Mkdir(mnt, 0o755))
		mountTmpfs(t, mnt)
		mountTmpfs(t, mnt)

		require.NoError(t, openRoot(t, base).DetachBeneath("wt1"))
		assert.True(t, isMounted(t, mnt))
	})

	t.Run("fails on a directory without a mount", func(t *testing.T) {
		t.Parallel()

		base := t.TempDir()
		require.NoError(t, os.Mkdir(filepath.Join(base, "wt1"), 0o755))

		root := openRoot(t, base)
		require.ErrorIs(t, root.DetachBeneath("wt1"), ErrNotMountPoint)
		require.ErrorIs(t, root.DetachBeneath("."), fs.ErrInvalid)
		require.ErrorIs(t, root.DetachBeneath("missing"), fs.ErrNotExist)
	})

	t.Run("rejects a planted symlink to a mount outside", func(t *testing.T) {
		t.Parallel()

		base := t.TempDir()
		outside := t.TempDir()
		mountTmpfs(t, outside)
		require.NoError(t, os.Symlink(outside, filepath.Join(base, "link")))

		require.ErrorIs(t, openRoot(t, base).DetachBeneath("link"), ErrSymlink)
		assert.True(t, isMounted(t, outside))
	})
}

func TestRemoveAllBeneath(t *testing.T) {
	t.Parallel()

	t.Run("removes a tree without following symlinks", func(t *testing.T) {
		t.Parallel()

		base := t.TempDir()
		outside := t.TempDir()
		keep := filepath.Join(outside, "keep")
		require.NoError(t, os.WriteFile(keep, []byte("keep"), 0o600))

		tree := filepath.Join(base, "tree")
		require.NoError(t, os.MkdirAll(filepath.Join(tree, "a", "b"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(tree, "a", "b", "file"), []byte("x"), 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(tree, "c"), []byte("x"), 0o600))
		require.NoError(t, os.Symlink(outside, filepath.Join(tree, "link")))
		require.NoError(t, os.Mkdir(filepath.Join(tree, "readonly"), 0o500))

		require.NoError(t, openRoot(t, base).RemoveAllBeneath("tree"))

		_, err := os.Lstat(tree)
		require.ErrorIs(t, err, fs.ErrNotExist)
		_, err = os.Stat(keep)
		require.NoError(t, err)
	})

	t.Run("ignores a missing path", func(t *testing.T) {
		t.Parallel()

		root := openRoot(t, t.TempDir())
		require.NoError(t, root.RemoveAllBeneath("missing"))
		require.NoError(t, root.RemoveAllBeneath("missing/child"))
		require.ErrorIs(t, root.RemoveAllBeneath("."), fs.ErrInvalid)
	})

	t.Run("rejects a symlink in a parent component", func(t *testing.T) {
		t.Parallel()

		base := t.TempDir()
		outside := t.TempDir()
		keep := filepath.Join(outside, "keep")
		require.NoError(t, os.WriteFile(keep, []byte("keep"), 0o600))
		require.NoError(t, os.Symlink(outside, filepath.Join(base, "link")))

		root := openRoot(t, base)
		require.ErrorIs(t, root.RemoveAllBeneath("link/keep"), ErrSymlink)
		require.NoError(t, root.RemoveAllBeneath("link"))

		_, err := os.Stat(keep)
		require.NoError(t, err)
		_, err = os.Lstat(filepath.Join(base, "link"))
		require.ErrorIs(t, err, fs.ErrNotExist)
	})

	t.Run("refuses to delete through a mount point", func(t *testing.T) {
		t.Parallel()

		base := t.TempDir()
		mnt := filepath.Join(base, "bus", "sub", "wt1")
		require.NoError(t, os.MkdirAll(mnt, 0o755))
		mountTmpfs(t, mnt)
		worktreeFile := filepath.Join(mnt, "file")
		require.NoError(t, os.WriteFile(worktreeFile, []byte("x"), 0o600))

		root := openRoot(t, base)
		require.ErrorIs(t, root.RemoveAllBeneath("bus"), ErrMountPoint)
		require.ErrorIs(t, root.RemoveAllBeneath("bus/sub/wt1"), ErrMountPoint)

		_, err := os.Stat(worktreeFile)
		require.NoError(t, err)
	})
}

func assertEmpty(t *testing.T, dir string) {
	t.Helper()

	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	assert.Empty(t, entries)
}
