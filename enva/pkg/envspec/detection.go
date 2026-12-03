package envspec

import (
	"github.com/nekomeowww/rc/enva/pkg/detect"
)

// NewFromDetection builds a valid EnvSpec v1 from toolchain detection
// results, such as those of toolchains.Detect, one group at a time:
//
//   - each overlay result becomes a default overlay of the kind it names,
//     built from the files it carries;
//   - the first tool manager result sets userSpace.toolManager;
//   - the first tool result of each name sets userSpace.tools, so the
//     detector registered first wins when several report a tool.
//
// The EnvSpec targets linux/amd64 on the DefaultBasePreset with
// DefaultWorkdir unless WithPlatform, WithBase, or WithWorkdir set others.
func NewFromDetection(results detect.Results, opts ...Option) (*EnvSpec, error) {
	o := newOptions(opts...)
	spec := &EnvSpec{
		SchemaVersion: SchemaVersionV1,
		Platform:      o.platform,
		Base:          o.base,
		Runtime: RuntimeSpec{
			Workdir: o.workdir,
		},
	}

	for _, r := range results.FilterByGroup(detect.GroupOverlay) {
		spec.Overlays = append(spec.Overlays, OverlayRef{
			Name:     r.Name,
			Kind:     OverlayKind(r.Name),
			LockPath: r.LockFile,
			Default:  true,
			Files:    r.Files,
		})
	}

	var toolManager ToolManager
	if managers := results.FilterByGroup(detect.GroupToolManager); len(managers) > 0 {
		toolManager = ToolManager(managers[0].Name)
	}

	tools := make(map[string]string)
	for _, r := range results.FilterByGroup(detect.GroupTool) {
		if _, ok := tools[r.Name]; !ok {
			tools[r.Name] = r.Version
		}
	}

	if len(tools) > 0 || toolManager != "" {
		spec.UserSpace = &UserSpec{
			ToolManager: toolManager,
			Tools:       tools,
		}
	}

	if err := spec.Validate(); err != nil {
		return nil, err
	}

	return spec, nil
}
