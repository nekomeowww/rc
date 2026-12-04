package builder

import (
	"fmt"

	"github.com/nekomeowww/rc/enva/pkg/envspec"
)

// FindUnsupportedFields returns the paths of the fields of spec that the
// schema accepts but Apply cannot honor, in schema order, so a caller
// rejects spec instead of ignoring them. Apply fails on them as well.
//
// userSpace.tools and userSpace.toolManager are not checked here: the tool
// manager slice decides which managers it supports.
func FindUnsupportedFields(spec *envspec.EnvSpec) []string {
	var fields []string
	// TODO: honor platform.libc and platform.cudaDriverMin once a Workspace
	// checks its node against them; until then they would promise a match
	// nothing enforces.
	if spec.Platform.Libc != "" {
		fields = append(fields, "platform.libc")
	}
	if spec.Platform.CUDADriverMin != "" {
		fields = append(fields, "platform.cudaDriverMin")
	}
	for index, overlay := range spec.Overlays {
		// TODO: honor overlays[].default once activation selects a default
		// overlay inside an environment; today a Workspace names its default
		// environment instead.
		if overlay.Default {
			fields = append(fields, fmt.Sprintf("overlays[%d].default", index))
		}
		// TODO: accept oci and weights overlays once Workspaces mount image
		// overlays, and nix overlays once Apply has a nix overlay builder.
		switch overlay.Kind {
		case envspec.OverlayKindOCI, envspec.OverlayKindWeights, envspec.OverlayKindNix:
			fields = append(fields, fmt.Sprintf("overlays[%d].kind", index))
		}
	}
	if spec.UserSpace != nil {
		// TODO: honor userSpace.dotfiles once Apply clones a dotfiles
		// repository, and userSpace.maintenance once Workspaces run
		// maintenance steps on a schedule.
		if spec.UserSpace.Dotfiles != nil {
			fields = append(fields, "userSpace.dotfiles")
		}
		if len(spec.UserSpace.Maintenance) > 0 {
			fields = append(fields, "userSpace.maintenance")
		}
	}

	return fields
}
