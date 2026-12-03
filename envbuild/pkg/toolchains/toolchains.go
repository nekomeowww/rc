// Package toolchains registers every toolchain detector and turns what they
// find in a repository into an EnvSpec.
//
// Each toolchain lives in its own subpackage with its detector and the file
// names it owns. To support a new toolchain, add a subpackage whose Detector
// implements detect.Detector and list it in Detectors.
package toolchains

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/nekomeowww/rc/envbuild/pkg/detect"
	"github.com/nekomeowww/rc/envbuild/pkg/envspec"
	"github.com/nekomeowww/rc/envbuild/pkg/toolchains/golang"
	"github.com/nekomeowww/rc/envbuild/pkg/toolchains/mise"
	"github.com/nekomeowww/rc/envbuild/pkg/toolchains/node"
	"github.com/nekomeowww/rc/envbuild/pkg/toolchains/pixi"
	"github.com/nekomeowww/rc/envbuild/pkg/toolchains/proto"
	"github.com/nekomeowww/rc/envbuild/pkg/toolchains/python"
)

// Detectors returns every toolchain detector in precedence order. When two
// detectors report the same tool, the earlier one wins, so tool managers
// that pin exact versions (mise) come before language manifests.
//
// NOTICE: Railpack (github.com/railwayapp/railpack) was evaluated as the
// language detector and not used. Its build planner resolves versions by
// downloading the mise binary and querying release indexes over the network,
// and it plans for one language provider per repository, so a repository
// with both go.mod and package.json would lose node. Revisit if Railpack
// exposes offline, per-provider version detection.
// Reference: NewGenerateContext and resolver.NewResolver in
// https://github.com/railwayapp/railpack/blob/v0.45.0/core/generate/context.go
func Detectors() []detect.Detector {
	return []detect.Detector{
		pixi.Detector{},
		proto.Detector{},
		mise.Detector{},
		node.Detector{},
		golang.Detector{},
		python.Detector{},
	}
}

// NewRegistry returns a Registry holding Detectors.
func NewRegistry() *detect.Registry {
	reg, err := detect.NewRegistry(Detectors()...)
	if err != nil {
		// Detectors holds fixed, uniquely named detectors.
		panic(err)
	}

	return reg
}

// DetectRepository runs every toolchain detector over the repository at dir
// and returns the EnvSpec they describe. When some detectors fail, it still
// returns the EnvSpec built from the others, together with their joined
// errors.
func DetectRepository(ctx context.Context, dir string) (*envspec.EnvSpec, error) {
	info, err := os.Stat(dir)
	if err != nil {
		return nil, fmt.Errorf("stat repository directory %q: %w", dir, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("path %q is not a directory", dir)
	}

	results, detectErr := NewRegistry().Run(ctx, os.DirFS(dir))
	spec, err := EnvSpec(results)
	if err != nil {
		return nil, errors.Join(detectErr, err)
	}

	return spec, detectErr
}

// EnvSpec builds a valid EnvSpec v1 on the default base preset from
// detection results, one group at a time:
//
//   - each overlay result becomes a default overlay of its kind;
//   - the first tool manager result sets userSpace.toolManager;
//   - the first tool result of each name sets userSpace.tools.
func EnvSpec(results detect.Results) (*envspec.EnvSpec, error) {
	spec := &envspec.EnvSpec{
		SchemaVersion: envspec.SchemaVersionV1,
		Platform: envspec.PlatformSpec{
			OS:   envspec.OSLinux,
			Arch: envspec.ArchAMD64,
		},
		Base: envspec.BaseSpec{
			Preset: envspec.DefaultBasePreset,
		},
		Runtime: envspec.RuntimeSpec{
			Workdir: envspec.DefaultWorkdir,
		},
	}

	for _, r := range results.Group(detect.GroupOverlay) {
		spec.Overlays = append(spec.Overlays, envspec.OverlayRef{
			Name:     r.Name,
			Kind:     envspec.OverlayKind(r.Name),
			LockPath: r.LockFile,
			Default:  true,
			Files:    r.Files,
		})
	}

	var toolManager envspec.ToolManager
	if managers := results.Group(detect.GroupToolManager); len(managers) > 0 {
		toolManager = envspec.ToolManager(managers[0].Name)
	}

	tools := make(map[string]string)
	for _, r := range results.Group(detect.GroupTool) {
		if _, ok := tools[r.Name]; !ok {
			tools[r.Name] = r.Version
		}
	}

	if len(tools) > 0 || toolManager != "" {
		spec.UserSpace = &envspec.UserSpec{
			ToolManager: toolManager,
			Tools:       tools,
		}
	}

	if err := spec.Validate(); err != nil {
		return nil, err
	}

	return spec, nil
}
