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
	"bytes"
	"context"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	testSetupCommand  = "setup"
	testApplyCommand  = "apply"
	testHomeFlag      = "--home"
	testWorkspaceFlag = "--workspace"
)

func TestSetupApplyCommand(t *testing.T) {
	t.Parallel()

	t.Run("applies a YAML spec file", func(t *testing.T) {
		t.Parallel()

		homeDir := t.TempDir()
		workspaceDir := t.TempDir()
		specPath := filepath.Join(t.TempDir(), "user-spec.yaml")
		yamlSpec := `
files:
  - path: ~/.rc-test
    content: "hello from yaml\n"
    mode: "0644"
  - path: /workspace/note.txt
    content: "workspace file\n"
`
		require.NoError(t, os.WriteFile(specPath, []byte(yamlSpec), 0o600))

		output := new(bytes.Buffer)
		command := NewCommand()
		command.SetArgs([]string{
			testSetupCommand,
			testApplyCommand,
			"--spec-file",
			specPath,
			testHomeFlag,
			homeDir,
			testWorkspaceFlag,
			workspaceDir,
		})
		command.SetOut(output)
		command.SetErr(output)

		require.NoError(t, command.ExecuteContext(context.Background()))

		gotHome, err := os.ReadFile(filepath.Join(homeDir, ".rc-test"))
		require.NoError(t, err)
		assert.Equal(t, "hello from yaml\n", string(gotHome))

		gotWorkspace, err := os.ReadFile(filepath.Join(workspaceDir, "note.txt"))
		require.NoError(t, err)
		assert.Equal(t, "workspace file\n", string(gotWorkspace))
	})

	t.Run("applies a base64 JSON spec", func(t *testing.T) {
		t.Parallel()

		homeDir := t.TempDir()
		workspaceDir := t.TempDir()
		jsonSpec := `{"files":[{"path":"~/.profile.local","content":"export TEST=1\n"}]}`
		encoded := base64.RawURLEncoding.EncodeToString([]byte(jsonSpec))

		output := new(bytes.Buffer)
		command := NewCommand()
		command.SetArgs([]string{
			testSetupCommand,
			testApplyCommand,
			"--spec-base64",
			encoded,
			testHomeFlag,
			homeDir,
			testWorkspaceFlag,
			workspaceDir,
		})
		command.SetOut(output)
		command.SetErr(output)

		require.NoError(t, command.ExecuteContext(context.Background()))

		got, err := os.ReadFile(filepath.Join(homeDir, ".profile.local"))
		require.NoError(t, err)
		assert.Equal(t, "export TEST=1\n", string(got))
	})
}

func TestSetupApplyCommandStdin(t *testing.T) {
	t.Run("applies a spec from stdin under the default home", func(t *testing.T) {
		homeDir := t.TempDir()
		t.Setenv("HOME", homeDir)

		output := new(bytes.Buffer)
		command := NewCommand()
		command.SetArgs([]string{
			testSetupCommand,
			testApplyCommand,
			testWorkspaceFlag,
			t.TempDir(),
		})
		command.SetIn(strings.NewReader(`{"files":[{"path":"~/.stdin-file","content":"via stdin"}]}`))
		command.SetOut(output)
		command.SetErr(output)

		require.NoError(t, command.ExecuteContext(context.Background()))

		got, err := os.ReadFile(filepath.Join(homeDir, ".stdin-file"))
		require.NoError(t, err)
		assert.Equal(t, "via stdin", string(got))
	})
}

func TestSetupApplyCommandValidationErrors(t *testing.T) {
	t.Parallel()

	t.Run("rejects mutually exclusive spec flags", func(t *testing.T) {
		t.Parallel()

		command := NewCommand()
		command.SetArgs([]string{
			testSetupCommand,
			testApplyCommand,
			"--spec-file",
			"a.yaml",
			"--spec-base64",
			"e30=",
		})
		err := command.ExecuteContext(context.Background())
		require.Error(t, err)
		assert.Contains(t, err.Error(), "mutually exclusive")
	})

	t.Run("rejects path traversal inline file", func(t *testing.T) {
		t.Parallel()

		command := NewCommand()
		command.SetArgs([]string{
			testSetupCommand,
			testApplyCommand,
			testHomeFlag,
			t.TempDir(),
			testWorkspaceFlag,
			t.TempDir(),
		})
		command.SetIn(strings.NewReader(`{"files":[{"path":"~/../bad","content":"nope"}]}`))
		err := command.ExecuteContext(context.Background())
		require.Error(t, err)
	})
}
