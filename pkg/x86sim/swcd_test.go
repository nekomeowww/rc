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
	"encoding/xml"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBuildSpawnCommand(t *testing.T) {
	t.Parallel()

	cli := NewCLI(WithExecutable("/usr/local/bin/x86sim"))
	cmd := cli.BuildSpawnCommand("/bin/launchctl", "bootstrap", "user/1000", "/Volumes/SystemRoot/tmp/com.apple.swcd.plist")

	assert.Equal(t, []string{
		"/usr/local/bin/x86sim",
		"spawn",
		"/bin/launchctl",
		"bootstrap",
		"user/1000",
		"/Volumes/SystemRoot/tmp/com.apple.swcd.plist",
	}, cmd.Args())
}

func TestHasRuntimeSWCD(t *testing.T) {
	t.Parallel()

	t.Run("ReturnsTrueWhenRuntimeShipsSWCD", func(t *testing.T) {
		t.Parallel()

		dataDir := t.TempDir()
		deviceDir := filepath.Join(dataDir, "var", "device-a64-test")
		swcdPath := filepath.Join(dataDir, "runtimes", "ios-27.2-arm64", "RuntimeRoot", "usr", "libexec", "swcd")

		require.NoError(t, os.MkdirAll(deviceDir, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(deviceDir, "runtime"), []byte("ios-27.2-arm64\n"), 0o600))
		require.NoError(t, os.MkdirAll(filepath.Dir(swcdPath), 0o755))
		require.NoError(t, os.WriteFile(swcdPath, []byte("binary"), 0o755))

		assert.True(t, HasRuntimeSWCD(deviceDir, dataDir))
	})

	t.Run("ReturnsFalseWhenRuntimeOmitsSWCD", func(t *testing.T) {
		t.Parallel()

		dataDir := t.TempDir()
		deviceDir := filepath.Join(dataDir, "var", "device-a64-watch")

		require.NoError(t, os.MkdirAll(deviceDir, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(deviceDir, "runtime"), []byte("watchos-27.2-arm64\n"), 0o600))

		assert.False(t, HasRuntimeSWCD(deviceDir, dataDir))
	})

	t.Run("RejectsTraversalRuntimeName", func(t *testing.T) {
		t.Parallel()

		dataDir := t.TempDir()
		deviceDir := filepath.Join(dataDir, "var", "device-a64-bad")

		require.NoError(t, os.MkdirAll(deviceDir, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(deviceDir, "runtime"), []byte("../escape\n"), 0o600))

		assert.False(t, HasRuntimeSWCD(deviceDir, dataDir))
	})
}

func TestRenderSWCDLaunchDaemonPlist(t *testing.T) {
	t.Parallel()

	t.Run("RendersValidXMLWithEscapedLogPath", func(t *testing.T) {
		t.Parallel()

		rendered, err := RenderSWCDLaunchDaemonPlist("/var/lib/device & test/device-a64-sim")
		require.NoError(t, err)

		assert.Contains(t, rendered, "<string>com.apple.swcd</string>")
		assert.Contains(t, rendered, "<key>com.apple.SharedWebCredentials</key>")
		assert.Contains(t, rendered, "<string>/usr/libexec/swcd</string>")
		assert.Contains(t, rendered, "/Volumes/SystemRoot/var/lib/device &amp; test/device-a64-sim/data/var/log/com.apple.swcd.log")

		var parsed any
		require.NoError(t, xml.Unmarshal([]byte(rendered), &parsed), "plist output must be well-formed XML")
	})

	t.Run("RejectsRelativePath", func(t *testing.T) {
		t.Parallel()

		_, err := RenderSWCDLaunchDaemonPlist("relative/device")
		require.ErrorIs(t, err, ErrInvalidArgument)
	})
}

func TestEnsureSWCDLaunchDaemon(t *testing.T) {
	t.Parallel()

	t.Run("WritesPlistAndPreservesExisting", func(t *testing.T) {
		t.Parallel()

		deviceDir := t.TempDir()
		launchDaemonsDir := filepath.Join(deviceDir, "LaunchDaemons")
		require.NoError(t, os.MkdirAll(launchDaemonsDir, 0o755))

		plistPath, present, err := EnsureSWCDLaunchDaemon(deviceDir)
		require.NoError(t, err)
		assert.True(t, present)
		assert.Equal(t, filepath.Join(launchDaemonsDir, "com.apple.swcd.plist"), plistPath)

		content, err := os.ReadFile(plistPath)
		require.NoError(t, err)
		assert.Contains(t, string(content), "<string>com.apple.swcd</string>")

		// Existing plist (for example provided by upstream x86sim) must not be overwritten.
		customContent := []byte("<!-- custom upstream plist -->")
		require.NoError(t, os.WriteFile(plistPath, customContent, 0o600))

		secondPath, secondPresent, err := EnsureSWCDLaunchDaemon(deviceDir)
		require.NoError(t, err)
		assert.True(t, secondPresent)
		assert.Equal(t, plistPath, secondPath)

		preserved, err := os.ReadFile(plistPath)
		require.NoError(t, err)
		assert.Equal(t, customContent, preserved)
	})

	t.Run("ReturnsFalseWhenLaunchDaemonsMissing", func(t *testing.T) {
		t.Parallel()

		deviceDir := t.TempDir()

		plistPath, present, err := EnsureSWCDLaunchDaemon(deviceDir)
		require.NoError(t, err)
		assert.False(t, present)
		assert.Empty(t, plistPath)
	})
}

func TestHasSWCDLaunchdService(t *testing.T) {
	t.Parallel()

	sample := "PID\tStatus\tLabel\n-\t0\tcom.apple.swcd.helper\n42\t0\tcom.apple.swcd\n"

	assert.True(t, hasSWCDLaunchdService(sample))
	assert.False(t, hasSWCDLaunchdService("-\t0\tcom.apple.swcd.helper\n"))
	assert.False(t, hasSWCDLaunchdService(""))
}

// WORKAROUND: Run TestClientEnsureSWCD subtests serially (no t.Parallel).
// Root cause: On Linux, writing a temporary executable script with os.WriteFile
// while a sibling parallel test concurrently calls fork() leaks the write FD
// into the forked child briefly before O_CLOEXEC runs, causing ETXTBSY on exec.
// Reference: https://github.com/golang/go/issues/22315
// Remove when: TestClientEnsureSWCD stops writing executable scripts to disk during tests.
func TestClientEnsureSWCD(t *testing.T) { //nolint:paralleltest // serial: temp script write+exec (golang/go#22315)
	setupSWCDFixture := func(t *testing.T) (string, string) {
		t.Helper()

		dataDir := t.TempDir()
		deviceDir := filepath.Join(dataDir, "var", "device-a64-sim")
		launchDaemonsDir := filepath.Join(deviceDir, "LaunchDaemons")
		swcdBin := filepath.Join(dataDir, "runtimes", "ios-27.2-arm64", "RuntimeRoot", "usr", "libexec", "swcd")

		require.NoError(t, os.MkdirAll(launchDaemonsDir, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(deviceDir, "runtime"), []byte("ios-27.2-arm64\n"), 0o600))
		require.NoError(t, os.MkdirAll(filepath.Dir(swcdBin), 0o755))
		require.NoError(t, os.WriteFile(swcdBin, []byte("swcd"), 0o755))

		return dataDir, deviceDir
	}

	t.Run("BootstrapsWhenMissingAndSkipsWhenAlreadyLoaded", func(t *testing.T) { //nolint:paralleltest // serial: temp script write+exec (golang/go#22315)
		marker := filepath.Join(t.TempDir(), "bootstrapped")
		bin, logPath := writeFakeCLI(t, fmt.Sprintf(`
if [ "$1" = "spawn" ] && [ "$2" = "/bin/launchctl" ] && [ "$3" = "list" ]; then
  if [ -f %q ]; then
    printf -- "-\t0\tcom.apple.swcd\n"
  else
    printf -- "-\t0\tcom.apple.SpringBoard\n"
  fi
  exit 0
fi
if [ "$1" = "spawn" ] && [ "$2" = "/bin/launchctl" ] && [ "$3" = "bootstrap" ]; then
  touch %q
  exit 0
fi
exit 1
`, marker, marker))

		dataDir, deviceDir := setupSWCDFixture(t)
		client := NewClient(
			WithBinaryPath(bin),
			WithDataDir(dataDir),
			WithDeviceDir(deviceDir),
		)

		require.NoError(t, client.EnsureSWCD(context.Background()))
		assert.FileExists(t, filepath.Join(deviceDir, "LaunchDaemons", "com.apple.swcd.plist"))

		expectedGuestPlist := darlingSystemRootPrefix + filepath.ToSlash(filepath.Join(deviceDir, "LaunchDaemons", "com.apple.swcd.plist"))

		logBytes, err := os.ReadFile(logPath)
		require.NoError(t, err)
		assert.Contains(t, string(logBytes), fmt.Sprintf("spawn /bin/launchctl bootstrap %s %s", launchdUserDomain(), expectedGuestPlist))

		// Second call observes com.apple.swcd in launchctl list and does not re-bootstrap.
		require.NoError(t, os.WriteFile(logPath, nil, 0o600))
		require.NoError(t, client.EnsureSWCD(context.Background()))

		secondLog, err := os.ReadFile(logPath)
		require.NoError(t, err)
		assert.NotContains(t, string(secondLog), "bootstrap")
	})

	t.Run("TreatsConcurrentBootstrapRaceAsSuccess", func(t *testing.T) { //nolint:paralleltest // serial: temp script write+exec (golang/go#22315)
		stateFile := filepath.Join(t.TempDir(), "listed")
		bin, _ := writeFakeCLI(t, fmt.Sprintf(`
if [ "$1" = "spawn" ] && [ "$2" = "/bin/launchctl" ] && [ "$3" = "list" ]; then
  if [ -f %q ]; then
    printf -- "-\t0\tcom.apple.swcd\n"
  else
    printf -- "-\t0\tcom.apple.SpringBoard\n"
  fi
  exit 0
fi
if [ "$1" = "spawn" ] && [ "$2" = "/bin/launchctl" ] && [ "$3" = "bootstrap" ]; then
  touch %q
  echo "Bootstrap failed: 37: Operation already in progress" >&2
  exit 37
fi
exit 1
`, stateFile, stateFile))

		dataDir, deviceDir := setupSWCDFixture(t)
		client := NewClient(
			WithBinaryPath(bin),
			WithDataDir(dataDir),
			WithDeviceDir(deviceDir),
		)

		require.NoError(t, client.EnsureSWCD(context.Background()))
	})

	t.Run("ReturnsErrorWhenBootstrapFailsAndServiceNotLoaded", func(t *testing.T) { //nolint:paralleltest // serial: temp script write+exec (golang/go#22315)
		bin, _ := writeFakeCLI(t, `
if [ "$1" = "spawn" ] && [ "$2" = "/bin/launchctl" ] && [ "$3" = "list" ]; then
  printf -- "-\t0\tcom.apple.SpringBoard\n"
  exit 0
fi
if [ "$1" = "spawn" ] && [ "$2" = "/bin/launchctl" ] && [ "$3" = "bootstrap" ]; then
  echo "Bootstrap failed: 5: Input/output error" >&2
  exit 5
fi
exit 1
`)

		dataDir, deviceDir := setupSWCDFixture(t)
		client := NewClient(
			WithBinaryPath(bin),
			WithDataDir(dataDir),
			WithDeviceDir(deviceDir),
		)

		err := client.EnsureSWCD(context.Background())
		require.Error(t, err)
		assert.Contains(t, err.Error(), "bootstrap com.apple.swcd")
	})

	t.Run("NoOpWhenRuntimeLacksSWCD", func(t *testing.T) { //nolint:paralleltest // serial: temp script write+exec (golang/go#22315)
		bin, logPath := writeFakeCLI(t, `exit 1`)
		dataDir := t.TempDir()
		deviceDir := filepath.Join(dataDir, "var", "device-a64-watch")
		require.NoError(t, os.MkdirAll(filepath.Join(deviceDir, "LaunchDaemons"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(deviceDir, "runtime"), []byte("watchos-27.2-arm64\n"), 0o600))

		client := NewClient(
			WithBinaryPath(bin),
			WithDataDir(dataDir),
			WithDeviceDir(deviceDir),
		)

		require.NoError(t, client.EnsureSWCD(context.Background()))
		assert.NoFileExists(t, filepath.Join(deviceDir, "LaunchDaemons", "com.apple.swcd.plist"))
		assert.NoFileExists(t, logPath)
	})
}
