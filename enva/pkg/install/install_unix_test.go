//go:build unix

package install

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/enva/pkg/activation"
	"github.com/nekomeowww/rc/enva/pkg/plan"
	"github.com/nekomeowww/rc/enva/pkg/toolchains/python"
)

// fakeLogEnv lists the variables a fake tool records with its arguments.
var fakeLogEnv = []string{
	"PIXI_CONFIG_FILE",
	"PIXI_CACHE_DIR",
	"UV_PROJECT_ENVIRONMENT",
	"UV_PYTHON_INSTALL_DIR",
	"UV_CACHE_DIR",
	"UV_PYTHON_PREFERENCE",
	"PNPM_CONFIG_STORE_DIR",
	"PNPM_CONFIG_CACHE_DIR",
	"PNPM_CONFIG_VIRTUAL_STORE_TYPE",
	"MISE_DATA_DIR",
	"MISE_CACHE_DIR",
	"MISE_TRUSTED_CONFIG_PATHS",
	"RUSTUP_HOME",
	"CARGO_HOME",
}

// fakeTools are shell scripts standing in for the tools: each logs its
// arguments, working directory, and fakeLogEnv to $FAKE_LOG, then prints
// what the installer reads.
var fakeTools = map[string]string{
	"pixi": `case "$1" in
shell-hook)
  envs=$(sed -n 's/^detached-environments = "\(.*\)"$/\1/p' "$PIXI_CONFIG_FILE")
  env="$envs/app-1234/envs/default"
  printf '{"environment_variables":{"PATH":"%s/bin:%s",' "$env" "$PATH"
  printf '"CONDA_PREFIX":"%s","PIXI_EXE":"/usr/bin/pixi"}}' "$env" ;;
esac`,
	"uv":   `mkdir -p "$UV_PROJECT_ENVIRONMENT/bin"`,
	"pnpm": `mkdir -p "$PNPM_CONFIG_STORE_DIR"`,
	"mise": `case "$1" in
install) mkdir -p "$MISE_DATA_DIR/installs/$2" ;;
env)
  name=${3%@*}
  bin="$MISE_DATA_DIR/installs/$name/1.2.3/bin"
  extra=''
  if [ -n "$CARGO_HOME" ]; then
    bin="$CARGO_HOME/bin"
    extra=',"CARGO_HOME":"'$CARGO_HOME'","RUSTUP_TOOLCHAIN":"1.98.1"'
  fi
  printf '{"PATH":"%s:%s",' "$bin" "$PATH"
  printf '"JAVA_HOME":"%s/installs/%s/1.2.3","MISE_SHELL":"sh"%s}' "$MISE_DATA_DIR" "$name" "$extra" ;;
esac`,
}

// writeFakeTools writes each script in tools as an executable in a fresh
// directory, logging its arguments, working directory, and fakeLogEnv to
// $FAKE_LOG before running the script body.
func writeFakeTools(t *testing.T, tools map[string]string) string {
	t.Helper()

	bin := t.TempDir()

	for name, script := range tools {
		record := `{ printf '%s' "$(basename "$0")"; for a in "$@"; do printf ' %s' "$a"; done; printf ' | cwd=%s' "$PWD"`

		var recordSb75 strings.Builder
		for _, envName := range fakeLogEnv {
			recordSb75.WriteString(` ; [ -n "$` + envName + `" ] && printf ' ` + envName + `=%s' "$` + envName + `"`)
		}

		record += recordSb75.String()

		record += `; echo; } >> "$FAKE_LOG"`
		require.NoError(t, os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+record+"\n"+script+"\n"), 0o755))
	}

	return bin
}

// setup returns a target with bin on PATH and the log file the fake tools write.
func setup(t *testing.T, bin string) (Target, string) {
	t.Helper()

	logFile := filepath.Join(t.TempDir(), "log")

	// The tools report their working directory with symlinks resolved,
	// as /private/var for /var on macOS.
	tempDir := func() string {
		dir, err := filepath.EvalSymlinks(t.TempDir())
		require.NoError(t, err)

		return dir
	}

	checkout := tempDir()
	for _, dir := range []string{
		"py",
		"apps/game",
	} {
		require.NoError(t, os.MkdirAll(filepath.Join(checkout, dir), 0o755))
	}

	return Target{
		Checkout: checkout,
		Dir:      filepath.Join(tempDir(), "opt", "rc", "envs", "k1"),
		CacheDir: filepath.Join(tempDir(), "cache"),
		Env: []string{
			"PATH=" + bin + ":/usr/bin:/bin",
			"FAKE_LOG=" + logFile,
		},
	}, logFile
}

func readLog(t *testing.T, logFile string) []string {
	t.Helper()

	data, err := os.ReadFile(logFile)
	require.NoError(t, err)

	return strings.Split(strings.TrimSpace(string(data)), "\n")
}

func TestInstallWithFakeTools(t *testing.T) {
	// NOTICE: Write all fake tool executables before t.Parallel so no
	// concurrent subtest can fork while a script file descriptor is still
	// open for writing. On Linux a forked child briefly inherits O_CLOEXEC
	// write fds until execve, causing ETXTBSY (`text file busy`,
	// `https://go.dev/issue/22315`). Safe to inline per subtest once Go
	// resolves issue #22315.
	bin := writeFakeTools(t, fakeTools)
	failingBin := writeFakeTools(t, map[string]string{
		"uv": "echo 'error: lockfile needs to be updated' >&2\nexit 2",
	})

	t.Parallel()

	t.Run("installs a pixi environment detached into the target", func(t *testing.T) {
		t.Parallel()

		target, logFile := setup(t, bin)
		unit := plan.Unit{
			Kind: plan.UnitKindPixi,
			Dir:  "py",
			Name: "default",
			Inputs: map[string]string{
				"pixi.toml": testDigest,
				"pixi.lock": testDigest,
			},
			LockFile:      "pixi.lock",
			PathDependent: true,
		}

		a, err := New().Install(t.Context(), unit, target)
		require.NoError(t, err)

		project := filepath.Join(target.Checkout, "py")
		lines := readLog(t, logFile)
		require.Len(t, lines, 2)

		manifest := filepath.Join(project, "pixi.toml")
		assert.Contains(t, lines[0], "pixi install --locked -e default --manifest-path "+manifest+" | cwd="+project)
		assert.Contains(t, lines[0], "PIXI_CACHE_DIR="+filepath.Join(target.CacheDir, "pixi"))
		assert.Contains(t, lines[1], "pixi shell-hook --json -e default")

		env := filepath.Join(target.Dir, "app-1234", "envs", "default")
		assert.Equal(t, &activation.Activation{
			Version: activation.CurrentVersion,
			Prepend: map[string][]string{
				"PATH": {
					filepath.Join(env, "bin"),
				},
			},
			Env: map[string]string{
				"CONDA_PREFIX": env,
			},
		}, a)

		written, err := activation.Read(target.Dir)
		require.NoError(t, err)
		assert.Equal(t, a, written)
	})

	t.Run("installs a pixi environment of pyproject.toml without a lockfile", func(t *testing.T) {
		t.Parallel()

		target, logFile := setup(t, bin)
		_, err := New().Install(t.Context(), plan.Unit{
			Kind: plan.UnitKindPixi,
			Name: "cuda",
			Inputs: map[string]string{
				python.ProjectFile: testDigest,
			},
		}, target)
		require.NoError(t, err)

		manifest := filepath.Join(target.Checkout, python.ProjectFile)
		assert.Contains(t, readLog(t, logFile)[0], "pixi install -e cuda --manifest-path "+manifest)
	})

	t.Run("syncs a uv project into the target's virtual environment", func(t *testing.T) {
		t.Parallel()

		target, logFile := setup(t, bin)
		a, err := New().Install(t.Context(), plan.Unit{
			Kind: plan.UnitKindUV,
			Inputs: map[string]string{
				python.UVLockFile: testDigest,
			},
			LockFile: python.UVLockFile,
		}, target)
		require.NoError(t, err)

		venv := filepath.Join(target.Dir, "venv")
		lines := readLog(t, logFile)
		require.Len(t, lines, 1)
		assert.Contains(t, lines[0], "uv sync --frozen | cwd="+target.Checkout)
		assert.Contains(t, lines[0], "UV_PROJECT_ENVIRONMENT="+venv)
		assert.Contains(t, lines[0], "UV_PYTHON_INSTALL_DIR="+filepath.Join(target.Dir, "python"))
		assert.Contains(t, lines[0], "UV_CACHE_DIR="+filepath.Join(target.CacheDir, "uv"))
		assert.Contains(t, lines[0], "UV_PYTHON_PREFERENCE=only-managed",
			"the virtual environment never links to a host Python")
		assert.Equal(t, []string{
			filepath.Join(venv, "bin"),
		}, a.Prepend["PATH"])
		assert.Equal(t, venv, a.Env["VIRTUAL_ENV"])
	})

	t.Run("syncs with the python a required tool unit puts on PATH", func(t *testing.T) {
		t.Parallel()

		target, logFile := setup(t, bin)
		_, err := New().Install(t.Context(), plan.Unit{
			Kind: plan.UnitKindUV,
			Requires: []string{
				".:tool/python",
			},
		}, target)
		require.NoError(t, err)

		assert.NotContains(t, readLog(t, logFile)[0], "UV_PYTHON_PREFERENCE")
	})

	t.Run("fills a pnpm store with the global virtual store", func(t *testing.T) {
		t.Parallel()

		target, logFile := setup(t, bin)
		a, err := New().Install(t.Context(), plan.Unit{
			Kind: plan.UnitKindPNPM,
			Inputs: map[string]string{
				"pnpm-lock.yaml": testDigest,
			},
			LockFile: "pnpm-lock.yaml",
		}, target)
		require.NoError(t, err)

		lines := readLog(t, logFile)
		require.Len(t, lines, 1)
		assert.Contains(t, lines[0], "pnpm install --frozen-lockfile | cwd="+target.Checkout)
		assert.Contains(t, lines[0], "PNPM_CONFIG_STORE_DIR="+filepath.Join(target.Dir, "store"))
		assert.Contains(t, lines[0], "PNPM_CONFIG_CACHE_DIR="+filepath.Join(target.Dir, "cache"))
		assert.Contains(t, lines[0], "PNPM_CONFIG_VIRTUAL_STORE_TYPE=global")
		assert.Equal(t, map[string]string{
			"PNPM_CONFIG_STORE_DIR":          filepath.Join(target.Dir, "store"),
			"PNPM_CONFIG_CACHE_DIR":          filepath.Join(target.Dir, "cache"),
			"PNPM_CONFIG_VIRTUAL_STORE_TYPE": "global",
		}, a.Env)
	})

	t.Run("installs a shared tool with mise in an empty directory", func(t *testing.T) {
		t.Parallel()

		target, logFile := setup(t, bin)
		a, err := New().Install(t.Context(), plan.Unit{
			Kind:    plan.UnitKindTool,
			Name:    "java",
			Version: "21",
		}, target)
		require.NoError(t, err)

		lines := readLog(t, logFile)
		require.Len(t, lines, 2)
		assert.Contains(t, lines[0], "mise install java@21 | cwd=")
		assert.NotContains(t, lines[0], "cwd="+target.Checkout)
		assert.NotContains(t, lines[0], "MISE_TRUSTED_CONFIG_PATHS")
		assert.Contains(t, lines[0], "MISE_DATA_DIR="+target.Dir)
		assert.Contains(t, lines[0], "MISE_CACHE_DIR="+filepath.Join(target.CacheDir, "mise"))
		assert.Contains(t, lines[1], "mise env --json java@21")
		assert.Equal(t, &activation.Activation{
			Version: activation.CurrentVersion,
			Prepend: map[string][]string{
				"PATH": {
					filepath.Join(target.Dir, "installs", "java", "1.2.3", "bin"),
				},
				"MISE_SHARED_INSTALL_DIRS": {
					filepath.Join(target.Dir, "installs"),
				},
			},
			Env: map[string]string{
				"JAVA_HOME": filepath.Join(target.Dir, "installs", "java", "1.2.3"),
			},
		}, a)
	})

	t.Run("installs a tool scoped to its project in the project, trusting it", func(t *testing.T) {
		t.Parallel()

		target, logFile := setup(t, bin)
		_, err := New().Install(t.Context(), plan.Unit{
			Kind: plan.UnitKindTool,
			Dir:  "apps/game",
			Name: "godot",
			Inputs: map[string]string{
				"mise.toml": testDigest,
			},
			ProjectScoped: true,
		}, target)
		require.NoError(t, err)

		project := filepath.Join(target.Checkout, "apps", "game")
		lines := readLog(t, logFile)
		assert.Contains(t, lines[0], "mise install godot | cwd="+project)
		assert.Contains(t, lines[0], "MISE_TRUSTED_CONFIG_PATHS="+project)
	})

	t.Run("installs rust into the target rather than the home directory", func(t *testing.T) {
		t.Parallel()

		target, logFile := setup(t, bin)
		a, err := New().Install(t.Context(), plan.Unit{
			Kind:    plan.UnitKindTool,
			Name:    "rust",
			Version: "1.98.1",
		}, target)
		require.NoError(t, err)

		lines := readLog(t, logFile)
		assert.Contains(t, lines[0], "RUSTUP_HOME="+filepath.Join(target.Dir, "rustup"))
		assert.Contains(t, lines[0], "CARGO_HOME="+filepath.Join(target.Dir, "cargo"))
		assert.Equal(t, []string{
			filepath.Join(target.Dir, "cargo", "bin"),
		}, a.Prepend["PATH"])
		assert.Equal(t, filepath.Join(target.Dir, "rustup"), a.Env["RUSTUP_HOME"])
		assert.Equal(t, "1.98.1", a.Env["RUSTUP_TOOLCHAIN"])
		assert.NotContains(t, a.Env, "CARGO_HOME")
	})

	t.Run("reports the end of a failing tool's error output", func(t *testing.T) {
		t.Parallel()

		target, _ := setup(t, failingBin)

		var output bytes.Buffer

		_, err := New(WithOutput(&output)).Install(t.Context(), plan.Unit{
			Kind: plan.UnitKindUV,
		}, target)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "uv sync: exit status 2: error: lockfile needs to be updated")
		assert.Contains(t, output.String(), "lockfile needs to be updated")
		assert.NoFileExists(t, filepath.Join(target.Dir, activation.FileName))
	})
}
