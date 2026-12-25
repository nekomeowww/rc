//go:build windows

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
)

func prepareGuestCommand(_ *exec.Cmd) {}

func pauseProcessGroup(_ int) error {
	return fmt.Errorf("process pause is not supported on Windows: %w", ErrUnimplemented)
}

func resumeProcessGroup(_ int) error {
	return fmt.Errorf("process resume is not supported on Windows: %w", ErrUnimplemented)
}

func terminateProcessGroup(proc *os.Process, _ bool) error {
	if proc == nil {
		return nil
	}

	err := proc.Kill()
	if errors.Is(err, os.ErrProcessDone) {
		return nil
	}

	if err != nil {
		return fmt.Errorf("kill guest process %d: %w", proc.Pid, err)
	}

	return nil
}
