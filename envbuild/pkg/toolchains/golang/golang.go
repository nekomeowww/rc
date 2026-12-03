// Package golang detects Go modules from go.mod.
package golang

import (
	"context"
	"fmt"
	"io/fs"
	"strings"

	"golang.org/x/mod/modfile"

	"github.com/nekomeowww/rc/envbuild/pkg/detect"
)

const (
	// Name is the toolchain name, also the tool it reports.
	Name = "go"
	// ModFile is the module file at the repository root.
	ModFile = "go.mod"
	// DefaultVersion is the version reported when go.mod has neither a go
	// nor a toolchain directive.
	DefaultVersion = "latest"
)

// Detector reports the go tool when the repository has go.mod. The version
// is the toolchain directive when present, since the go command switches to
// that toolchain, and the go directive otherwise.
// Reference: https://go.dev/doc/toolchain#config
type Detector struct{}

// Name returns the detector name.
func (Detector) Name() string {
	return Name
}

// Detect parses go.mod from the repository root.
func (Detector) Detect(_ context.Context, fsys fs.FS) ([]detect.Result, error) {
	data, ok, err := detect.ReadFile(fsys, ModFile)
	if err != nil || !ok {
		return nil, err
	}

	f, err := modfile.Parse(ModFile, data, nil)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", ModFile, err)
	}

	result := detect.Result{
		Group:   detect.GroupTool,
		Name:    Name,
		Version: DefaultVersion,
		Source:  ModFile,
	}
	switch {
	case f.Toolchain != nil && toolchainVersion(f.Toolchain.Name) != "":
		result.Version = toolchainVersion(f.Toolchain.Name)
		result.Source = ModFile + " > toolchain"
	case f.Go != nil && f.Go.Version != "":
		result.Version = f.Go.Version
		result.Source = ModFile + " > go"
	}

	return []detect.Result{
		result,
	}, nil
}

// toolchainVersion turns a toolchain name such as "go1.26.1" or
// "go1.26.1-custom" into the release version "1.26.1".
// Reference: https://go.dev/doc/toolchain#name
func toolchainVersion(name string) string {
	version, ok := strings.CutPrefix(name, "go")
	if !ok {
		return ""
	}
	version, _, _ = strings.Cut(version, "-")

	return version
}
