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

// Package actions executes ordered Workspace runtime lifecycle actions.
package actions

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"

	"github.com/nekomeowww/rc/internal/common/lifecycle"
	"github.com/nekomeowww/rc/internal/common/podlayout"
)

// Run executes actions serially and stops at the first failure.
func Run(ctx context.Context, actions []lifecycle.Action, stdin io.Reader, stdout, stderr io.Writer) error {
	for index, action := range actions {
		command, err := actionCommand(ctx, action)
		if err != nil {
			return fmt.Errorf("prepare lifecycle action %d: %w", index+1, err)
		}

		command.Stdin = stdin
		command.Stdout = stdout

		command.Stderr = stderr

		err = command.Run()
		if err != nil {
			return fmt.Errorf("run lifecycle action %d: %w", index+1, err)
		}
	}

	return nil
}

func actionCommand(ctx context.Context, action lifecycle.Action) (*exec.Cmd, error) {
	hasCommand := len(action.Command) > 0

	hasScript := action.Script != ""

	if hasCommand == hasScript {
		return nil, errors.New("exactly one of command or script must be set")
	}

	var command *exec.Cmd

	if hasCommand {
		if action.Command[0] == "" {
			return nil, errors.New("command executable must not be empty")
		}

		command = exec.CommandContext(ctx, action.Command[0], action.Command[1:]...)
	} else {
		arguments := podlayout.Current().ScriptCommand(action.Script)
		command = exec.CommandContext(ctx, arguments[0], arguments[1:]...)
	}

	command.Dir = action.WorkingDirectory
	if command.Dir == "" {
		command.Dir = podlayout.Current().Workspace
	}

	return command, nil
}
