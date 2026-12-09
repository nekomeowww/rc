// Package install installs the units of a plan into the paths it is given:
// a toolchain into a mise data directory, a pixi environment into a
// detached environments directory, a uv project's virtual environment, or
// a pnpm store. The caller picks the paths, so the same install can run in
// a builder that publishes the result and in a Workspace that installs
// locally. Each install writes how to activate its result into the result
// as activation.json; see package activation.
package install

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/nekomeowww/rc/enva/pkg/activation"
	"github.com/nekomeowww/rc/enva/pkg/fspath"
	"github.com/nekomeowww/rc/enva/pkg/plan"
)

// Target is where a unit installs and what it installs with. Every path is
// absolute and is where Workspaces see it too, since what the tools
// install records it.
type Target struct {
	// Checkout is the repository checkout the plan was computed from. A
	// project unit, or a tool unit scoped to its project, installs against
	// the project under it; a pnpm install writes the project's
	// node_modules links there. Other tool units ignore it.
	Checkout string
	// Dir is the artifact directory the unit installs into. Install writes
	// activation.json at its root.
	Dir string
	// CacheDir is where the tool keeps its downloads. It must be on the
	// filesystem of Dir, so installs hard-link from it rather than copy.
	CacheDir string
	// Env is the environment the tool runs with, as "key=value" entries,
	// such as the process environment with the activations of the unit's
	// required tool units applied. Its PATH finds the tool. Install sets
	// the variables that point the tool at Dir and CacheDir on top.
	Env []string
}

// Option configures an Installer.
type Option func(*options)

type options struct {
	output io.Writer
}

// WithOutput sets where the tools' output goes. Without it the output is
// discarded, except the end of the error output of a tool that fails,
// which its error holds.
func WithOutput(w io.Writer) Option {
	return func(o *options) {
		o.output = w
	}
}

// Installer installs units.
type Installer struct {
	output io.Writer
}

// New returns an Installer.
func New(opts ...Option) *Installer {
	o := options{
		output: io.Discard,
	}
	for _, opt := range opts {
		opt(&o)
	}

	return &Installer{
		output: o.output,
	}
}

// Install installs u into t.Dir and writes the activation of the result
// to t.Dir as activation.json, which it also returns. Installing into a
// Dir that already holds the unit is cheap: every tool checks what is
// installed first.
func (i *Installer) Install(ctx context.Context, u plan.Unit, t Target) (*activation.Activation, error) {
	if err := u.Validate(); err != nil {
		return nil, err
	}

	paths := map[string]string{
		"directory": t.Dir,
		"cache":     t.CacheDir,
	}
	if u.Kind != plan.UnitKindTool || u.ProjectScoped {
		paths["checkout"] = t.Checkout
	}

	for name, dir := range paths {
		if !filepath.IsAbs(dir) {
			return nil, fmt.Errorf("unit %s: %s path %q is not absolute", u.ID(), name, dir)
		}
	}

	if err := errors.Join(os.MkdirAll(t.Dir, 0o755), os.MkdirAll(t.CacheDir, 0o755)); err != nil {
		return nil, fmt.Errorf("unit %s: %w", u.ID(), err)
	}

	var (
		a   *activation.Activation
		err error
	)

	switch u.Kind {
	case plan.UnitKindTool:
		a, err = i.installTool(ctx, u, t)
	case plan.UnitKindPixi:
		a, err = i.installPixi(ctx, u, t)
	case plan.UnitKindUV:
		a, err = i.installUV(ctx, u, t)
	case plan.UnitKindPNPM:
		a, err = i.installPNPM(ctx, u, t)
	}

	if err != nil {
		return nil, fmt.Errorf("unit %s: %w", u.ID(), err)
	}

	if err := a.Write(t.Dir); err != nil {
		return nil, fmt.Errorf("unit %s: %w", u.ID(), err)
	}

	return a, nil
}

// projectDir returns the directory of u's project in t's checkout.
func projectDir(u plan.Unit, t Target) (string, error) {
	if u.Dir == "" {
		return t.Checkout, nil
	}

	rel, err := fspath.NewRel(u.Dir)
	if err != nil {
		return "", fmt.Errorf("project dir %q: %w", u.Dir, err)
	}

	return rel.Localize(t.Checkout)
}
