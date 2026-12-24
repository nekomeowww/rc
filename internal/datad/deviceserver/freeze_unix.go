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
	"errors"
	"fmt"
	"os"
	"os/exec"
	"syscall"
)

func prepareGuestCommand(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setpgid: true,
	}
}

// NOTICE: Rootless Device Pods cannot write to cgroup.freeze without host cgroup v2
// delegation, so pauseProcessGroup/resumeProcessGroup signal the guest's dedicated
// process group (-pid) with SIGSTOP/SIGCONT instead of using the cgroup v2 freezer.
func pauseProcessGroup(pid int) error {
	if pid <= 0 {
		return fmt.Errorf("invalid guest pid %d: %w", pid, ErrGuestNotRunning)
	}

	err := syscall.Kill(-pid, syscall.SIGSTOP)
	if errors.Is(err, syscall.ESRCH) {
		return fmt.Errorf("guest process group %d not found: %w", pid, ErrGuestNotRunning)
	}

	if err != nil {
		return fmt.Errorf("send SIGSTOP to process group %d: %w", pid, err)
	}

	return nil
}

func resumeProcessGroup(pid int) error {
	if pid <= 0 {
		return fmt.Errorf("invalid guest pid %d: %w", pid, ErrGuestNotRunning)
	}

	err := syscall.Kill(-pid, syscall.SIGCONT)
	if errors.Is(err, syscall.ESRCH) {
		return fmt.Errorf("guest process group %d not found: %w", pid, ErrGuestNotRunning)
	}

	if err != nil {
		return fmt.Errorf("send SIGCONT to process group %d: %w", pid, err)
	}

	return nil
}

func terminateProcessGroup(proc *os.Process, force bool) error {
	if proc == nil || proc.Pid <= 0 {
		return nil
	}

	sig := syscall.SIGTERM
	if force {
		sig = syscall.SIGKILL
	}

	err := syscall.Kill(-proc.Pid, sig)
	if errors.Is(err, syscall.ESRCH) {
		return nil
	}

	if err != nil {
		return fmt.Errorf("signal guest process group %d: %w", proc.Pid, err)
	}

	return nil
}
