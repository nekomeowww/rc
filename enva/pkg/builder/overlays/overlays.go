// Package overlays defines how an overlay is built from its inline files:
// a Builder per overlay kind, and a Registry the in-place builder looks
// them up in.
//
// A Builder knows its toolchain: the binaries it needs, the files it reads,
// the step that installs the overlay into its mount path, and how a
// Workspace activates the result. The in-place builder owns the rest:
// writing the files, running the step, capturing and pushing the layer.
// Builders of each kind live in subpackages, overlays/<tool>, which the
// in-place builder registers. They belong to the builder, not to the
// toolchain detectors under toolchains: they produce the builder's steps
// and run its tools, while detection only describes a repository.
package overlays

import (
	"context"
	"errors"
	"fmt"

	"github.com/nekomeowww/rc/enva/pkg/builder/step"
	"github.com/nekomeowww/rc/enva/pkg/envspec"
)

// CABundle is the CA bundle the tools directory holds next to the tools.
// The static pixi and proto binaries read only the system store or
// SSL_CERT_FILE, and base images such as ubuntu ship no CA certificates.
const CABundle = "ca-certificates.crt"

// Input is an overlay to build and where its build runs.
type Input struct {
	Overlay envspec.OverlayRef
	// MountPath is where the overlay is built and later mounted, an
	// absolute path in the build's root filesystem.
	MountPath string
	// Root is the build's root filesystem as the builder process sees it.
	// Steps run with Root as their root, so InstallStep uses MountPath
	// alone; ReadActivation reads the installed files under Root.
	Root string
	// ToolsDir holds the binaries Tools lists and CABundle.
	ToolsDir string
	// ScratchDir holds caches and files the build writes outside the
	// overlay and the environment layer.
	ScratchDir string
	// LockMode is how the overlay's lockfile resolves.
	LockMode envspec.LockMode
}

// Builder builds the overlays of one kind.
type Builder interface {
	// Kind returns the overlay kind the Builder builds.
	Kind() envspec.OverlayKind
	// Tools returns the names of the binaries in the tools directory the
	// build runs, in a fixed order.
	Tools() []string
	// Files returns the files to write into the mount path before the
	// build, by path relative to it.
	Files(ov envspec.OverlayRef) map[string]string
	// InstallStep returns the step that installs the overlay into its
	// mount path, where Files are written.
	InstallStep(in Input) step.Step
	// ReadActivation returns how a Workspace activates the overlay once
	// InstallStep has run.
	ReadActivation(in Input) (*envspec.ActivationSpec, error)
}

// ReplayInput is an overlay to replay on the current host and where its
// files live.
type ReplayInput struct {
	Overlay envspec.OverlayRef
	// Dir is the overlay's directory on the current host, in host path form.
	Dir string
	// ToolsDir holds the overlay's tool binary, or is empty to find it on PATH.
	ToolsDir string
	// LockMode is how the overlay's lockfile resolves.
	LockMode envspec.LockMode
}

// Replayer is a Builder that also installs its overlays on the current
// host for builder.Apply, on any OS: with the tool found on the host and
// with no shell.
type Replayer interface {
	// ReplaySteps returns the steps that install the overlay into in.Dir,
	// where Files are written. They set step.Step.Args.
	ReplaySteps(in ReplayInput) []step.Step
	// ReadReplayActivation returns how a shell activates the overlay once
	// ReplaySteps ran, with host paths. It may run the overlay's tool with
	// the environment env.
	ReadReplayActivation(ctx context.Context, in ReplayInput, env []string) (*envspec.ActivationSpec, error)
}

// Registry holds one Builder per overlay kind.
type Registry struct {
	builders map[envspec.OverlayKind]Builder
}

// NewRegistry returns a Registry holding builders. It fails for a nil
// Builder, a Builder of a kind that is mounted rather than built, and a
// second Builder of a kind.
func NewRegistry(builders ...Builder) (*Registry, error) {
	byKind := make(map[envspec.OverlayKind]Builder, len(builders))

	for _, b := range builders {
		if b == nil {
			return nil, errors.New("overlay builder is nil")
		}

		kind := b.Kind()
		if !kind.Built() {
			return nil, fmt.Errorf("overlay kind %q is not built from files", kind)
		}

		if _, ok := byKind[kind]; ok {
			return nil, fmt.Errorf("overlay builder for kind %q is already registered", kind)
		}

		byKind[kind] = b
	}

	return &Registry{
		builders: byKind,
	}, nil
}

// Lookup returns the Builder of kind.
func (r *Registry) Lookup(kind envspec.OverlayKind) (Builder, bool) {
	b, ok := r.builders[kind]

	return b, ok
}
