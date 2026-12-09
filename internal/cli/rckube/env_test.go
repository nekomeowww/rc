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
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/enva/pkg/builder"
	"github.com/nekomeowww/rc/enva/pkg/envspec"
	"github.com/nekomeowww/rc/enva/pkg/report"
)

const testApplyStep = "hf-home"

func runEnvCommand(t *testing.T, args ...string) (string, error) {
	t.Helper()

	output := new(bytes.Buffer)
	command := NewCommand()
	command.SetArgs(append([]string{"env"}, args...))
	command.SetOut(output)
	command.SetErr(output)
	err := command.ExecuteContext(context.Background())

	return output.String(), err
}

func TestEnvApply(t *testing.T) {
	t.Parallel()

	if goruntime.GOOS == envspec.OSWindows.String() {
		t.Skip("the steps of this test are POSIX shell scripts")
	}

	newApplyConfig := func(t *testing.T, run string) (string, string) {
		t.Helper()

		dir, err := filepath.EvalSymlinks(t.TempDir())
		require.NoError(t, err)

		home := filepath.Join(dir, "home")
		require.NoError(t, os.MkdirAll(home, 0o755))

		config := filepath.Join(dir, "config.json")
		writeTestConfig(t, config, &builder.Config{
			EnvSpec: &envspec.EnvSpec{
				SchemaVersion: envspec.SchemaVersionV1,
				Platform: envspec.PlatformSpec{
					Arch: envspec.ArchAMD64,
				},
				Base: envspec.BaseSpec{
					Image: testBaseImage,
				},
				UserSpace: &envspec.UserSpec{
					Setup: []envspec.LifecycleStep{
						{
							Name: testApplyStep,
							Run:  run,
						},
						{
							Name: "winget",
							OS:   envspec.OSWindows,
							Run:  "winget install Git.Git",
						},
					},
				},
			},
			Platform: envspec.PlatformSpec{
				OS:   envspec.OS(goruntime.GOOS),
				Arch: envspec.ArchAMD64,
			},
			HomeDir:      home,
			WorkspaceDir: filepath.Join(dir, "workspace"),
			OutputDir:    filepath.Join(dir, "output"),
		})

		return config, home
	}
	readResult := func(t *testing.T, path string) builder.ApplyResult {
		t.Helper()

		data, err := os.ReadFile(path)
		require.NoError(t, err)

		var result builder.ApplyResult

		require.NoError(t, json.Unmarshal(data, &result))

		return result
	}

	t.Run("replays the EnvSpec and writes the result next to the config", func(t *testing.T) {
		t.Parallel()

		config, home := newApplyConfig(t, `echo 'export HF_HOME=$HOME/.cache/hf' >> .bashrc`)

		output, err := runEnvCommand(t, "apply", "--config", config)
		require.NoError(t, err, output)

		bashrc, err := os.ReadFile(filepath.Join(home, ".bashrc"))
		require.NoError(t, err)
		assert.Equal(t, "export HF_HOME=$HOME/.cache/hf\n", string(bashrc))
		assert.Contains(t, output, `"step":"`+testApplyStep+`"`, "progress is printed per step")
		result := readResult(t, filepath.Join(filepath.Dir(config), applyResultFile))
		assert.Equal(t, []report.BuildStepSummary{
			{
				Name:   testApplyStep,
				Status: report.StepStatusCompleted,
			},
			{
				Name:   "winget",
				Status: report.StepStatusSkipped,
			},
		}, clearDurations(result.Steps))
	})

	t.Run("fails and writes the failing step to the result", func(t *testing.T) {
		t.Parallel()

		config, _ := newApplyConfig(t, "echo broken; exit 3")
		resultFile := filepath.Join(t.TempDir(), "result.json")

		_, err := runEnvCommand(t, "apply", "--config", config, "--result", resultFile)
		require.Error(t, err)

		result := readResult(t, resultFile)
		require.NotNil(t, result.FailedStep)
		assert.Equal(t, testApplyStep, result.FailedStep.Name)
		assert.Contains(t, result.FailedStep.LogTail, "broken")
		assert.NotEmpty(t, result.Error)
	})

	t.Run("ends the output with the activation of mise tools too large for the termination log", func(t *testing.T) {
		t.Parallel()

		dir, err := filepath.EvalSymlinks(t.TempDir())
		require.NoError(t, err)

		tools := filepath.Join(dir, "tools")
		data := filepath.Join(dir, "prefix", "mise")
		// A mise whose rust reports CARGO_HOME, RUSTUP_HOME, and the cargo
		// bin, with more variables than a termination log holds.
		writeTestFile(t, filepath.Join(tools, "mise"), `#!/bin/sh
case "$1" in
install) mkdir -p "$CARGO_HOME/bin" ;;
env)
	printf '{"PATH":"%s/bin:%s","CARGO_HOME":"%s","RUSTUP_HOME":"%s"' "$CARGO_HOME" "$PATH" "$CARGO_HOME" "$RUSTUP_HOME"
	i=0
	while [ $i -lt 100 ]; do printf ',"RUST_VARIABLE_%03d":"%0100d"' $i 0; i=$((i+1)); done
	printf '}\n'
	;;
esac
`)
		require.NoError(t, os.Chmod(filepath.Join(tools, "mise"), 0o755))
		config := filepath.Join(dir, "config.json")
		writeTestConfig(t, config, &builder.Config{
			EnvSpec: &envspec.EnvSpec{
				SchemaVersion: envspec.SchemaVersionV1,
				Platform: envspec.PlatformSpec{
					Arch: envspec.ArchAMD64,
				},
				Base: envspec.BaseSpec{
					Image: testBaseImage,
				},
				UserSpace: &envspec.UserSpec{
					ToolManager: envspec.ToolManagerMise,
					Tools: map[string]string{
						"rust": "1.84.0",
					},
				},
			},
			Platform: envspec.PlatformSpec{
				OS:   envspec.OS(goruntime.GOOS),
				Arch: envspec.ArchAMD64,
			},
			HomeDir:     filepath.Join(dir, "home"),
			OutputDir:   filepath.Join(dir, "output"),
			ToolsDir:    tools,
			ToolDataDir: data,
		})

		terminationLog := filepath.Join(t.TempDir(), "termination-log")

		output, err := runEnvCommand(t, "apply", "--config", config, "--termination-log", terminationLog)
		require.NoError(t, err, output)

		logData, err := os.ReadFile(terminationLog)
		require.NoError(t, err)

		var decoded report.ApplyTerminationLog

		require.NoError(t, json.Unmarshal(logData, &decoded))
		assert.True(t, decoded.ActivationInLog)

		lines := strings.Split(strings.TrimSpace(output), "\n")

		var record report.ApplyResultRecord

		require.NoError(t, json.Unmarshal([]byte(lines[len(lines)-1]), &record))
		require.NotNil(t, record.ApplyResult)
		activation := record.ApplyResult.Activation
		assert.Equal(t, []string{filepath.Join(data, "cargo", "bin")}, activation.PathPrepend)
		assert.Equal(t, filepath.Join(data, "cargo"), activation.Env["CARGO_HOME"])
		assert.Equal(t, filepath.Join(data, "rustup"), activation.Env["RUSTUP_HOME"])
		assert.Len(t, activation.Env, 102)
	})

	t.Run("writes the result to the termination log as well", func(t *testing.T) {
		t.Parallel()

		config, _ := newApplyConfig(t, "true")
		terminationLog := filepath.Join(t.TempDir(), "termination-log")

		output, err := runEnvCommand(t, "apply", "--config", config, "--termination-log", terminationLog)
		require.NoError(t, err, output)

		result := readResult(t, terminationLog)
		assert.Len(t, result.Steps, 2)
		assert.NoFileExists(t, filepath.Join(filepath.Dir(config), applyResultFile), "a build Pod mounts the config read-only and reads the termination log")

		lines := strings.Split(strings.TrimSpace(output), "\n")

		var record report.ApplyResultRecord

		require.NoError(t, json.Unmarshal([]byte(lines[len(lines)-1]), &record), "the output ends with the whole result")
		require.NotNil(t, record.ApplyResult)
		assert.Len(t, record.ApplyResult.Steps, 2)
	})

	t.Run("replays once and records it in the marker", func(t *testing.T) {
		t.Parallel()

		config, home := newApplyConfig(t, `echo once >> .bashrc`)
		marker := filepath.Join(t.TempDir(), ".rc", "applied")

		for range 2 {
			output, err := runEnvCommand(t, "apply", "--config", config, "--marker", marker)
			require.NoError(t, err, output)
		}

		assert.FileExists(t, marker)

		bashrc, err := os.ReadFile(filepath.Join(home, ".bashrc"))
		require.NoError(t, err)
		assert.Equal(t, "once\n", string(bashrc), "the marker skips the second replay")
	})

	t.Run("creates the home it replays in", func(t *testing.T) {
		t.Parallel()

		config, home := newApplyConfig(t, `echo created >> .bashrc`)
		require.NoError(t, os.RemoveAll(home))

		output, err := runEnvCommand(t, "apply", "--config", config)
		require.NoError(t, err, output)

		assert.FileExists(t, filepath.Join(home, ".bashrc"))
	})

	t.Run("leaves no marker when the replay fails", func(t *testing.T) {
		t.Parallel()

		config, _ := newApplyConfig(t, "exit 3")
		marker := filepath.Join(t.TempDir(), "applied")

		_, err := runEnvCommand(t, "apply", "--config", config, "--marker", marker)
		require.Error(t, err)

		assert.NoFileExists(t, marker)
	})

	t.Run("fails a replay that leaves the prefix empty", func(t *testing.T) {
		t.Parallel()

		prefix := t.TempDir()
		require.NoError(t, os.MkdirAll(filepath.Join(prefix, "lost+found"), 0o755))
		config, _ := newApplyConfig(t, "true")
		terminationLog := filepath.Join(t.TempDir(), "termination-log")

		_, err := runEnvCommand(t, "apply", "--config", config, "--termination-log", terminationLog, "--prefix", prefix)

		require.ErrorIs(t, err, errEmptyPrefix)
		result := readResult(t, terminationLog)
		assert.Equal(t, report.ApplyFailureReasonEmptyPrefix, result.FailureReason)
		assert.Equal(t, errEmptyPrefix.Error()+": "+prefix, result.Error)

		filled, _ := newApplyConfig(t, `echo x > "$RC_ENV_PREFIX/tool"`)
		_, err = runEnvCommand(t, "apply", "--config", filled, "--termination-log", terminationLog, "--prefix", prefix)
		require.NoError(t, err, "--prefix exports RC_ENV_PREFIX to the steps")
		assert.FileExists(t, filepath.Join(prefix, "tool"))
	})
}

func TestEnvSeed(t *testing.T) {
	t.Parallel()

	newSource := func(t *testing.T) string {
		t.Helper()

		source := t.TempDir()
		require.NoError(t, os.MkdirAll(filepath.Join(source, ".config", "tool"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(source, ".bashrc"), []byte("export A=1\n"), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(source, ".config", "tool", "run"), []byte("#!/bin/sh\n"), 0o755))

		return source
	}

	t.Run("copies the source into the target and writes the marker", func(t *testing.T) {
		t.Parallel()

		source := newSource(t)
		target := t.TempDir()

		output, err := runEnvCommand(t, "seed", "--from", source, "--to", target)
		require.NoError(t, err, output)

		bashrc, err := os.ReadFile(filepath.Join(target, ".bashrc"))
		require.NoError(t, err)
		assert.Equal(t, "export A=1\n", string(bashrc))

		info, err := os.Stat(filepath.Join(target, ".config", "tool", "run"))
		require.NoError(t, err)

		if goruntime.GOOS != envspec.OSWindows.String() {
			assert.Equal(t, os.FileMode(0o755), info.Mode().Perm(), "keep the mode")
		}

		assert.FileExists(t, filepath.Join(target, filepath.FromSlash(seedMarker)))
	})

	t.Run("seeds a home only once", func(t *testing.T) {
		t.Parallel()

		source := newSource(t)
		target := t.TempDir()
		_, err := runEnvCommand(t, "seed", "--from", source, "--to", target)
		require.NoError(t, err)
		require.NoError(t, os.Remove(filepath.Join(target, ".bashrc")), "the user deletes a seeded file")

		_, err = runEnvCommand(t, "seed", "--from", source, "--to", target)
		require.NoError(t, err)

		assert.NoFileExists(t, filepath.Join(target, ".bashrc"), "a seeded home is never seeded again")
	})

	t.Run("seeds nothing from a missing source", func(t *testing.T) {
		t.Parallel()

		target := t.TempDir()

		_, err := runEnvCommand(t, "seed", "--from", filepath.Join(t.TempDir(), "missing"), "--to", target)
		require.NoError(t, err)

		assert.FileExists(t, filepath.Join(target, filepath.FromSlash(seedMarker)))
	})
}
func clearDurations(steps []report.BuildStepSummary) []report.BuildStepSummary {
	for i := range steps {
		steps[i].DurationMs = 0
	}

	return steps
}
