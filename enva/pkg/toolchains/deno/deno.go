// Package deno detects Deno (https://deno.com) projects.
package deno

import (
	"context"
	"io/fs"
	"strings"

	"deps.dev/util/semver"

	"github.com/nekomeowww/rc/enva/pkg/detect"
	"github.com/nekomeowww/rc/enva/pkg/toolchains/packagejson"
	"github.com/nekomeowww/rc/enva/pkg/toolchains/versionfile"
	"github.com/nekomeowww/rc/enva/pkg/toolchains/versionrange"
)

const (
	// Name is the toolchain name, also the tool it reports.
	Name = "deno"
	// VersionFile is the Deno version file mise reads.
	VersionFile = ".deno-version"
	// DefaultVersion is the deno version when the repository asks for none.
	// Source: https://github.com/railwayapp/railpack/blob/v0.45.0/core/providers/deno/deno.go#L13
	DefaultVersion = "2"
)

// Files mark a Deno project: the configuration files railpack detects and
// the lockfile and entry points new-dockerfile also detects.
// Source: https://github.com/railwayapp/railpack/blob/v0.45.0/core/providers/deno/deno.go#L27-L30
// Source: https://github.com/flexstack/new-dockerfile/blob/v0.5.2/runtime/deno.go#L27-L43
var Files = []string{
	"deno.json",
	"deno.jsonc",
	"deno.lock",
	"deps.ts",
	"mod.ts",
}

// Detector reports the deno tool when the repository has one of Files or
// .deno-version. The version comes from .deno-version, then
// devEngines.runtime of the package manifest, as mise reads them, then
// DefaultVersion.
// Source: https://github.com/jdx/mise/blob/v2026.12.2/registry/deno.toml
type Detector struct{}

// Name returns the detector name.
func (Detector) Name() string {
	return Name
}

// Detect reads Deno's files from the repository root.
func (Detector) Detect(_ context.Context, fsys fs.FS) ([]detect.Result, error) {
	versionFile, err := versionfile.Read(fsys, VersionFile)
	if err != nil {
		return nil, err
	}

	signal, err := detect.FindFirst(fsys, Files...)
	if err != nil {
		return nil, err
	}

	if signal == "" && versionFile != "" {
		signal = VersionFile
	}

	if signal == "" {
		return nil, nil
	}

	manifest, err := packagejson.Read(fsys)
	if err != nil {
		return nil, err
	}

	if manifest == nil {
		manifest = &packagejson.Manifest{}
	}

	return []detect.Result{
		detect.Tool(Name,
			detect.VersionSource{
				Version: strings.TrimPrefix(versionFile, "v"),
				Source:  VersionFile,
			},
			detect.VersionSource{
				Version: versionrange.Installable(semver.NPM, manifest.DevEngines.Runtime.VersionOf(Name)),
				Source:  manifest.File + " > devEngines > runtime",
			},
			detect.VersionSource{
				Version: DefaultVersion,
				Source:  signal,
			},
		),
	}, nil
}
