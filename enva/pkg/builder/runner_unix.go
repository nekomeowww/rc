//go:build unix

package builder

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"github.com/nekomeowww/rc/enva/pkg/builder/step"
)

const (
	// leftoverGrace is how long processes a step left running get to exit
	// after SIGTERM before they are killed.
	leftoverGrace = 3 * time.Second
	// outputDrainTimeout bounds reading the step output after its processes
	// are gone, in case one escaped (see stopLeftovers).
	outputDrainTimeout = 10 * time.Second
)

// RunShellStep runs a step with /bin/sh -ec from the root directory, in
// its own process group so cancelling the build also stops what the step
// started.
//
// Like a Dockerfile RUN, a step does not leave processes behind: whatever it
// started and left running (`service x start`, `daemon &`) is stopped before
// the next step runs and before the filesystem is captured, and the step
// output says so. The step's output goes through a pipe this function owns,
// so a leftover holding it cannot keep the step from finishing.
func RunShellStep(ctx context.Context, s step.Step, env []string, out io.Writer) error {
	becomeSubreaper()

	r, w, err := os.Pipe()
	if err != nil {
		return fmt.Errorf("create output pipe: %w", err)
	}
	defer func() {
		_ = r.Close()
	}()
	copied := make(chan struct{})
	go func() {
		_, _ = io.Copy(out, r)
		close(copied)
	}()

	cmd := exec.CommandContext(ctx, "/bin/sh", "-ec", s.Script)
	cmd.Dir = "/"
	cmd.Env = env
	cmd.Stdout = w
	cmd.Stderr = w
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setpgid: true,
	}
	cmd.Cancel = func() error {
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	runErr := cmd.Start()
	_ = w.Close()
	var stopped []string
	if runErr == nil {
		runErr = cmd.Wait()
		stopped = stopLeftovers(cmd.Process.Pid)
	}

	select {
	case <-copied:
	case <-time.After(outputDrainTimeout):
		_ = r.Close()
		<-copied
	}
	if len(stopped) > 0 {
		_, _ = fmt.Fprintf(out, "Stopped %s the step left running: %s\n",
			pluralProcesses(len(stopped)), strings.Join(stopped, ", "))
	}

	return runErr
}

func pluralProcesses(n int) string {
	if n == 1 {
		return "1 process"
	}

	return fmt.Sprintf("%d processes", n)
}
