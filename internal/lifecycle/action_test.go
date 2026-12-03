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

package lifecycle

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testGOOSWindows = "windows"

func TestActionRequiresExactlyOneExecutableForm(t *testing.T) {
	t.Parallel()
	for _, action := range []Action{
		{},
		{Command: []string{"true"}, Script: "true"},
		{Command: []string{""}},
	} {
		err := Run(context.Background(), []Action{action}, nil, new(bytes.Buffer), new(bytes.Buffer))
		assert.Error(t, err)
	}
}

func TestStepHash(t *testing.T) {
	t.Parallel()

	base := Action{
		Name:             "install-tools",
		RunPolicy:        RunPolicyOnce,
		Script:           "echo ok",
		WorkingDirectory: DefaultWorkingDirectory,
		Timeout:          5 * time.Minute,
	}
	sameContent := Action{
		Name:      "install-tools",
		RunPolicy: RunPolicyAlways,
		Script:    "echo ok",
		Timeout:   20 * time.Minute,
	}

	t.Run("ignores the run policy and timeout", func(t *testing.T) {
		t.Parallel()

		assert.Equal(t, StepHash(base), StepHash(sameContent), "empty workingDirectory normalizes to default and policy/timeout do not affect hash")
	})

	t.Run("changes with the script, name, or working directory", func(t *testing.T) {
		t.Parallel()

		editedScript := base
		editedScript.Script = "echo updated"
		assert.NotEqual(t, StepHash(base), StepHash(editedScript))

		editedName := base
		editedName.Name = "install-tools-v2"
		assert.NotEqual(t, StepHash(base), StepHash(editedName))

		editedDir := base
		editedDir.WorkingDirectory = "/workspace/app"
		assert.NotEqual(t, StepHash(base), StepHash(editedDir))
	})
}

func TestRunWithOptions(t *testing.T) {
	t.Parallel()

	t.Run("skips an unchanged Once step and reruns it when edited", func(t *testing.T) {
		if runtime.GOOS == testGOOSWindows {
			t.Skip("uses POSIX shell script")
		}
		t.Parallel()

		homeDir := t.TempDir()
		workDir := t.TempDir()
		counterFile := filepath.Join(workDir, "runs.log")

		action := Action{
			Name:             "bootstrap",
			RunPolicy:        RunPolicyOnce,
			Script:           "printf 'run\\n' >> " + counterFile,
			WorkingDirectory: workDir,
		}

		opts := RunOptions{HomeDir: homeDir}
		require.NoError(t, RunWithOptions(context.Background(), []Action{action}, nil, new(bytes.Buffer), new(bytes.Buffer), opts))

		markerPath := DoneMarkerPath(homeDir, action)
		_, err := os.Stat(markerPath)
		require.NoError(t, err, "marker file must be created under <home>/.rc/lifecycle-done/<step-hash>")

		data, err := os.ReadFile(counterFile)
		require.NoError(t, err)
		assert.Equal(t, 1, strings.Count(string(data), "run\n"))

		// Re-running the exact same Once action must skip immediately.
		require.NoError(t, RunWithOptions(context.Background(), []Action{action}, nil, new(bytes.Buffer), new(bytes.Buffer), opts))
		data, err = os.ReadFile(counterFile)
		require.NoError(t, err)
		assert.Equal(t, 1, strings.Count(string(data), "run\n"), "unchanged Once step must skip on re-run")

		// Editing the script produces a new hash and runs once under the new hash.
		edited := action
		edited.Script = "printf 'run-v2\\n' >> " + counterFile
		require.NoError(t, RunWithOptions(context.Background(), []Action{edited}, nil, new(bytes.Buffer), new(bytes.Buffer), opts))
		data, err = os.ReadFile(counterFile)
		require.NoError(t, err)
		assert.Equal(t, 1, strings.Count(string(data), "run-v2\n"))

		// Re-running the edited action skips again.
		require.NoError(t, RunWithOptions(context.Background(), []Action{edited}, nil, new(bytes.Buffer), new(bytes.Buffer), opts))
		data, err = os.ReadFile(counterFile)
		require.NoError(t, err)
		assert.Equal(t, 1, strings.Count(string(data), "run-v2\n"))
	})

	t.Run("runs an Always step every time", func(t *testing.T) {
		if runtime.GOOS == testGOOSWindows {
			t.Skip("uses POSIX shell script")
		}
		t.Parallel()

		homeDir := t.TempDir()
		workDir := t.TempDir()
		counterFile := filepath.Join(workDir, "always.log")

		action := Action{
			Name:             "maintenance",
			RunPolicy:        RunPolicyAlways,
			Script:           "printf 'tick\\n' >> " + counterFile,
			WorkingDirectory: workDir,
		}

		opts := RunOptions{HomeDir: homeDir}
		require.NoError(t, RunWithOptions(context.Background(), []Action{action}, nil, new(bytes.Buffer), new(bytes.Buffer), opts))
		require.NoError(t, RunWithOptions(context.Background(), []Action{action}, nil, new(bytes.Buffer), new(bytes.Buffer), opts))

		data, err := os.ReadFile(counterFile)
		require.NoError(t, err)
		assert.Equal(t, 2, strings.Count(string(data), "tick\n"))
		_, statErr := os.Stat(DoneMarkerPath(homeDir, action))
		assert.ErrorIs(t, statErr, os.ErrNotExist)
	})

	t.Run("fails a step that exceeds its timeout", func(t *testing.T) {
		if runtime.GOOS == testGOOSWindows {
			t.Skip("uses POSIX shell sleep")
		}
		t.Parallel()

		homeDir := t.TempDir()
		workDir := t.TempDir()
		action := Action{
			Name:             "hang-step",
			RunPolicy:        RunPolicyOnce,
			Command:          []string{"sleep", "5"},
			WorkingDirectory: workDir,
			Timeout:          150 * time.Millisecond,
		}

		start := time.Now()
		err := RunWithOptions(context.Background(), []Action{action}, nil, new(bytes.Buffer), new(bytes.Buffer), RunOptions{HomeDir: homeDir})
		elapsed := time.Since(start)

		require.Error(t, err)
		assert.ErrorIs(t, err, context.DeadlineExceeded)
		assert.Contains(t, err.Error(), "hang-step")
		assert.Contains(t, err.Error(), "timed out")
		assert.Less(t, elapsed, 3*time.Second)

		// A timed-out Once step must NOT write its completion marker.
		_, statErr := os.Stat(DoneMarkerPath(homeDir, action))
		assert.ErrorIs(t, statErr, os.ErrNotExist)
	})
}
