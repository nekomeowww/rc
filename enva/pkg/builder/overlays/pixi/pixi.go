// Package pixi builds pixi overlays: it installs the pixi
// environment of an overlay's pixi.toml into its mount path and turns the
// environment's `pixi shell-hook` output into its activation.
package pixi

import (
	"cmp"
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"

	"al.essio.dev/pkg/shellescape"
	"github.com/samber/lo"

	"github.com/nekomeowww/rc/enva/pkg/builder/overlays"
	"github.com/nekomeowww/rc/enva/pkg/builder/step"
	"github.com/nekomeowww/rc/enva/pkg/envspec"
)

// tool is the pixi binary in the tools directory, pinned by PIXI_VERSION
// in images/enva/Dockerfile.
const tool = "pixi"

// defaultEnvName is the pixi environment an overlay without envName
// installs.
const defaultEnvName = "default"

// buildOnlyEnv lists shell-hook variables that describe the build, not
// the environment: PATH is the build's PATH with the environment's bin
// prepended (the Workspace gets the prepend instead), PIXI_EXE names the
// pixi binary of the build, and the rest mark an interactive pixi shell.
//
// NOTICE: every other shell-hook variable reaches the Workspace. Recheck
// this list against `pixi shell-hook --json` output when bumping
// PIXI_VERSION in images/enva/Dockerfile.
var buildOnlyEnv = []string{
	"PATH",
	"PIXI_EXE",
	"PIXI_IN_SHELL",
	"PIXI_PROMPT",
}

// Builder builds pixi overlays.
type Builder struct{}

var _ overlays.Builder = Builder{}

// Kind returns envspec.OverlayKindPixi.
func (Builder) Kind() envspec.OverlayKind {
	return envspec.OverlayKindPixi
}

// Tools returns the pixi binary.
func (Builder) Tools() []string {
	return []string{
		tool,
	}
}

// Files returns the overlay's files. A lockfile with another name is also
// written as pixi.lock, where pixi looks for it.
func (Builder) Files(ov envspec.OverlayRef) map[string]string {
	lockPath := cmp.Or(ov.LockPath, envspec.PixiLockFile)

	lock, ok := ov.Files[lockPath]

	if !ok || lockPath == envspec.PixiLockFile {
		return ov.Files
	}

	return lo.Assign(ov.Files, map[string]string{
		envspec.PixiLockFile: lock,
	})
}

// InstallStep returns the step that installs the overlay's pixi
// environment into its mount path and writes the environment's
// `pixi shell-hook --json` output to the scratch directory for ReadActivation.
// With a lockfile, pixi installs exactly what it locks (--locked), or does
// not even check it against pixi.toml in the frozen lock mode (--frozen).
func (Builder) InstallStep(in overlays.Input) step.Step {
	ov := in.Overlay
	pixiBin := shellescape.Quote(filepath.Join(in.ToolsDir, tool))
	manifest := shellescape.Quote(path.Join(in.MountPath, envspec.PixiManifestFile))
	env := shellescape.Quote(cmp.Or(ov.EnvName, defaultEnvName))

	flag := ""
	if lock := lockFlag(in.Overlay, in.LockMode); lock != "" {
		flag = " " + lock
	}

	return step.Step{
		Name: "overlay-" + ov.Name,
		Script: fmt.Sprintf(
			"cd %s\n%s install%s -e %s --manifest-path %s\n%s shell-hook --json -e %s --manifest-path %s > %s",
			shellescape.Quote(in.MountPath),
			pixiBin,
			flag,
			env,
			manifest,
			pixiBin,
			env,
			manifest,
			shellescape.Quote(activationFile(in)),
		),
		// Keep pixi's caches out of the overlay and the environment layer.
		Env: map[string]string{
			"PIXI_HOME":         filepath.Join(in.ScratchDir, "pixi-home"),
			"PIXI_CACHE_DIR":    filepath.Join(in.ScratchDir, "cache", "pixi"),
			"RATTLER_CACHE_DIR": filepath.Join(in.ScratchDir, "cache", "rattler"),
		},
	}
}

// ReadActivation puts the environment's bin on PATH and sets the variables
// `pixi shell-hook` reported, except those in buildOnlyEnv.
func (Builder) ReadActivation(in overlays.Input) (*envspec.ActivationSpec, error) {
	raw, err := os.ReadFile(activationFile(in))
	if err != nil {
		return nil, fmt.Errorf("overlay %s: read pixi shell-hook output: %w", in.Overlay.Name, err)
	}

	hook, err := decodeShellHook(in.Overlay.Name, raw)
	if err != nil {
		return nil, err
	}

	// TODO: set ShellHookPath to the environment's activation scripts so
	// packages that ship them (conda activate.d) run in a Workspace shell;
	// do it when an overlay needs more than its variables.
	return &envspec.ActivationSpec{
		PathPrepend: []string{
			path.Join(in.MountPath, ".pixi", "envs", cmp.Or(in.Overlay.EnvName, defaultEnvName), "bin"),
		},
		Env: lo.OmitByKeys(hook, buildOnlyEnv),
	}, nil
}

// lockFlag returns how pixi install treats the overlay's lockfile: it
// installs exactly what it locks (--locked), or does not even check it
// against pixi.toml in the frozen lock mode (--frozen). Without a lockfile
// it returns "", and pixi solves.
func lockFlag(overlay envspec.OverlayRef, mode envspec.LockMode) string {
	_, locked := overlay.Files[cmp.Or(overlay.LockPath, envspec.PixiLockFile)]

	switch {
	case locked && mode == envspec.LockModeFrozen:
		return "--frozen"
	case locked:
		return "--locked"
	default:
		return ""
	}
}

// decodeShellHook returns the variables of `pixi shell-hook --json`
// output raw.
func decodeShellHook(overlayName string, raw []byte) (map[string]string, error) {
	var hook struct {
		EnvironmentVariables map[string]string `json:"environment_variables"` //nolint:tagliatelle // pixi shell-hook --json schema
	}

	err := json.Unmarshal(raw, &hook)
	if err != nil {
		return nil, fmt.Errorf("overlay %s: decode pixi shell-hook output: %w", overlayName, err)
	}

	return hook.EnvironmentVariables, nil
}

// activationFile is where InstallStep writes the shell-hook output.
func activationFile(in overlays.Input) string {
	return filepath.Join(in.ScratchDir, "activation-"+in.Overlay.Name+".json")
}
