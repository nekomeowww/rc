package builder

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/nekomeowww/rc/enva/pkg/builder/overlays"
	"github.com/nekomeowww/rc/enva/pkg/builder/overlays/pixi"
	"github.com/nekomeowww/rc/enva/pkg/builder/overlays/proto"
	"github.com/nekomeowww/rc/enva/pkg/envspec"
	"github.com/nekomeowww/rc/enva/pkg/report"
)

// Activation is how a shell activates an environment Apply replayed. It
// is derived from what Apply installed, never written in the EnvSpec.
type Activation = report.Activation

// ReadActivationOption configures ReadActivation.
type ReadActivationOption func(*readActivationConfig)

type readActivationConfig struct {
	root     string
	toolsDir string
	env      []string
}

// WithActivationRoot sets the root directory under which overlays are
// installed (default "/").
func WithActivationRoot(root string) ReadActivationOption {
	return func(cfg *readActivationConfig) {
		cfg.root = root
	}
}

// WithActivationToolsDir sets the directory probed for overlay tool binaries
// before falling back to PATH (default DefaultToolsDir).
func WithActivationToolsDir(dir string) ReadActivationOption {
	return func(cfg *readActivationConfig) {
		cfg.toolsDir = dir
	}
}

// WithActivationEnv sets the environment variables passed when invoking
// overlay tools (default os.Environ()).
func WithActivationEnv(env []string) ReadActivationOption {
	return func(cfg *readActivationConfig) {
		cfg.env = env
	}
}

// ReadActivation returns the activation of the overlays of spec that are
// already installed under the configured root at their mount paths. It asks
// each overlay's tool, as Apply does after installing, without installing
// anything. Overlays whose activation cannot be read are skipped and reported
// in warnings.
//
// NOTICE: `pixi shell-hook` installs the environment first when pixi.lock is
// out of date with pixi.toml. A Draft where the last pixi command succeeded
// is up to date.
func ReadActivation(
	ctx context.Context,
	spec *envspec.EnvSpec,
	opts ...ReadActivationOption,
) (Activation, []string) {
	var activation Activation
	if spec == nil || len(spec.Overlays) == 0 {
		return activation, nil
	}
	cfg := readActivationConfig{
		root:     "/",
		toolsDir: DefaultToolsDir,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	env := cfg.env
	if env == nil {
		env = os.Environ()
	}

	reg, err := defaultOverlayRegistry()
	if err != nil {
		return activation, []string{err.Error()}
	}

	var warnings []string
	for _, ov := range spec.Overlays {
		// TODO: derive the activation of overlays that mount an image once
		// an editor Pod mounts them.
		if !ov.Kind.Built() {
			continue
		}
		ob, ok := reg.Lookup(ov.Kind)
		replayer, replays := ob.(overlays.Replayer)
		if !ok || !replays {
			warnings = append(warnings, fmt.Sprintf("overlay %s: the activation of kind %s cannot be derived", ov.Name, ov.Kind))
			continue
		}
		dir := filepath.Join(cmp.Or(cfg.root, "/"), filepath.FromSlash(ov.MountPathOrDefault()))
		if _, err := os.Stat(dir); err != nil {
			warnings = append(warnings, fmt.Sprintf(
				"overlay %s: %s is not installed here, so its activation is left out",
				ov.Name,
				dir,
			))
			continue
		}
		overlayActivation, err := replayer.ReadReplayActivation(ctx, overlays.ReplayInput{
			Overlay:  ov,
			Dir:      dir,
			ToolsDir: resolveOverlayToolsDir(cfg.toolsDir, ob),
		}, env)
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("%v; its activation is left out", err))
			continue
		}
		addActivation(&activation, overlayActivation)
	}

	return activation, warnings
}

// defaultOverlayRegistry returns the Registry of every overlay kind built
// from inline files.
func defaultOverlayRegistry() (*overlays.Registry, error) {
	return overlays.NewRegistry(
		pixi.Builder{},
		proto.Builder{},
	)
}

// resolveOverlayToolsDir returns toolsDir when it holds ob's primary binary,
// or "" so exec resolves the tool on PATH.
//
// NOTICE: exec resolves a bare tool name against the PATH of this process,
// not of a custom StepEnv.
func resolveOverlayToolsDir(toolsDir string, ob overlays.Builder) string {
	tools := ob.Tools()
	if toolsDir == "" || len(tools) == 0 {
		return ""
	}
	if _, err := exec.LookPath(filepath.Join(toolsDir, tools[0])); err == nil {
		return toolsDir
	}

	return ""
}

// addActivation appends the activation of one overlay to a.
func addActivation(a *Activation, spec *envspec.ActivationSpec) {
	if spec == nil {
		return
	}
	a.PathPrepend = append(a.PathPrepend, spec.PathPrepend...)
	addActivationEnv(a, spec.Env)
	if spec.ShellHookPath != "" {
		a.ShellHooks = append(a.ShellHooks, spec.ShellHookPath)
	}
}

// addActivationEnv sets the variables of env in a, replacing earlier values.
func addActivationEnv(a *Activation, env map[string]string) {
	if len(env) == 0 {
		return
	}
	if a.Env == nil {
		a.Env = make(map[string]string)
	}
	maps.Copy(a.Env, env)
}
