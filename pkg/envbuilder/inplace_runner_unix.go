//go:build unix

package envbuilder

import (
	"context"
	"io"
	"os/exec"
	"syscall"
)

// ShellStepRunner runs a step with /bin/sh -ec from the root directory, in
// its own process group so cancelling the build also stops what the step
// started.
func ShellStepRunner(ctx context.Context, step InPlaceStep, env []string, out io.Writer) error {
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
