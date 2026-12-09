package builder

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/samber/lo"

	"github.com/nekomeowww/rc/enva/pkg/builder/overlays"
	"github.com/nekomeowww/rc/enva/pkg/builder/overlays/mise"
	"github.com/nekomeowww/rc/enva/pkg/builder/overlays/pixi"
	"github.com/nekomeowww/rc/enva/pkg/builder/overlays/proto"
	"github.com/nekomeowww/rc/enva/pkg/builder/toolmanagers/misecli"
	"github.com/nekomeowww/rc/enva/pkg/envspec"
	"github.com/nekomeowww/rc/enva/pkg/report"
	"github.com/nekomeowww/rc/enva/pkg/utils"
)

// ToolDataDirName is the subdirectory under a Prefix environment's root where
// userSpace tools are installed.
const ToolDataDirName = ".tools"

// ToolDataDirEnv returns the environment variables that keep userSpace tools
// installed under dir, or nil when dir is empty.
func ToolDataDirEnv(dir string) map[string]string {
	return misecli.DataDirEnv(dir)
}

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

// ReadActivation returns the activation of the userSpace tools and overlays
// of spec that are already installed under the configured root at their mount
// paths. It asks each tool, as Apply does after installing, without installing
// anything. Tools or overlays whose activation cannot be read are skipped and
// reported in warnings.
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
	if spec == nil {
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

	var warnings []string
	// The tools come first, as Apply installs them before the overlays.
	toolActivation, err := ReadToolsActivation(ctx, spec, cfg.toolsDir, env)
	if err != nil {
		warnings = append(warnings, fmt.Sprintf("userSpace.tools: %v; their activation is left out", err))
	} else {
		addActivation(&activation, toolActivation)
	}

	if len(spec.Overlays) == 0 {
		return activation, warnings
	}

	reg, err := defaultOverlayRegistry()
	if err != nil {
		return activation, append(warnings, err.Error())
	}

	for _, overlay := range spec.Overlays {
		// TODO: derive the activation of overlays that mount an image once
		// an editor Pod mounts them.
		if !overlay.Kind.Built() {
			continue
		}

		overlayBuilder, ok := reg.Lookup(overlay.Kind)

		replayer, replays := overlayBuilder.(overlays.Replayer)

		if !ok || !replays {
			warnings = append(warnings, fmt.Sprintf("overlay %s: the activation of kind %s cannot be derived", overlay.Name, overlay.Kind))
			continue
		}

		dir := filepath.Join(cmp.Or(cfg.root, "/"), filepath.FromSlash(overlay.MountPathOrDefault()))

		_, err := os.Stat(dir)
		if err != nil {
			warnings = append(warnings, fmt.Sprintf(
				"overlay %s: %s is not installed here, so its activation is left out",
				overlay.Name,
				dir,
			))

			continue
		}

		overlayActivation, err := replayer.ReadReplayActivation(ctx, overlays.ReplayInput{
			Overlay:  overlay,
			Dir:      dir,
			ToolsDir: resolveOverlayToolsDir(cfg.toolsDir, overlayBuilder),
		}, env)
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("%v; its activation is left out", err))
			continue
		}

		addActivation(&activation, overlayActivation)
	}

	return activation, warnings
}

// ReadToolsActivation returns the activation of the userSpace tools of spec
// without installing anything, using the tool binary in toolsDir or on PATH.
// It returns (nil, nil) when spec has no userSpace tools.
func ReadToolsActivation(
	ctx context.Context,
	spec *envspec.EnvSpec,
	toolsDir string,
	env []string,
) (*envspec.ActivationSpec, error) {
	if spec == nil || spec.UserSpace == nil || len(spec.UserSpace.Tools) == 0 {
		return nil, nil
	}

	if !toolManagerSupported(spec.UserSpace.ToolManager) {
		return nil, fmt.Errorf("the activation of tool manager %s cannot be derived", spec.UserSpace.ToolManager)
	}

	binary, err := lookUpTool(toolsDir, misecli.Tool)
	if err != nil {
		return nil, err
	}

	if env == nil {
		env = os.Environ()
	}

	return misecli.ReadActivation(ctx, misecli.Input{
		Tools:  spec.UserSpace.Tools,
		Binary: binary,
	}, env)
}

// defaultOverlayRegistry returns the Registry of every overlay kind built
// from inline files.
func defaultOverlayRegistry() (*overlays.Registry, error) {
	return overlays.NewRegistry(
		pixi.Builder{},
		proto.Builder{},
		mise.Builder{},
	)
}

// FindToolsDir returns toolsDir when it holds tool, or "" so callers fall
// back to PATH.
//
// NOTICE: exec resolves a bare tool name against the PATH of this process,
// not of a custom StepEnv.
func FindToolsDir(toolsDir, tool string) string {
	if toolsDir == "" || tool == "" {
		return ""
	}

	_, err := exec.LookPath(filepath.Join(toolsDir, tool))
	if err == nil {
		return toolsDir
	}

	return ""
}

// lookUpTool returns the path to tool in toolsDir when present, else on PATH.
func lookUpTool(toolsDir, tool string) (string, error) {
	if dir := FindToolsDir(toolsDir, tool); dir != "" {
		return filepath.Join(dir, tool), nil
	}

	found, err := exec.LookPath(tool)
	if err != nil {
		return "", fmt.Errorf("%s is not in %s or on PATH", tool, cmp.Or(toolsDir, "a tools directory"))
	}

	return found, nil
}

// resolveOverlayToolsDir returns toolsDir when it holds ob's primary binary,
// or "" so exec resolves the tool on PATH.
func resolveOverlayToolsDir(toolsDir string, ob overlays.Builder) string {
	tools := ob.Tools()
	if len(tools) == 0 {
		return ""
	}

	return FindToolsDir(toolsDir, tools[0])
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

// activate returns environ, KEY=VALUE entries, with spec applied: its
// directories put before PATH and its variables set. environ is not
// modified.
func activate(environ []string, spec *envspec.ActivationSpec) []string {
	if spec == nil {
		return environ
	}

	key, value, _ := utils.LookupEnv(environ, "PATH")
	pathList := slices.Concat(spec.PathPrepend, filepath.SplitList(value))

	return utils.MergeEnv(environ, lo.Assign(spec.Env, map[string]string{
		lo.CoalesceOrEmpty(key, "PATH"): strings.Join(lo.Compact(pathList), string(filepath.ListSeparator)),
	}))
}
