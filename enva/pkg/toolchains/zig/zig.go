// Package zig detects Zig (https://ziglang.org) projects.
package zig

import (
	"context"
	"io/fs"

	"github.com/nekomeowww/rc/enva/pkg/detect"
	"github.com/nekomeowww/rc/enva/pkg/toolchains/versionfile"
)

const (
	// Name is the toolchain name, also the tool it reports.
	Name = "zig"
	// BuildFile is the Zig build script.
	BuildFile = "build.zig"
	// PackageFile is the Zig package manifest.
	PackageFile = "build.zig.zon"
	// VersionFile is the Zig version file mise reads.
	VersionFile = ".zig-version"
	// DefaultVersion is the zig version when the repository asks for none.
	// Source: https://github.com/railwayapp/railpack/blob/v0.45.0/core/providers/zig/zig.go#L54
	DefaultVersion = "latest"
)

// Detector reports the zig tool when the repository has build.zig,
// build.zig.zon, or .zig-version. The version comes from .zig-version, then
// DefaultVersion.
// Source: https://github.com/railwayapp/railpack/blob/v0.45.0/core/providers/zig/zig.go#L37-L56
// Source: https://github.com/jdx/mise/blob/v2026.12.2/registry/zig.toml
//
// TODO: build.zig.zon can set minimum_zig_version. Neither railpack nor
// mise reads it; read it when a project needs a Zig older than the latest.
type Detector struct{}

// Name returns the detector name.
func (Detector) Name() string {
	return Name
}

// Detect reads Zig's files from the repository root.
func (Detector) Detect(_ context.Context, fsys fs.FS) ([]detect.Result, error) {
	signal, err := detect.FindFirst(fsys, BuildFile, PackageFile, VersionFile)
	if err != nil || signal == "" {
		return nil, err
	}

	version, err := versionfile.Read(fsys, VersionFile)
	if err != nil {
		return nil, err
	}

	return []detect.Result{
		detect.Tool(Name,
			detect.VersionSource{
				Version: version,
				Source:  VersionFile,
			},
			detect.VersionSource{
				Version: DefaultVersion,
				Source:  signal,
			},
		),
	}, nil
}
