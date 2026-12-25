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

package sandbox

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"

	rcsupervisor "github.com/nekomeowww/rc/internal/rckube/supervisor"
)

const osWindows = "windows"

// RuntimeEnv resolves in-Pod home/workspace directories, path normalization,
// and platform default shell selection for sandbox protocol servers.
type RuntimeEnv struct {
	HomeDir      string
	WorkspaceDir string
}

// NewRuntimeEnv resolves homeDir and workspaceDir with fallbacks to supervisor
// roots and os.UserHomeDir.
func NewRuntimeEnv(supervisor *rcsupervisor.Supervisor, homeDir, workspaceDir string) RuntimeEnv {
	if homeDir == "" && supervisor != nil {
		homeDir = supervisor.HomeDir()
	}

	if homeDir == "" {
		homeDir, _ = os.UserHomeDir()
	}

	if workspaceDir == "" && supervisor != nil {
		workspaceDir = supervisor.WorkspaceDir()
	}

	if workspaceDir == "" {
		workspaceDir = homeDir
	}

	return RuntimeEnv{
		HomeDir:      homeDir,
		WorkspaceDir: workspaceDir,
	}
}

// DefaultShell returns the platform default shell binary path.
func (e RuntimeEnv) DefaultShell() string {
	if runtime.GOOS == osWindows {
		return "cmd.exe"
	}

	return "/bin/sh"
}

// ExecShellCommand returns the platform shell binary and arguments to run command.
func (e RuntimeEnv) ExecShellCommand(command string) (string, []string) {
	if runtime.GOOS == osWindows {
		return "cmd.exe", []string{"/C", command}
	}

	return "/bin/sh", []string{"-c", command}
}

// ResolvePath resolves raw according to sandbox path rules:
//   - "" or "~" -> HomeDir
//   - "~/..." -> joined to HomeDir
//   - absolute -> cleaned as-is
//   - relative -> joined to WorkspaceDir (falling back to HomeDir if empty)
func (e RuntimeEnv) ResolvePath(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "~" {
		return e.HomeDir
	}

	if after, ok := strings.CutPrefix(raw, "~/"); ok {
		return filepath.Clean(filepath.Join(e.HomeDir, after))
	}

	if filepath.IsAbs(raw) {
		return filepath.Clean(raw)
	}

	baseDir := e.WorkspaceDir
	if baseDir == "" {
		baseDir = e.HomeDir
	}

	return filepath.Clean(filepath.Join(baseDir, raw))
}
