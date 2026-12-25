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
	"math"
	"os/exec"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestProcessGroupFreeze(t *testing.T) {
	t.Parallel()

	t.Run("rejects non-positive pid without signaling current process group", func(t *testing.T) {
		t.Parallel()

		err := pauseProcessGroup(0)
		require.ErrorIs(t, err, ErrGuestNotRunning)

		err = pauseProcessGroup(-1)
		require.ErrorIs(t, err, ErrGuestNotRunning)

		err = resumeProcessGroup(0)
		require.ErrorIs(t, err, ErrGuestNotRunning)

		err = resumeProcessGroup(-42)
		require.ErrorIs(t, err, ErrGuestNotRunning)
	})

	t.Run("pauses, resumes, and terminates a process group", func(t *testing.T) {
		t.Parallel()

		cmd := exec.Command("sleep", "30")
		prepareGuestCommand(cmd)
		require.NoError(t, cmd.Start())

		pid := cmd.Process.Pid
		t.Cleanup(func() {
			_ = terminateProcessGroup(cmd.Process, true)
			_ = cmd.Wait()
		})

		require.NoError(t, pauseProcessGroup(pid))
		require.NoError(t, resumeProcessGroup(pid))
		require.NoError(t, terminateProcessGroup(cmd.Process, true))
		_ = cmd.Wait()

		// Terminating an already-exited process group is idempotent.
		assert.NoError(t, terminateProcessGroup(cmd.Process, false))
	})

	t.Run("translates ESRCH to ErrGuestNotRunning", func(t *testing.T) {
		t.Parallel()

		// MaxInt32 exceeds OS PID limits on Linux and macOS, avoiding PID-reuse flakes.
		const nonexistentPID = math.MaxInt32

		require.ErrorIs(t, pauseProcessGroup(nonexistentPID), ErrGuestNotRunning)
		require.ErrorIs(t, resumeProcessGroup(nonexistentPID), ErrGuestNotRunning)
	})
}
