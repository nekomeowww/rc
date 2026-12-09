// Package proto builds proto overlays: it installs the tools an
// overlay's .prototools lists into its mount path, which becomes the
// overlay's PROTO_HOME.
package proto

import (
	"fmt"
	"path"
	"path/filepath"

	"al.essio.dev/pkg/shellescape"

	"github.com/nekomeowww/rc/enva/pkg/builder/overlays"
	"github.com/nekomeowww/rc/enva/pkg/builder/step"
	"github.com/nekomeowww/rc/enva/pkg/envspec"
)

const (
	// tool is the proto binary in the tools directory, pinned by
	// PROTO_VERSION in images/enva/Dockerfile.
	tool = "proto"
	// shimTool is the proto-shim binary shipped with proto.
	shimTool = "proto-shim"
	// homeEnv is the variable naming the directory proto installs into.
	homeEnv = "PROTO_HOME"
)

// Builder builds proto overlays.
type Builder struct{}

var _ overlays.Builder = Builder{}

// Kind returns envspec.OverlayKindProto.
func (Builder) Kind() envspec.OverlayKind {
	return envspec.OverlayKindProto
}

// Tools returns the proto and proto-shim binaries.
func (Builder) Tools() []string {
	return []string{
		tool,
		shimTool,
	}
}

// Files returns the overlay's files.
func (Builder) Files(ov envspec.OverlayRef) map[string]string {
	return ov.Files
}

// InstallStep returns the step that runs `proto install` with the mount
// path as PROTO_HOME.
func (Builder) InstallStep(in overlays.Input) step.Step {
	// NOTICE: proto creates tool shims only when proto-shim is in
	// $PROTO_HOME/bin (proto 0.64.1: "Unable to create shims as the
	// proto-shim binary cannot be found").
	// Remove when: a proto release creates shims without it there;
	// recheck when bumping PROTO_VERSION in images/enva/Dockerfile.
	return step.Step{
		Name: "overlay-" + in.Overlay.Name,
		Script: fmt.Sprintf(
			"cd %s\nmkdir -p bin && cp %s bin/%s\n%s install",
			shellescape.Quote(in.MountPath),
			shellescape.Quote(filepath.Join(in.ToolsDir, shimTool)),
			shimTool,
			shellescape.Quote(filepath.Join(in.ToolsDir, tool)),
		),
		Env: map[string]string{
			homeEnv: in.MountPath,
		},
	}
}

// ReadActivation puts the overlay's bin and every installed tool's own bin on
// PATH and sets PROTO_HOME.
func (Builder) ReadActivation(in overlays.Input) (*envspec.ActivationSpec, error) {
	// bin links each tool's primary binary only; companions such as npm
	// live in the tool's own bin, which proto otherwise reaches through
	// shims that need the proto binary at runtime.
	// WORKAROUND: put every tools/<tool>/<version>/bin on PATH.
	// Root cause: the Workspace has no proto binary for the shims.
	// Reference: the $PROTO_HOME/tools layout of the proto that
	// images/enva/Dockerfile pins (PROTO_VERSION).
	// Remove when: the overlay ships a proto that its shims can run.
	toolBins, err := filepath.Glob(filepath.Join(in.Root, filepath.FromSlash(in.MountPath), "tools", "*", "*", "bin"))
	if err != nil {
		return nil, fmt.Errorf("overlay %s: list tool directories: %w", in.Overlay.Name, err)
	}

	pathPrepend := []string{
		path.Join(in.MountPath, "bin"),
	}

	for _, dir := range toolBins {
		rel, err := filepath.Rel(in.Root, dir)
		if err != nil {
			return nil, fmt.Errorf("rel: %w", err)
		}

		pathPrepend = append(pathPrepend, "/"+filepath.ToSlash(rel))
	}

	return &envspec.ActivationSpec{
		PathPrepend: pathPrepend,
		Env: map[string]string{
			homeEnv: in.MountPath,
		},
	}, nil
}
