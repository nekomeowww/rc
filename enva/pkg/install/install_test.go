package install

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/enva/pkg/activation"
	"github.com/nekomeowww/rc/enva/pkg/plan"
	"github.com/nekomeowww/rc/enva/pkg/toolchains/python"
)

const testDigest = "sha256:0000000000000000000000000000000000000000000000000000000000000000"

func TestInstall(t *testing.T) {
	t.Parallel()

	t.Run("rejects relative paths", func(t *testing.T) {
		t.Parallel()

		_, err := New().Install(t.Context(), plan.Unit{
			Kind: plan.UnitKindPNPM,
		}, Target{
			Checkout: "work/app",
			Dir:      t.TempDir(),
			CacheDir: t.TempDir(),
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), `checkout path "work/app" is not absolute`)
	})

	t.Run("does not need a checkout for a shared tool", func(t *testing.T) {
		t.Parallel()

		_, err := New().Install(t.Context(), plan.Unit{
			Kind:    plan.UnitKindTool,
			Name:    "node",
			Version: "22",
		}, Target{
			Dir:      t.TempDir(),
			CacheDir: t.TempDir(),
			Env: []string{
				"PATH=",
			},
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "mise: executable file not found")
	})

	t.Run("rejects an invalid unit", func(t *testing.T) {
		t.Parallel()

		_, err := New().Install(t.Context(), plan.Unit{
			Kind:     plan.UnitKindUV,
			LockFile: python.UVLockFile,
			Inputs: map[string]string{
				python.ProjectFile: testDigest,
			},
		}, Target{})
		require.Error(t, err)
		assert.Contains(t, err.Error(), `lockfile "uv.lock"`)
	})

	t.Run("rejects projectDir paths that escape the checkout", func(t *testing.T) {
		t.Parallel()

		checkout := t.TempDir()
		for _, dir := range []string{
			"../escape",
			`..\..\escape`,
			"C:escape",
			"/etc/passwd",
		} {
			_, err := projectDir(plan.Unit{
				Kind: plan.UnitKindPNPM,
				Dir:  dir,
			}, Target{
				Checkout: checkout,
			})
			require.Error(t, err, "dir %q", dir)
		}
	})
}

// realToolsEnv opts in to the tests that run the real tools, which download
// packages from the network.
const realToolsEnv = "RC_TEST_REAL_TOOLS"

// realTarget skips the test unless realToolsEnv is 1 and tool is on PATH,
// and returns a target whose checkout holds files and the plan unit of
// kind computed from them.
func realTarget(t *testing.T, tool string, files map[string]string) Target {
	t.Helper()

	if os.Getenv(realToolsEnv) != "1" {
		t.Skipf("set %s=1 to run the real %s", realToolsEnv, tool)
	}

	_, err := exec.LookPath(tool)
	if err != nil {
		t.Skipf("%s is not on PATH", tool)
	}

	root := t.TempDir()

	checkout := filepath.Join(root, "workspace", "app")
	for name, content := range files {
		require.NoError(t, os.MkdirAll(filepath.Dir(filepath.Join(checkout, name)), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(checkout, name), []byte(content), 0o644))
	}

	return Target{
		Checkout: checkout,
		Dir:      filepath.Join(root, "opt", "rc", "envs", "k1"),
		CacheDir: filepath.Join(root, "cache"),
		Env:      os.Environ(),
	}
}

// computeUnit locks the project in t's checkout with lock, then returns
// its only unit of kind.
func computeUnit(t *testing.T, target Target, kind plan.UnitKind, lock ...string) plan.Unit {
	t.Helper()

	if len(lock) > 0 {
		cmd := exec.CommandContext(t.Context(), lock[0], lock[1:]...)
		cmd.Dir = target.Checkout
		cmd.Env = target.Env
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, string(out))
	}

	units, err := plan.Compute(t.Context(), os.DirFS(target.Checkout))
	require.NoError(t, err)

	for _, u := range units {
		if u.Kind == kind {
			return u
		}
	}

	require.FailNow(t, "no unit", "kind %s in %v", kind, units)

	return plan.Unit{}
}

func TestInstallWithRealTools(t *testing.T) {
	t.Parallel()

	t.Run("uv", func(t *testing.T) {
		t.Parallel()

		target := realTarget(t, "uv", map[string]string{
			python.ProjectFile: `[project]
name = "app"
version = "0.1.0"
requires-python = ">=3.9"
dependencies = ["six==1.17.0"]

[tool.uv]
package = false
`,
		})
		unit := computeUnit(t, target, plan.UnitKindUV, "uv", "lock")

		a, err := New(WithOutput(t.Output())).Install(t.Context(), unit, target)
		require.NoError(t, err)

		assert.FileExists(t, filepath.Join(target.Dir, "venv", "pyvenv.cfg"))
		assert.NoDirExists(t, filepath.Join(target.Checkout, ".venv"))
		assert.Equal(t, filepath.Join(target.Dir, "venv"), a.Env["VIRTUAL_ENV"])
	})

	t.Run("pnpm", func(t *testing.T) {
		t.Parallel()

		target := realTarget(t, "pnpm", map[string]string{
			"package.json": `{"name":"app","private":true,"dependencies":{"is-number":"7.0.0"}}`,
		})
		target.Env = append(target.Env, "PNPM_CONFIG_STORE_DIR="+filepath.Join(target.Dir, "store"))
		unit := computeUnit(t, target, plan.UnitKindPNPM, "pnpm", "install", "--lockfile-only")

		a, err := New(WithOutput(t.Output())).Install(t.Context(), unit, target)
		require.NoError(t, err)

		link, err := filepath.EvalSymlinks(filepath.Join(target.Checkout, "node_modules", "is-number"))
		require.NoError(t, err)
		store, err := filepath.EvalSymlinks(filepath.Join(target.Dir, "store"))
		require.NoError(t, err)
		assert.True(t, strings.HasPrefix(link, store), "node_modules links into the store: %s", link)
		assert.Equal(t, "global", a.Env["PNPM_CONFIG_VIRTUAL_STORE_TYPE"])
	})

	t.Run("pixi", func(t *testing.T) {
		t.Parallel()

		target := realTarget(t, "pixi", map[string]string{
			"pixi.toml": `[workspace]
name = "app"
channels = ["conda-forge"]
platforms = ["linux-64", "linux-aarch64", "osx-arm64", "osx-64", "win-64"]

[dependencies]
zlib = "*"
`,
		})
		unit := computeUnit(t, target, plan.UnitKindPixi, "pixi", "lock")

		a, err := New(WithOutput(t.Output())).Install(t.Context(), unit, target)
		require.NoError(t, err)

		require.Contains(t, a.Env, "CONDA_PREFIX")
		assert.True(t, strings.HasPrefix(a.Env["CONDA_PREFIX"], target.Dir),
			"the environment is detached into the target: %s", a.Env["CONDA_PREFIX"])
		assert.DirExists(t, a.Env["CONDA_PREFIX"])
		assert.NoDirExists(t, filepath.Join(target.Checkout, ".pixi", "envs"))
	})

	t.Run("mise", func(t *testing.T) {
		t.Parallel()

		target := realTarget(t, "mise", nil)
		a, err := New(WithOutput(t.Output())).Install(t.Context(), plan.Unit{
			Kind:    plan.UnitKindTool,
			Name:    "jq",
			Version: "1.7.1",
		}, target)
		require.NoError(t, err)

		require.NotEmpty(t, a.Prepend[pathVar])
		assert.True(t, strings.HasPrefix(a.Prepend[pathVar][0], target.Dir),
			"the tool is installed into the target: %v", a.Prepend[pathVar])

		written, err := activation.Read(target.Dir)
		require.NoError(t, err)
		assert.Equal(t, a, written)
	})
}
