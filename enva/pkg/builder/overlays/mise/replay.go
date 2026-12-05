package mise

import (
	"context"
	"fmt"
	"path/filepath"

	"github.com/nekomeowww/rc/enva/pkg/builder/overlays"
	"github.com/nekomeowww/rc/enva/pkg/builder/step"
	"github.com/nekomeowww/rc/enva/pkg/builder/toolmanagers/misecli"
	"github.com/nekomeowww/rc/enva/pkg/envspec"
)

var _ overlays.Replayer = Builder{}

// ReplaySteps returns the step that runs `mise install` of the overlay's
// config files in its directory on the host, into the directory.
func (Builder) ReplaySteps(in overlays.ReplayInput) []step.Step {
	s := misecli.InstallStep(miseReplayInput(in))
	s.Name = "overlay-" + in.Overlay.Name

	return []step.Step{
		s,
	}
}

// ReadReplayActivation runs `mise env --json` of the overlay's config
// files with env and turns it into the activation, as ReadActivation
// does, with host paths.
func (Builder) ReadReplayActivation(
	ctx context.Context,
	in overlays.ReplayInput,
	env []string,
) (*envspec.ActivationSpec, error) {
	activation, err := misecli.ReadActivation(ctx, miseReplayInput(in), env)
	if err != nil {
		return nil, fmt.Errorf("overlay %s: %w", in.Overlay.Name, err)
	}

	return activation, nil
}

func miseReplayInput(in overlays.ReplayInput) misecli.Input {
	return misecli.Input{
		Binary:    filepath.Join(in.ToolsDir, misecli.Tool),
		ConfigDir: in.Dir,
		DataDir:   in.Dir,
	}
}
