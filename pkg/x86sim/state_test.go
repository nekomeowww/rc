//go:build !windows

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

package x86sim

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHasInstalledRuntime(t *testing.T) {
	t.Parallel()

	t.Run("returns false for empty or missing dataDir", func(t *testing.T) {
		t.Parallel()

		assert.False(t, HasInstalledRuntime(""))
		assert.False(t, HasInstalledRuntime("   "))
		assert.False(t, HasInstalledRuntime(filepath.Join(t.TempDir(), "missing")))
	})

	t.Run("recognizes extracted runtime directories and ignores hidden entries and files", func(t *testing.T) {
		t.Parallel()

		dataDir := t.TempDir()
		runtimesDir := filepath.Join(dataDir, "runtimes")
		require.NoError(t, os.MkdirAll(filepath.Join(runtimesDir, ".hidden"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(runtimesDir, "README"), []byte("note"), 0o600))

		assert.False(t, HasInstalledRuntime(dataDir))

		require.NoError(t, os.MkdirAll(filepath.Join(runtimesDir, "iOS-24B91016s"), 0o755))
		assert.True(t, HasInstalledRuntime(dataDir))
	})

	// ROOT CAUSE:
	//
	// An interrupted `x86sim runtime fetch` leaves only
	// <dataDir>/runtimes/<runtime>/download/runtime.aar behind.
	// HasInstalledRuntime counted every runtime directory as installed, so the
	// Device skipped the fetch and `x86sim device create` failed.
	//
	// HasInstalledRuntime now skips a runtime directory whose only entry is the
	// in-progress download/ directory.
	t.Run("ignores runtime directories that only hold an in-progress download", func(t *testing.T) {
		t.Parallel()

		dataDir := t.TempDir()
		runtimeDir := filepath.Join(dataDir, "runtimes", "ios-27.2-24B8117-arm64")
		downloadDir := filepath.Join(runtimeDir, "download")
		require.NoError(t, os.MkdirAll(downloadDir, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(downloadDir, "runtime.aar"), []byte("partial"), 0o600))

		assert.False(t, HasInstalledRuntime(dataDir))

		require.NoError(t, os.MkdirAll(filepath.Join(runtimeDir, "RuntimeRoot"), 0o755))
		assert.True(t, HasInstalledRuntime(dataDir))
	})

	t.Run("ignores symlinked runtime directories that only hold an in-progress download", func(t *testing.T) {
		t.Parallel()

		dataDir := t.TempDir()
		runtimesDir := filepath.Join(dataDir, "runtimes")
		target := filepath.Join(t.TempDir(), "ios-27.2-24B8117-arm64")
		require.NoError(t, os.MkdirAll(filepath.Join(target, "download"), 0o755))
		require.NoError(t, os.MkdirAll(runtimesDir, 0o755))
		require.NoError(t, os.Symlink(target, filepath.Join(runtimesDir, "ios-27.2-24B8117-arm64")))

		assert.False(t, HasInstalledRuntime(dataDir))
	})

	// ROOT CAUSE:
	//
	// EnsureAssetLinks symlinks mounted OCI ImageVolume runtimes into
	// <dataDir>/runtimes/<build>. Because os.ReadDir entry.IsDir returns false
	// for symlinks, HasInstalledRuntime returned false even when a valid
	// runtime directory was symlinked in place.
	//
	// HasInstalledRuntime now resolves symlink entries via os.Stat and treats
	// symlinks to directories as installed runtimes while still rejecting
	// dangling symlinks and symlinks to regular files.
	t.Run("recognizes symlinked runtime directories and rejects dangling or file symlinks", func(t *testing.T) {
		t.Parallel()

		dataDir := t.TempDir()
		runtimesDir := filepath.Join(dataDir, "runtimes")
		require.NoError(t, os.MkdirAll(runtimesDir, 0o755))

		// Dangling symlink -> false.
		require.NoError(t, os.Symlink(filepath.Join(t.TempDir(), "does-not-exist"), filepath.Join(runtimesDir, "iOS-dangling")))
		assert.False(t, HasInstalledRuntime(dataDir))

		// Symlink to regular file -> false.
		regularFile := filepath.Join(t.TempDir(), "runtime.dmg")
		require.NoError(t, os.WriteFile(regularFile, []byte("file"), 0o600))
		require.NoError(t, os.Symlink(regularFile, filepath.Join(runtimesDir, "iOS-file")))
		assert.False(t, HasInstalledRuntime(dataDir))

		// Hidden symlink to directory -> false.
		hiddenTarget := filepath.Join(t.TempDir(), "hidden-runtime")
		require.NoError(t, os.MkdirAll(hiddenTarget, 0o755))
		require.NoError(t, os.Symlink(hiddenTarget, filepath.Join(runtimesDir, ".hidden-link")))
		assert.False(t, HasInstalledRuntime(dataDir))

		// Valid symlink to runtime directory via EnsureAssetLinks -> true.
		mountedRuntime := filepath.Join(t.TempDir(), "mounted-ios-27-2")
		require.NoError(t, os.MkdirAll(mountedRuntime, 0o755))
		require.NoError(t, EnsureAssetLinks([]AssetLink{
			{
				SourcePath: mountedRuntime,
				TargetPath: filepath.Join(runtimesDir, "iOS-24B91016s"),
			},
		}, dataDir))

		assert.True(t, HasInstalledRuntime(dataDir))
	})
}
