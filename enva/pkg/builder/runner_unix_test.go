//go:build unix

package builder

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/nekomeowww/rc/enva/pkg/builder/step"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func runShellStep(t *testing.T, script string) (string, time.Duration) {
	t.Helper()

	var out bytes.Buffer

	start := time.Now()
	err := RunShellStep(context.Background(), step.Step{
		Name:   "leftover",
		Script: script,
	}, os.Environ(), &out)
	require.NoError(t, err, out.String())

	return out.String(), time.Since(start)
}

func requireStopped(t *testing.T, pidFile string) {
	t.Helper()

	raw, err := os.ReadFile(pidFile)
	require.NoError(t, err)
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	require.NoError(t, err)
	// A stopped process stays a zombie when an earlier RunShellStep made
	// the test a child subreaper, which RunHostStep does not reap.
	stat, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
	if err == nil {
		_, fields, _ := strings.Cut(string(stat), ") ")
		assert.True(t, strings.HasPrefix(fields, "Z"), "process %d still runs: %s", pid, stat)

		return
	}

	err = syscall.Kill(pid, 0)
	assert.ErrorIs(t, err, syscall.ESRCH, "process %d still exists: %v", pid, err)
}

//nolint:paralleltest // RunShellStep stops and reaps all descendants of the test process.
func TestRunShellStepLeftovers(t *testing.T) {
	// ROOT CAUSE:
	//
	// On Linux, RunShellStep becomes a child subreaper and stopLeftovers stops
	// and reaps every descendant of the test process. Running this test or its
	// subtests in parallel let one subtest reap another subtest's leftover
	// process (missing the "the step left running" log) or reap a concurrent
	// RunHostStep child before cmd.Wait ("wait: waitid: no child processes").
	t.Run("returns when a background process holds the output", func(t *testing.T) {
		pidFile := filepath.Join(t.TempDir(), "pid")
		out, took := runShellStep(t, "sleep 60 & echo $! > "+pidFile+"; echo done")

		assert.Less(t, took, 20*time.Second)
		assert.Contains(t, out, "done")
		requireStopped(t, pidFile)
	})

	t.Run("stops a background process that closed the output", func(t *testing.T) {
		pidFile := filepath.Join(t.TempDir(), "pid")
		out, _ := runShellStep(t, "sleep 60 </dev/null >/dev/null 2>&1 & echo $! > "+pidFile)

		requireStopped(t, pidFile)
		assert.Contains(t, out, "the step left running")
	})
}

func runHostStep(t *testing.T, s step.Step) (string, error) {
	t.Helper()

	var out bytes.Buffer

	err := RunHostStep(context.Background(), s, os.Environ(), &out)

	return out.String(), err
}

func TestRunHostStep(t *testing.T) {
	t.Parallel()

	t.Run("runs the script in its directory", func(t *testing.T) {
		t.Parallel()

		dir, err := filepath.EvalSymlinks(t.TempDir())
		require.NoError(t, err)
		out, err := runHostStep(t, step.Step{
			Name:   "pwd",
			Script: "pwd",
			Dir:    dir,
		})
		require.NoError(t, err)
		assert.Equal(t, dir+"\n", out)
	})

	t.Run("runs args with no shell", func(t *testing.T) {
		t.Parallel()

		out, err := runHostStep(t, step.Step{
			Name: "echo",
			Args: []string{
				"echo",
				"$HOME; not expanded",
			},
		})
		require.NoError(t, err)
		assert.Equal(t, "$HOME; not expanded\n", out)
	})

	t.Run("stops on the first failing command", func(t *testing.T) {
		t.Parallel()

		out, err := runHostStep(t, step.Step{
			Name:   "fail",
			Script: "false\necho unreachable",
		})
		require.Error(t, err)
		assert.NotContains(t, out, "unreachable")
	})

	t.Run("stops what the step left in its process group", func(t *testing.T) {
		t.Parallel()

		pidFile := filepath.Join(t.TempDir(), "pid")
		_, err := runHostStep(t, step.Step{
			Name:   "leftover",
			Script: "sleep 60 </dev/null >/dev/null 2>&1 & echo $! > " + pidFile,
		})
		require.NoError(t, err)
		requireStopped(t, pidFile)
	})

	// RunShellStep stops every process below the caller, which in a
	// long-lived caller such as rc-kube includes processes no step started.
	t.Run("leaves the caller's other processes running", func(t *testing.T) {
		t.Parallel()

		other := exec.Command("sleep", "60")
		require.NoError(t, other.Start())
		t.Cleanup(func() {
			_ = other.Process.Kill()
			_ = other.Wait()
		})

		_, err := runHostStep(t, step.Step{
			Name:   "noop",
			Script: ":",
		})
		require.NoError(t, err)
		assert.NoError(t, syscall.Kill(other.Process.Pid, 0))
	})
}
