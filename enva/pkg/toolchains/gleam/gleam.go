// Package gleam detects Gleam (https://gleam.run) projects.
package gleam

import (
	"context"
	"io/fs"

	"github.com/nekomeowww/rc/enva/pkg/detect"
)

const (
	// Name is the toolchain name, also the gleam tool it reports.
	Name = "gleam"
	// ErlangName is the Erlang/OTP tool Gleam's Erlang target runs on.
	ErlangName = "erlang"
	// ManifestFile is the Gleam project file.
	ManifestFile = "gleam.toml"
	// DefaultVersion is the version of both tools; railpack pins neither.
	// Source: https://github.com/railwayapp/railpack/blob/v0.45.0/core/providers/gleam/gleam.go#L35-L63
	// License: MIT, see enva/third_party/railpack/LICENSE.
	DefaultVersion = "latest"
)

// Detector reports the gleam and erlang tools when the repository has
// gleam.toml.
// Source: https://github.com/railwayapp/railpack/blob/v0.45.0/core/providers/gleam/gleam.go#L14-L16
//
// TODO: gleam.toml can require a compiler version (`gleam = ">= 1.4.0"`).
// Neither railpack nor mise reads it; resolve it with versionrange when a
// project needs an older compiler than the latest.
type Detector struct{}

// Name returns the detector name.
func (Detector) Name() string {
	return Name
}

// Detect looks for gleam.toml at the repository root.
func (Detector) Detect(_ context.Context, fsys fs.FS) ([]detect.Result, error) {
	signal, err := detect.FindFirst(fsys, ManifestFile)
	if err != nil || signal == "" {
		return nil, err
	}

	latest := detect.VersionSource{
		Version: DefaultVersion,
		Source:  signal,
	}

	return []detect.Result{
		detect.Tool(Name, latest),
		detect.Tool(ErlangName, latest),
	}, nil
}
