package install

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/BurntSushi/toml"

	"github.com/nekomeowww/rc/enva/pkg/activation"
	"github.com/nekomeowww/rc/enva/pkg/plan"
	"github.com/nekomeowww/rc/enva/pkg/toolchains/pixi"
)

// pixiBuildOnlyEnv lists the `pixi shell-hook` variables that describe the
// install rather than the environment: PATH, which becomes the activation's
// PATH entries, the pixi binary, and the markers of an interactive pixi
// shell.
//
// NOTICE: every other shell-hook variable is activated. Recheck this list
// against `pixi shell-hook --json` when bumping the pixi version.
var pixiBuildOnlyEnv = []string{
	pathVar,
	"PIXI_EXE",
	"PIXI_IN_SHELL",
	"PIXI_PROMPT",
}

// installPixi installs the pixi environment of u against the manifest in
// the checkout, as a detached environment under t.Dir with the package
// cache in t.CacheDir, so pixi hard-links packages from the cache. Its
// activation is what `pixi shell-hook --json` reports.
// Reference: https://github.com/prefix-dev/pixi/blob/v0.86.0/docs/reference/pixi_configuration.md#detached-environments
func (i *Installer) installPixi(ctx context.Context, unit plan.Unit, target Target) (_ *activation.Activation, err error) {
	dir, err := projectDir(unit, target)
	if err != nil {
		return nil, err
	}

	manifest := pixi.ManifestFile
	if _, ok := unit.Inputs[manifest]; !ok {
		manifest = pixi.PyProjectFile
	}

	manifest = filepath.Join(dir, manifest)

	configDir, err := os.MkdirTemp("", "enva-pixi-config-")
	if err != nil {
		return nil, fmt.Errorf("mkdir temp: %w", err)
	}

	defer func() {
		err = errors.Join(err, os.RemoveAll(configDir))
	}()

	config, err := toml.Marshal(map[string]string{
		"detached-environments": target.Dir,
	})
	if err != nil {
		return nil, fmt.Errorf("encode pixi config: %w", err)
	}

	configFile := filepath.Join(configDir, "config.toml")

	err = os.WriteFile(configFile, config, 0o644)
	if err != nil {
		return nil, fmt.Errorf("write file: %w", err)
	}

	env := withEnv(target.Env, map[string]string{
		"PIXI_CONFIG_FILE":  configFile,
		"PIXI_CACHE_DIR":    filepath.Join(target.CacheDir, "pixi"),
		"RATTLER_CACHE_DIR": filepath.Join(target.CacheDir, "rattler"),
	})

	args := []string{
		"install",
	}
	if unit.LockFile != "" {
		args = append(args, "--locked")
	}

	args = append(args, "-e", unit.Name, "--manifest-path", manifest)

	_, err = i.run(ctx, dir, env, "pixi", args...)
	if err != nil {
		return nil, err
	}

	out, err := i.run(ctx, dir, env, "pixi",
		"shell-hook",
		"--json",
		"-e",
		unit.Name,
		"--manifest-path",
		manifest,
	)
	if err != nil {
		return nil, err
	}

	var hook struct {
		EnvironmentVariables map[string]string `json:"environment_variables"` //nolint:tagliatelle // pixi shell-hook --json schema
	}

	err = json.Unmarshal(out, &hook)
	if err != nil {
		return nil, fmt.Errorf("decode pixi shell-hook output: %w", err)
	}

	basePath, _ := activation.Lookup(env, pathVar)

	return &activation.Activation{
		Prepend: map[string][]string{
			pathVar: prependedPaths(hook.EnvironmentVariables["PATH"], basePath),
		},
		Env: omitEnv(hook.EnvironmentVariables, func(name string) bool {
			return slices.Contains(pixiBuildOnlyEnv, name)
		}),
	}, nil
}
