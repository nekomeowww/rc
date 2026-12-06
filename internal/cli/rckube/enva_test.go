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
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/enva/pkg/envspec"
	processruntime "github.com/nekomeowww/rc/internal/execution"
	runtime "github.com/nekomeowww/rc/internal/rckube"
)

const (
	testEnvaDirFlag    = "--dir"
	testEnvaPyName     = "py-env"
	testEnvaNodeName   = "js-env"
	testEnvaPOSIXShell = "sh"
)

func runEnvaCommand(t *testing.T, stdin io.Reader, args ...string) (string, error) {
	t.Helper()

	output := new(bytes.Buffer)
	command := NewEnvaCommand()
	command.SetArgs(args)
	command.SetOut(output)
	command.SetErr(output)
	if stdin != nil {
		command.SetIn(stdin)
	}
	err := command.ExecuteContext(context.Background())

	return output.String(), err
}

func prepareTestActivationDir(t *testing.T) string {
	t.Helper()

	activationFile := filepath.Join(t.TempDir(), "input.json")
	activation := processruntime.RuntimeActivation{
		Default: testEnvaPyName,
		Environments: []processruntime.EnvironmentActivation{
			{
				Name:   testEnvaPyName,
				Prefix: "/opt/rc/envs/" + testEnvaPyName,
				Activation: processruntime.Activation{
					PathPrepend: []string{"/opt/rc/envs/" + testEnvaPyName + "/bin"},
					Env: []processruntime.ActivationVariable{
						{
							Name:  "ENVA_TEST_LANG",
							Value: "python",
						},
						{
							Name:  "ENVA_PY_ONLY",
							Value: "1",
						},
					},
				},
			},
			{
				Name:   testEnvaNodeName,
				Prefix: "/opt/rc/envs/" + testEnvaNodeName,
				Activation: processruntime.Activation{
					PathPrepend: []string{"/opt/rc/envs/" + testEnvaNodeName + "/bin"},
					Env: []processruntime.ActivationVariable{
						{
							Name:  "ENVA_TEST_LANG",
							Value: "javascript",
						},
						{
							Name:  "ENVA_NODE_ONLY",
							Value: "1",
						},
					},
				},
			},
		},
	}
	raw, err := json.Marshal(activation)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(activationFile, raw, 0o600))

	directory := t.TempDir()
	// PrepareActivation mutates the calling process env; isolate with t.Setenv.
	t.Setenv("PATH", os.Getenv("PATH"))
	t.Setenv("RC_ENV_DIR", "")
	t.Setenv("RC_ENV_ACTIVE", "")
	t.Setenv("RC_ENV_PREFIX", "")
	t.Setenv("RC_ENV_HOME_ACTIVE", "")
	t.Setenv("ENVA_TEST_LANG", "")
	t.Setenv("ENVA_PY_ONLY", "")
	t.Setenv("ENVA_NODE_ONLY", "")
	t.Setenv("RC_ENV_SAVED_PATH", "")
	t.Setenv("RC_ENV_SAVED_ENVA_TEST_LANG", "")
	t.Setenv("RC_ENV_SAVED_ENVA_PY_ONLY", "")
	t.Setenv("RC_ENV_SAVED_ENVA_NODE_ONLY", "")
	require.NoError(t, runtime.PrepareActivation(activationFile, directory))

	return directory
}

func TestEnvaCommand(t *testing.T) {
	directory := prepareTestActivationDir(t)

	t.Run("lists mounted environments with active marker", func(t *testing.T) {
		output, err := runEnvaCommand(t, nil, testEnvaDirFlag, directory, "list")
		require.NoError(t, err)
		assert.Equal(t, "* "+testEnvaPyName+"\n  "+testEnvaNodeName+"\n", output)
	})

	t.Run("shows active default and mounted environments", func(t *testing.T) {
		output, err := runEnvaCommand(t, nil, testEnvaDirFlag, directory, "status")
		require.NoError(t, err)
		assert.Contains(t, output, "Active:  "+testEnvaPyName+"\n")
		assert.Contains(t, output, "Default: "+testEnvaPyName+"\n")
		assert.Contains(t, output, "* "+testEnvaPyName+" (/opt/rc/envs/"+testEnvaPyName+")\n")
		assert.Contains(t, output, "  "+testEnvaNodeName+" (/opt/rc/envs/"+testEnvaNodeName+")\n")
	})

	skipWindows := func(t *testing.T) {
		t.Helper()
		if goruntime.GOOS == envspec.OSWindows.String() {
			t.Skip("POSIX shell test")
		}
	}

	t.Run("runs command in target environment without polluting parent", func(t *testing.T) {
		skipWindows(t)
		output, err := runEnvaCommand(
			t,
			nil,
			testEnvaDirFlag,
			directory,
			"run",
			testEnvaNodeName,
			"--",
			testEnvaPOSIXShell,
			"-c",
			`printf '%s|%s|%s|%s' "$RC_ENV_ACTIVE" "$ENVA_TEST_LANG" "${ENVA_PY_ONLY:-unset}" "$ENVA_NODE_ONLY"`,
		)
		require.NoError(t, err)
		assert.Equal(t, testEnvaNodeName+"|javascript|unset|1", output)
		assert.Equal(t, testEnvaPyName, os.Getenv("RC_ENV_ACTIVE"))
	})

	t.Run("propagates child exit code", func(t *testing.T) {
		skipWindows(t)
		_, err := runEnvaCommand(
			t,
			nil,
			testEnvaDirFlag,
			directory,
			"run",
			testEnvaNodeName,
			"--",
			testEnvaPOSIXShell,
			"-c",
			"exit 7",
		)
		exitErr, ok := errors.AsType[*exec.ExitError](err)
		require.True(t, ok, "expected *exec.ExitError, got %v", err)
		assert.Equal(t, 7, exitErr.ExitCode())
	})

	t.Run("launches subshell with target environment active", func(t *testing.T) {
		skipWindows(t)
		bash, err := exec.LookPath("bash")
		if err != nil {
			t.Skip("bash not installed")
		}
		stdin := strings.NewReader("printf '%s|%s|%s\\n' \"$RC_ENV_ACTIVE\" \"$ENVA_TEST_LANG\" \"${ENVA_PY_ONLY:-unset}\"\nexit\n")
		output, err := runEnvaCommand(
			t,
			stdin,
			testEnvaDirFlag,
			directory,
			"shell",
			testEnvaNodeName,
			"--",
			bash,
		)
		require.NoError(t, err)
		assert.Equal(t, testEnvaNodeName+"|javascript|unset", strings.TrimSpace(output))
		assert.Equal(t, testEnvaPyName, os.Getenv("RC_ENV_ACTIVE"))
	})
}
