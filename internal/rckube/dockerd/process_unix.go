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

package dockerd

import (
	"errors"
	"fmt"
	"os"
	"syscall"
)

// daemonProcAttr starts the dockerd command line in its own process group,
// so killDaemon reaches every process of it.
func daemonProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setpgid: true}
}

// killDaemon sends SIGKILL to the process group of the dockerd command line.
//
// NOTICE: the command line is `docker-init -- dockerd`. docker-init (tini)
// passes SIGTERM on to dockerd, but SIGKILL ends docker-init itself, so a
// kill of only that process leaves dockerd running.
// Reference: kill(2) (https://man7.org/linux/man-pages/man2/kill.2.html),
// a negative pid signals every process of the process group.
func killDaemon(process *os.Process) error {
	err := syscall.Kill(-process.Pid, syscall.SIGKILL)
	if err != nil && !errors.Is(err, syscall.ESRCH) {
		return fmt.Errorf("kill the dockerd process group %d: %w", process.Pid, err)
	}

	return nil
}
