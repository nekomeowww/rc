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
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func writeFakeCLI(t *testing.T, scriptBody string) (string, string) {
	t.Helper()

	dir := t.TempDir()
	logPath := filepath.Join(dir, "invocations.log")
	binPath := filepath.Join(dir, "fake-x86sim.sh")

	content := "#!/bin/sh\n" +
		"echo \"$*\" >> \"" + logPath + "\"\n" +
		scriptBody + "\n"

	require.NoError(t, os.WriteFile(binPath, []byte(content), 0o700))

	return binPath, logPath
}

// WORKAROUND: Run TestClient subtests serially (no t.Parallel).
// Root cause: On Linux, writing a temporary executable script with os.WriteFile
// while a sibling parallel test concurrently calls fork() leaks the write FD
// into the forked child briefly before O_CLOEXEC runs, causing ETXTBSY on exec.
// Reference: https://github.com/golang/go/issues/22315
// Remove when: TestClient stops writing executable scripts to disk during tests.
func TestClient(t *testing.T) {
	t.Run("executes version, provisioning, fidelity, and hardware commands", func(t *testing.T) { //nolint:paralleltest // serial: temp script write+exec (golang/go#22315)
		bin, logPath := writeFakeCLI(t, `
case "$1" in
  version)
    echo "warning: stderr noise" >&2
    echo "x86Sim 0.18.0 (Darling buildA, nonroot mode)"
    ;;
  runtime)
    mkdir -p "$X86SIM_DATA/runtimes/iOS-$3"
    ;;
  device)
    dir="$X86SIM_DATA/var/device-a64-duo"
    mkdir -p "$dir"
    echo "iPhone Duo" > "$dir/model"
    echo "ios-27.2" > "$dir/runtime"
    echo "$dir"
    ;;
  fidelity|wait|ctl|aot)
    ;;
  *)
    echo "unknown: $*" >&2
    exit 1
    ;;
esac
`)

		dataDir := filepath.Join(t.TempDir(), "data")
		cacheDir := filepath.Join(t.TempDir(), "cache")

		client := NewClient(
			WithBinaryPath(bin),
			WithDataDir(dataDir),
			WithCacheDir(cacheDir),
		)

		ver, err := client.QueryVersion(context.Background())
		require.NoError(t, err)
		assert.Equal(t, "x86Sim 0.18.0 (Darling buildA, nonroot mode)", ver)

		require.NoError(t, client.FetchRuntime(context.Background(), "24A00001"))
		assert.True(t, HasInstalledRuntime(dataDir))

		createdDir, err := client.CreateDevice(context.Background(), "iPhone Duo", "duo")
		require.NoError(t, err)
		assert.Equal(t, filepath.Join(dataDir, "var", "device-a64-duo"), createdDir)
		assert.True(t, HasProvisionedDevice(createdDir))

		client.SetDeviceDir(createdDir)
		require.NoError(t, client.SetFidelity(context.Background(), FidelityHigh))
		require.NoError(t, client.WaitHome(context.Background(), 30*time.Second))
		require.NoError(t, client.PressButton(context.Background(), ButtonHome, 0))
		require.NoError(t, client.SetHingeAngle(context.Background(), 0, DefaultHingeAnimation))
		require.NoError(t, client.SetOrientation(context.Background(), OrientationLandscapeLeft))

		logBytes, err := os.ReadFile(logPath)
		require.NoError(t, err)

		logText := string(logBytes)
		assert.Contains(t, logText, "runtime fetch 24A00001")
		assert.Contains(t, logText, "device create --model iPhone Duo duo")
		assert.Contains(t, logText, "fidelity high")
		assert.Contains(t, logText, "wait home 30")
		assert.Contains(t, logText, "ctl simtouch button home")
		assert.Contains(t, logText, "ctl simtouch raw hinge 0 300")
		assert.Contains(t, logText, "ctl simtouch orientation landscapeLeft")
	})

	t.Run("lists runtimes through runtime list --json", func(t *testing.T) { //nolint:paralleltest // serial: temp script write+exec (golang/go#22315)
		bin, logPath := writeFakeCLI(t, `
if [ "$1 $2 $3 $4" = "runtime list ios --json" ]; then
  echo '{"schema":1,"runtimes":[{"version":"27.2","build":"24B8117","platform":"ios","downloaded":false}]}'
  exit 0
fi
echo "unknown: $*" >&2
exit 1
`)
		client := NewClient(WithBinaryPath(bin))

		runtimes, err := client.ListRuntimes(context.Background(), PlatformIOS)
		require.NoError(t, err)
		require.Len(t, runtimes, 1)
		assert.Equal(t, "24B8117", runtimes[0].Build)
		assert.False(t, runtimes[0].Downloaded)

		logBytes, err := os.ReadFile(logPath)
		require.NoError(t, err)
		assert.Contains(t, string(logBytes), "runtime list ios --json")
	})

	t.Run("returns runtime list process and decode errors", func(t *testing.T) { //nolint:paralleltest // serial: temp script write+exec (golang/go#22315)
		failing, _ := writeFakeCLI(t, `
echo "unknown flag: --json" >&2
exit 2
`)
		_, err := NewClient(WithBinaryPath(failing)).ListRuntimes(context.Background(), PlatformIOS)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "unknown flag: --json")

		plain, _ := writeFakeCLI(t, `
echo "iOS 27.2 (24B8117) 8.3 GB"
`)
		_, err = NewClient(WithBinaryPath(plain)).ListRuntimes(context.Background(), PlatformIOS)
		require.Error(t, err)
	})

	t.Run("clears stale Darling prefix caches when version changes while keeping AOT cache", func(t *testing.T) {
		bin, _ := writeFakeCLI(t, `
if [ "$1" = "version" ]; then
  echo "$FAKE_X86SIM_VERSION"
  exit 0
fi
exit 0
`)
		cacheDir := filepath.Join(t.TempDir(), "cache")
		prefixDir := filepath.Join(cacheDir, "a64prefix-duo")
		aotDir := filepath.Join(cacheDir, "jc-24B91016s")

		require.NoError(t, os.MkdirAll(prefixDir, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(prefixDir, "old"), []byte("old"), 0o600))
		require.NoError(t, os.MkdirAll(aotDir, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(aotDir, "profile"), []byte("keep"), 0o600))

		t.Setenv("FAKE_X86SIM_VERSION", "x86Sim 0.18.0 (Darling buildA, nonroot mode)")

		client := NewClient(
			WithBinaryPath(bin),
			WithCacheDir(cacheDir),
		)

		require.NoError(t, client.ReconcileCacheVersion(context.Background()))
		assert.NoDirExists(t, prefixDir)
		assert.FileExists(t, filepath.Join(aotDir, "profile"))

		// Recreate prefix for same version; second check preserves it.
		require.NoError(t, os.MkdirAll(prefixDir, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(prefixDir, "fresh"), []byte("v18"), 0o600))
		require.NoError(t, client.ReconcileCacheVersion(context.Background()))
		assert.FileExists(t, filepath.Join(prefixDir, "fresh"))

		// Version bump clears prefix and updates stamp.
		t.Setenv("FAKE_X86SIM_VERSION", "x86Sim 0.19.0 (Darling buildB, nonroot mode)")
		require.NoError(t, client.ReconcileCacheVersion(context.Background()))
		assert.NoDirExists(t, prefixDir)

		stampBytes, err := os.ReadFile(filepath.Join(cacheDir, versionStampFile))
		require.NoError(t, err)
		assert.Equal(t, "x86Sim 0.19.0 (Darling buildB, nonroot mode)", strings.TrimSpace(string(stampBytes)))
	})

	t.Run("redirects legacy asset links into X86SIM_DATA and preserves bounded error tail", func(t *testing.T) { //nolint:paralleltest // serial: temp script write+exec (golang/go#22315)
		dataDir := filepath.Join(t.TempDir(), "x86sim")
		assetSrc := filepath.Join(t.TempDir(), "applesim")
		require.NoError(t, os.MkdirAll(assetSrc, 0o755))

		err := EnsureAssetLinks([]AssetLink{
			{
				SourcePath: assetSrc,
				TargetPath: legacyDataPrefix + "/applesim",
			},
		}, dataDir)
		require.NoError(t, err)

		linkTarget, err := os.Readlink(filepath.Join(dataDir, "applesim"))
		require.NoError(t, err)
		assert.Equal(t, assetSrc, linkTarget)

		emittedBytes := MaxCLIOutputBytes * 3
		bin, _ := writeFakeCLI(t, `
head -c `+strconv.Itoa(emittedBytes)+` /dev/zero | tr '\0' 'A' >&2
printf 'FINAL_FAILURE_MARKER\n' >&2
exit 1
`)
		client := NewClient(WithBinaryPath(bin))
		err = client.PressButton(context.Background(), ButtonHome, 0)
		require.Error(t, err)
		assert.NotContains(t, err.Error(), bin)
		assert.LessOrEqual(t, len(err.Error()), MaxCLIOutputBytes+256)
		assert.Less(t, len(err.Error()), emittedBytes)
		assert.Contains(t, err.Error(), "x86sim ctl failed")
		assert.Contains(t, err.Error(), "FINAL_FAILURE_MARKER")
	})
}
