package install

import (
	"context"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/nekomeowww/rc/enva/pkg/activation"
	"github.com/nekomeowww/rc/enva/pkg/plan"
)

// installUV syncs the virtual environment of u's project into t.Dir/venv
// with `uv sync --frozen` in the checkout, so editable installs point at
// the checkout, and uv's cache to t.CacheDir. Unless u requires a python
// tool unit, whose activation t.Env carries, uv only uses a Python it
// downloads into t.Dir/python, since the virtual environment links to its
// interpreter and a Python found on the host may be missing where the
// artifact is mounted.
// Reference: https://docs.astral.sh/uv/concepts/projects/config/#project-environment-path
// Reference: https://docs.astral.sh/uv/reference/environment/#uv_python_install_dir
// Reference: https://docs.astral.sh/uv/concepts/python-versions/#requiring-or-disabling-managed-python-versions
func (i *Installer) installUV(ctx context.Context, u plan.Unit, t Target) (*activation.Activation, error) {
	venv := filepath.Join(t.Dir, "venv")

	vars := map[string]string{
		"UV_PROJECT_ENVIRONMENT": venv,
		"UV_PYTHON_INSTALL_DIR":  filepath.Join(t.Dir, "python"),
		"UV_CACHE_DIR":           filepath.Join(t.CacheDir, "uv"),
	}
	if !slices.ContainsFunc(u.Requires, func(id string) bool {
		return strings.HasSuffix(id, ":"+plan.UnitKindTool.String()+"/python")
	}) {
		vars["UV_PYTHON_PREFERENCE"] = "only-managed"
	}

	env := withEnv(t.Env, vars)

	args := []string{
		"sync",
	}
	if u.LockFile != "" {
		args = append(args, "--frozen")
	}

	dir, err := projectDir(u, t)
	if err != nil {
		return nil, err
	}

	if _, err := i.run(ctx, dir, env, "uv", args...); err != nil {
		return nil, err
	}

	bin := "bin"
	if runtime.GOOS == "windows" {
		bin = "Scripts"
	}

	return &activation.Activation{
		Prepend: map[string][]string{
			pathVar: {
				filepath.Join(venv, bin),
			},
		},
		Env: map[string]string{
			"VIRTUAL_ENV":            venv,
			"UV_PROJECT_ENVIRONMENT": venv,
		},
	}, nil
}
