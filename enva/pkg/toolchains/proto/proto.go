// Package proto detects proto toolchains (https://moonrepo.dev/proto) and
// names the file a proto overlay is built from.
package proto

import (
	"context"
	"fmt"
	"io/fs"
	"maps"
	"slices"

	"github.com/BurntSushi/toml"

	"github.com/nekomeowww/rc/enva/pkg/detect"
)

const (
	// Name is the toolchain name, also the overlay kind and the name of the
	// detected overlay.
	Name = "proto"
	// ToolsFile is the tool list a proto overlay is built from.
	ToolsFile = ".prototools"
)

// Detector reports a proto overlay holding .prototools when the file pins
// at least one tool. A .prototools with only tables, such as [plugins] or
// [settings], gives proto nothing to install, so it is not reported.
// Reference: https://moonrepo.dev/docs/proto/config#pinning-versions
type Detector struct{}

// Name returns the detector name.
func (Detector) Name() string {
	return Name
}

// Detect reads .prototools from the repository root.
func (Detector) Detect(_ context.Context, fsys fs.FS) ([]detect.Result, error) {
	tools, ok, err := detect.ReadFile(fsys, ToolsFile)
	if err != nil || !ok {
		return nil, err
	}

	var cfg map[string]any
	if _, err := toml.Decode(string(tools), &cfg); err != nil {
		return nil, fmt.Errorf("parse %s: %w", ToolsFile, err)
	}
	// A tool pin is a top-level string; tables configure proto itself.
	if !slices.ContainsFunc(slices.Collect(maps.Values(cfg)), func(v any) bool {
		_, ok := v.(string)
		return ok
	}) {
		return nil, nil
	}

	return []detect.Result{
		{
			Group:  detect.GroupOverlay,
			Name:   Name,
			Source: ToolsFile,
			Files: map[string]string{
				ToolsFile: string(tools),
			},
		},
	}, nil
}
