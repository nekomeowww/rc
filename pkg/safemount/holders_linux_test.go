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
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

// holderCwd is the Holder.Kind of a process whose working directory is in
// the file system.
const holderCwd = "cwd"

// holderComm is the command the holder test processes run.
const holderComm = "sleep"

func startSleep(t *testing.T, dir string, files ...*os.File) int {
	t.Helper()

	cmd := exec.Command(holderComm, "60")
	cmd.Dir = dir
	cmd.ExtraFiles = files
	require.NoError(t, cmd.Start())
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})

	return cmd.Process.Pid
}

func TestFindHolders(t *testing.T) {
	t.Parallel()

	t.Run("finds processes on a mounted file system", func(t *testing.T) {
		t.Parallel()

		mnt := t.TempDir()
		mountTmpfs(t, mnt)
		file, err := os.Create(filepath.Join(mnt, "file"))
		require.NoError(t, err)

		inside := startSleep(t, mnt)
		withFile := startSleep(t, t.TempDir(), file)
		outside := startSleep(t, t.TempDir())
		require.NoError(t, file.Close())

		holders, err := FindHolders(deviceOf(t, mnt))
		require.NoError(t, err)

		assert.Contains(t, holders, Holder{PID: inside, Comm: holderComm, Kind: holderCwd})
		assert.Contains(t, holders, Holder{PID: withFile, Comm: holderComm, Kind: "fd"})

		for _, holder := range holders {
			assert.NotEqual(t, outside, holder.PID)
			assert.NotEqual(t, os.Getpid(), holder.PID)
		}
	})

	// ROOT CAUSE:
	//
	// FindHolders matched processes by st_dev alone. Directory-backed
	// volumes (hostpath, local-path, NFS sub directories) share one file
	// system, so every process working anywhere on that disk held every
	// claim on it, and a hot unmount stayed Busy for good in the Kind e2e
	// suite.
	//
	// WithinTree limits holders to files at or below the claim directory of
	// the file system, read from the mount ID of each file and the root of
	// that mount in the holder's mountinfo.
	t.Run("finds only processes inside a tree of a shared file system", func(t *testing.T) {
		t.Parallel()

		mnt := t.TempDir()
		mountTmpfs(t, mnt)
		require.NoError(t, os.MkdirAll(filepath.Join(mnt, "claim", "sub"), 0o755))
		require.NoError(t, os.MkdirAll(filepath.Join(mnt, "other"), 0o755))
		require.NoError(t, os.MkdirAll(filepath.Join(mnt, "claimed"), 0o755))

		// The bind mount exposes the claim directory, as kubelet publishes a
		// directory-backed volume.
		bound := filepath.Join(mnt, "claimed")
		require.NoError(t, unix.Mount(filepath.Join(mnt, "claim"), bound, "", unix.MS_BIND, ""))
		t.Cleanup(func() { _ = unix.Unmount(bound, unix.MNT_DETACH) })

		claim := openRoot(t, bound)
		root, err := claim.PathInFilesystem()
		require.NoError(t, err)
		assert.Equal(t, "/claim", root)
		require.NoError(t, claim.Close())

		throughBind := startSleep(t, filepath.Join(bound, "sub"))
		direct := startSleep(t, filepath.Join(mnt, "claim"))
		sibling := startSleep(t, filepath.Join(mnt, "other"))
		file, err := os.Create(filepath.Join(mnt, "other", "file"))
		require.NoError(t, err)
		siblingFile := startSleep(t, t.TempDir(), file)
		require.NoError(t, file.Close())

		holders, err := FindHolders(deviceOf(t, mnt), WithinTree(root))
		require.NoError(t, err)

		assert.Contains(t, holders, Holder{PID: throughBind, Comm: holderComm, Kind: holderCwd})
		assert.Contains(t, holders, Holder{PID: direct, Comm: holderComm, Kind: holderCwd})

		for _, holder := range holders {
			assert.NotEqual(t, sibling, holder.PID, "a sibling directory is outside the claim")
			assert.NotEqual(t, siblingFile, holder.PID, "a file in a sibling directory is outside the claim")
		}
	})

	t.Run("reads a proc root", func(t *testing.T) {
		t.Parallel()

		target := t.TempDir()
		targetFile := filepath.Join(target, "file")
		require.NoError(t, os.WriteFile(targetFile, []byte("x"), 0o600))
		device := deviceOf(t, target)
		mapsDevice := strconv.FormatUint(uint64(unix.Major(device)), 16) + ":" + strconv.FormatUint(uint64(unix.Minor(device)), 16)

		proc := t.TempDir()
		require.NoError(t, os.MkdirAll(filepath.Join(proc, "100"), 0o755))
		require.NoError(t, os.Symlink(target, filepath.Join(proc, "100", holderCwd)))
		require.NoError(t, os.Symlink("/missing-root", filepath.Join(proc, "100", "root")))
		require.NoError(t, os.WriteFile(filepath.Join(proc, "100", "comm"), []byte("worker\n"), 0o600))
		// A process that exited during the scan leaves an empty directory.
		require.NoError(t, os.MkdirAll(filepath.Join(proc, "200"), 0o755))
		require.NoError(t, os.MkdirAll(filepath.Join(proc, "300", "fd"), 0o755))
		require.NoError(t, os.Symlink(targetFile, filepath.Join(proc, "300", "fd", "3")))
		require.NoError(t, os.Symlink("/missing", filepath.Join(proc, "300", "fd", "4")))
		require.NoError(t, os.WriteFile(filepath.Join(proc, "300", "maps"), []byte(
			"7f0000000000-7f0000001000 rw-p 00000000 "+mapsDevice+" 0 \n"+
				"00400000-00452000 r-xp 00000000 "+mapsDevice+" 1234 "+targetFile+"\n",
		), 0o600))
		require.NoError(t, os.Symlink("100", filepath.Join(proc, "self")))

		holders, err := FindHolders(device, WithProcRoot(proc))
		require.NoError(t, err)
		assert.ElementsMatch(t, []Holder{
			{PID: 100, Comm: "worker", Kind: holderCwd},
			{PID: 300, Kind: "fd"},
			{PID: 300, Kind: "map"},
		}, holders)
	})

	t.Run("fails on a missing proc root", func(t *testing.T) {
		t.Parallel()

		_, err := FindHolders(0, WithProcRoot(filepath.Join(t.TempDir(), "missing")))
		require.Error(t, err)
	})
}
