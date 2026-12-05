package install

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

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
