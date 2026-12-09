// Package bun detects projects that use Bun (https://bun.sh) as their
// JavaScript runtime or package manager.
package bun

import (
	"context"
	"io/fs"
	"regexp"
	"strings"

	"deps.dev/util/semver"

	"github.com/nekomeowww/rc/enva/pkg/detect"
	"github.com/nekomeowww/rc/enva/pkg/toolchains/packagejson"
	"github.com/nekomeowww/rc/enva/pkg/toolchains/versionfile"
	"github.com/nekomeowww/rc/enva/pkg/toolchains/versionrange"
)

const (
	// Name is the toolchain name, also the tool it reports.
	Name = "bun"
	// ConfigFile is the Bun configuration file.
	ConfigFile = "bunfig.toml"
	// VersionFile is the community Bun version file mise reads.
	VersionFile = ".bun-version"
	// DefaultVersion is the bun version when the repository asks for none.
	// Source: https://github.com/railwayapp/railpack/blob/v0.45.0/core/providers/node/node.go#L21
	DefaultVersion = "latest"
)

// LockFiles are the text and binary Bun lockfiles.
var LockFiles = []string{
	"bun.lock",
	"bun.lockb",
}

// scriptPattern matches "bun" or "bunx" run as a command in a package
// script.
// Source: https://github.com/railwayapp/railpack/blob/v0.45.0/core/providers/node/node.go#L71-L72
// License: MIT, see enva/third_party/railpack/LICENSE.
var scriptPattern = regexp.MustCompile(`(^|\s|;|&|&&|\||\|\|)bunx?\s`)

// Detector reports the bun tool when the repository has a Bun lockfile,
// bunfig.toml, or .bun-version, names bun in its package manifest
// (devEngines, packageManager, or engines), or runs bun in a package
// script.
//
// The version comes from, in order: .bun-version, devEngines.runtime,
// devEngines.packageManager, packageManager, engines.bun, then
// DefaultVersion.
// Source: https://github.com/railwayapp/railpack/blob/v0.45.0/core/providers/node/node.go#L731-L759
// Source: https://github.com/railwayapp/railpack/blob/v0.45.0/core/providers/node/package_manager.go#L446-L458
// Source: https://github.com/flexstack/new-dockerfile/blob/v0.5.2/runtime/bun.go#L26-L40
// Source: https://github.com/jdx/mise/blob/v2026.12.2/src/config/config_file/idiomatic_version/package_json.rs
// License: MIT, see enva/third_party/railpack/LICENSE and
// enva/third_party/new-dockerfile/LICENSE.
type Detector struct{}

// Name returns the detector name.
func (Detector) Name() string {
	return Name
}

// Detect reads Bun's files and the package manifest from the repository
// root.
func (Detector) Detect(_ context.Context, fsys fs.FS) ([]detect.Result, error) {
	manifest, err := packagejson.Read(fsys)
	if err != nil {
		return nil, err
	}

	if manifest == nil {
		manifest = &packagejson.Manifest{}
	}

	versionFile, err := versionfile.Read(fsys, VersionFile)
	if err != nil {
		return nil, err
	}

	sources := make([]detect.VersionSource, 0, 6)
	sources = append(sources, []detect.VersionSource{
		{
			Version: strings.TrimPrefix(versionFile, "v"),
			Source:  VersionFile,
		},
		{
			Version: versionrange.Installable(semver.NPM, manifest.DevEngines.Runtime.VersionOf(Name)),
			Source:  manifest.File + " > devEngines > runtime",
		},
		{
			Version: versionrange.Installable(semver.NPM, manifest.DevEngines.PackageManager.VersionOf(Name)),
			Source:  manifest.File + " > devEngines > packageManager",
		},
		{
			Version: manifest.PackageManagerVersion(Name),
			Source:  manifest.File + " > packageManager",
		},
		{
			Version: versionrange.Installable(semver.NPM, manifest.Engines[Name]),
			Source:  manifest.File + " > engines > bun",
		},
	}...)

	signal, err := signalOf(fsys, manifest, sources)
	if err != nil || signal == "" {
		return nil, err
	}

	return []detect.Result{
		detect.Tool(Name, append(sources, detect.VersionSource{
			Version: DefaultVersion,
			Source:  signal,
		})...),
	}, nil
}

// signalOf returns the file that shows the repository uses bun, or an empty
// string.
func signalOf(fsys fs.FS, manifest *packagejson.Manifest, sources []detect.VersionSource) (string, error) {
	for _, s := range sources {
		if s.Version != "" {
			return s.Source, nil
		}
	}

	found, err := detect.FindFirst(fsys, append([]string{
		ConfigFile,
	}, LockFiles...)...)
	if err != nil || found != "" {
		return found, err
	}

	if manifest.DevEngines.Runtime.Name == Name ||
		manifest.DevEngines.PackageManager.Name == Name ||
		manifest.PackageManagerName() == Name {
		return manifest.File, nil
	}

	for _, script := range manifest.Scripts {
		if scriptPattern.MatchString(script) {
			return manifest.File + " > scripts", nil
		}
	}

	return "", nil
}
