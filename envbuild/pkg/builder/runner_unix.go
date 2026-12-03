//go:build unix

package builder

import (
	"context"
	"io"
	"os/exec"
	"syscall"
)

// ShellStepRunner runs a step with /bin/sh -ec from the root directory, in
// its own process group so cancelling the build also stops what the step
// started.
//
// REVIEW: the process group is killed only on cancellation. A step that
// leaves a background process behind keeps it running while later steps run
// and the filesystem is captured, and if that process still holds the
// output pipe, Run waits until the build is cancelled: with WaitDelay unset,
// os/exec reads the pipes until every holder closes them (`go doc
// os/exec.Cmd.WaitDelay`). Decide whether to kill the group after each step
// and set WaitDelay.
func ShellStepRunner(ctx context.Context, step Step, env []string, out io.Writer) error {
	cmd := exec.CommandContext(ctx, "/bin/sh", "-ec", step.Script)
	cmd.Dir = "/"
	cmd.Env = env
	cmd.Stdout = out
	cmd.Stderr = out
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setpgid: true,
	}
	cmd.Cancel = func() error {
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}

	return cmd.Run()
}
