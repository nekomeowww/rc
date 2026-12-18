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

package main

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
	runtime "github.com/nekomeowww/rc/internal/runtime/rckube"
)

const (
	testEnvaDirFlag    = "--dir"
	testEnvaJSONFlag   = "--json"
	testEnvaPyName     = "py-env"
	testEnvaNodeName   = "js-env"
	testEnvaLangVar    = "ENVA_TEST_LANG"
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
							Name:  testEnvaLangVar,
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
							Name:  testEnvaLangVar,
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
	// PrepareActivation mutates the calling process env; isolate with t.Setenv
	// and unset the test variables so they start absent rather than empty.
	t.Setenv("PATH", os.Getenv("PATH"))

	for _, name := range []string{
		"RC_ENV_DIR",
		"RC_ENV_ACTIVE",
		"RC_ENV_PREFIX",
		"RC_ENV_HOME_ACTIVE",
		testEnvaLangVar,
		"ENVA_PY_ONLY",
		"ENVA_NODE_ONLY",
		"RC_ENV_SAVED_PATH",
		"RC_ENV_SAVED_ENVA_TEST_LANG",
		"RC_ENV_SAVED_ENVA_PY_ONLY",
		"RC_ENV_SAVED_ENVA_NODE_ONLY",
	} {
		t.Setenv(name, "")
		require.NoError(t, os.Unsetenv(name))
	}

	require.NoError(t, runtime.PrepareActivation(activationFile, directory))

	return directory
}

//nolint:paralleltest // prepareTestActivationDir calls t.Setenv
func TestEnvaCommand(t *testing.T) {
	directory := prepareTestActivationDir(t)

	t.Run("lists mounted environments with active marker and JSON output", func(t *testing.T) {
		output, err := runEnvaCommand(t, nil, testEnvaDirFlag, directory, "list")
		require.NoError(t, err)
		assert.Equal(t, "* "+testEnvaPyName+"\n  "+testEnvaNodeName+"\n", output)

		jsonOutput, err := runEnvaCommand(t, nil, testEnvaDirFlag, directory, "list", testEnvaJSONFlag)
		require.NoError(t, err)

		var entries []envaListEntry

		require.NoError(t, json.Unmarshal([]byte(jsonOutput), &entries))
		require.Len(t, entries, 2)
		assert.Equal(t, envaListEntry{
			Name:    testEnvaPyName,
			Prefix:  "/opt/rc/envs/" + testEnvaPyName,
			Active:  true,
			Default: true,
		}, entries[0])
		assert.Equal(t, envaListEntry{
			Name:    testEnvaNodeName,
			Prefix:  "/opt/rc/envs/" + testEnvaNodeName,
			Active:  false,
			Default: false,
		}, entries[1])
	})

	t.Run("shows active default and mounted environments in text and JSON", func(t *testing.T) {
		output, err := runEnvaCommand(t, nil, testEnvaDirFlag, directory, "status")
		require.NoError(t, err)
		assert.Contains(t, output, "Active:  "+testEnvaPyName+"\n")
		assert.Contains(t, output, "Default: "+testEnvaPyName+"\n")
		assert.Contains(t, output, "* "+testEnvaPyName+" (/opt/rc/envs/"+testEnvaPyName+")\n")
		assert.Contains(t, output, "  "+testEnvaNodeName+" (/opt/rc/envs/"+testEnvaNodeName+")\n")

		jsonOutput, err := runEnvaCommand(t, nil, testEnvaDirFlag, directory, "status", testEnvaJSONFlag)
		require.NoError(t, err)

		var status envaStatusOutput

		require.NoError(t, json.Unmarshal([]byte(jsonOutput), &status))
		assert.Equal(t, []string{testEnvaPyName}, status.Active)
		assert.Equal(t, testEnvaPyName, status.Default)
		assert.Len(t, status.Mounted, 2)
	})

	t.Run("prints exports for posix fish pwsh and json via enva env", func(t *testing.T) {
		posix, err := runEnvaCommand(t, nil, testEnvaDirFlag, directory, "env", testEnvaNodeName)
		require.NoError(t, err)
		assert.Contains(t, posix, "unset ENVA_PY_ONLY\n")
		assert.Contains(t, posix, "export ENVA_NODE_ONLY='1'\n")
		assert.Contains(t, posix, "export ENVA_TEST_LANG='javascript'\n")

		fish, err := runEnvaCommand(t, nil, testEnvaDirFlag, directory, "env", testEnvaNodeName, "--shell", "fish")
		require.NoError(t, err)
		assert.Contains(t, fish, "set -e ENVA_PY_ONLY\n")
		assert.Contains(t, fish, "set -gx ENVA_NODE_ONLY '1'\n")

		pwsh, err := runEnvaCommand(t, nil, testEnvaDirFlag, directory, "env", testEnvaNodeName, "--shell", "pwsh")
		require.NoError(t, err)
		assert.Contains(t, pwsh, "Remove-Item -LiteralPath 'Env:ENVA_PY_ONLY'")
		assert.Contains(t, pwsh, "Set-Item -LiteralPath 'Env:ENVA_NODE_ONLY' -Value '1'")

		jsonOutput, err := runEnvaCommand(t, nil, testEnvaDirFlag, directory, "env", testEnvaNodeName, testEnvaJSONFlag)
		require.NoError(t, err)

		var diff runtime.EnvironmentDiff

		require.NoError(t, json.Unmarshal([]byte(jsonOutput), &diff))
		assert.Equal(t, "javascript", diff.Set[testEnvaLangVar])
		assert.Contains(t, diff.Unset, "ENVA_PY_ONLY")
	})

	t.Run("lists available environments on unknown target", func(t *testing.T) {
		_, err := runEnvaCommand(t, nil, testEnvaDirFlag, directory, "env", "missing")
		require.ErrorContains(t, err, `unknown environment "missing"`)
		require.ErrorContains(t, err, testEnvaPyName+", "+testEnvaNodeName)
	})

	skipWindows := func(t *testing.T) {
		t.Helper()

		if goruntime.GOOS == envspec.OSWindows.String() {
			t.Skip("POSIX shell test")
		}
	}

	t.Run("runs command in target and stacked environments without polluting parent", func(t *testing.T) {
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

		stacked, err := runEnvaCommand(
			t,
			nil,
			testEnvaDirFlag,
			directory,
			"run",
			testEnvaPyName+","+testEnvaNodeName,
			"--",
			testEnvaPOSIXShell,
			"-c",
			`printf '%s|%s|%s|%s' "$RC_ENV_ACTIVE" "$ENVA_TEST_LANG" "$ENVA_PY_ONLY" "$ENVA_NODE_ONLY"`,
		)
		require.NoError(t, err)
		assert.Equal(t, testEnvaPyName+","+testEnvaNodeName+"|javascript|1|1", stacked)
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

// ROOT CAUSE:
//
// runEnvaChild constructed exec.CommandContext(ctx, argv[0], argv[1:]...)
// before setting process.Env = childEnv. Go's os/exec resolves argv[0] via
// LookPath against the parent process's PATH at construction time, ignoring
// childEnv's PATH.
// Before the fix, `enva run <target> -- <tool>` failed with ErrNotFound for
// tools only on the target environment's PATH, or silently executed a shadowed
// binary from the caller's active environment instead of the target's.
//
// The fix resolves bare executable names against childEnv's PATH before
// constructing the exec.Cmd.
//
//nolint:paralleltest // mutates process env via prepareTestActivationDir / t.Setenv
func TestEnvaRunPathResolution(t *testing.T) {
	if goruntime.GOOS == envspec.OSWindows.String() {
		t.Skip("POSIX script test")
	}

	pyBin := filepath.Join(t.TempDir(), "py-bin")
	jsBin := filepath.Join(t.TempDir(), "js-bin")
	require.NoError(t, os.MkdirAll(pyBin, 0o755))
	require.NoError(t, os.MkdirAll(jsBin, 0o755))

	writeScript := func(dir, name, body string) {
		t.Helper()

		scriptPath := filepath.Join(dir, name)
		require.NoError(t, os.WriteFile(scriptPath, []byte("#!/bin/sh\n"+body+"\n"), 0o755))
	}

	writeScript(pyBin, "shared-tool", "printf 'from-py'")
	writeScript(jsBin, "shared-tool", "printf 'from-js'")
	writeScript(jsBin, "js-only-tool", "printf 'js-only'")

	activationFile := filepath.Join(t.TempDir(), "input.json")
	activation := processruntime.RuntimeActivation{
		Default: testEnvaPyName,
		Environments: []processruntime.EnvironmentActivation{
			{
				Name:   testEnvaPyName,
				Prefix: filepath.Dir(pyBin),
				Activation: processruntime.Activation{
					PathPrepend: []string{pyBin},
				},
			},
			{
				Name:   testEnvaNodeName,
				Prefix: filepath.Dir(jsBin),
				Activation: processruntime.Activation{
					PathPrepend: []string{jsBin},
				},
			},
		},
	}
	raw, err := json.Marshal(activation)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(activationFile, raw, 0o600))

	directory := t.TempDir()
	t.Setenv("PATH", os.Getenv("PATH"))

	for _, name := range []string{
		"RC_ENV_DIR",
		"RC_ENV_ACTIVE",
		"RC_ENV_PREFIX",
		"RC_ENV_HOME_ACTIVE",
		"RC_ENV_SAVED_PATH",
	} {
		t.Setenv(name, "")
		require.NoError(t, os.Unsetenv(name))
	}

	require.NoError(t, runtime.PrepareActivation(activationFile, directory))

	t.Run("resolves tool present only in target environment PATH", func(t *testing.T) {
		output, runErr := runEnvaCommand(t, nil, testEnvaDirFlag, directory, "run", testEnvaNodeName, "--", "js-only-tool")
		require.NoError(t, runErr)
		assert.Equal(t, "js-only", output)
	})

	t.Run("prefers target environment binary over caller active environment", func(t *testing.T) {
		output, runErr := runEnvaCommand(t, nil, testEnvaDirFlag, directory, "run", testEnvaNodeName, "--", "shared-tool")
		require.NoError(t, runErr)
		assert.Equal(t, "from-js", output)
	})
}

// ROOT CAUSE:
//
// In a blank Workspace with no Prefix WorkspaceEnvironments mounted, rc-kube
// serve skips PrepareActivation and never writes /run/rc/env/activation.json.
// Before the fix, envaOptions.open called runtime.OpenRuntimeEnvironments
// unconditionally, so `enva status`, `enva list`, and other subcommands failed
// with a raw filesystem ENOENT error ("read activation metadata ...: no such
// file or directory").
//
// The fix treats os.ErrNotExist in the default activation directory (when --dir
// is not explicitly passed) as zero mounted environments while preserving real
// errors for explicit --dir paths, invalid JSON, and other non-ENOENT failures.
//
//nolint:paralleltest // mutates process env via t.Setenv
func TestEnvaEmptyActivation(t *testing.T) {
	t.Setenv("RC_ENV_ACTIVE", "")
	require.NoError(t, os.Unsetenv("RC_ENV_ACTIVE"))

	for _, dirCase := range []struct {
		name string
		dir  func(t *testing.T) string
	}{
		{
			name: "missing activation directory",
			dir: func(t *testing.T) string {
				t.Helper()

				return filepath.Join(t.TempDir(), "missing")
			},
		},
		{
			name: "empty activation directory",
			dir: func(t *testing.T) string {
				t.Helper()

				return t.TempDir()
			},
		},
	} {
		t.Run(dirCase.name, func(t *testing.T) {
			t.Setenv(runtime.ActivationDirectoryVariable, dirCase.dir(t))

			t.Run("status reports no environments in text and JSON", func(t *testing.T) {
				output, err := runEnvaCommand(t, nil, "status")
				require.NoError(t, err)
				assert.Equal(t, "Active:  (none)\nDefault: (none)\nMounted: (none)\n", output)

				jsonOutput, err := runEnvaCommand(t, nil, "status", testEnvaJSONFlag)
				require.NoError(t, err)

				var status envaStatusOutput

				require.NoError(t, json.Unmarshal([]byte(jsonOutput), &status))
				assert.Empty(t, status.Active)
				assert.Empty(t, status.Default)
				assert.Empty(t, status.Mounted)
			})

			t.Run("list returns empty text and empty JSON array", func(t *testing.T) {
				output, err := runEnvaCommand(t, nil, "list")
				require.NoError(t, err)
				assert.Empty(t, output)

				jsonOutput, err := runEnvaCommand(t, nil, "list", testEnvaJSONFlag)
				require.NoError(t, err)
				assert.JSONEq(t, "[]", jsonOutput)
			})

			t.Run("env run and shell report no mounted environments instead of ENOENT", func(t *testing.T) {
				_, err := runEnvaCommand(t, nil, "env")
				require.ErrorContains(t, err, "no Prefix environments are mounted")

				_, err = runEnvaCommand(t, nil, "env", testEnvaPyName)
				require.ErrorContains(t, err, "no Prefix environments are mounted")

				_, err = runEnvaCommand(t, nil, "run", testEnvaPyName, "--", testEnvaPOSIXShell, "-c", "true")
				require.ErrorContains(t, err, "no Prefix environments are mounted")

				_, err = runEnvaCommand(t, nil, "shell")
				require.ErrorContains(t, err, "no Prefix environments are mounted")
			})
		})
	}

	t.Run("returns error when explicit --dir does not exist", func(t *testing.T) {
		missingDir := filepath.Join(t.TempDir(), "missing")

		_, err := runEnvaCommand(t, nil, testEnvaDirFlag, missingDir, "status")
		require.ErrorIs(t, err, os.ErrNotExist)

		_, err = runEnvaCommand(t, nil, testEnvaDirFlag, missingDir, "list")
		require.ErrorIs(t, err, os.ErrNotExist)
	})

	t.Run("returns error on invalid JSON in default activation directory", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, runtime.ActivationMetadataFileName), []byte("{invalid"), 0o600))
		t.Setenv(runtime.ActivationDirectoryVariable, dir)

		_, err := runEnvaCommand(t, nil, "status")
		require.ErrorContains(t, err, "decode activation metadata")

		_, err = runEnvaCommand(t, nil, "list")
		require.ErrorContains(t, err, "decode activation metadata")
	})

	t.Run("returns error on non-ENOENT read failure in default activation directory", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, os.Mkdir(filepath.Join(dir, runtime.ActivationMetadataFileName), 0o755))
		t.Setenv(runtime.ActivationDirectoryVariable, dir)

		_, err := runEnvaCommand(t, nil, "status")
		require.ErrorContains(t, err, "read activation metadata")
		require.NotErrorIs(t, err, os.ErrNotExist)
	})
}
