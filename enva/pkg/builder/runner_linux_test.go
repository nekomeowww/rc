package builder

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

//nolint:paralleltest // Subreaper daemon test observes process-wide child reaping.
func TestRunShellStepDaemons(t *testing.T) {
	// ROOT CAUSE:
	//
	// Steps ran in their own process group, which was killed only when the
	// build was cancelled. A daemon that called setsid (start-stop-daemon,
	// `service postgresql start`) left the group and kept running, and
	// writing files, while later steps ran and the filesystem was captured.
	//
	// enva is a child subreaper (PID 1 in the build container), so such
	// daemons reparent to it and are stopped after the step.
	t.Run("stops a daemon that left the process group", func(t *testing.T) {
		pidFile := filepath.Join(t.TempDir(), "pid")
		daemon := "setsid sh -c 'echo $$ > " + pidFile + "; exec sleep 60' </dev/null >/dev/null 2>&1 &"
		out, took := runShellStep(t, daemon+" sleep 0.5")

		assert.Less(t, took, 20*time.Second)
		requireStopped(t, pidFile)
		assert.Contains(t, out, "Stopped 1 process the step left running")
	})
}
