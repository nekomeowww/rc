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

// Package lifecycle executes ordered Workspace runtime lifecycle actions.
package lifecycle

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/nekomeowww/rc/internal/rcnative"
)

const (
	// DefaultWorkingDirectory is used when a lifecycle action omits workingDirectory.
	DefaultWorkingDirectory = "/workspace"
	// DefaultTimeout bounds one lifecycle action when timeout is omitted or non-positive.
	DefaultTimeout = 10 * time.Minute
	// RunPolicyAlways executes an action on every Pod start.
	RunPolicyAlways = "Always"
	// RunPolicyOnce skips an action when its content-addressed marker already exists.
	RunPolicyOnce = "Once"
	// LifecycleDoneDirName stores content-addressed completion markers under <home>/.rc/.
	LifecycleDoneDirName = "lifecycle-done"
)

// Action is the runtime representation of one exact argv or shell script.
type Action struct {
	Name             string        `json:"name,omitempty"`
	RunPolicy        string        `json:"runPolicy,omitempty"`
	Command          []string      `json:"command,omitempty"`
	Script           string        `json:"script,omitempty"`
	WorkingDirectory string        `json:"workingDirectory,omitempty"`
	Timeout          time.Duration `json:"timeout,omitempty"`
}

// RunOptions configures optional runtime overrides for RunWithOptions.
type RunOptions struct {
	// HomeDir overrides the home directory used for RunPolicy: Once markers.
	// When empty, HOME from the process environment is used, falling back to
	// rcnative.Current().Home.
	HomeDir string
}

// StepHash computes a deterministic SHA-256 hex digest of the normalized step
// name, command/script, and workingDirectory. It never hashes environment
// variables or secret values.
func StepHash(action Action) string {
	workingDir := action.WorkingDirectory
	if workingDir == "" {
		workingDir = DefaultWorkingDirectory
	}
	payload := struct {
		Name             string   `json:"name,omitempty"`
		Command          []string `json:"command,omitempty"`
		Script           string   `json:"script,omitempty"`
		WorkingDirectory string   `json:"workingDirectory"`
	}{
		Name:             action.Name,
		Command:          action.Command,
		Script:           action.Script,
		WorkingDirectory: workingDir,
	}
	data, _ := json.Marshal(payload)
	sum := sha256.Sum256(data)

	return hex.EncodeToString(sum[:])
}

// DoneMarkerPath returns the persistent marker path for a RunPolicy: Once action.
func DoneMarkerPath(homeDir string, action Action) string {
	return filepath.Join(homeDir, ".rc", LifecycleDoneDirName, StepHash(action))
}

// Encode serializes actions into one argument safe for a Pod command.
func Encode(actions []Action) (string, error) {
	data, err := json.Marshal(actions)
	if err != nil {
		return "", fmt.Errorf("marshal lifecycle actions: %w", err)
	}

	return base64.RawURLEncoding.EncodeToString(data), nil
}

// Decode restores actions encoded by Encode.
func Decode(encoded string) ([]Action, error) {
	data, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return nil, fmt.Errorf("decode lifecycle actions: %w", err)
	}
	actions := make([]Action, 0)
	if err := json.Unmarshal(data, &actions); err != nil {
		return nil, fmt.Errorf("unmarshal lifecycle actions: %w", err)
	}

	return actions, nil
}

// Run executes actions serially and stops at the first failure.
func Run(ctx context.Context, actions []Action, stdin io.Reader, stdout, stderr io.Writer) error {
	return RunWithOptions(ctx, actions, stdin, stdout, stderr, RunOptions{})
}

// RunWithOptions executes actions serially with explicit runtime options.
func RunWithOptions(ctx context.Context, actions []Action, stdin io.Reader, stdout, stderr io.Writer, opts RunOptions) error {
	homeDir := resolveHomeDir(opts.HomeDir)
	for index, action := range actions {
		if err := runAction(ctx, index, action, homeDir, stdin, stdout, stderr); err != nil {
			return err
		}
	}

	return nil
}

func runAction(ctx context.Context, index int, action Action, homeDir string, stdin io.Reader, stdout, stderr io.Writer) error {
	label := actionLabel(index, action)
	policy := action.RunPolicy
	if policy == "" {
		policy = RunPolicyAlways
	}
	if policy != RunPolicyAlways && policy != RunPolicyOnce {
		return fmt.Errorf("prepare lifecycle action %s: unsupported runPolicy %q", label, policy)
	}

	var markerPath string
	if policy == RunPolicyOnce {
		markerPath = DoneMarkerPath(homeDir, action)
		if _, err := os.Stat(markerPath); err == nil {
			return nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("check lifecycle action %s marker: %w", label, err)
		}
	}

	timeout := action.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	stepCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	command, err := actionCommand(stepCtx, action)
	if err != nil {
		return fmt.Errorf("prepare lifecycle action %s: %w", label, err)
	}
	command.Stdin = stdin
	command.Stdout = stdout
	command.Stderr = stderr
	// NOTICE: On timeout the context kills only the direct child. When stdout or
	// stderr is not an *os.File, a grandchild still holding the pipe would keep
	// Run waiting on the copy; WaitDelay bounds that wait after the kill.
	// Reference: `go doc os/exec.Cmd.WaitDelay`.
	command.WaitDelay = 2 * time.Second

	if err := command.Run(); err != nil {
		if errors.Is(stepCtx.Err(), context.DeadlineExceeded) {
			return fmt.Errorf("lifecycle action %s timed out after %s: %w", label, timeout, context.DeadlineExceeded)
		}

		return fmt.Errorf("run lifecycle action %s: %w", label, err)
	}

	if policy == RunPolicyOnce {
		if err := writeDoneMarker(markerPath); err != nil {
			return fmt.Errorf("record lifecycle action %s completion marker: %w", label, err)
		}
	}

	return nil
}

func writeDoneMarker(markerPath string) error {
	dir := filepath.Dir(markerPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmpFile, err := os.CreateTemp(dir, ".lifecycle-done-*")
	if err != nil {
		return err
	}
	tmpPath := tmpFile.Name()
	content := []byte(time.Now().UTC().Format(time.RFC3339Nano) + "\n")
	if _, err := tmpFile.Write(content); err != nil {
		_ = tmpFile.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmpFile.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}

	return os.Rename(tmpPath, markerPath)
}

func resolveHomeDir(override string) string {
	if override != "" {
		return override
	}
	if envHome := os.Getenv("HOME"); envHome != "" && envHome != "/" {
		return envHome
	}

	return rcnative.Current().Home
}

func actionLabel(index int, action Action) string {
	if action.Name != "" {
		return fmt.Sprintf("%d (%s)", index+1, action.Name)
	}

	return fmt.Sprintf("%d", index+1)
}

func actionCommand(ctx context.Context, action Action) (*exec.Cmd, error) {
	hasCommand := len(action.Command) > 0
	hasScript := action.Script != ""
	if hasCommand == hasScript {
		return nil, fmt.Errorf("exactly one of command or script must be set")
	}
	var command *exec.Cmd
	if hasCommand {
		if action.Command[0] == "" {
			return nil, fmt.Errorf("command executable must not be empty")
		}
		command = exec.CommandContext(ctx, action.Command[0], action.Command[1:]...)
	} else {
		arguments := rcnative.Current().ScriptCommand(action.Script)
		command = exec.CommandContext(ctx, arguments[0], arguments[1:]...)
	}
	command.Dir = action.WorkingDirectory
	if command.Dir == "" {
		command.Dir = rcnative.Current().Workspace
	}

	return command, nil
}
