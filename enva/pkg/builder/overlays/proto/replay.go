package proto

import (
	"context"
	"fmt"
	"path/filepath"

	"github.com/nekomeowww/rc/enva/pkg/builder/overlays"
	"github.com/nekomeowww/rc/enva/pkg/builder/step"
	"github.com/nekomeowww/rc/enva/pkg/envspec"
)

var _ overlays.Replayer = Builder{}

// ReplaySteps returns the step that runs `proto install` in the overlay's
// directory on the host, with the directory as PROTO_HOME.
//
// NOTICE: unlike InstallStep it does not copy proto-shim into the
// overlay's bin, so proto creates no shims there; ReadReplayActivation
// puts every tool's own bin on PATH instead, which needs no shims.
func (Builder) ReplaySteps(in overlays.ReplayInput) []step.Step {
	return []step.Step{
		{
			Name: "overlay-" + in.Overlay.Name,
			Args: []string{
				filepath.Join(in.ToolsDir, tool),
				"install",
			},
			Dir: in.Dir,
			Env: map[string]string{
				homeEnv: in.Dir,
			},
		},
	}
}

// ReadReplayActivation puts the overlay's bin and every installed tool's
// own bin on PATH and sets PROTO_HOME, as ReadActivation does, with host
// paths.
func (Builder) ReadReplayActivation(
	_ context.Context,
	in overlays.ReplayInput,
	_ []string,
) (*envspec.ActivationSpec, error) {
	toolBins, err := filepath.Glob(filepath.Join(in.Dir, "tools", "*", "*", "bin"))
	if err != nil {
		return nil, fmt.Errorf("overlay %s: list tool directories: %w", in.Overlay.Name, err)
	}

	return &envspec.ActivationSpec{
		PathPrepend: append([]string{
			filepath.Join(in.Dir, "bin"),
		}, toolBins...),
		Env: map[string]string{
			homeEnv: in.Dir,
		},
	}, nil
}
