// Package node detects Node.js projects: the node runtime and the npm,
// pnpm, or Yarn package manager they use. Bun has its own package.
package node

import (
	"cmp"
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
	Name = "node"
	// NvmrcFile is the nvm version file.
	NvmrcFile = ".nvmrc"
	// NodeVersionFile is the version file nodenv, fnm, and others read.
	NodeVersionFile = ".node-version"

	// NPMLockFile is the npm lockfile.
	NPMLockFile = "package-lock.json"
	// PNPMLockFile is the pnpm lockfile.
	PNPMLockFile = "pnpm-lock.yaml"
	// YarnLockFile is the Yarn lockfile.
	YarnLockFile = "yarn.lock"
	// YVMRCFile is the Yarn Version Manager version file.
	YVMRCFile = ".yvmrc"

	// NPMName, PNPMName, and YarnName are the package manager tools.
	NPMName  = "npm"
	PNPMName = "pnpm"
	YarnName = "yarn"
)

// Default versions, ported from railpack.
// Source: https://github.com/railwayapp/railpack/blob/v0.45.0/core/providers/node/node.go#L20
// Source: https://github.com/railwayapp/railpack/blob/v0.45.0/core/providers/node/package_manager.go#L22-L24
// Source: https://github.com/railwayapp/railpack/blob/v0.45.0/core/providers/node/package_manager.go#L418-L426
// License: MIT, see enva/third_party/railpack/LICENSE.
const (
	// DefaultVersion is the node version when the repository asks for none.
	DefaultVersion = "lts"
	// LatestPNPMVersion leaves pnpm unpinned when the manifest names no
	// version. pnpm-lock.yaml only names its format: pnpm 9 and every later
	// major write lockfileVersion 9.0, so it does not tell the pnpm version.
	LatestPNPMVersion = "latest"
	// DefaultYarnClassicVersion and DefaultYarnBerryVersion are the Yarn
	// major versions for a yarn.lock with and without .yarnrc.yml.
	DefaultYarnClassicVersion = "1"
	DefaultYarnBerryVersion   = "2"
)

// yarnrcFiles mark a Yarn Berry (2 and later) project.
var yarnrcFiles = []string{
	".yarnrc.yml",
	".yarnrc.yaml",
}

// Detector reports the node tool when the repository has a package manifest,
// a node version file, or an npm, pnpm, or Yarn lockfile, and the pnpm,
// Yarn, or pinned npm package manager it uses.
//
// The node version comes from, in order: .nvmrc, .node-version,
// devEngines.runtime, engines.node, then DefaultVersion. The version files
// and devEngines come first because mise reads them, and railpack lets
// mise's versions override engines.node; engines.node is a compatibility
// range, so it is resolved to its lowest allowed major.
// Source: https://github.com/railwayapp/railpack/blob/v0.45.0/core/providers/node/node.go#L427-L439
// Source: https://github.com/jdx/mise/blob/v2026.12.2/registry/node.toml
// Source: https://github.com/flexstack/new-dockerfile/blob/v0.5.2/runtime/node.go#L219-L351
type Detector struct{}

// Name returns the detector name.
func (Detector) Name() string {
	return Name
}

// Detect reads the package manifest, version files, and lockfiles from the
// repository root.
func (Detector) Detect(_ context.Context, fsys fs.FS) ([]detect.Result, error) {
	manifest, err := packagejson.Read(fsys)
	if err != nil {
		return nil, err
	}

	nvmrc, err := versionfile.Read(fsys, NvmrcFile)
	if err != nil {
		return nil, err
	}

	nodeVersion, err := versionfile.Read(fsys, NodeVersionFile)
	if err != nil {
		return nil, err
	}

	lock, err := detect.FindFirst(fsys, NPMLockFile, PNPMLockFile, YarnLockFile)
	if err != nil {
		return nil, err
	}

	if manifest == nil && nvmrc == "" && nodeVersion == "" && lock == "" {
		return nil, nil
	}

	if manifest == nil {
		manifest = &packagejson.Manifest{}
	}

	signal := cmp.Or(manifest.File, nvmrcSignal(nvmrc), nodeVersionSignal(nodeVersion), lock)
	results := []detect.Result{
		detect.Tool(Name,
			detect.VersionSource{
				Version: nvmrcVersion(nvmrc),
				Source:  NvmrcFile,
			},
			detect.VersionSource{
				Version: strings.TrimPrefix(nodeVersion, "v"),
				Source:  NodeVersionFile,
			},
			detect.VersionSource{
				Version: versionrange.Installable(semver.NPM, manifest.DevEngines.Runtime.VersionOf(Name)),
				Source:  manifest.File + " > devEngines > runtime",
			},
			engine(manifest, Name),
			detect.VersionSource{
				Version: DefaultVersion,
				Source:  signal,
			},
		),
	}

	manager, err := PackageManagerOf(fsys, manifest)
	if err != nil {
		return nil, err
	}

	tool, ok, err := packageManagerTool(fsys, manifest, manager)
	if err != nil {
		return nil, err
	}

	if ok {
		results = append(results, tool)
	}

	return results, nil
}

// nvmrcVersion turns an .nvmrc version into one mise reads: nvm writes
// "v22" and "lts/*", mise wants "22" and "lts".
// Source: https://github.com/jdx/mise/blob/v2026.12.2/src/plugins/core/node.rs#L749-L763
func nvmrcVersion(version string) string {
	return strings.ReplaceAll(strings.TrimPrefix(version, "v"), "lts/*", "lts")
}

func nvmrcSignal(version string) string {
	if version == "" {
		return ""
	}

	return NvmrcFile
}

func nodeVersionSignal(version string) string {
	if version == "" {
		return ""
	}

	return NodeVersionFile
}

// engine returns the version engines.<name> allows, resolved to one
// installable version.
func engine(manifest *packagejson.Manifest, name string) detect.VersionSource {
	version, _ := versionrange.Resolve(semver.NPM, manifest.Engines[name])

	return detect.VersionSource{
		Version: version,
		Source:  manifest.File + " > engines > " + name,
	}
}
