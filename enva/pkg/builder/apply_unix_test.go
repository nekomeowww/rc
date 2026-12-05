//go:build unix

package builder

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/enva/pkg/builder/step"
	"github.com/nekomeowww/rc/enva/pkg/envspec"
	"github.com/nekomeowww/rc/enva/pkg/report"
)

// fakePixi installs an environment with a python under the manifest's
// directory, and prints its shell-hook output.
const fakePixi = `#!/bin/sh
case "$1" in
install)
	mkdir -p .pixi/envs/default/bin
	echo python > .pixi/envs/default/bin/python
	echo "installed $*"
	;;
shell-hook)
	cat <<JSON
{"environment_variables":{
"CONDA_PREFIX":"$PWD/.pixi/envs/default",
"PATH":"$PWD/.pixi/envs/default/bin:$PATH"}}
JSON
	;;
esac
`

// applyRunner runs steps on the host, except the system package install,
// which it only records so the test needs no root and no apt.
type applyRunner struct {
	ran []step.Step
}

func (r *applyRunner) run(ctx context.Context, s step.Step, env []string, out io.Writer) error {
	r.ran = append(r.ran, s)
	if s.Name == stepInstallPackages {
		return nil
	}

	return RunHostStep(ctx, s, env, out)
}

func newApplyTest(t *testing.T) (*Builder, *applyRunner, *bytes.Buffer, Options) {
	t.Helper()

	spec := inPlaceSpec(t, &envspec.SystemSpec{
		PackageManager: envspec.PackageManagerAPT,
		Packages: []string{
			"libgl1",
		},
	})
	spec.Overlays = []envspec.OverlayRef{
		{
			Name: "proj",
			Kind: envspec.OverlayKindPixi,
			Files: map[string]string{
				envspec.PixiManifestFile: "[workspace]\n",
				envspec.PixiLockFile:     "version: 6\n",
			},
		},
	}
	spec.UserSpace = &envspec.UserSpec{
		Files: []envspec.InlineFile{
			{
				Path:    "~/.config/hf/env",
				Content: "HF_HOME=~/.cache/hf\n",
			},
			{
				Path:    "/workspace/README.md",
				Content: "# proj\n",
			},
		},
		Setup: []envspec.LifecycleStep{
			{
				Name: "hf-home",
				Run:  `echo 'export HF_HOME=$HOME/.cache/hf' >> .bashrc`,
			},
			{
				Name:    "token",
				Workdir: "~/.config",
				Env: map[string]envspec.EnvValue{
					"TOKEN": {
						Type:  envspec.EnvValueTypeSecret,
						Value: inPlaceSecretID,
					},
				},
				Run: `pwd; echo "token=$TOKEN"`,
			},
		},
	}
	require.NoError(t, spec.Validate())

	tools := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(tools, "pixi"), []byte(fakePixi), 0o755))
	dirs := make([]string, 0, 3)
	for range 3 {
		dir, err := filepath.EvalSymlinks(t.TempDir())
		require.NoError(t, err)
		dirs = append(dirs, dir)
	}

	runner := &applyRunner{}
	logs := &bytes.Buffer{}
	opts := Options{
		Spec:         spec,
		LockMode:     envspec.LockModeFloating,
		Secrets:      map[string][]byte{inPlaceSecretID: []byte(inPlaceSecretValue)},
		Root:         dirs[0],
		HomeDir:      dirs[1],
		WorkspaceDir: dirs[2],
		ToolsDir:     tools,
		StepEnv: []string{
			"PATH=/usr/bin:/bin",
		},
		RunStep:   runner.run,
		LogWriter: logs,
	}
	b, err := New(nil, nil)
	require.NoError(t, err)

	return b, runner, logs, opts
}

func TestApply(t *testing.T) {
	t.Parallel()

	t.Run("replays the EnvSpec on the host", func(t *testing.T) {
		t.Parallel()

		b, runner, logs, opts := newApplyTest(t)
		result, err := b.Apply(context.Background(), opts)
		require.NoError(t, err, logs.String())

		system := report.BuildStepSummary{
			Name:   "system",
			Status: report.StepStatusSkipped,
		}
		if runtime.GOOS == "linux" {
			system = report.BuildStepSummary{
				Name:   stepInstallPackages,
				Status: report.StepStatusCompleted,
			}
		}
		got := make([]report.BuildStepSummary, 0, len(result.Steps))
		for _, s := range result.Steps {
			got = append(got, report.BuildStepSummary{
				Name:   s.Name,
				Status: s.Status,
			})
		}
		assert.Equal(t, []report.BuildStepSummary{
			system,
			{
				Name:   "hf-home",
				Status: report.StepStatusCompleted,
			},
			{
				Name:   "token",
				Status: report.StepStatusCompleted,
			},
			{
				Name:   "overlay-proj",
				Status: report.StepStatusCompleted,
			},
		}, got)

		hf, err := os.ReadFile(filepath.Join(opts.HomeDir, ".config", "hf", "env"))
		require.NoError(t, err)
		assert.Equal(t, "HF_HOME=~/.cache/hf\n", string(hf))
		assert.FileExists(t, filepath.Join(opts.WorkspaceDir, "README.md"))
		bashrc, err := os.ReadFile(filepath.Join(opts.HomeDir, ".bashrc"))
		require.NoError(t, err)
		assert.Equal(t, "export HF_HOME=$HOME/.cache/hf\n", string(bashrc))

		assert.Contains(t, logs.String(), filepath.Join(opts.HomeDir, ".config")+"\n")
		assert.Contains(t, logs.String(), "token=***")
		assert.NotContains(t, logs.String(), inPlaceSecretValue)

		proj := filepath.Join(opts.Root, "opt", "rc", "envs", "proj")
		manifest, err := os.ReadFile(filepath.Join(proj, envspec.PixiManifestFile))
		require.NoError(t, err)
		assert.Equal(t, "[workspace]\n", string(manifest))
		assert.FileExists(t, filepath.Join(proj, ".pixi", "envs", "default", "bin", "python"))
		assert.Contains(t, logs.String(), "installed install --locked -e default")

		envBin := filepath.Join(proj, ".pixi", "envs", "default", "bin")
		assert.Equal(t, Activation{
			PathPrepend: []string{
				envBin,
			},
			Env: map[string]string{
				"CONDA_PREFIX": filepath.Join(proj, ".pixi", "envs", "default"),
			},
		}, result.Activation)
		require.Len(t, result.Overlays, 1)
		assert.Equal(t, "proj", result.Overlays[0].Name)

		assert.Equal(t, runtime.GOOS == "linux", runner.ran[0].Name == stepInstallPackages,
			"system packages are installed on Linux only")
	})

	t.Run("keeps an existing file unless it overwrites", func(t *testing.T) {
		t.Parallel()

		b, _, _, opts := newApplyTest(t)
		opts.Spec.Overlays = nil
		opts.Spec.UserSpace.Setup = nil
		opts.Spec.UserSpace.Files[1].Overwrite = true
		mine := filepath.Join(opts.HomeDir, ".config", "hf", "env")
		require.NoError(t, os.MkdirAll(filepath.Dir(mine), 0o755))
		require.NoError(t, os.WriteFile(mine, []byte("mine"), 0o644))
		readme := filepath.Join(opts.WorkspaceDir, "README.md")
		require.NoError(t, os.WriteFile(readme, []byte("old"), 0o644))

		_, err := b.Apply(context.Background(), opts)
		require.NoError(t, err)

		got, err := os.ReadFile(mine)
		require.NoError(t, err)
		assert.Equal(t, "mine", string(got))
		got, err = os.ReadFile(readme)
		require.NoError(t, err)
		assert.Equal(t, "# proj\n", string(got))
	})

	t.Run("stops at the first failing step", func(t *testing.T) {
		t.Parallel()

		b, runner, _, opts := newApplyTest(t)
		opts.Spec.UserSpace.Setup[0].Run = "echo broken; exit 3"

		result, err := b.Apply(context.Background(), opts)
		require.Error(t, err)
		require.NotNil(t, result)
		assert.Equal(t, err.Error(), result.Error)
		require.NotNil(t, result.FailedStep)
		assert.Equal(t, "hf-home", result.FailedStep.Name)
		assert.Contains(t, result.FailedStep.LogTail, "broken")
		for _, s := range runner.ran {
			assert.NotEqual(t, "token", s.Name)
		}
	})

	t.Run("stops a step at its timeout", func(t *testing.T) {
		t.Parallel()

		b, _, _, opts := newApplyTest(t)
		opts.Spec.UserSpace.Setup[0].Run = "sleep 30"
		opts.Spec.UserSpace.Setup[0].Timeout = "100ms"

		start := time.Now()
		result, err := b.Apply(context.Background(), opts)
		require.Error(t, err)
		assert.Less(t, time.Since(start), 10*time.Second)
		assert.Equal(t, "hf-home", result.FailedStep.Name)
		assert.False(t, result.Cancelled)
	})

	t.Run("skips a setup step gated to another OS", func(t *testing.T) {
		t.Parallel()

		b, runner, _, opts := newApplyTest(t)
		opts.Spec.UserSpace.Setup[0].OS = envspec.OSWindows
		opts.Spec.UserSpace.Setup[1].OS = envspec.OS(runtime.GOOS)

		result, err := b.Apply(context.Background(), opts)
		require.NoError(t, err)

		gated := opts.Spec.UserSpace.Setup[0].Name
		names := make([]string, 0, len(runner.ran))
		for _, s := range runner.ran {
			names = append(names, s.Name)
		}
		assert.NotContains(t, names, gated)
		assert.Contains(t, names, opts.Spec.UserSpace.Setup[1].Name)
		assert.Contains(t, result.Steps, report.BuildStepSummary{
			Name:   gated,
			Status: report.StepStatusSkipped,
		})
		assert.NoFileExists(t, filepath.Join(opts.HomeDir, ".bashrc"))
	})

	t.Run("rejects the fields it cannot apply", func(t *testing.T) {
		t.Parallel()

		b, runner, _, opts := newApplyTest(t)
		opts.Spec.Platform.Libc = "glibc"
		opts.Spec.Overlays = append(opts.Spec.Overlays, envspec.OverlayRef{
			Name: "weights",
			Kind: envspec.OverlayKindWeights,
			Ref:  "registry.example.com/models/llama:1",
		})

		_, err := b.Apply(context.Background(), opts)

		require.ErrorContains(t, err, "platform.libc, overlays[1].kind")
		assert.Empty(t, runner.ran, "nothing runs before the rejection")
	})

	t.Run("replays only the system part", func(t *testing.T) {
		t.Parallel()

		b, runner, _, opts := newApplyTest(t)
		opts.Only = ApplyPartSystem

		result, err := b.Apply(context.Background(), opts)
		require.NoError(t, err)

		for _, s := range result.Steps {
			assert.NotEqual(t, "hf-home", s.Name)
			assert.NotEqual(t, "overlay-proj", s.Name)
		}
		assert.NoFileExists(t, filepath.Join(opts.HomeDir, ".config", "hf", "env"))
		assert.NoDirExists(t, filepath.Join(opts.Root, "opt", "rc", "envs", "proj"))
		onlyPackages := len(runner.ran) == 1 && runner.ran[0].Name == stepInstallPackages
		assert.Equal(t, envspec.OS(runtime.GOOS) == envspec.OSLinux, onlyPackages,
			"only the system packages are installed, on Linux")
	})

	t.Run("replays only the user part", func(t *testing.T) {
		t.Parallel()

		b, runner, _, opts := newApplyTest(t)
		opts.Only = ApplyPartUser

		result, err := b.Apply(context.Background(), opts)
		require.NoError(t, err)

		for _, s := range runner.ran {
			assert.NotEqual(t, stepInstallPackages, s.Name)
		}
		assert.Equal(t, "hf-home", result.Steps[0].Name)
		assert.FileExists(t, filepath.Join(opts.HomeDir, ".config", "hf", "env"))
		assert.DirExists(t, filepath.Join(opts.Root, "opt", "rc", "envs", "proj"))
	})

	t.Run("refuses to run for another OS", func(t *testing.T) {
		t.Parallel()

		b, runner, _, opts := newApplyTest(t)
		opts.OS = envspec.OSWindows

		_, err := b.Apply(context.Background(), opts)
		require.ErrorContains(t, err, "cannot apply")
		assert.Empty(t, runner.ran)
	})
}
