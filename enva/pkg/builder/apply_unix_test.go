//go:build unix

package builder

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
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

// testHFHomeStep is the first setup step of newApplyTest.
const testHFHomeStep = "hf-home"

// testDeno is the tool fakeMise installs.
const testDeno = "deno"

// fakeMise installs deno under MISE_DATA_DIR, logging its arguments, and
// prints the `mise env --json` output of deno.
const fakeMise = `#!/bin/sh
case "$1" in
install)
	mkdir -p "$MISE_DATA_DIR/installs/deno/2/bin"
	printf '#!/bin/sh\necho deno ran\n' > "$MISE_DATA_DIR/installs/deno/2/bin/deno"
	chmod +x "$MISE_DATA_DIR/installs/deno/2/bin/deno"
	echo "mise $* yes=$MISE_YES cache=$MISE_CACHE_DIR"
	;;
env)
	cat <<JSON
{"PATH":"$MISE_DATA_DIR/installs/deno/2/bin:$PATH","DENO_NO_UPDATE_CHECK":"1"}
JSON
	;;
esac
`

// fakeToolsDir holds the fake tools the tests run: pixi and mise. They are
// written once in TestMain, before any test starts, and linked into the
// tests' tool directories. A test that writes a binary and then execs it
// can see ETXTBSY (fork/exec: text file busy) when another parallel test
// forks while the file is still open for writing, as the child inherits
// the write descriptor until it execs; a file written once up front has no
// write descriptor left to inherit.
var fakeToolsDir string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "rc-builder-fake-tools-")
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, "create fake tools dir:", err)

		os.Exit(1)
	}

	fakeToolsDir = dir

	for name, body := range map[string]string{
		"pixi": fakePixi,
		"mise": fakeMise,
	} {
		err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o755)
		if err != nil {
			_, _ = fmt.Fprintln(os.Stderr, "write fake tool "+name+":", err)
			_ = os.RemoveAll(dir)

			os.Exit(1)
		}
	}

	code := m.Run()
	_ = os.RemoveAll(dir)

	os.Exit(code)
}

// linkTool links the fake tool name into dir, where the builder looks it up.
func linkTool(t *testing.T, dir, name string) {
	t.Helper()

	require.NoError(t, os.Symlink(filepath.Join(fakeToolsDir, name), filepath.Join(dir, name)))
}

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
				Name: testHFHomeStep,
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
	linkTool(t, tools, "pixi")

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
				Name:   testHFHomeStep,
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
		assert.Equal(t, testHFHomeStep, result.FailedStep.Name)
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
		assert.Equal(t, testHFHomeStep, result.FailedStep.Name)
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
			assert.NotEqual(t, testHFHomeStep, s.Name)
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

		assert.Equal(t, testHFHomeStep, result.Steps[0].Name)
		assert.FileExists(t, filepath.Join(opts.HomeDir, ".config", "hf", "env"))
		assert.DirExists(t, filepath.Join(opts.Root, "opt", "rc", "envs", "proj"))
	})

	t.Run("installs the userSpace tools with mise and runs later steps with them", func(t *testing.T) {
		t.Parallel()

		b, runner, logs, opts := newApplyTest(t)
		linkTool(t, opts.ToolsDir, "mise")
		opts.Spec.UserSpace.ToolManager = envspec.ToolManagerAuto
		opts.Spec.UserSpace.Tools = map[string]string{
			testDeno: "2",
		}
		opts.Spec.UserSpace.Setup[0].Run = testDeno
		opts.ToolDataDir = filepath.Join(opts.Root, "opt", "rc", "envs", "web", "mise")
		opts.OutputDir = t.TempDir()

		result, err := b.Apply(context.Background(), opts)
		require.NoError(t, err, logs.String())

		names := make([]string, 0, len(runner.ran))
		for _, s := range runner.ran {
			names = append(names, s.Name)
		}

		toolsIdx := slices.Index(names, "tools")
		setupIdx := slices.Index(names, testHFHomeStep)

		require.GreaterOrEqual(t, toolsIdx, 0, "expected tools step to run")
		require.GreaterOrEqual(t, setupIdx, 0, "expected setup step to run")
		assert.Less(t, toolsIdx, setupIdx,
			"tools are installed before the setup steps")
		assert.Contains(t, logs.String(), "mise install deno@2 yes=1 cache="+filepath.Join(opts.OutputDir, "cache", "mise"))
		assert.Contains(t, logs.String(), "deno ran", "setup steps run with the tools")

		proj := filepath.Join(opts.Root, "opt", "rc", "envs", "proj")
		assert.Equal(t, Activation{
			PathPrepend: []string{
				filepath.Join(opts.ToolDataDir, "installs", testDeno, "2", "bin"),
				filepath.Join(proj, ".pixi", "envs", "default", "bin"),
			},
			Env: map[string]string{
				"DENO_NO_UPDATE_CHECK": "1",
				"CONDA_PREFIX":         filepath.Join(proj, ".pixi", "envs", "default"),
			},
		}, result.Activation)
	})

	t.Run("installs a mise overlay from its config files", func(t *testing.T) {
		t.Parallel()

		b, _, logs, opts := newApplyTest(t)
		linkTool(t, opts.ToolsDir, "mise")
		opts.Spec.Overlays = []envspec.OverlayRef{
			{
				Name: "web",
				Kind: envspec.OverlayKindMise,
				Files: map[string]string{
					envspec.ToolVersionsFile: "deno 2\n",
				},
			},
		}
		opts.OutputDir = t.TempDir()

		result, err := b.Apply(context.Background(), opts)
		require.NoError(t, err, logs.String())

		web := filepath.Join(opts.Root, "opt", "rc", "envs", "web")
		toolVersions, err := os.ReadFile(filepath.Join(web, envspec.ToolVersionsFile))
		require.NoError(t, err)
		assert.Equal(t, "deno 2\n", string(toolVersions))
		assert.Contains(t, logs.String(), "mise install yes=1")
		assert.Equal(t, Activation{
			PathPrepend: []string{
				filepath.Join(web, "installs", testDeno, "2", "bin"),
			},
			Env: map[string]string{
				"DENO_NO_UPDATE_CHECK": "1",
			},
		}, result.Activation)
	})

	t.Run("fails on tools of a tool manager it cannot replay", func(t *testing.T) {
		t.Parallel()

		b, runner, _, opts := newApplyTest(t)
		opts.Spec.UserSpace.ToolManager = envspec.ToolManagerProto
		opts.Spec.UserSpace.Tools = map[string]string{
			testDeno: "2",
		}

		result, err := b.Apply(context.Background(), opts)
		require.ErrorContains(t, err, "envspec sets fields that apply does not support: userSpace.toolManager")
		assert.Nil(t, result)
		assert.Empty(t, runner.ran)
	})

	t.Run("fails on tools without mise", func(t *testing.T) {
		t.Parallel()

		_, err := exec.LookPath("mise")
		if err == nil {
			t.Skip("mise is on PATH")
		}

		b, _, _, opts := newApplyTest(t)
		opts.Spec.UserSpace.Tools = map[string]string{
			testDeno: "2",
		}

		result, err := b.Apply(context.Background(), opts)
		require.ErrorContains(t, err, "userSpace.tools: mise is not in "+opts.ToolsDir)
		assert.Equal(t, err.Error(), result.Error)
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
