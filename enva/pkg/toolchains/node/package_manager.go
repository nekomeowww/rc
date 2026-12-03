package node

import (
	"io/fs"
	"strings"

	"deps.dev/util/semver"

	"github.com/nekomeowww/rc/enva/pkg/detect"
	"github.com/nekomeowww/rc/enva/pkg/toolchains/bun"
	"github.com/nekomeowww/rc/enva/pkg/toolchains/packagejson"
	"github.com/nekomeowww/rc/enva/pkg/toolchains/versionfile"
	"github.com/nekomeowww/rc/enva/pkg/toolchains/versionrange"
)

// PackageManagerOf returns the package manager a JavaScript project uses:
// "npm", "pnpm", "yarn", or "bun". It checks, in order, the
// devEngines.packageManager and packageManager declarations, the lockfiles,
// and engines, and falls back to npm.
//
// Ported from getPackageManager in railpack, with devEngines.packageManager
// first as mise reads it before packageManager.
// Source: https://github.com/railwayapp/railpack/blob/v0.45.0/core/providers/node/node.go#L598-L659
// Source: https://github.com/jdx/mise/blob/v2026.12.2/src/config/config_file/idiomatic_version/package_json.rs
// License: MIT, see enva/third_party/railpack/LICENSE.
func PackageManagerOf(fsys fs.FS, manifest *packagejson.Manifest) (string, error) {
	for _, declared := range []string{
		manifest.DevEngines.PackageManager.Name,
		manifest.PackageManagerName(),
	} {
		switch declared {
		case NPMName, PNPMName, YarnName, bun.Name:
			return declared, nil
		}
	}

	for _, lock := range []struct {
		manager string
		files   []string
	}{
		{
			manager: PNPMName,
			files: []string{
				PNPMLockFile,
			},
		},
		{
			manager: bun.Name,
			files:   bun.LockFiles,
		},
		{
			manager: YarnName,
			files: append([]string{
				YarnLockFile,
			}, yarnrcFiles...),
		},
	} {
		found, err := detect.FindFirst(fsys, lock.files...)
		if err != nil {
			return "", err
		}
		if found != "" {
			return lock.manager, nil
		}
	}

	for _, name := range []string{
		PNPMName,
		bun.Name,
		YarnName,
	} {
		if strings.TrimSpace(manifest.Engines[name]) != "" {
			return name, nil
		}
	}

	return NPMName, nil
}

// packageManagerTool returns the tool result of the package manager, at the
// version from, in order: devEngines.packageManager, packageManager,
// engines, the pnpm lockfile or .yvmrc, then the default. It reports false
// for bun, which package bun reports, and for npm without a pinned version,
// since npm ships with node.
// Source: https://github.com/railwayapp/railpack/blob/v0.45.0/core/providers/node/package_manager.go#L381-L459
// Source: https://github.com/jdx/mise/blob/v2026.12.2/src/config/config_file/idiomatic_version/package_json.rs
// License: MIT, see enva/third_party/railpack/LICENSE.
func packageManagerTool(fsys fs.FS, manifest *packagejson.Manifest, manager string) (detect.Result, bool, error) {
	declared := []detect.VersionSource{
		{
			Version: versionrange.Installable(semver.NPM, manifest.DevEngines.PackageManager.VersionOf(manager)),
			Source:  manifest.File + " > devEngines > packageManager",
		},
		{
			Version: manifest.PackageManagerVersion(manager),
			Source:  manifest.File + " > packageManager",
		},
		engine(manifest, manager),
	}

	switch manager {
	case PNPMName:
		lockVersion, err := pnpmLockVersion(fsys)
		if err != nil {
			return detect.Result{}, false, err
		}

		return detect.Tool(PNPMName, append(declared,
			detect.VersionSource{
				Version: lockVersion,
				Source:  PNPMLockFile,
			},
			detect.VersionSource{
				Version: DefaultPNPMVersion,
				Source:  PNPMLockFile,
			},
		)...), true, nil
	case YarnName:
		yvmrc, err := versionfile.Read(fsys, YVMRCFile)
		if err != nil {
			return detect.Result{}, false, err
		}
		defaultVersion, err := defaultYarnVersion(fsys)
		if err != nil {
			return detect.Result{}, false, err
		}

		return detect.Tool(YarnName, append([]detect.VersionSource{
			{
				Version: yvmrc,
				Source:  YVMRCFile,
			},
		}, append(declared,
			detect.VersionSource{
				Version: defaultVersion,
				Source:  YarnLockFile,
			},
		)...)...), true, nil
	case NPMName:
		tool := detect.Tool(NPMName, declared...)

		return tool, tool.Version != "", nil
	default:
		return detect.Result{}, false, nil
	}
}

// pnpmLockVersion returns the oldest pnpm major that writes the
// lockfileVersion of pnpm-lock.yaml, or an empty string.
// Source: https://github.com/railwayapp/railpack/blob/v0.45.0/core/providers/node/package_manager.go#L388-L408
// License: MIT, see enva/third_party/railpack/LICENSE.
func pnpmLockVersion(fsys fs.FS) (string, error) {
	data, ok, err := detect.ReadFile(fsys, PNPMLockFile)
	if err != nil || !ok {
		return "", err
	}

	lockfile := string(data)
	for _, entry := range []struct {
		prefixes []string
		version  string
	}{
		{
			prefixes: []string{
				"lockfileVersion: 5.3",
			},
			version: "6",
		},
		{
			prefixes: []string{
				"lockfileVersion: 5.4",
			},
			version: "7",
		},
		{
			prefixes: []string{
				"lockfileVersion: '6.0'",
				"lockfileVersion: 6.0",
				"lockfileVersion: '6.1'",
			},
			version: "8",
		},
		{
			// pnpm 9 introduced lockfileVersion 9.0, and later majors still
			// write it.
			prefixes: []string{
				"lockfileVersion: '9.0'",
				"lockfileVersion: 9.0",
			},
			version: "9",
		},
	} {
		for _, prefix := range entry.prefixes {
			if strings.HasPrefix(lockfile, prefix) {
				return entry.version, nil
			}
		}
	}

	return "", nil
}

func defaultYarnVersion(fsys fs.FS) (string, error) {
	yarnrc, err := detect.FindFirst(fsys, yarnrcFiles...)
	if err != nil {
		return "", err
	}
	if yarnrc != "" {
		return DefaultYarnBerryVersion, nil
	}

	return DefaultYarnClassicVersion, nil
}
