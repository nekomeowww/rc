package envspec

import (
	"crypto/sha256"
	"fmt"
	"maps"
	"strings"

	"github.com/nekomeowww/rc/enva/pkg/detect"
)

// NewFromDetection builds a valid EnvSpec v1 from toolchain detection
// results, such as those of toolchains.Detect, one group at a time:
//
//   - each overlay result becomes a default overlay of the kind it names,
//     built from the files it carries. An overlay of a non-default
//     environment is named "<kind>-<environment>";
//   - the first tool manager result sets userSpace.toolManager;
//   - the first tool result of each tool sets userSpace.tools, so the
//     detector registered first wins when several report a tool. A tool
//     named with a backend, such as "npm:pnpm", is the same tool as "pnpm".
//     Results that are ignored or resolved at build carry no version to use
//     and are skipped.
//
// An overlay whose files exceed MaxOverlayFilesBytes only because of its
// lockfile keeps its manifest and loses the lockfile. NewFromDetection then
// returns the valid EnvSpec together with an *OmittedLockFilesError naming
// each lockfile, its size, and its digest, so the caller can warn and still
// use the EnvSpec. Any other error comes with a nil EnvSpec.
//
// TODO: a tool only resolved at build, such as a mise tool pinned with a
// template and found by no other detector, is left out of userSpace.tools.
// The project planning slice of the shared environment design hands such
// tools to mise.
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

	var omitted []OmittedLockFile
	for _, r := range results.FilterByGroup(detect.GroupOverlay) {
		overlay := OverlayRef{
			Name:     r.Name,
			Kind:     OverlayKind(r.Name),
			LockPath: r.LockFile,
			EnvName:  r.EnvName,
			Default:  true,
			Files:    r.Files,
		}
		if r.EnvName != "" {
			overlay.Name = r.Name + "-" + r.EnvName
		}
		if overlay.filesBytes() > MaxOverlayFilesBytes && overlay.LockPath != "" {
			lock := overlay.Files[overlay.LockPath]
			omitted = append(omitted, OmittedLockFile{
				Overlay: overlay.Name,
				Path:    overlay.LockPath,
				Size:    len(lock),
				Digest:  fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(lock))),
			})
			overlay.Files = maps.Clone(overlay.Files)
			delete(overlay.Files, overlay.LockPath)
			overlay.LockPath = ""
		}
		spec.Overlays = append(spec.Overlays, overlay)
	}

	var toolManager ToolManager
	if managers := results.FilterByGroup(detect.GroupToolManager); len(managers) > 0 {
		toolManager = ToolManager(managers[0].Name)
	}

	tools := make(map[string]string)
	seen := make(map[string]bool)
	for _, r := range results.FilterByGroup(detect.GroupTool) {
		if r.Ignored != "" || r.ResolvedAtBuild {
			continue
		}
		// A backend-qualified name, such as mise's "npm:pnpm", installs the
		// same tool as the plain name.
		_, key, ok := strings.Cut(r.Name, ":")
		if !ok {
			key = r.Name
		}
		if !seen[key] {
			seen[key] = true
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
	if len(omitted) > 0 {
		return spec, &OmittedLockFilesError{
			LockFiles: omitted,
		}
	}

	return spec, nil
}
