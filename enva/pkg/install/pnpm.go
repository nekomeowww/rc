package install

import (
	"context"
	"path/filepath"

	"github.com/nekomeowww/rc/enva/pkg/activation"
	"github.com/nekomeowww/rc/enva/pkg/plan"
)

// installPNPM installs u's project with pnpm in the checkout, with the
// store in t.Dir/store, the metadata cache that `pnpm install --offline`
// needs in t.Dir/cache, and the global virtual store, so the project's
// node_modules hold only links into the store. Both directories are the
// artifact; t.CacheDir is not used.
//
// The activation points pnpm at the same directories.
//
// NOTICE: pnpm refuses a read-only store, since it writes its index.db
// there even when nothing is missing, so a Workspace mounts a writable copy
// of the artifact at t.Dir before it installs with --offline.
//
// NOTICE: the settings are PNPM_CONFIG_* variables and virtualStoreType,
// which pnpm 12 reads; earlier versions ignore them.
// Reference: https://pnpm.io/git-worktrees
// Reference: https://pnpm.io/settings#cachedir
func (i *Installer) installPNPM(ctx context.Context, u plan.Unit, t Target) (*activation.Activation, error) {
	vars := map[string]string{
		"PNPM_CONFIG_STORE_DIR":          filepath.Join(t.Dir, "store"),
		"PNPM_CONFIG_CACHE_DIR":          filepath.Join(t.Dir, "cache"),
		"PNPM_CONFIG_VIRTUAL_STORE_TYPE": "global",
	}

	args := []string{
		"install",
	}
	if u.LockFile != "" {
		args = append(args, "--frozen-lockfile")
	}

	dir, err := projectDir(u, t)
	if err != nil {
		return nil, err
	}

	if _, err := i.run(ctx, dir, withEnv(t.Env, vars), "pnpm", args...); err != nil {
		return nil, err
	}

	return &activation.Activation{
		Env: vars,
	}, nil
}
