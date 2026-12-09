// Package misecli runs mise: it installs tools, the userSpace tools of an
// EnvSpec or those of a project's mise.toml and .tool-versions, and turns
// `mise env --json` output into their activation.
package misecli

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/samber/lo"

	"github.com/nekomeowww/rc/enva/pkg/builder/step"
	"github.com/nekomeowww/rc/enva/pkg/envspec"
	"github.com/nekomeowww/rc/enva/pkg/utils"
)

// Tool is the mise binary in the tools directory, pinned by MISE_VERSION
// in docker/packages/mise/install.sh.
const Tool = "mise"

// noGlobalConfigFile is the global config file of a mise run that reads
// the config files of one directory only. Nothing creates it.
const noGlobalConfigFile = ".rc-no-global-mise.toml"

// Input is a set of tools to install with mise and where mise runs.
type Input struct {
	// Tools maps tool names, such as node or npm:prettier, to versions.
	// With ConfigDir it may be empty: mise then installs the tools of the
	// config files there.
	Tools map[string]string
	// ConfigDir, when set, is a project directory whose config files
	// (mise.toml, .tool-versions) mise reads, and only those: they are
	// trusted, and the config files of its parents and the user's global
	// config are ignored. mise runs there.
	ConfigDir string
	// Binary is the mise binary to run.
	Binary string
	// DataDir is where mise installs the tools, MISE_DATA_DIR. mise's
	// default in the home is used when it is empty.
	DataDir string
	// ScratchDir is where mise runs, away from the config files of any
	// project, and keeps its cache. The temporary directory when empty.
	ScratchDir string
}

// InstallStep returns the step that runs `mise install` of every tool at
// its version, or of the tools of the config files in ConfigDir. It
// writes no mise config file.
func InstallStep(in Input) step.Step {
	return step.Step{
		Name: "tools",
		Args: append([]string{
			in.Binary,
			"install",
		}, toolArgs(in.Tools)...),
		Dir: in.dir(),
		Env: in.env(),
	}
}

// ReadActivation runs `mise env --json` of the tools, or of the config
// files in ConfigDir, with env and turns its variables into the
// activation: PATH into the entries mise put before env's PATH, the
// installed tools' directories, and every other variable as is.
func ReadActivation(ctx context.Context, in Input, env []string) (*envspec.ActivationSpec, error) {
	cmd := exec.CommandContext(ctx, in.Binary, append([]string{
		"env",
		"--json",
	}, toolArgs(in.Tools)...)...)
	cmd.Dir = in.dir()
	cmd.Env = utils.MergeEnv(env, in.env())

	raw, err := cmd.Output()
	if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
		return nil, fmt.Errorf("mise env: %w: %s", err, exitErr.Stderr)
	}

	if err != nil {
		return nil, fmt.Errorf("mise env: %w", err)
	}

	_, envPath, _ := utils.LookupEnv(env, "PATH")

	return DecodeActivation(raw, envPath)
}

// DecodeActivation turns `mise env --json` output raw, of a mise run with
// basePath as PATH, into the activation: PATH into the entries mise put
// before basePath, and every other variable as is.
func DecodeActivation(raw []byte, basePath string) (*envspec.ActivationSpec, error) {
	var vars map[string]string

	err := json.Unmarshal(raw, &vars)
	if err != nil {
		return nil, fmt.Errorf("decode mise env output: %w", err)
	}

	// Windows names the variable Path; environment names are
	// case-insensitive there.
	isPath := func(key string, _ string) bool {
		return strings.EqualFold(key, "PATH")
	}
	varsPath, _ := lo.FindKeyBy(vars, isPath)

	return &envspec.ActivationSpec{
		PathPrepend: lo.Without(filepath.SplitList(vars[varsPath]), filepath.SplitList(basePath)...),
		Env:         lo.OmitBy(vars, isPath),
	}, nil
}

// DataDirEnv returns the variables that keep what mise installs under
// dataDir, none when dataDir is empty: MISE_DATA_DIR, and the homes of the
// installers mise delegates to that otherwise install into the home.
// mise's rust installs toolchains with rustup into RUSTUP_HOME and
// CARGO_HOME, and `mise env` reports both with CARGO_HOME/bin on PATH.
//
// NOTICE: the other backends install into MISE_DATA_DIR (npm:, pipx:,
// cargo:, go: binaries) and only keep caches in the home. Recheck when
// adding a core tool that delegates to an installer of its own.
// Reference: https://mise.jdx.dev/lang/rust.html
func DataDirEnv(dataDir string) map[string]string {
	if dataDir == "" {
		return nil
	}

	return map[string]string{
		"MISE_DATA_DIR": dataDir,
		"CARGO_HOME":    joinChild(dataDir, "cargo"),
		"RUSTUP_HOME":   joinChild(dataDir, "rustup"),
	}
}

// joinChild appends elem to dir preserving dir's path style: POSIX slash
// paths (such as Linux container paths built on Windows) stay slash-separated,
// Windows backslash paths (such as Windows container paths built on Linux)
// stay backslash-separated, and other paths use filepath.Join.
func joinChild(dir, elem string) string {
	switch {
	case strings.HasPrefix(dir, "/"):
		return path.Join(dir, elem)
	case strings.Contains(dir, `\`):
		return strings.TrimRight(dir, `\`) + `\` + elem
	default:
		return filepath.Join(dir, elem)
	}
}

// toolArgs returns tool@version of every tool, in name order.
func toolArgs(tools map[string]string) []string {
	return lo.Map(slices.Sorted(maps.Keys(tools)), func(name string, _ int) string {
		return name + "@" + tools[name]
	})
}

// dir is where mise runs.
func (in Input) dir() string {
	return cmp.Or(in.ConfigDir, in.ScratchDir, os.TempDir())
}

// env returns the variables mise runs with: no prompts, the data
// directory, and a cache in the scratch directory.
func (in Input) env() map[string]string {
	env := map[string]string{
		"MISE_YES": "1",
	}
	maps.Copy(env, DataDirEnv(in.DataDir))

	if in.ScratchDir != "" {
		env["MISE_CACHE_DIR"] = filepath.Join(in.ScratchDir, "cache", "mise")
	}
	// mise reads no config file in a ceiling path or above it, and the
	// global config file from MISE_GLOBAL_CONFIG_FILE.
	// Reference: https://mise.jdx.dev/configuration.html#environment-variables
	// NOTICE: the global config file is one that never exists, because
	// mise 2026.12.3 fails on os.DevNull ("unknown config file type").
	if in.ConfigDir != "" {
		env["MISE_TRUSTED_CONFIG_PATHS"] = in.ConfigDir
		env["MISE_CEILING_PATHS"] = filepath.Dir(in.ConfigDir)
		env["MISE_GLOBAL_CONFIG_FILE"] = filepath.Join(in.ConfigDir, noGlobalConfigFile)
	}

	return env
}
