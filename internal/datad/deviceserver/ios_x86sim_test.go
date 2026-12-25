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

package deviceserver

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/utils/ptr"

	devicev1alpha1 "github.com/nekomeowww/rc/apis/sdk/go/datad/device/v1alpha1"
	"github.com/nekomeowww/rc/internal/testutil/nettest"
	"github.com/nekomeowww/rc/pkg/x86sim"
)

func writeFakeX86Sim(t *testing.T, scriptBody string) (string, string) {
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

const defaultFakeX86SimBody = `
case "$1" in
  ctl)
    if [ "$2" = "boot" ] && [ "$3" != "--stop" ]; then
      trap 'exit 0' TERM INT
      sleep 30 &
      wait $!
    fi
    exit 0
    ;;
  serve)
    trap 'exit 0' TERM INT
    sleep 30 &
    wait $!
    ;;
  runtime)
    if [ "$2" = "fetch" ] && [ -n "$X86SIM_DATA" ]; then
      mkdir -p "$X86SIM_DATA/runtimes/iOS-$3"
    fi
    exit 0
    ;;
  device)
    if [ "$2" = "create" ] && [ -n "$X86SIM_DATA" ]; then
      slug=""
      for arg in "$@"; do slug="$arg"; done
      dir="$X86SIM_DATA/var/device-a64-$slug"
      mkdir -p "$dir"
      echo "iPhone" > "$dir/model"
      echo "ios-27.2" > "$dir/runtime"
      echo "$dir"
    fi
    exit 0
    ;;
  version)
    echo "${FAKE_X86SIM_VERSION:-x86Sim 0.18.0 (Darling testbuild, nonroot mode)}"
    exit 0
    ;;
  fidelity|wait)
    exit 0
    ;;
  *)
    echo "unknown command: $*" >&2
    exit 1
    ;;
esac
`

const (
	testRuntimeModel = "iPhone 17"
	testRuntimeBuild = "24B8117"
)

// fakeX86SimRuntimeListBody returns a fake x86sim script whose
// `runtime list ios --json` reports build 24B8117 with the given downloaded
// flag until `runtime fetch` unpacks it, and whose `device create` fails like
// x86sim does while no runtime is unpacked.
func fakeX86SimRuntimeListBody(downloaded bool) string {
	return `
listed=` + strconv.FormatBool(downloaded) + `
if [ -d "$X86SIM_DATA/runtimes/ios-27.2-24B8117-arm64/RuntimeRoot" ]; then
  listed=true
fi
case "$1 $2" in
  "runtime list")
    printf '{"schema":1,"runtimes":[{"version":"27.2","build":"24B8117","name":"iOS 27.2 Simulator Runtime","gb":8.3,"platform":"ios","beta":false,"alt_of":"","downloaded":%s}]}\n' "$listed"
    exit 0
    ;;
  "runtime fetch")
    mkdir -p "$X86SIM_DATA/runtimes/ios-27.2-$3-arm64/RuntimeRoot"
    exit 0
    ;;
  "device create")
    if [ "$listed" != true ] && ! ls -d "$X86SIM_DATA"/runtimes/*/RuntimeRoot >/dev/null 2>&1; then
      echo "needs a iOS runtime that supports it in runtimes/" >&2
      exit 1
    fi
    ;;
esac
` + defaultFakeX86SimBody
}

func readInvocations(t *testing.T, logPath string) string {
	t.Helper()

	logBytes, err := os.ReadFile(logPath)
	require.NoError(t, err)

	return string(logBytes)
}

// lockedBuffer serializes writes from the driver and its child process copiers.
type lockedBuffer struct {
	mu  sync.Mutex
	buf strings.Builder
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	return l.buf.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()

	return l.buf.String()
}

// WORKAROUND: Run TestX86SimDriver and its subtests serially (no t.Parallel).
// Root cause: On Linux, writing a temporary executable script with os.WriteFile
// while a sibling parallel test concurrently calls fork() leaks the write FD
// into the forked child briefly before O_CLOEXEC runs, causing ETXTBSY on exec.
// Reference: https://github.com/golang/go/issues/22315
// Remove when: TestX86SimDriver stops writing executable scripts to disk during tests.
// boundPort returns the port of a loopback address from nettest.
func boundPort(t *testing.T, addr string) int32 {
	t.Helper()

	_, port, err := net.SplitHostPort(addr)
	require.NoError(t, err)

	parsed, err := strconv.ParseInt(port, 10, 32)
	require.NoError(t, err)

	return int32(parsed)
}

func TestX86SimDriver(t *testing.T) {
	// ROOT CAUSE:
	//
	// Start previously spawned the guest via exec.CommandContext(ctx, bin, args...),
	// binding the long-lived simulator process to the incoming Start RPC context.
	// As soon as the Start RPC returned and its context was canceled, Go killed the guest.
	//
	// Start now spawns the guest with a detached exec.Cmd + Setpgid and a reaper goroutine,
	// so canceling the Start context does not kill the guest.
	t.Run("guest survives after Start context cancellation", func(t *testing.T) { //nolint:paralleltest // serial: temp script write+exec (golang/go#22315)
		bin, _ := writeFakeX86Sim(t, defaultFakeX86SimBody)
		drv := NewX86SimDriver(X86SimDriverConfig{
			Model:      "iPhone 16",
			BinaryPath: bin,
		})
		t.Cleanup(func() {
			_, _ = drv.Stop(context.Background(), WithForce())
		})

		startCtx, cancel := context.WithCancel(context.Background())
		state, err := drv.Start(startCtx)
		require.NoError(t, err)
		assert.Equal(t, devicev1alpha1.GuestState_GUEST_STATE_RUNNING, state)

		cancel()
		time.Sleep(150 * time.Millisecond)

		state, msg := drv.State()
		assert.Equal(t, devicev1alpha1.GuestState_GUEST_STATE_RUNNING, state)
		assert.Empty(t, msg)
	})

	t.Run("reaper marks state failed when guest crashes unexpectedly", func(t *testing.T) { //nolint:paralleltest // serial: temp script write+exec (golang/go#22315)
		bin, _ := writeFakeX86Sim(t, `
if [ "$1" = "ctl" ] && [ "$2" = "boot" ]; then
  sleep 0.05
  exit 1
fi
`)
		drv := NewX86SimDriver(X86SimDriverConfig{
			BinaryPath: bin,
		})

		state, err := drv.Start(context.Background())
		require.NoError(t, err)
		assert.Equal(t, devicev1alpha1.GuestState_GUEST_STATE_RUNNING, state)

		require.Eventually(t, func() bool {
			cur, _ := drv.State()

			return cur == devicev1alpha1.GuestState_GUEST_STATE_FAILED
		}, 3*time.Second, 20*time.Millisecond)

		_, msg := drv.State()
		assert.Contains(t, msg, "exited")
	})

	t.Run("stop supports graceful shutdown and force kill", func(t *testing.T) { //nolint:paralleltest // serial: temp script write+exec (golang/go#22315)
		bin, logPath := writeFakeX86Sim(t, defaultFakeX86SimBody)
		drv := NewX86SimDriver(X86SimDriverConfig{
			BinaryPath: bin,
		})

		_, err := drv.Start(context.Background())
		require.NoError(t, err)

		state, err := drv.Stop(context.Background())
		require.NoError(t, err)
		assert.Equal(t, devicev1alpha1.GuestState_GUEST_STATE_STOPPED, state)

		logBytes, err := os.ReadFile(logPath)
		require.NoError(t, err)
		assert.Contains(t, string(logBytes), "ctl boot --stop")

		require.NoError(t, os.WriteFile(logPath, nil, 0o600))

		_, err = drv.Start(context.Background())
		require.NoError(t, err)

		state, err = drv.Stop(context.Background(), WithForce())
		require.NoError(t, err)
		assert.Equal(t, devicev1alpha1.GuestState_GUEST_STATE_STOPPED, state)

		logBytes, err = os.ReadFile(logPath)
		require.NoError(t, err)
		assert.NotContains(t, string(logBytes), "ctl boot --stop")
	})

	t.Run("enforces pause, resume, start, and stop state transitions", func(t *testing.T) { //nolint:paralleltest // serial: temp script write+exec (golang/go#22315)
		bin, logPath := writeFakeX86Sim(t, defaultFakeX86SimBody)
		drv := NewX86SimDriver(X86SimDriverConfig{
			BinaryPath: bin,
		})
		t.Cleanup(func() {
			_, _ = drv.Stop(context.Background(), WithForce())
		})

		_, err := drv.Pause(context.Background())
		require.ErrorIs(t, err, ErrFailedPrecondition)

		_, err = drv.Resume(context.Background())
		require.ErrorIs(t, err, ErrFailedPrecondition)

		_, err = drv.Start(context.Background())
		require.NoError(t, err)

		state, err := drv.Resume(context.Background())
		require.NoError(t, err)
		assert.Equal(t, devicev1alpha1.GuestState_GUEST_STATE_RUNNING, state)

		state, err = drv.Pause(context.Background())
		require.NoError(t, err)
		assert.Equal(t, devicev1alpha1.GuestState_GUEST_STATE_PAUSED, state)

		_, err = drv.Start(context.Background())
		require.ErrorIs(t, err, ErrFailedPrecondition)

		state, err = drv.Resume(context.Background())
		require.NoError(t, err)
		assert.Equal(t, devicev1alpha1.GuestState_GUEST_STATE_RUNNING, state)

		state, err = drv.Resume(context.Background())
		require.NoError(t, err)
		assert.Equal(t, devicev1alpha1.GuestState_GUEST_STATE_RUNNING, state)

		_, err = drv.Pause(context.Background())
		require.NoError(t, err)

		require.NoError(t, os.WriteFile(logPath, nil, 0o600))

		stopCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()

		state, err = drv.Stop(stopCtx)
		require.NoError(t, err)
		assert.Equal(t, devicev1alpha1.GuestState_GUEST_STATE_STOPPED, state)

		logBytes, err := os.ReadFile(logPath)
		require.NoError(t, err)
		assert.NotContains(t, string(logBytes), "ctl boot --stop")
	})

	t.Run("controls fold state, orientation, and buttons", func(t *testing.T) { //nolint:paralleltest // serial: temp script write+exec (golang/go#22315)
		bin, logPath := writeFakeX86Sim(t, defaultFakeX86SimBody)
		drv := NewX86SimDriver(X86SimDriverConfig{
			Model:         testFoldableModel,
			BinaryPath:    bin,
			Foldable:      true,
			HingeMinAngle: 0,
			HingeMaxAngle: 180,
			SupportedButtons: []devicev1alpha1.HardwareButton{
				devicev1alpha1.HardwareButton_HARDWARE_BUTTON_SIDE,
				devicev1alpha1.HardwareButton_HARDWARE_BUTTON_VOLUME_UP,
			},
		})

		foldResp, err := drv.SetFoldState(context.Background(), devicev1alpha1.FoldPosture_FOLD_POSTURE_FOLDED, nil)
		require.NoError(t, err)
		assert.Equal(t, devicev1alpha1.FoldPosture_FOLD_POSTURE_FOLDED, foldResp.GetPosture())
		assert.Equal(t, int32(0), foldResp.GetCurrentHingeAngle())

		foldResp, err = drv.SetFoldState(context.Background(), devicev1alpha1.FoldPosture_FOLD_POSTURE_UNSPECIFIED, ptr.To[int32](180))
		require.NoError(t, err)
		assert.Equal(t, devicev1alpha1.FoldPosture_FOLD_POSTURE_UNFOLDED, foldResp.GetPosture())
		assert.Equal(t, int32(180), foldResp.GetCurrentHingeAngle())

		_, err = drv.SetFoldState(context.Background(), devicev1alpha1.FoldPosture_FOLD_POSTURE_UNSPECIFIED, ptr.To[int32](270))
		require.ErrorIs(t, err, ErrInvalidArgument)

		_, err = drv.SetFoldState(context.Background(), devicev1alpha1.FoldPosture_FOLD_POSTURE_UNSPECIFIED, nil)
		require.ErrorIs(t, err, ErrInvalidArgument)

		rotResp, err := drv.SetOrientation(context.Background(), devicev1alpha1.Orientation_ORIENTATION_LANDSCAPE_RIGHT)
		require.NoError(t, err)
		assert.Equal(t, devicev1alpha1.Orientation_ORIENTATION_LANDSCAPE_RIGHT, rotResp.GetOrientation())

		_, err = drv.SetOrientation(context.Background(), devicev1alpha1.Orientation_ORIENTATION_UNSPECIFIED)
		require.ErrorIs(t, err, ErrInvalidArgument)

		require.NoError(t, drv.PressButton(context.Background(), devicev1alpha1.HardwareButton_HARDWARE_BUTTON_VOLUME_UP, 0))
		require.NoError(t, drv.PressButton(context.Background(), devicev1alpha1.HardwareButton_HARDWARE_BUTTON_SIDE, time.Second))
		require.ErrorIs(t, drv.PressButton(context.Background(), devicev1alpha1.HardwareButton_HARDWARE_BUTTON_UNSPECIFIED, 0), ErrInvalidArgument)
		require.ErrorIs(t, drv.PressButton(context.Background(), devicev1alpha1.HardwareButton_HARDWARE_BUTTON_SIDE, -time.Second), ErrInvalidArgument)

		logBytes, err := os.ReadFile(logPath)
		require.NoError(t, err)

		logText := string(logBytes)
		assert.Contains(t, logText, "ctl simtouch raw hinge 0 300")
		assert.Contains(t, logText, "ctl simtouch raw hinge 180 300")
		assert.Contains(t, logText, "ctl simtouch orientation landscapeRight")
		assert.Contains(t, logText, "ctl simtouch button volup")
		assert.Contains(t, logText, "ctl simtouch button side 1000")
	})

	t.Run("isolates HardwareInfo slice copies and handles non-foldable config", func(t *testing.T) { //nolint:paralleltest // serial: temp script write+exec (golang/go#22315)
		drv := NewX86SimDriver(X86SimDriverConfig{
			Model:         "iPhone 16",
			Foldable:      false,
			HingeMinAngle: 0,
			HingeMaxAngle: 180,
			SupportedButtons: []devicev1alpha1.HardwareButton{
				devicev1alpha1.HardwareButton_HARDWARE_BUTTON_SIDE,
			},
		})

		info, err := drv.HardwareInfo(context.Background())
		require.NoError(t, err)
		assert.False(t, info.GetFoldable())
		assert.Equal(t, int32(0), info.GetHingeMinAngle())
		assert.Equal(t, int32(0), info.GetHingeMaxAngle())
		require.Len(t, info.GetSupportedButtons(), 1)

		info.SupportedButtons[0] = devicev1alpha1.HardwareButton_HARDWARE_BUTTON_BACK

		info2, err := drv.HardwareInfo(context.Background())
		require.NoError(t, err)
		assert.Equal(t, []devicev1alpha1.HardwareButton{
			devicev1alpha1.HardwareButton_HARDWARE_BUTTON_SIDE,
		}, info2.GetSupportedButtons())

		_, err = drv.SetFoldState(context.Background(), devicev1alpha1.FoldPosture_FOLD_POSTURE_FOLDED, nil)
		require.ErrorIs(t, err, ErrUnimplemented)
	})

	t.Run("handles concurrent reads and hardware operations without data races", func(t *testing.T) { //nolint:paralleltest // serial: temp script write+exec (golang/go#22315)
		bin, _ := writeFakeX86Sim(t, defaultFakeX86SimBody)
		drv := NewX86SimDriver(X86SimDriverConfig{
			Model:         testFoldableModel,
			BinaryPath:    bin,
			Foldable:      true,
			HingeMinAngle: 0,
			HingeMaxAngle: 180,
			SupportedButtons: []devicev1alpha1.HardwareButton{
				devicev1alpha1.HardwareButton_HARDWARE_BUTTON_HOME,
			},
		})

		var wg sync.WaitGroup
		for range 4 {
			wg.Go(func() {
				for range 5 {
					state, _ := drv.State()
					assert.Equal(t, devicev1alpha1.GuestState_GUEST_STATE_STOPPED, state)

					info, infoErr := drv.HardwareInfo(context.Background())
					if infoErr != nil {
						t.Errorf("HardwareInfo returned error: %v", infoErr)
					} else {
						assert.Equal(t, testFoldableModel, info.GetModel())
					}

					rotResp, rotErr := drv.SetOrientation(context.Background(), devicev1alpha1.Orientation_ORIENTATION_PORTRAIT)
					if rotErr != nil {
						t.Errorf("SetOrientation returned error: %v", rotErr)
					} else {
						assert.Equal(t, devicev1alpha1.Orientation_ORIENTATION_PORTRAIT, rotResp.GetOrientation())
					}

					btnErr := drv.PressButton(context.Background(), devicev1alpha1.HardwareButton_HARDWARE_BUTTON_HOME, 0)
					if btnErr != nil {
						t.Errorf("PressButton returned error: %v", btnErr)
					}
				}
			})
		}

		wg.Wait()
	})

	t.Run("links assets, fetches configured runtimeBuild, creates device with exact model, and launches ctl boot plus serve", func(t *testing.T) { //nolint:paralleltest // serial: temp script write+exec (golang/go#22315)
		bin, logPath := writeFakeX86Sim(t, defaultFakeX86SimBody)
		dataDir := filepath.Join(t.TempDir(), "x86sim")
		assetSrc := filepath.Join(t.TempDir(), "applesim-mount")
		require.NoError(t, os.MkdirAll(assetSrc, 0o755))

		drv := NewX86SimDriver(X86SimDriverConfig{
			Model:        "iPhone 17",
			BinaryPath:   bin,
			DataDir:      dataDir,
			RuntimeBuild: "24B8117",
			Fidelity:     x86sim.FidelityFast,
			DisplayPort:  7380,
			AssetLinks: []x86sim.AssetLink{
				{
					SourcePath: assetSrc,
					TargetPath: "/root/.local/share/x86sim/applesim",
				},
			},
		})
		t.Cleanup(func() {
			_, _ = drv.Stop(context.Background(), WithForce())
		})

		state, err := drv.Start(context.Background())
		require.NoError(t, err)
		assert.Equal(t, devicev1alpha1.GuestState_GUEST_STATE_RUNNING, state)

		linkTarget, err := os.Readlink(filepath.Join(dataDir, "applesim"))
		require.NoError(t, err)
		assert.Equal(t, assetSrc, linkTarget)

		assert.FileExists(t, filepath.Join(dataDir, "var", "device-a64-iphone-17", "model"))
		assert.FileExists(t, filepath.Join(dataDir, "var", "device-a64-iphone-17", "runtime"))

		require.Eventually(t, func() bool {
			logBytes, readErr := os.ReadFile(logPath)
			if readErr != nil {
				return false
			}

			logText := string(logBytes)

			return strings.Contains(logText, "runtime fetch 24B8117") &&
				strings.Contains(logText, "device create --model iPhone 17 iphone-17") &&
				strings.Contains(logText, "fidelity fast") &&
				strings.Contains(logText, "ctl boot") &&
				strings.Contains(logText, "serve run --listen 0.0.0.0:7380")
		}, 3*time.Second, 20*time.Millisecond)

		state, err = drv.Stop(context.Background())
		require.NoError(t, err)
		assert.Equal(t, devicev1alpha1.GuestState_GUEST_STATE_STOPPED, state)
	})

	// ROOT CAUSE:
	//
	// An interrupted `x86sim runtime fetch` leaves
	// <dataDir>/runtimes/<runtime>/download/runtime.aar on the persistent
	// volume. provisionDevice asked only x86sim.HasInstalledRuntime, which
	// counted that directory as an installed runtime, so it skipped the fetch
	// and `x86sim device create` failed on every later Start.
	//
	// When runtimeBuild is configured, provisionDevice now asks
	// `x86sim runtime list ios --json` and fetches again (x86sim resumes the
	// download) when the build is missing or not downloaded.
	t.Run("fetches runtimeBuild again after an interrupted download", func(t *testing.T) { //nolint:paralleltest // serial: temp script write+exec (golang/go#22315)
		dataDir := filepath.Join(t.TempDir(), "x86sim")
		downloadDir := filepath.Join(dataDir, "runtimes", "ios-27.2-24B8117-arm64", "download")
		require.NoError(t, os.MkdirAll(downloadDir, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(downloadDir, "runtime.aar"), []byte("partial"), 0o600))

		bin, logPath := writeFakeX86Sim(t, fakeX86SimRuntimeListBody(false))
		drv := NewX86SimDriver(X86SimDriverConfig{
			Model:        testRuntimeModel,
			BinaryPath:   bin,
			DataDir:      dataDir,
			RuntimeBuild: testRuntimeBuild,
		})
		t.Cleanup(func() {
			_, _ = drv.Stop(context.Background(), WithForce())
		})

		state, err := drv.Start(context.Background())
		require.NoError(t, err)
		assert.Equal(t, devicev1alpha1.GuestState_GUEST_STATE_RUNNING, state)

		logText := readInvocations(t, logPath)
		fetchAt := strings.Index(logText, "runtime fetch 24B8117")
		createAt := strings.Index(logText, "device create --model iPhone 17")
		require.NotEqual(t, -1, fetchAt, "runtime fetch was not called:\n%s", logText)
		require.NotEqual(t, -1, createAt, "device create was not called:\n%s", logText)
		assert.Less(t, fetchAt, createAt)
	})

	t.Run("skips runtime fetch when x86sim lists runtimeBuild as downloaded", func(t *testing.T) { //nolint:paralleltest // serial: temp script write+exec (golang/go#22315)
		dataDir := filepath.Join(t.TempDir(), "x86sim")
		bin, logPath := writeFakeX86Sim(t, fakeX86SimRuntimeListBody(true))
		drv := NewX86SimDriver(X86SimDriverConfig{
			Model:        testRuntimeModel,
			BinaryPath:   bin,
			DataDir:      dataDir,
			RuntimeBuild: testRuntimeBuild,
		})
		t.Cleanup(func() {
			_, _ = drv.Stop(context.Background(), WithForce())
		})

		_, err := drv.Start(context.Background())
		require.NoError(t, err)

		logText := readInvocations(t, logPath)
		assert.Contains(t, logText, "runtime list ios --json")
		assert.NotContains(t, logText, "runtime fetch")
		assert.Contains(t, logText, "device create --model iPhone 17")
	})

	t.Run("fetches runtimeBuild when x86sim does not list it", func(t *testing.T) { //nolint:paralleltest // serial: temp script write+exec (golang/go#22315)
		dataDir := filepath.Join(t.TempDir(), "x86sim")
		// An unrelated runtime directory does not stand in for the configured build.
		require.NoError(t, os.MkdirAll(filepath.Join(dataDir, "runtimes", "ios-26.0-23A0000-arm64", "RuntimeRoot"), 0o755))

		bin, logPath := writeFakeX86Sim(t, strings.Replace(
			fakeX86SimRuntimeListBody(true),
			`"build":"24B8117"`,
			`"build":"23A0000"`,
			1,
		))
		drv := NewX86SimDriver(X86SimDriverConfig{
			Model:        testRuntimeModel,
			BinaryPath:   bin,
			DataDir:      dataDir,
			RuntimeBuild: testRuntimeBuild,
		})
		t.Cleanup(func() {
			_, _ = drv.Stop(context.Background(), WithForce())
		})

		_, err := drv.Start(context.Background())
		require.NoError(t, err)
		assert.Contains(t, readInvocations(t, logPath), "runtime fetch 24B8117")
	})

	t.Run("falls back to the runtimes directory when runtime list fails", func(t *testing.T) { //nolint:paralleltest // serial: temp script write+exec (golang/go#22315)
		dataDir := filepath.Join(t.TempDir(), "x86sim")
		require.NoError(t, os.MkdirAll(filepath.Join(dataDir, "runtimes", "ios-27.2-24B8117-arm64", "RuntimeRoot"), 0o755))

		output := &lockedBuffer{}

		bin, logPath := writeFakeX86Sim(t, `
if [ "$1" = "runtime" ] && [ "$2" = "list" ]; then
  echo "unknown flag: --json" >&2
  exit 2
fi
`+defaultFakeX86SimBody)
		drv := NewX86SimDriver(X86SimDriverConfig{
			Model:        testRuntimeModel,
			BinaryPath:   bin,
			DataDir:      dataDir,
			RuntimeBuild: testRuntimeBuild,
			Output:       output,
		})
		t.Cleanup(func() {
			_, _ = drv.Stop(context.Background(), WithForce())
		})

		_, err := drv.Start(context.Background())
		require.NoError(t, err)

		logText := readInvocations(t, logPath)
		assert.Contains(t, logText, "runtime list ios --json")
		assert.NotContains(t, logText, "runtime fetch")
		assert.Contains(t, logText, "device create --model iPhone 17")
		assert.Contains(t, output.String(), "unknown flag: --json")
	})

	t.Run("rejects cold provisioning when no runtime is installed and runtimeBuild is unset", func(t *testing.T) { //nolint:paralleltest // serial: temp script write+exec (golang/go#22315)
		bin, _ := writeFakeX86Sim(t, defaultFakeX86SimBody)
		dataDir := filepath.Join(t.TempDir(), "x86sim")

		drv := NewX86SimDriver(X86SimDriverConfig{
			Model:      "iPhone Duo",
			BinaryPath: bin,
			DataDir:    dataDir,
		})

		state, err := drv.Start(context.Background())
		require.ErrorIs(t, err, ErrFailedPrecondition)
		assert.Equal(t, devicev1alpha1.GuestState_GUEST_STATE_FAILED, state)
	})

	// ROOT CAUSE:
	//
	// Upgrading a persistent device volume across x86sim releases that bump the
	// embedded Darling build left stale a64prefix-* directories in X86SIM_CACHE,
	// causing backboardd to abort on boot.
	//
	// X86SimDriver now reconciles the x86sim version stamp in X86SIM_CACHE via
	// pkg/x86sim before boot, clearing a64prefix-* while preserving jc-* AOT caches.
	t.Run("clears stale Darling prefix caches when x86sim version changes", func(t *testing.T) {
		bin, _ := writeFakeX86Sim(t, defaultFakeX86SimBody)
		cacheDir := filepath.Join(t.TempDir(), "cache")
		prefixDir := filepath.Join(cacheDir, "a64prefix-duo")
		aotDir := filepath.Join(cacheDir, "jc-24B91016s")

		require.NoError(t, os.MkdirAll(prefixDir, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(prefixDir, "stale"), []byte("old"), 0o600))
		require.NoError(t, os.MkdirAll(aotDir, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(aotDir, "profile"), []byte("keep"), 0o600))

		t.Setenv("FAKE_X86SIM_VERSION", "x86Sim 0.18.0 (Darling buildA, nonroot mode)")

		drv := NewX86SimDriver(X86SimDriverConfig{
			BinaryPath: bin,
			CacheDir:   cacheDir,
		})
		t.Cleanup(func() {
			_, _ = drv.Stop(context.Background(), WithForce())
		})

		_, err := drv.Start(context.Background())
		require.NoError(t, err)
		assert.NoDirExists(t, prefixDir)
		assert.FileExists(t, filepath.Join(aotDir, "profile"))

		_, err = drv.Stop(context.Background(), WithForce())
		require.NoError(t, err)

		require.NoError(t, os.MkdirAll(prefixDir, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(prefixDir, "fresh"), []byte("v18"), 0o600))

		_, err = drv.Start(context.Background())
		require.NoError(t, err)
		assert.FileExists(t, filepath.Join(prefixDir, "fresh"))

		_, err = drv.Stop(context.Background(), WithForce())
		require.NoError(t, err)

		t.Setenv("FAKE_X86SIM_VERSION", "x86Sim 0.19.0 (Darling buildB, nonroot mode)")

		_, err = drv.Start(context.Background())
		require.NoError(t, err)
		assert.NoDirExists(t, prefixDir)
		assert.FileExists(t, filepath.Join(aotDir, "profile"))
	})

	// ROOT CAUSE:
	//
	// WarmPool Pods launch with --auto-start --pause-when-ready. If a Device
	// claimed the warm Pod and invoked Resume() while WaitReady was still in
	// flight, Resume() succeeded as a no-op and the standby goroutine later
	// called Pause(), freezing the already-claimed guest.
	//
	// Resume() now marks the driver claimed and PauseIfUnclaimed skips pausing
	// once claimed.
	t.Run("suppresses standby PauseIfUnclaimed after Resume claims a running warm guest", func(t *testing.T) { //nolint:paralleltest // serial: temp script write+exec (golang/go#22315)
		bin, _ := writeFakeX86Sim(t, defaultFakeX86SimBody)
		drv := NewX86SimDriver(X86SimDriverConfig{
			BinaryPath: bin,
		})
		t.Cleanup(func() {
			_, _ = drv.Stop(context.Background(), WithForce())
		})

		_, err := drv.Start(context.Background())
		require.NoError(t, err)

		// Device adoption calls Resume while the warm Pod is still running.
		state, err := drv.Resume(context.Background())
		require.NoError(t, err)
		assert.Equal(t, devicev1alpha1.GuestState_GUEST_STATE_RUNNING, state)

		// Standby goroutine finishes WaitReady and calls PauseIfUnclaimed -> must stay RUNNING.
		state, err = drv.PauseIfUnclaimed(context.Background())
		require.NoError(t, err)
		assert.Equal(t, devicev1alpha1.GuestState_GUEST_STATE_RUNNING, state)
	})

	// ROOT CAUSE:
	//
	// reapCompanion previously discarded the exit status of `x86sim serve run`,
	// leaving the guest reported as RUNNING even when the display server exited
	// immediately (e.g. port bind error).
	//
	// Unexpected display server exits now mark the guest FAILED and tear down
	// the orphaned simulator process.
	t.Run("marks guest failed when display server exits unexpectedly", func(t *testing.T) { //nolint:paralleltest // serial: temp script write+exec (golang/go#22315)
		bin, _ := writeFakeX86Sim(t, `
case "$1" in
  ctl)
    if [ "$2" = "boot" ] && [ "$3" != "--stop" ]; then
      trap 'exit 0' TERM INT
      sleep 30 &
      wait $!
    fi
    exit 0
    ;;
  serve)
    sleep 0.05
    exit 1
    ;;
  *)
    exit 0
    ;;
esac
`)
		drv := NewX86SimDriver(X86SimDriverConfig{
			BinaryPath:  bin,
			DisplayPort: 7380,
		})
		t.Cleanup(func() {
			_, _ = drv.Stop(context.Background(), WithForce())
		})

		_, err := drv.Start(context.Background())
		require.NoError(t, err)

		require.Eventually(t, func() bool {
			cur, msg := drv.State()

			return cur == devicev1alpha1.GuestState_GUEST_STATE_FAILED && strings.Contains(msg, "display server exited")
		}, 3*time.Second, 20*time.Millisecond)
	})

	// ROOT CAUSE:
	//
	// reapGuest previously cleared d.cmd on unexpected guest crashes without
	// terminating d.serveCmd, leaking the display server process on DisplayPort
	// and causing subsequent Start calls to overwrite d.serveCmd and collide on
	// the bound port.
	//
	// reapGuest now terminates the companion display server on unexpected guest
	// exits and startLocked defensively stops any lingering companion before
	// launching a replacement.
	t.Run("kills display server when guest crashes unexpectedly and allows clean restart", func(t *testing.T) { //nolint:paralleltest // serial: temp script write+exec (golang/go#22315)
		stateDir := t.TempDir()
		bootMarker := filepath.Join(stateDir, "booted-once")
		servePIDPath := filepath.Join(stateDir, "serve.pid")

		bin, _ := writeFakeX86Sim(t, `
case "$1" in
  ctl)
    if [ "$2" = "boot" ] && [ "$3" != "--stop" ]; then
      if [ ! -f "`+bootMarker+`" ]; then
        touch "`+bootMarker+`"
        sleep 0.05
        exit 1
      fi
      trap 'exit 0' TERM INT
      sleep 30 &
      wait $!
    fi
    exit 0
    ;;
  serve)
    echo "$$" > "`+servePIDPath+`"
    trap 'exit 0' TERM INT
    sleep 30 &
    wait $!
    ;;
  *)
    exit 0
    ;;
esac
`)

		drv := NewX86SimDriver(X86SimDriverConfig{
			BinaryPath:  bin,
			DisplayPort: 7380,
		})
		t.Cleanup(func() {
			_, _ = drv.Stop(context.Background(), WithForce())
		})

		_, err := drv.Start(context.Background())
		require.NoError(t, err)

		var firstServePID int
		require.Eventually(t, func() bool {
			raw, readErr := os.ReadFile(servePIDPath)
			if readErr != nil {
				return false
			}

			pid, parseErr := strconv.Atoi(strings.TrimSpace(string(raw)))
			if parseErr != nil || pid <= 0 {
				return false
			}

			firstServePID = pid

			return true
		}, 3*time.Second, 10*time.Millisecond)

		t.Cleanup(func() {
			if firstServePID > 0 {
				_ = syscall.Kill(-firstServePID, syscall.SIGKILL)
			}
		})

		require.Eventually(t, func() bool {
			cur, _ := drv.State()

			return cur == devicev1alpha1.GuestState_GUEST_STATE_FAILED
		}, 3*time.Second, 20*time.Millisecond)

		require.Eventually(t, func() bool {
			return errors.Is(syscall.Kill(firstServePID, 0), syscall.ESRCH)
		}, 3*time.Second, 20*time.Millisecond, "leaked display server process %d should be killed after guest crash", firstServePID)

		// Restarting after crash must succeed and spawn a new display server.
		state, err := drv.Start(context.Background())
		require.NoError(t, err)
		assert.Equal(t, devicev1alpha1.GuestState_GUEST_STATE_RUNNING, state)

		require.Eventually(t, func() bool {
			raw, readErr := os.ReadFile(servePIDPath)
			if readErr != nil {
				return false
			}

			pid, parseErr := strconv.Atoi(strings.TrimSpace(string(raw)))

			return parseErr == nil && pid > 0 && pid != firstServePID
		}, 3*time.Second, 20*time.Millisecond)
	})

	// ROOT CAUSE:
	//
	// stopLocked previously passed stopCfg.force instead of stopCfg.force || wasPaused
	// to stopCompanion. Because a paused companion process group is SIGSTOP'd,
	// SIGTERM was queued until gracefulStopTimeout (2s) expired before escalating
	// to SIGKILL.
	//
	// stopLocked now force-kills the companion immediately when wasPaused is true.
	t.Run("stops paused guest and companion immediately without graceful timeout stall", func(t *testing.T) { //nolint:paralleltest // serial: temp script write+exec (golang/go#22315)
		readyDir := t.TempDir()
		bootReady := filepath.Join(readyDir, "boot.ready")
		serveReady := filepath.Join(readyDir, "serve.ready")

		bin, _ := writeFakeX86Sim(t, `
case "$1" in
  ctl)
    if [ "$2" = "boot" ] && [ "$3" != "--stop" ]; then
      trap 'exit 0' TERM INT
      touch "`+bootReady+`"
      sleep 30 &
      wait $!
    fi
    exit 0
    ;;
  serve)
    trap 'exit 0' TERM INT
    touch "`+serveReady+`"
    sleep 30 &
    wait $!
    ;;
  *)
    exit 0
    ;;
esac
`)
		drv := NewX86SimDriver(X86SimDriverConfig{
			BinaryPath:  bin,
			DisplayPort: 7380,
		})
		t.Cleanup(func() {
			_, _ = drv.Stop(context.Background(), WithForce())
		})

		_, err := drv.Start(context.Background())
		require.NoError(t, err)

		require.Eventually(t, func() bool {
			_, bootErr := os.Stat(bootReady)
			_, serveErr := os.Stat(serveReady)

			return bootErr == nil && serveErr == nil
		}, 3*time.Second, 10*time.Millisecond)

		state, err := drv.Pause(context.Background())
		require.NoError(t, err)
		assert.Equal(t, devicev1alpha1.GuestState_GUEST_STATE_PAUSED, state)

		stopCtx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()

		stopStarted := time.Now()
		state, err = drv.Stop(stopCtx)
		elapsed := time.Since(stopStarted)

		require.NoError(t, err)
		assert.Equal(t, devicev1alpha1.GuestState_GUEST_STATE_STOPPED, state)
		assert.Less(t, elapsed, gracefulStopTimeout/2, "stopping a paused companion should force-kill immediately instead of waiting for gracefulStopTimeout")
	})

	t.Run("proxies display port to loopback serve process and updates ActivityTracker across lifecycle", func(t *testing.T) { //nolint:paralleltest // serial: temp script write+exec (golang/go#22315)
		stateDir := t.TempDir()
		serveAddrFile := filepath.Join(stateDir, "serve-addr.txt")

		bin, _ := writeFakeX86Sim(t, `
case "$1" in
  ctl)
    if [ "$2" = "boot" ] && [ "$3" != "--stop" ]; then
      trap 'exit 0' TERM INT
      sleep 30 &
      wait $!
    fi
    exit 0
    ;;
  serve)
    echo "$4" > "`+serveAddrFile+`"
    trap 'exit 0' TERM INT
    sleep 30 &
    wait $!
    ;;
  *)
    exit 0
    ;;
esac
`)

		// The display proxy port and the loopback ports for x86sim serve
		// (one for Start, one for Reboot) stay bound for the whole test.
		listeners := nettest.New(t)
		displayPort := boundPort(t, listeners.Bind(t))
		listeners.BindEphemeral(t)
		listeners.BindEphemeral(t)

		tracker := NewActivityTracker()
		drv := NewX86SimDriver(X86SimDriverConfig{
			BinaryPath:        bin,
			DisplayPort:       displayPort,
			DisplayListenHost: "127.0.0.1",
			ActivityTracker:   tracker,
			Listen:            listeners.Listen,
		})
		t.Cleanup(func() {
			_, _ = drv.Stop(context.Background(), WithForce())
		})

		state, err := drv.Start(context.Background())
		require.NoError(t, err)
		assert.Equal(t, devicev1alpha1.GuestState_GUEST_STATE_RUNNING, state)

		var firstUpstreamAddr string
		require.Eventually(t, func() bool {
			raw, readErr := os.ReadFile(serveAddrFile)
			if readErr != nil {
				return false
			}

			firstUpstreamAddr = strings.TrimSpace(string(raw))

			return firstUpstreamAddr != ""
		}, 3*time.Second, 15*time.Millisecond)

		displayAddr := net.JoinHostPort("127.0.0.1", strconv.Itoa(int(displayPort)))

		assert.True(t, strings.HasPrefix(firstUpstreamAddr, "127.0.0.1:"), "x86sim serve must bind loopback when ActivityTracker is set")
		assert.NotEqual(t, displayAddr, firstUpstreamAddr, "loopback upstream port must differ from public DisplayPort")

		// Stand up a real echo listener on the loopback address handed to x86sim serve.
		startEchoOn := func(addr string) func() {
			ln, listenErr := listeners.Listen(t.Context(), "tcp", addr)
			require.NoError(t, listenErr)

			var wg sync.WaitGroup
			wg.Go(func() {
				for {
					conn, acceptErr := ln.Accept()
					if acceptErr != nil {
						return
					}

					wg.Go(func() {
						defer func() { _ = conn.Close() }()

						_, _ = io.Copy(conn, conn)
					})
				}
			})

			return func() {
				_ = ln.Close()

				wg.Wait()
			}
		}

		stopFirstUpstream := startEchoOn(firstUpstreamAddr)
		t.Cleanup(stopFirstUpstream)

		clientConn, err := net.DialTimeout("tcp", displayAddr, 2*time.Second)
		require.NoError(t, err)

		_, err = clientConn.Write([]byte("video-frame"))
		require.NoError(t, err)

		echoed := make([]byte, len("video-frame"))
		_, err = io.ReadFull(clientConn, echoed)
		require.NoError(t, err)
		assert.Equal(t, []byte("video-frame"), echoed)

		lastAct, lastStream, active := tracker.Snapshot()
		assert.Equal(t, int32(1), active)
		assert.False(t, lastStream.IsZero())
		assert.False(t, lastAct.IsZero())

		// Pause must drop active viewer connections so ActiveStreams returns to 0 while keeping the proxy ready for Resume.
		state, err = drv.Pause(context.Background())
		require.NoError(t, err)
		assert.Equal(t, devicev1alpha1.GuestState_GUEST_STATE_PAUSED, state)

		require.Eventually(t, func() bool {
			_, _, count := tracker.Snapshot()

			return count == 0
		}, 2*time.Second, 15*time.Millisecond)

		_ = clientConn.Close()

		state, err = drv.Resume(context.Background())
		require.NoError(t, err)
		assert.Equal(t, devicev1alpha1.GuestState_GUEST_STATE_RUNNING, state)

		resumedConn, err := net.DialTimeout("tcp", displayAddr, 2*time.Second)
		require.NoError(t, err)

		_, err = resumedConn.Write([]byte("after-resume"))
		require.NoError(t, err)

		resumedBuf := make([]byte, len("after-resume"))
		_, err = io.ReadFull(resumedConn, resumedBuf)
		require.NoError(t, err)
		assert.Equal(t, []byte("after-resume"), resumedBuf)
		require.NoError(t, resumedConn.Close())

		require.Eventually(t, func() bool {
			_, _, count := tracker.Snapshot()

			return count == 0
		}, 2*time.Second, 15*time.Millisecond)

		// Reboot must cleanly release and re-bind DisplayPort without port leaks.
		stopFirstUpstream()
		require.NoError(t, os.Remove(serveAddrFile))

		state, err = drv.Reboot(context.Background(), WithForce())
		require.NoError(t, err)
		assert.Equal(t, devicev1alpha1.GuestState_GUEST_STATE_RUNNING, state)

		var secondUpstreamAddr string
		require.Eventually(t, func() bool {
			raw, readErr := os.ReadFile(serveAddrFile)
			if readErr != nil {
				return false
			}

			secondUpstreamAddr = strings.TrimSpace(string(raw))

			return secondUpstreamAddr != ""
		}, 3*time.Second, 15*time.Millisecond)

		stopSecondUpstream := startEchoOn(secondUpstreamAddr)
		t.Cleanup(stopSecondUpstream)

		rebootedConn, err := net.DialTimeout("tcp", displayAddr, 2*time.Second)
		require.NoError(t, err)

		_, err = rebootedConn.Write([]byte("after-reboot"))
		require.NoError(t, err)

		rebootedBuf := make([]byte, len("after-reboot"))
		_, err = io.ReadFull(rebootedConn, rebootedBuf)
		require.NoError(t, err)
		assert.Equal(t, []byte("after-reboot"), rebootedBuf)
		require.NoError(t, rebootedConn.Close())

		// Stop must close the proxy and release DisplayPort immediately.
		state, err = drv.Stop(context.Background(), WithForce())
		require.NoError(t, err)
		assert.Equal(t, devicev1alpha1.GuestState_GUEST_STATE_STOPPED, state)

		assert.True(t, listeners.Released(displayAddr), "DisplayPort must be released after Stop")
	})

	t.Run("closes display stream proxy when display server crashes unexpectedly", func(t *testing.T) { //nolint:paralleltest // serial: temp script write+exec (golang/go#22315)
		bin, _ := writeFakeX86Sim(t, `
case "$1" in
  ctl)
    if [ "$2" = "boot" ] && [ "$3" != "--stop" ]; then
      trap 'exit 0' TERM INT
      sleep 30 &
      wait $!
    fi
    exit 0
    ;;
  serve)
    sleep 0.05
    exit 1
    ;;
  *)
    exit 0
    ;;
esac
`)

		listeners := nettest.New(t)
		displayPort := boundPort(t, listeners.Bind(t))
		listeners.BindEphemeral(t)

		drv := NewX86SimDriver(X86SimDriverConfig{
			BinaryPath:        bin,
			DisplayPort:       displayPort,
			DisplayListenHost: "127.0.0.1",
			ActivityTracker:   NewActivityTracker(),
			Listen:            listeners.Listen,
		})
		t.Cleanup(func() {
			_, _ = drv.Stop(context.Background(), WithForce())
		})

		_, err := drv.Start(context.Background())
		require.NoError(t, err)

		require.Eventually(t, func() bool {
			cur, msg := drv.State()

			return cur == devicev1alpha1.GuestState_GUEST_STATE_FAILED && strings.Contains(msg, "display server exited")
		}, 3*time.Second, 20*time.Millisecond)

		displayAddr := net.JoinHostPort("127.0.0.1", strconv.Itoa(int(displayPort)))
		require.Eventually(t, func() bool {
			return listeners.Released(displayAddr)
		}, 2*time.Second, 20*time.Millisecond, "DisplayPort must be released after unexpected display server exit")
	})

	// ROOT CAUSE:
	//
	// Upstream x86sim v0.18.0 omits com.apple.swcd from its LaunchDaemons allowlist
	// and regenerates <deviceDir>/LaunchDaemons on every boot. Without swcd,
	// ASWebAuthenticationSession HTTPS callbacks fail immediately in SafariViewService
	// with WebAuthenticationSession Code=1.
	//
	// X86SimDriver now writes com.apple.swcd.plist and bootstraps com.apple.swcd into
	// launchd_sim once home readiness is reached (both in background after Start and
	// synchronously inside WaitReady before WarmPool PauseIfUnclaimed).
	t.Run("bootstraps com.apple.swcd once after Start and before WarmPool PauseIfUnclaimed", func(t *testing.T) { //nolint:paralleltest // serial: temp script write+exec (golang/go#22315)
		dataDir := t.TempDir()
		deviceDir := filepath.Join(dataDir, "var", "device-a64-duo")
		swcdBin := filepath.Join(dataDir, "runtimes", "ios-27.2-arm64", "RuntimeRoot", "usr", "libexec", "swcd")
		require.NoError(t, os.MkdirAll(filepath.Join(deviceDir, "LaunchDaemons"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(deviceDir, "model"), []byte("iPhone Duo\n"), 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(deviceDir, "runtime"), []byte("ios-27.2-arm64\n"), 0o600))
		require.NoError(t, os.MkdirAll(filepath.Dir(swcdBin), 0o755))
		require.NoError(t, os.WriteFile(swcdBin, []byte("swcd"), 0o755))

		bootstrapped := filepath.Join(t.TempDir(), "swcd-bootstrapped")
		bin, logPath := writeFakeX86Sim(t, `
case "$1" in
  ctl)
    if [ "$2" = "boot" ] && [ "$3" != "--stop" ]; then
      trap 'exit 0' TERM INT
      sleep 30 &
      wait $!
    fi
    exit 0
    ;;
  wait)
    exit 0
    ;;
  spawn)
    if [ "$2" = "/bin/launchctl" ] && [ "$3" = "list" ]; then
      if [ -f "`+bootstrapped+`" ]; then
        printf -- "-\t0\tcom.apple.swcd\n"
      else
        printf -- "-\t0\tcom.apple.SpringBoard\n"
      fi
      exit 0
    fi
    if [ "$2" = "/bin/launchctl" ] && [ "$3" = "bootstrap" ]; then
      touch "`+bootstrapped+`"
      exit 0
    fi
    exit 1
    ;;
  version|fidelity)
    exit 0
    ;;
  *)
    exit 1
    ;;
esac
`)

		drv := NewX86SimDriver(X86SimDriverConfig{
			Model:      "iPhone Duo",
			BinaryPath: bin,
			DataDir:    dataDir,
			DeviceDir:  deviceDir,
		})
		t.Cleanup(func() {
			_, _ = drv.Stop(context.Background(), WithForce())
		})

		state, err := drv.Start(context.Background())
		require.NoError(t, err)
		assert.Equal(t, devicev1alpha1.GuestState_GUEST_STATE_RUNNING, state)

		require.NoError(t, drv.WaitReady(context.Background(), 5*time.Second))

		assert.FileExists(t, filepath.Join(deviceDir, "LaunchDaemons", "com.apple.swcd.plist"))
		assert.FileExists(t, bootstrapped)

		// PauseIfUnclaimed succeeds cleanly after WaitReady finished bootstrapping swcd.
		pausedState, err := drv.PauseIfUnclaimed(context.Background())
		require.NoError(t, err)
		assert.Equal(t, devicev1alpha1.GuestState_GUEST_STATE_PAUSED, pausedState)

		logBytes, err := os.ReadFile(logPath)
		require.NoError(t, err)
		assert.Equal(t, 1, strings.Count(string(logBytes), "spawn /bin/launchctl bootstrap"), "swcd must be bootstrapped exactly once per boot")
	})
}

func TestX86SimDriverSWCDBootstrap(t *testing.T) { //nolint:paralleltest // serial: temp script write+exec (golang/go#22315)
	// newDriver returns a driver for a fake x86sim. `wait` blocks until the home
	// file exists, and `spawn` runs spawnBody.
	newDriver := func(t *testing.T, spawnBody string) (*X86SimDriver, string, string) {
		t.Helper()

		dataDir := t.TempDir()
		deviceDir := filepath.Join(dataDir, "var", "device-a64-duo")
		swcdBin := filepath.Join(dataDir, "runtimes", "ios", "RuntimeRoot", "usr", "libexec", "swcd")
		require.NoError(t, os.MkdirAll(filepath.Join(deviceDir, "LaunchDaemons"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(deviceDir, "model"), []byte("Test Phone\n"), 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(deviceDir, "runtime"), []byte("ios\n"), 0o600))
		require.NoError(t, os.MkdirAll(filepath.Dir(swcdBin), 0o755))
		require.NoError(t, os.WriteFile(swcdBin, []byte("swcd"), 0o755))

		home := filepath.Join(t.TempDir(), "home")
		bin, logPath := writeFakeX86Sim(t, `
case "$1" in
  ctl)
    if [ "$2" = "boot" ] && [ "$3" != "--stop" ]; then
      exec sleep 30
    fi
    ;;
  wait)
    while [ ! -f "`+home+`" ]; do sleep 0.05; done
    ;;
  spawn)
    `+spawnBody+`
    ;;
esac
exit 0
`)

		drv := NewX86SimDriver(X86SimDriverConfig{
			Model:      "Test Phone",
			BinaryPath: bin,
			DataDir:    dataDir,
			DeviceDir:  deviceDir,
		})
		t.Cleanup(func() {
			_, _ = drv.Stop(context.Background(), WithForce())
		})

		return drv, logPath, home
	}

	countCalls := func(t *testing.T, logPath, call string) int {
		t.Helper()

		logBytes, err := os.ReadFile(logPath)
		if errors.Is(err, os.ErrNotExist) { // The first call creates the file.
			return 0
		}

		require.NoError(t, err)

		return strings.Count(string(logBytes), call)
	}

	const bootstrapCall = "spawn /bin/launchctl bootstrap"

	t.Run("bootstraps in the background after Start", func(t *testing.T) { //nolint:paralleltest // serial: temp script write+exec (golang/go#22315)
		drv, logPath, home := newDriver(t, "true")

		_, err := drv.Start(context.Background())
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(home, nil, 0o600))

		require.Eventually(t, func() bool {
			return countCalls(t, logPath, bootstrapCall) == 1
		}, 10*time.Second, 20*time.Millisecond)
	})

	// ROOT CAUSE:
	//
	// Pause cancels the background bootstrap, because a frozen guest cannot
	// answer it. Resume did not start it again. A Device paused before its home
	// screen appeared never ran com.apple.swcd during that boot.
	//
	// Resume now restarts a bootstrap that has not finished.
	t.Run("restarts an unfinished bootstrap after Resume", func(t *testing.T) { //nolint:paralleltest // serial: temp script write+exec (golang/go#22315)
		drv, logPath, home := newDriver(t, "true")

		_, err := drv.Start(context.Background())
		require.NoError(t, err)
		_, err = drv.Pause(context.Background())
		require.NoError(t, err)
		_, err = drv.Resume(context.Background())
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(home, nil, 0o600))

		require.Eventually(t, func() bool {
			return countCalls(t, logPath, bootstrapCall) == 1
		}, 10*time.Second, 20*time.Millisecond)
	})

	t.Run("bootstraps again after Reboot", func(t *testing.T) { //nolint:paralleltest // serial: temp script write+exec (golang/go#22315)
		drv, logPath, home := newDriver(t, "true")
		require.NoError(t, os.WriteFile(home, nil, 0o600))

		_, err := drv.Start(context.Background())
		require.NoError(t, err)
		require.NoError(t, drv.WaitReady(context.Background(), time.Second))

		calls := countCalls(t, logPath, bootstrapCall)

		_, err = drv.Reboot(context.Background(), WithForce())
		require.NoError(t, err)
		_, err = drv.Pause(context.Background())
		require.NoError(t, err)
		_, err = drv.Resume(context.Background())
		require.NoError(t, err)

		require.Eventually(t, func() bool {
			return countCalls(t, logPath, bootstrapCall) > calls
		}, 10*time.Second, 20*time.Millisecond)
	})

	t.Run("skips an attempt that belongs to an earlier boot", func(t *testing.T) { //nolint:paralleltest // serial: temp script write+exec (golang/go#22315)
		drv, logPath, _ := newDriver(t, "true")

		_, err := drv.Start(context.Background())
		require.NoError(t, err)
		require.NoError(t, drv.ensureSWCDOnce(context.Background(), &swcdBootstrap{}))
		assert.Zero(t, countCalls(t, logPath, "spawn"))
	})

	t.Run("Start cancels the attempt of a failed boot", func(t *testing.T) { //nolint:paralleltest // serial: temp script write+exec (golang/go#22315)
		drv, _, _ := newDriver(t, "true")

		_, err := drv.Start(context.Background())
		require.NoError(t, err)

		// The state is FAILED before the reaper clears bootCancel when the display
		// server exits first.
		drv.mu.Lock()
		cancelBoot := drv.bootCancel
		failedGuest := drv.cmd
		canceled := false
		drv.bootCancel = func() {
			canceled = true

			cancelBoot()
		}
		drv.state = devicev1alpha1.GuestState_GUEST_STATE_FAILED
		drv.mu.Unlock()

		t.Cleanup(func() {
			_ = terminateProcessGroup(failedGuest.Process, true)
		})

		_, err = drv.Start(context.Background())
		require.NoError(t, err)
		assert.True(t, canceled)
	})

	t.Run("WaitReady does not bootstrap before Start", func(t *testing.T) { //nolint:paralleltest // serial: temp script write+exec (golang/go#22315)
		drv, logPath, home := newDriver(t, "true")
		require.NoError(t, os.WriteFile(home, nil, 0o600))

		require.NoError(t, drv.WaitReady(context.Background(), time.Second))
		assert.Zero(t, countCalls(t, logPath, "spawn"))
	})

	t.Run("does not repeat a finished bootstrap after Resume", func(t *testing.T) { //nolint:paralleltest // serial: temp script write+exec (golang/go#22315)
		drv, logPath, home := newDriver(t, "true")
		require.NoError(t, os.WriteFile(home, nil, 0o600))

		_, err := drv.Start(context.Background())
		require.NoError(t, err)
		require.NoError(t, drv.WaitReady(context.Background(), time.Second))
		_, err = drv.Pause(context.Background())
		require.NoError(t, err)

		waitCalls := countCalls(t, logPath, "wait home")

		_, err = drv.Resume(context.Background())
		require.NoError(t, err)
		assert.Never(t, func() bool {
			return countCalls(t, logPath, "wait home") > waitCalls
		}, 500*time.Millisecond, 50*time.Millisecond)
	})

	// ROOT CAUSE:
	//
	// WaitReady held a driver-wide mutex while `launchctl` ran without a time
	// limit. Start and Reboot needed the same mutex while they held opMu. One
	// `launchctl` call that did not return blocked all lifecycle operations and
	// kept WarmPool replicas from pausing.
	//
	// The mutex now belongs to one boot, and each attempt has a time limit.
	t.Run("does not block Reboot while launchctl hangs", func(t *testing.T) { //nolint:paralleltest // serial: temp script write+exec (golang/go#22315)
		drv, logPath, home := newDriver(t, "exec sleep 30")

		_, err := drv.Start(context.Background())
		require.NoError(t, err)

		// Cancel the background attempt, so that WaitReady owns the one that hangs.
		drv.mu.Lock()
		drv.bootCancel()
		drv.mu.Unlock()

		require.NoError(t, os.WriteFile(home, nil, 0o600))

		waitCtx, cancelWait := context.WithCancel(context.Background())
		waitDone := make(chan struct{})

		go func() {
			defer close(waitDone)

			_ = drv.WaitReady(waitCtx, time.Second)
		}()

		t.Cleanup(func() {
			cancelWait()
			<-waitDone
		})

		require.Eventually(t, func() bool {
			return countCalls(t, logPath, "spawn /bin/launchctl list") == 1
		}, 10*time.Second, 20*time.Millisecond)

		rebootDone := make(chan error, 1)

		go func() {
			_, rebootErr := drv.Reboot(context.Background(), WithForce())
			rebootDone <- rebootErr
		}()

		select {
		case rebootErr := <-rebootDone:
			require.NoError(t, rebootErr)
		case <-time.After(5 * time.Second):
			cancelWait()
			t.Fatal("Reboot did not return while launchctl was hanging")
		}
	})

	t.Run("WaitReady returns after the time limit when launchctl hangs", func(t *testing.T) { //nolint:paralleltest // serial: temp script write+exec (golang/go#22315)
		// Without exec, sleep is a child that keeps the output pipes open after
		// the fake x86sim is killed.
		drv, _, home := newDriver(t, "sleep 30")
		drv.swcdTimeout = 200 * time.Millisecond

		require.NoError(t, os.WriteFile(home, nil, 0o600))

		_, err := drv.Start(context.Background())
		require.NoError(t, err)

		start := time.Now()

		require.NoError(t, drv.WaitReady(context.Background(), time.Second))
		assert.Less(t, time.Since(start), 20*time.Second)
	})
}
