package install

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/samber/lo"

	"github.com/nekomeowww/rc/enva/pkg/activation"
	"github.com/nekomeowww/rc/enva/pkg/plan"
	"github.com/nekomeowww/rc/enva/pkg/toolchains/rust"
)

// installTool installs the tool of u with mise, with t.Dir as mise's data
// directory and the downloads in t.CacheDir. A tool scoped to its project
// installs in the project's directory, trusting its mise configuration,
// so the repository's plugins and templates apply; any other tool installs
// in an empty directory, so only the tool and version decide what it gets.
//
// The activation is what `mise env` reports for the tool, and
// MISE_SHARED_INSTALL_DIRS pointing at t.Dir/installs, where mise looks for
// tools it may not write to.
//
// rust installs with rustup into t.Dir/rustup and t.Dir/cargo rather than
// the home directory, and is activated with RUSTUP_HOME and cargo's bin.
// CARGO_HOME is left to the caller, since cargo writes its registry there.
// Reference: https://mise.jdx.dev/configuration/settings.html#shared_install_dirs
// Reference: https://mise.jdx.dev/lang/rust.html
func (i *Installer) installTool(ctx context.Context, unit plan.Unit, target Target) (_ *activation.Activation, err error) {
	scratch, err := os.MkdirTemp("", "enva-mise-")
	if err != nil {
		return nil, fmt.Errorf("mkdir temp: %w", err)
	}

	defer func() {
		err = errors.Join(err, os.RemoveAll(scratch))
	}()

	vars := map[string]string{
		"MISE_DATA_DIR":           target.Dir,
		"MISE_CACHE_DIR":          filepath.Join(target.CacheDir, "mise"),
		"MISE_STATE_DIR":          filepath.Join(scratch, "state"),
		"MISE_CONFIG_DIR":         filepath.Join(scratch, "config"),
		"MISE_GLOBAL_CONFIG_FILE": filepath.Join(scratch, "config", "config.toml"),
		"MISE_YES":                "1",
	}

	dir := filepath.Join(scratch, "work")
	if unit.ProjectScoped {
		dir, err = projectDir(unit, target)
		if err != nil {
			return nil, err
		}

		vars["MISE_TRUSTED_CONFIG_PATHS"] = dir
	} else {
		err := os.Mkdir(dir, 0o755)
		if err != nil {
			return nil, fmt.Errorf("mkdir: %w", err)
		}
	}

	isRust := unit.Tool() == rust.Name
	if isRust {
		vars["RUSTUP_HOME"] = filepath.Join(target.Dir, "rustup")
		vars["CARGO_HOME"] = filepath.Join(target.Dir, "cargo")
	}

	env := withEnv(target.Env, vars)

	tool := unit.Name
	if unit.Version != "" {
		tool += "@" + unit.Version
	}

	_, err = i.run(ctx, dir, env, "mise", "install", tool)
	if err != nil {
		return nil, err
	}

	out, err := i.run(ctx, dir, env, "mise", "env", "--json", tool)
	if err != nil {
		return nil, err
	}

	var toolEnv map[string]string

	err = json.Unmarshal(out, &toolEnv)
	if err != nil {
		return nil, fmt.Errorf("decode mise env output: %w", err)
	}

	basePath, _ := activation.Lookup(env, pathVar)

	act := &activation.Activation{
		Prepend: map[string][]string{
			pathVar: prependedPaths(toolEnv[pathVar], basePath),
			"MISE_SHARED_INSTALL_DIRS": {
				filepath.Join(target.Dir, "installs"),
			},
		},
		Env: omitEnv(toolEnv, func(name string) bool {
			return name == pathVar ||
				strings.HasPrefix(name, "MISE_") ||
				strings.HasPrefix(name, "__MISE_") ||
				(isRust && name == "CARGO_HOME")
		}),
	}
	if isRust {
		act.Prepend[pathVar] = lo.Uniq(append([]string{
			filepath.Join(target.Dir, "cargo", "bin"),
		}, act.Prepend[pathVar]...))
		if act.Env == nil {
			act.Env = make(map[string]string)
		}

		act.Env["RUSTUP_HOME"] = vars["RUSTUP_HOME"]
	}

	return act, nil
}
