// Package proto detects proto toolchains (https://moonrepo.dev/proto) and
// names the file a proto overlay is built from.
package proto

import (
	"context"
	"io/fs"

	"github.com/nekomeowww/rc/envbuild/pkg/detect"
)

const (
	// Name is the toolchain name, also the overlay kind and the name of the
	// detected overlay.
	Name = "proto"
	// ToolsFile is the tool list a proto overlay is built from.
	ToolsFile = ".prototools"
)

// Detector reports a proto overlay holding .prototools.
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
