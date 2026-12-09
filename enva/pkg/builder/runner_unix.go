//go:build unix

package builder

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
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
//
// NOTICE: on Linux the caller becomes a child subreaper and every process
// below it is stopped after each step, which is right only when the caller
// runs nothing but steps, as in a build container. A long-lived caller
// uses RunHostStep.
func RunShellStep(ctx context.Context, s step.Step, env []string, out io.Writer) error {
	becomeSubreaper()

	s.Dir = cmp.Or(s.Dir, "/")

	return runUnixStep(ctx, s, env, out, stopLeftovers)
}

// RunHostStep runs a step on the current host for Apply: Args directly, or
// Script with /bin/sh -ec, in the step's directory or the caller's.
//
// Like RunShellStep it runs the step in its own process group and stops
// what the step left running in that group, but it never becomes a child
// subreaper and never touches processes outside the group, so callers such
// as rc-kube may run it while they run other processes. A daemon that left
// the group (setsid) keeps running.
func RunHostStep(ctx context.Context, s step.Step, env []string, out io.Writer) error {
	return runUnixStep(ctx, s, env, out, stopProcessGroup)
}

// runUnixStep runs s in its own process group, then stops what it left
// running with stop, which gets the group ID and returns what it stopped.
func runUnixStep(
	ctx context.Context,
	srv step.Step,
	env []string,
	out io.Writer,
	stop func(pgid int) []string,
) error {
	pipeReader, pipeWriter, err := os.Pipe()
	if err != nil {
		return fmt.Errorf("create output pipe: %w", err)
	}

	defer func() {
		_ = pipeReader.Close()
	}()

	copied := make(chan struct{})

	go func() {
		_, _ = io.Copy(out, pipeReader)

		close(copied)
	}()

	args := srv.Args
	if len(args) == 0 {
		args = []string{
			"/bin/sh",
			"-ec",
			srv.Script,
		}
	}

	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	cmd.Dir = srv.Dir
	cmd.Env = env
	cmd.Stdout = pipeWriter
	cmd.Stderr = pipeWriter
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setpgid: true,
	}
	cmd.Cancel = func() error {
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	runErr := cmd.Start()
	_ = pipeWriter.Close()

	var stopped []string

	if runErr == nil {
		runErr = cmd.Wait()
		stopped = stop(cmd.Process.Pid)
	}

	select {
	case <-copied:
	case <-time.After(outputDrainTimeout):
		_ = pipeReader.Close()

		<-copied
	}

	if len(stopped) > 0 {
		_, _ = fmt.Fprintf(out, "Stopped %s the step left running: %s\n",
			pluralProcesses(len(stopped)), strings.Join(stopped, ", "))
	}

	if runErr != nil {
		return fmt.Errorf("wait: %w", runErr)
	}

	return nil
}

// stopProcessGroup stops the step's process group: SIGTERM, leftoverGrace
// to exit, then SIGKILL. It cannot find processes that left the group.
func stopProcessGroup(pgid int) []string {
	if syscall.Kill(-pgid, 0) != nil {
		return nil
	}

	_ = syscall.Kill(-pgid, syscall.SIGTERM)

	deadline := time.Now().Add(leftoverGrace)
	for syscall.Kill(-pgid, 0) == nil {
		if time.Now().After(deadline) {
			_ = syscall.Kill(-pgid, syscall.SIGKILL)
			break
		}

		time.Sleep(50 * time.Millisecond)
	}

	return []string{
		"process group " + strconv.Itoa(pgid),
	}
}

func pluralProcesses(n int) string {
	if n == 1 {
		return "1 process"
	}

	return fmt.Sprintf("%d processes", n)
}
