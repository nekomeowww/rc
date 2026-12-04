//go:build unix

package builder

import (
	"bytes"
	"context"
	"errors"
	"os"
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
	err = syscall.Kill(pid, 0)
	assert.True(t, errors.Is(err, syscall.ESRCH), "process %d still exists: %v", pid, err)
}

func TestRunShellStepLeftovers(t *testing.T) {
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
