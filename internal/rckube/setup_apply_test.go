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

package rckube

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/envbuild/pkg/envspec"
)

const (
	testDotfilesRepo = "https://example.com/user/dotfiles.git"
	testGoVersion    = "1.24"
	testBadContent   = "bad"
)

type recordedCommandRunner struct {
	commands []CommandSpec
	onRun    func(ctx context.Context, cmd CommandSpec) error
}

func (r *recordedCommandRunner) Run(ctx context.Context, cmd CommandSpec) error {
	r.commands = append(r.commands, cmd)
	if r.onRun != nil {
		return r.onRun(ctx, cmd)
	}

	return nil
}

func TestParseUserSpec(t *testing.T) {
	t.Parallel()

	t.Run("parses JSON", func(t *testing.T) {
		t.Parallel()

		jsonPayload := `{
		"toolManager": "mise",
		"tools": {"go": "1.24"},
		"files": [
			{"path": "~/.gitconfig", "content": "[user]\nname = agent\n", "mode": "0600"}
		]
	}`
		spec, err := ParseUserSpec([]byte(jsonPayload))
		require.NoError(t, err)
		assert.Equal(t, envspec.ToolManagerMise, spec.ToolManager)
		assert.Equal(t, map[string]string{
			"go": testGoVersion,
		}, spec.Tools)
		require.Len(t, spec.Files, 1)
		assert.Equal(t, "~/.gitconfig", spec.Files[0].Path)
		assert.Equal(t, "0600", spec.Files[0].Mode)
	})

	t.Run("parses YAML", func(t *testing.T) {
		t.Parallel()

		yamlPayload := `
toolManager: proto
tools:
  node: "22"
dotfiles:
  repository: https://example.com/user/dotfiles.git
  ref: main
files:
  - path: /workspace/.envrc
    content: "export FOO=bar\n"
    overwrite: true
`
		yamlSpec, err := ParseUserSpec([]byte(yamlPayload))
		require.NoError(t, err)
		assert.Equal(t, envspec.ToolManagerProto, yamlSpec.ToolManager)
		require.NotNil(t, yamlSpec.Dotfiles)
		assert.Equal(t, testDotfilesRepo, yamlSpec.Dotfiles.Repository)
		assert.Equal(t, "main", yamlSpec.Dotfiles.Ref)
		require.Len(t, yamlSpec.Files, 1)
		assert.True(t, yamlSpec.Files[0].Overwrite)
	})

	t.Run("rejects invalid payloads", func(t *testing.T) {
		t.Parallel()

		cases := []struct {
			name    string
			payload string
		}{
			{
				name:    "empty",
				payload: "   \n",
			},
			{
				name:    "unknown field",
				payload: `{"unknownField": true}`,
			},
			{
				name:    "invalid tool manager",
				payload: `{"toolManager": "asdf"}`,
			},
			{
				name:    "path traversal",
				payload: `{"files": [{"path": "~/../etc/passwd", "content": "x"}]}`,
			},
			{
				name:    "invalid mode",
				payload: `{"files": [{"path": "~/.bashrc", "content": "x", "mode": "9999"}]}`,
			},
			{
				name:    "empty dotfiles repository",
				payload: `{"dotfiles": {"ref": "main"}}`,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				_, err := ParseUserSpec([]byte(tc.payload))
				require.Error(t, err)
			})
		}
	})
}

func TestApplyUserSpaceInlineFiles(t *testing.T) {
	t.Parallel()

	t.Run("writes files with their modes and keeps user edits on re-apply", func(t *testing.T) {
		t.Parallel()

		homeDir := t.TempDir()
		workspaceDir := t.TempDir()

		spec := &envspec.UserSpec{
			Files: []envspec.InlineFile{
				{
					Path:    "~/.config/app/settings.json",
					Content: `{"theme":"dark"}`,
				},
				{
					Path:    "~/.ssh/config",
					Content: "Host example.com\n",
					Mode:    "0600",
				},
				{
					Path:      "/workspace/scripts/hello.sh",
					Content:   "#!/bin/sh\necho hi\n",
					Mode:      "0755",
					Overwrite: true,
				},
			},
		}

		require.NoError(t, ApplyUserSpace(context.Background(), spec, ApplyUserSpaceOptions{
			HomeDir:      homeDir,
			WorkspaceDir: workspaceDir,
		}))

		settingsPath := filepath.Join(homeDir, ".config", "app", "settings.json")
		sshConfigPath := filepath.Join(homeDir, ".ssh", "config")
		scriptPath := filepath.Join(workspaceDir, "scripts", "hello.sh")

		gotSettings, err := os.ReadFile(settingsPath)
		require.NoError(t, err)
		assert.Equal(t, `{"theme":"dark"}`, string(gotSettings))

		gotSSH, err := os.ReadFile(sshConfigPath)
		require.NoError(t, err)
		assert.Equal(t, "Host example.com\n", string(gotSSH))

		gotScript, err := os.ReadFile(scriptPath)
		require.NoError(t, err)
		assert.Equal(t, "#!/bin/sh\necho hi\n", string(gotScript))

		if runtime.GOOS != "windows" {
			settingsInfo, err := os.Stat(settingsPath)
			require.NoError(t, err)
			assert.Equal(t, os.FileMode(0o644), settingsInfo.Mode().Perm())

			sshInfo, err := os.Stat(sshConfigPath)
			require.NoError(t, err)
			assert.Equal(t, os.FileMode(0o600), sshInfo.Mode().Perm())

			scriptInfo, err := os.Stat(scriptPath)
			require.NoError(t, err)
			assert.Equal(t, os.FileMode(0o755), scriptInfo.Mode().Perm())
		}

		// Simulate user editing both files; re-apply should preserve Overwrite==false
		// and update Overwrite==true.
		require.NoError(t, os.WriteFile(settingsPath, []byte(`{"theme":"user-custom"}`), 0o644))
		require.NoError(t, os.WriteFile(scriptPath, []byte("#!/bin/sh\necho edited\n"), 0o755))

		require.NoError(t, ApplyUserSpace(context.Background(), spec, ApplyUserSpaceOptions{
			HomeDir:      homeDir,
			WorkspaceDir: workspaceDir,
		}))

		gotSettings, err = os.ReadFile(settingsPath)
		require.NoError(t, err)
		assert.Equal(t, `{"theme":"user-custom"}`, string(gotSettings), "overwrite=false must not clobber user edits")

		gotScript, err = os.ReadFile(scriptPath)
		require.NoError(t, err)
		assert.Equal(t, "#!/bin/sh\necho hi\n", string(gotScript), "overwrite=true must replace existing file")
	})

	t.Run("rejects traversal and symlink escapes", func(t *testing.T) {
		t.Parallel()

		homeDir := t.TempDir()
		workspaceDir := t.TempDir()
		outsideDir := t.TempDir()

		// Traversal path rejected.
		err := ApplyUserSpace(context.Background(), &envspec.UserSpec{
			Files: []envspec.InlineFile{
				{
					Path:    "~/../escape.txt",
					Content: testBadContent,
				},
			},
		}, ApplyUserSpaceOptions{
			HomeDir:      homeDir,
			WorkspaceDir: workspaceDir,
		})
		require.Error(t, err)

		// Path outside ~/ and /workspace/ rejected.
		err = ApplyUserSpace(context.Background(), &envspec.UserSpec{
			Files: []envspec.InlineFile{
				{
					Path:    "/etc/rc-should-not-write",
					Content: testBadContent,
				},
			},
		}, ApplyUserSpaceOptions{
			HomeDir:      homeDir,
			WorkspaceDir: workspaceDir,
		})
		require.Error(t, err)

		if runtime.GOOS == "windows" {
			return
		}

		// Parent directory symlink escaping homeDir is rejected.
		require.NoError(t, os.Symlink(outsideDir, filepath.Join(homeDir, "escape-dir")))
		err = ApplyUserSpace(context.Background(), &envspec.UserSpec{
			Files: []envspec.InlineFile{
				{
					Path:    "~/escape-dir/pwned.txt",
					Content: testBadContent,
				},
			},
		}, ApplyUserSpaceOptions{
			HomeDir:      homeDir,
			WorkspaceDir: workspaceDir,
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "escapes target root")

		// Target file symlink escaping workspaceDir is rejected.
		outsideFile := filepath.Join(outsideDir, "secret.txt")
		require.NoError(t, os.WriteFile(outsideFile, []byte("original"), 0o600))
		require.NoError(t, os.Symlink(outsideFile, filepath.Join(workspaceDir, "link.txt")))
		err = ApplyUserSpace(context.Background(), &envspec.UserSpec{
			Files: []envspec.InlineFile{
				{
					Path:      "/workspace/link.txt",
					Content:   "clobbered",
					Overwrite: true,
				},
			},
		}, ApplyUserSpaceOptions{
			HomeDir:      homeDir,
			WorkspaceDir: workspaceDir,
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "escapes target root")

		gotOutside, readErr := os.ReadFile(outsideFile)
		require.NoError(t, readErr)
		assert.Equal(t, "original", string(gotOutside))
	})
}

func TestApplyUserSpaceDotfiles(t *testing.T) {
	t.Parallel()

	t.Run("clones, installs, and skips an unchanged spec", func(t *testing.T) {
		t.Parallel()

		homeDir := t.TempDir()
		workspaceDir := t.TempDir()
		expectedTarget := filepath.Join(homeDir, "dotfiles")

		runner := &recordedCommandRunner{
			onRun: func(_ context.Context, cmd CommandSpec) error {
				// Simulate git clone creating the repo directory with install.sh.
				if cmd.Name == "git" && len(cmd.Args) >= 3 && cmd.Args[0] == "clone" {
					if err := os.MkdirAll(filepath.Join(cmd.Args[2], ".git"), 0o755); err != nil {
						return err
					}
					return os.WriteFile(filepath.Join(cmd.Args[2], "install.sh"), []byte("#!/bin/sh\n"), 0o755)
				}
				return nil
			},
		}

		spec := &envspec.UserSpec{
			Dotfiles: &envspec.DotfilesSpec{
				Repository: testDotfilesRepo,
				Ref:        "v1.0.0",
			},
		}

		require.NoError(t, ApplyUserSpace(context.Background(), spec, ApplyUserSpaceOptions{
			HomeDir:      homeDir,
			WorkspaceDir: workspaceDir,
			Runner:       runner,
		}))

		require.Len(t, runner.commands, 3)
		assert.Equal(t, "git", runner.commands[0].Name)
		assert.Equal(t, []string{
			"clone",
			testDotfilesRepo,
			expectedTarget,
		}, runner.commands[0].Args)
		assert.Equal(t, []string{
			"HOME=" + homeDir,
		}, runner.commands[0].Env)

		assert.Equal(t, "git", runner.commands[1].Name)
		assert.Equal(t, []string{
			"-C",
			expectedTarget,
			"checkout",
			"v1.0.0",
		}, runner.commands[1].Args)

		assert.Equal(t, expectedTarget, runner.commands[2].Dir)
		assert.Contains(t, commandScript(t, runner.commands[2]), "install.sh")

		markerPath := DotfilesMarkerPath(homeDir, spec.Dotfiles)
		_, err := os.Stat(markerPath)
		require.NoError(t, err, "dotfiles completion marker must exist")

		// Second run with the same spec must be a no-op (no git, no install script).
		runner.commands = nil
		require.NoError(t, ApplyUserSpace(context.Background(), spec, ApplyUserSpaceOptions{
			HomeDir:      homeDir,
			WorkspaceDir: workspaceDir,
			Runner:       runner,
		}))
		assert.Empty(t, runner.commands, "re-run with unchanged dotfiles spec must skip clone/install")

		// Changing Ref changes the marker hash and runs update + install.
		updatedSpec := &envspec.UserSpec{
			Dotfiles: &envspec.DotfilesSpec{
				Repository: testDotfilesRepo,
				Ref:        "v2.0.0",
			},
		}
		require.NoError(t, ApplyUserSpace(context.Background(), updatedSpec, ApplyUserSpaceOptions{
			HomeDir:      homeDir,
			WorkspaceDir: workspaceDir,
			Runner:       runner,
		}))
		require.Len(t, runner.commands, 3)
		assert.Equal(t, []string{
			"-C",
			expectedTarget,
			"fetch",
			"--all",
			"--tags",
		}, runner.commands[0].Args)
		assert.Equal(t, []string{
			"-C",
			expectedTarget,
			"checkout",
			"v2.0.0",
		}, runner.commands[1].Args)
		assert.Contains(t, commandScript(t, runner.commands[2]), "install.sh")

		updatedMarkerPath := DotfilesMarkerPath(homeDir, updatedSpec.Dotfiles)
		assert.NotEqual(t, markerPath, updatedMarkerPath)
		_, err = os.Stat(updatedMarkerPath)
		require.NoError(t, err)
	})

	t.Run("auto-detects bootstrap.sh when install.sh is absent", func(t *testing.T) {
		t.Parallel()

		homeDir := t.TempDir()
		customTarget := filepath.Join(homeDir, "my-dots")
		require.NoError(t, os.MkdirAll(filepath.Join(customTarget, ".git"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(customTarget, "bootstrap.sh"), []byte("#!/bin/sh\n"), 0o755))

		runner := &recordedCommandRunner{}
		spec := &envspec.UserSpec{
			Dotfiles: &envspec.DotfilesSpec{
				Repository: testDotfilesRepo,
				TargetPath: "~/my-dots",
			},
		}

		require.NoError(t, ApplyUserSpace(context.Background(), spec, ApplyUserSpaceOptions{
			HomeDir:      homeDir,
			WorkspaceDir: t.TempDir(),
			Runner:       runner,
		}))

		require.Len(t, runner.commands, 3)
		assert.Equal(t, []string{
			"-C",
			customTarget,
			"fetch",
			"--all",
			"--tags",
		}, runner.commands[0].Args)
		assert.Equal(t, []string{
			"-C",
			customTarget,
			"pull",
			"--ff-only",
		}, runner.commands[1].Args)
		assert.Equal(t, customTarget, runner.commands[2].Dir)
		assert.Contains(t, commandScript(t, runner.commands[2]), "bootstrap.sh")
	})

	t.Run("runs explicit installCommand instead of auto-detected scripts", func(t *testing.T) {
		t.Parallel()

		homeDir := t.TempDir()
		target := filepath.Join(homeDir, "dotfiles")
		require.NoError(t, os.MkdirAll(filepath.Join(target, ".git"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(target, "install.sh"), []byte("#!/bin/sh\n"), 0o755))

		runner := &recordedCommandRunner{}
		spec := &envspec.UserSpec{
			Dotfiles: &envspec.DotfilesSpec{
				Repository:     testDotfilesRepo,
				InstallCommand: "make install",
			},
		}

		require.NoError(t, ApplyUserSpace(context.Background(), spec, ApplyUserSpaceOptions{
			HomeDir:      homeDir,
			WorkspaceDir: t.TempDir(),
			Runner:       runner,
		}))

		require.Len(t, runner.commands, 3)
		assert.Equal(t, target, runner.commands[2].Dir)
		assert.Contains(t, commandScript(t, runner.commands[2]), "make install")
	})

	t.Run("failed install does not write marker", func(t *testing.T) {
		t.Parallel()

		homeDir := t.TempDir()
		runner := &recordedCommandRunner{
			onRun: func(_ context.Context, cmd CommandSpec) error {
				if cmd.Name != "git" {
					return errors.New("install failed")
				}
				return nil
			},
		}
		spec := &envspec.UserSpec{
			Dotfiles: &envspec.DotfilesSpec{
				Repository:     testDotfilesRepo,
				InstallCommand: "./fail.sh",
			},
		}

		err := ApplyUserSpace(context.Background(), spec, ApplyUserSpaceOptions{
			HomeDir:      homeDir,
			WorkspaceDir: t.TempDir(),
			Runner:       runner,
		})
		require.Error(t, err)
		_, statErr := os.Stat(DotfilesMarkerPath(homeDir, spec.Dotfiles))
		assert.True(t, errors.Is(statErr, os.ErrNotExist), "marker must not be written when install fails")
	})
}

func TestApplyUserSpaceTools(t *testing.T) {
	t.Parallel()

	t.Run("defaults to mise for empty and auto toolManager", func(t *testing.T) {
		t.Parallel()

		for _, manager := range []envspec.ToolManager{
			"",
			envspec.ToolManagerAuto,
			envspec.ToolManagerMise,
		} {
			homeDir := t.TempDir()
			runner := &recordedCommandRunner{}
			spec := &envspec.UserSpec{
				ToolManager: manager,
				Tools: map[string]string{
					"node": "22",
					"go":   "1.24",
				},
			}

			require.NoError(t, ApplyUserSpace(context.Background(), spec, ApplyUserSpaceOptions{
				HomeDir:      homeDir,
				WorkspaceDir: t.TempDir(),
				Runner:       runner,
			}))

			require.Len(t, runner.commands, 1)
			assert.Equal(t, "mise", runner.commands[0].Name)
			assert.Equal(t, []string{
				"use",
				"--global",
				"go@1.24",
				"node@22",
			}, runner.commands[0].Args)
			assert.Equal(t, homeDir, runner.commands[0].Dir)
			assert.Equal(t, []string{
				"HOME=" + homeDir,
			}, runner.commands[0].Env)
		}
	})

	t.Run("installs tools via proto in sorted order", func(t *testing.T) {
		t.Parallel()

		homeDir := t.TempDir()
		runner := &recordedCommandRunner{}
		spec := &envspec.UserSpec{
			ToolManager: envspec.ToolManagerProto,
			Tools: map[string]string{
				"rust": "1.85",
				"go":   "1.24",
			},
		}

		require.NoError(t, ApplyUserSpace(context.Background(), spec, ApplyUserSpaceOptions{
			HomeDir:      homeDir,
			WorkspaceDir: t.TempDir(),
			Runner:       runner,
		}))

		require.Len(t, runner.commands, 2)
		assert.Equal(t, "proto", runner.commands[0].Name)
		assert.Equal(t, []string{
			"install",
			"--pin",
			"global",
			"go",
			testGoVersion,
		}, runner.commands[0].Args)
		assert.Equal(t, "proto", runner.commands[1].Name)
		assert.Equal(t, []string{
			"install",
			"--pin",
			"global",
			"rust",
			"1.85",
		}, runner.commands[1].Args)
	})
}

// commandScript returns the script a lifecycle command runs: the argument
// after sh's -c option, PowerShell's -EncodedCommand on Windows, which is
// base64 of UTF-16LE (rcnative scriptCommand) and is decoded first, or the
// script file sh runs.
func commandScript(t *testing.T, cmd CommandSpec) string {
	t.Helper()

	args := cmd.Args
	for i, arg := range args {
		if i+1 >= len(args) {
			break
		}
		if strings.HasPrefix(arg, "-c") || strings.HasPrefix(arg, "-ec") {
			return args[i+1]
		}
		if arg != "-EncodedCommand" {
			continue
		}
		data, err := base64.StdEncoding.DecodeString(args[i+1])
		require.NoError(t, err)
		require.Zero(t, len(data)%2)
		words := make([]uint16, len(data)/2)
		for j := range words {
			words[j] = binary.LittleEndian.Uint16(data[j*2:])
		}

		return string(utf16.Decode(words))
	}
	require.NotEmpty(t, args)

	// sh runs a script file given as its only argument.
	return args[len(args)-1]
}
