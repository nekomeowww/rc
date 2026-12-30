//go:build linux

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

package safemount

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"
)

// namespaceEnv marks the test binary that TestMain started in its own mount
// namespace. Its value is "root" when the parent ran as root and "userns"
// when it ran unprivileged and the child got a user namespace that maps only
// its own IDs to 0.
const namespaceEnv = "RC_SAFEMOUNT_TEST_NAMESPACE"

// mountSkipReason is set when the tests cannot mount, and tests that mount
// skip with it.
var mountSkipReason string

// TestMain runs the tests again in a new mount namespace, adding a user
// namespace when the process is not root, so that mounts stay private to the
// test run. When the kernel or the sandbox forbids that, the tests run here
// and the ones that mount skip.
func TestMain(m *testing.M) {
	if os.Getenv(namespaceEnv) == "" {
		code, err := runInNamespaces()
		if err == nil {
			os.Exit(code)
		}

		mountSkipReason = "could not create a mount namespace: " + err.Error()

		os.Exit(m.Run())
	}

	err := unix.Mount("", "/", "", unix.MS_REC|unix.MS_PRIVATE, "")
	if err != nil {
		mountSkipReason = "could not make mounts private: " + err.Error()
	}

	os.Exit(m.Run())
}

func runInNamespaces() (int, error) {
	namespace := "root"
	attr := &syscall.SysProcAttr{Cloneflags: syscall.CLONE_NEWNS}
	if os.Geteuid() != 0 {
		namespace = "userns"
		attr.Cloneflags |= syscall.CLONE_NEWUSER
		attr.UidMappings = []syscall.SysProcIDMap{{
			ContainerID: 0,
			HostID:      os.Geteuid(),
			Size:        1,
		}}
		attr.GidMappings = []syscall.SysProcIDMap{{
			ContainerID: 0,
			HostID:      os.Getegid(),
			Size:        1,
		}}
	}

	cmd := exec.Command(os.Args[0], os.Args[1:]...) //nolint:gosec // Re-executes the test binary itself.
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr

	cmd.Env = append(os.Environ(), namespaceEnv+"="+namespace)
	cmd.SysProcAttr = attr

	err := cmd.Start()
	if err != nil {
		return 0, err
	}

	code := 0

	err = cmd.Wait()
	if err != nil {
		code = 1
	}
	if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
		code = max(exitErr.ExitCode(), 1)
	}

	return code, nil
}
