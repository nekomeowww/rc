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

package device

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/utils/ptr"

	devicev1alpha1 "github.com/nekomeowww/rc/apis/sdk/go/datad/device/v1alpha1"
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
  boot)
    trap 'exit 0' TERM INT
    sleep 30 &
    wait $!
    ;;
  shutdown|ctl)
    exit 0
    ;;
  *)
    echo "unknown command: $1" >&2
    exit 1
    ;;
esac
`

// WORKAROUND: Run TestX86SimDriver and its subtests serially (no t.Parallel).
// Root cause: On Linux, writing a temporary executable script with os.WriteFile
// while a sibling parallel test concurrently calls fork() leaks the write FD
// into the forked child briefly before O_CLOEXEC runs, causing ETXTBSY on exec.
// Reference: https://github.com/golang/go/issues/22315
// Remove when: TestX86SimDriver stops writing executable scripts to disk during tests.
func TestX86SimDriver(t *testing.T) { //nolint:paralleltest // serial: temp script write+exec races with fork on Linux (golang/go#22315)
	// ROOT CAUSE:
	//
	// Start previously spawned the guest via exec.CommandContext(ctx, bin, args...),
	// binding the long-lived simulator process to the incoming Start RPC context.
	// As soon as the Start RPC returned and its context was canceled, Go killed the guest.
	//
	// Start now spawns the guest with exec.Command + Setpgid and a reaper goroutine,
	// so canceling the Start context does not kill the guest.
	t.Run("guest survives after Start context cancellation", func(t *testing.T) { //nolint:paralleltest // serial: temp script write+exec (golang/go#22315)
		bin, _ := writeFakeX86Sim(t, defaultFakeX86SimBody)
		drv := NewX86SimDriver(X86SimDriverConfig{
			Model:      "iphone-16",
			BinaryPath: bin,
		})
		t.Cleanup(func() {
			_, _ = drv.Stop(context.Background(), WithForce())
		})

		startCtx, cancel := context.WithCancel(context.Background())
		state, err := drv.Start(startCtx)
		require.NoError(t, err)
		assert.Equal(t, devicev1alpha1.GuestState_GUEST_STATE_RUNNING, state)

		// Cancel the Start RPC context immediately after Start returns.
		cancel()
		time.Sleep(150 * time.Millisecond)

		state, msg := drv.State()
		assert.Equal(t, devicev1alpha1.GuestState_GUEST_STATE_RUNNING, state)
		assert.Empty(t, msg)
	})

	t.Run("reaper marks state failed when guest crashes unexpectedly", func(t *testing.T) { //nolint:paralleltest // serial: temp script write+exec (golang/go#22315)
		bin, _ := writeFakeX86Sim(t, `
if [ "$1" = "boot" ]; then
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
		assert.Contains(t, string(logBytes), "shutdown")

		// Truncate log and verify WithForce skips graceful CLI shutdown.
		require.NoError(t, os.WriteFile(logPath, nil, 0o600))

		_, err = drv.Start(context.Background())
		require.NoError(t, err)

		state, err = drv.Stop(context.Background(), WithForce())
		require.NoError(t, err)
		assert.Equal(t, devicev1alpha1.GuestState_GUEST_STATE_STOPPED, state)

		logBytes, err = os.ReadFile(logPath)
		require.NoError(t, err)
		assert.NotContains(t, string(logBytes), "shutdown")
	})

	t.Run("enforces pause, resume, start, and stop state transitions", func(t *testing.T) { //nolint:paralleltest // serial: temp script write+exec (golang/go#22315)
		bin, logPath := writeFakeX86Sim(t, defaultFakeX86SimBody)
		drv := NewX86SimDriver(X86SimDriverConfig{
			BinaryPath: bin,
		})
		t.Cleanup(func() {
			_, _ = drv.Stop(context.Background(), WithForce())
		})

		// Cannot pause or resume while stopped.
		_, err := drv.Pause(context.Background())
		require.ErrorIs(t, err, ErrFailedPrecondition)

		_, err = drv.Resume(context.Background())
		require.ErrorIs(t, err, ErrFailedPrecondition)

		// Start -> Resume (idempotent) -> Pause -> Start rejected -> Resume -> Resume (idempotent) -> Pause -> Stop (no hang).
		_, err = drv.Start(context.Background())
		require.NoError(t, err)

		state, err := drv.Resume(context.Background())
		require.NoError(t, err)
		assert.Equal(t, devicev1alpha1.GuestState_GUEST_STATE_RUNNING, state)

		state, err = drv.Pause(context.Background())
		require.NoError(t, err)
		assert.Equal(t, devicev1alpha1.GuestState_GUEST_STATE_PAUSED, state)

		// Starting while paused must fail precondition rather than spawning a second process.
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

		// Stopping a paused guest skips graceful CLI shutdown and completes promptly.
		require.NoError(t, os.WriteFile(logPath, nil, 0o600))

		stopCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()

		state, err = drv.Stop(stopCtx)
		require.NoError(t, err)
		assert.Equal(t, devicev1alpha1.GuestState_GUEST_STATE_STOPPED, state)

		logBytes, err := os.ReadFile(logPath)
		require.NoError(t, err)
		assert.NotContains(t, string(logBytes), "shutdown")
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

		// Fold by posture.
		foldResp, err := drv.SetFoldState(context.Background(), devicev1alpha1.FoldPosture_FOLD_POSTURE_FOLDED, nil)
		require.NoError(t, err)
		assert.Equal(t, devicev1alpha1.FoldPosture_FOLD_POSTURE_FOLDED, foldResp.GetPosture())
		assert.Equal(t, int32(0), foldResp.GetCurrentHingeAngle())

		// Unfold by angle.
		foldResp, err = drv.SetFoldState(context.Background(), devicev1alpha1.FoldPosture_FOLD_POSTURE_UNSPECIFIED, ptr.To[int32](180))
		require.NoError(t, err)
		assert.Equal(t, devicev1alpha1.FoldPosture_FOLD_POSTURE_UNFOLDED, foldResp.GetPosture())
		assert.Equal(t, int32(180), foldResp.GetCurrentHingeAngle())

		// Out-of-range angle rejected.
		_, err = drv.SetFoldState(context.Background(), devicev1alpha1.FoldPosture_FOLD_POSTURE_UNSPECIFIED, ptr.To[int32](270))
		require.ErrorIs(t, err, ErrInvalidArgument)

		// Unspecified posture without angle rejected.
		_, err = drv.SetFoldState(context.Background(), devicev1alpha1.FoldPosture_FOLD_POSTURE_UNSPECIFIED, nil)
		require.ErrorIs(t, err, ErrInvalidArgument)

		// Orientation.
		rotResp, err := drv.SetOrientation(context.Background(), devicev1alpha1.Orientation_ORIENTATION_LANDSCAPE_RIGHT)
		require.NoError(t, err)
		assert.Equal(t, devicev1alpha1.Orientation_ORIENTATION_LANDSCAPE_RIGHT, rotResp.GetOrientation())

		_, err = drv.SetOrientation(context.Background(), devicev1alpha1.Orientation_ORIENTATION_UNSPECIFIED)
		require.ErrorIs(t, err, ErrInvalidArgument)

		// Buttons (including timed hold duration).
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
			Model:         "iphone-16",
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

		// Mutate returned slice and verify driver retains original value.
		info.SupportedButtons[0] = devicev1alpha1.HardwareButton_HARDWARE_BUTTON_BACK

		info2, err := drv.HardwareInfo(context.Background())
		require.NoError(t, err)
		assert.Equal(t, []devicev1alpha1.HardwareButton{
			devicev1alpha1.HardwareButton_HARDWARE_BUTTON_SIDE,
		}, info2.GetSupportedButtons())

		_, err = drv.SetFoldState(context.Background(), devicev1alpha1.FoldPosture_FOLD_POSTURE_FOLDED, nil)
		require.ErrorIs(t, err, ErrUnimplemented)
	})

	t.Run("caps noisy CLI output without leaking binary path", func(t *testing.T) { //nolint:paralleltest // serial: temp script write+exec (golang/go#22315)
		bin, _ := writeFakeX86Sim(t, `
head -c 131072 /dev/zero | tr '\0' 'A'
exit 1
`)
		drv := NewX86SimDriver(X86SimDriverConfig{
			BinaryPath: bin,
		})

		err := drv.PressButton(context.Background(), devicev1alpha1.HardwareButton_HARDWARE_BUTTON_HOME, 0)
		require.Error(t, err)
		assert.NotContains(t, err.Error(), bin)
		assert.LessOrEqual(t, len(err.Error()), maxCLIOutputBytes+256)
		assert.Contains(t, err.Error(), "x86sim ctl failed")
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
					_, _ = drv.State()
					_, _ = drv.HardwareInfo(context.Background())
					_, _ = drv.SetOrientation(context.Background(), devicev1alpha1.Orientation_ORIENTATION_PORTRAIT)
					_ = drv.PressButton(context.Background(), devicev1alpha1.HardwareButton_HARDWARE_BUTTON_HOME, 0)
				}
			})
		}

		wg.Wait()
	})
}
