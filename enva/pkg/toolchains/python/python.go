// Package python detects Python projects: the python interpreter and the
// uv, Poetry, PDM, or Pipenv package manager they use.
package python

import (
	"context"
	"fmt"
	"io/fs"

	"deps.dev/util/semver"
	"github.com/BurntSushi/toml"

	"github.com/nekomeowww/rc/enva/pkg/detect"
	"github.com/nekomeowww/rc/enva/pkg/toolchains/versionfile"
	"github.com/nekomeowww/rc/enva/pkg/toolchains/versionrange"
)

const (
	// Name is the toolchain name, also the tool it reports.
	Name = "python"
	// ProjectFile is the project file at the repository root.
	ProjectFile = "pyproject.toml"
	// RequirementsFile is the pip requirements file.
	RequirementsFile = "requirements.txt"
	// PipfileFile is the Pipenv project file.
	PipfileFile = "Pipfile"
	// PipfileLockFile is the Pipenv lockfile.
	PipfileLockFile = "Pipfile.lock"
	// RuntimeFile is the Heroku-style runtime file, such as "python-3.11.4".
	RuntimeFile = "runtime.txt"
	// VersionFile is the pyenv version file.
	VersionFile = ".python-version"
	// VersionsFile is the pyenv version file that lists several versions.
	VersionsFile = ".python-versions"

	// UVName, PoetryName, PDMName, and PipenvName are the package managers.
	UVName     = "uv"
	PoetryName = "poetry"
	PDMName    = "pdm"
	PipenvName = "pipenv"

	// UVLockFile, PoetryLockFile, and PDMLockFile are their lockfiles.
	UVLockFile     = "uv.lock"
	PoetryLockFile = "poetry.lock"
	PDMLockFile    = "pdm.lock"

	// DefaultVersion is the python version when the repository asks for
	// none.
	// Source: https://github.com/railwayapp/railpack/blob/v0.45.0/core/providers/python/python.go#L17
	DefaultVersion = "3.13"
	// DefaultPackageManagerVersion is the version of a detected package
	// manager; projects rarely pin one.
	// Source: https://github.com/railwayapp/railpack/blob/v0.45.0/core/providers/python/python.go#L384-L417
	DefaultPackageManagerVersion = "latest"
)

// Files mark a Python project: the manifests and entry points railpack and
// new-dockerfile detect, the lockfiles, and the version files mise reads.
// Source: https://github.com/railwayapp/railpack/blob/v0.45.0/core/providers/python/python.go#L66-L73
// Source: https://github.com/railwayapp/railpack/blob/v0.45.0/core/providers/python/python.go#L180-L187
// Source: https://github.com/flexstack/new-dockerfile/blob/v0.5.2/runtime/python.go#L25-L50
// Source: https://github.com/jdx/mise/blob/v2026.12.2/registry/python.toml
var Files = []string{
	ProjectFile,
	RequirementsFile,
	PipfileFile,
	PipfileLockFile,
	UVLockFile,
	PoetryLockFile,
	PDMLockFile,
	RuntimeFile,
	VersionFile,
	VersionsFile,
	"main.py",
	"app.py",
	"application.py",
	"app/__init__.py",
	"start.py",
	"bot.py",
	"hello.py",
	"server.py",
}

// project is the part of pyproject.toml the detector reads.
// Reference: https://packaging.python.org/en/latest/specifications/pyproject-toml/
type project struct {
	Project struct {
		RequiresPython string `toml:"requires-python"`
	} `toml:"project"`
	Tool map[string]toml.Primitive `toml:"tool"`
}

// pipfile is the part of a Pipfile the detector reads.
// Reference: https://pipenv.pypa.io/en/latest/specifiers.html#specifying-versions-of-python
type pipfile struct {
	Requires struct {
		PythonFullVersion string `toml:"python_full_version"`
		PythonVersion     string `toml:"python_version"`
	} `toml:"requires"`
}

// Detector reports the python tool when the repository has one of Files,
// and each package manager the project uses.
//
// The python version comes from, in order: .python-version and
// .python-versions, runtime.txt, the Pipfile [requires] section,
// project.requires-python, then DefaultVersion. The version files come
// first because mise reads them and railpack lets mise's versions override
// the manifests; railpack reads runtime.txt over the Pipfile.
// requires-python is a compatibility range, so it resolves to its lowest
// allowed minor version, or the highest when it has only an upper bound.
// Source: https://github.com/railwayapp/railpack/blob/v0.45.0/core/providers/python/python.go#L371-L429
// Source: https://github.com/flexstack/new-dockerfile/blob/v0.5.2/runtime/python.go#L233-L331
// License: MIT, see enva/third_party/railpack/LICENSE and
// enva/third_party/new-dockerfile/LICENSE.
type Detector struct{}

// Name returns the detector name.
func (Detector) Name() string {
	return Name
}

// Detect reads Python's files from the repository root.
func (Detector) Detect(_ context.Context, fsys fs.FS) ([]detect.Result, error) {
	signal, err := detect.FindFirst(fsys, Files...)
	if err != nil || signal == "" {
		return nil, err
	}

	var proj project

	err = decode(fsys, ProjectFile, &proj)
	if err != nil {
		return nil, err
	}

	var pip pipfile

	err = decode(fsys, PipfileFile, &pip)
	if err != nil {
		return nil, err
	}

	sources, err := versionFileSources(fsys)
	if err != nil {
		return nil, err
	}

	requiresPython, _ := versionrange.Resolve(semver.PyPI, proj.Project.RequiresPython, versionrange.WithParts(2))

	python := detect.Tool(Name, append(sources,
		detect.VersionSource{
			Version: pip.Requires.PythonFullVersion,
			Source:  PipfileFile + " > requires > python_full_version",
		},
		detect.VersionSource{
			Version: pip.Requires.PythonVersion,
			Source:  PipfileFile + " > requires > python_version",
		},
		detect.VersionSource{
			Version: requiresPython,
			Source:  ProjectFile + " > project > requires-python",
		},
		detect.VersionSource{
			Version: DefaultVersion,
			Source:  signal,
		},
	)...)

	managers, err := packageManagers(fsys, proj)
	if err != nil {
		return nil, err
	}

	return append([]detect.Result{
		python,
	}, managers...), nil
}

func versionFileSources(fsys fs.FS) ([]detect.VersionSource, error) {
	var sources []detect.VersionSource

	for _, name := range []string{
		VersionFile,
		VersionsFile,
	} {
		version, err := versionfile.Read(fsys, name)
		if err != nil {
			return nil, err
		}

		sources = append(sources, detect.VersionSource{
			Version: version,
			Source:  name,
		})
	}

	runtime, err := versionfile.Read(fsys, RuntimeFile)
	if err != nil {
		return nil, err
	}

	return append(sources, detect.VersionSource{
		Version: versionfile.FindNumber(runtime),
		Source:  RuntimeFile,
	}), nil
}

// packageManagers returns a result for each package manager the project
// uses: one with a lockfile, as railpack detects it, or with a [tool.<name>]
// table in pyproject.toml.
// Source: https://github.com/railwayapp/railpack/blob/v0.45.0/core/providers/python/python.go#L581-L595
// License: MIT, see enva/third_party/railpack/LICENSE.
func packageManagers(fsys fs.FS, proj project) ([]detect.Result, error) {
	var results []detect.Result

	for _, item := range []struct {
		name  string
		files []string
	}{
		{
			name: UVName,
			files: []string{
				UVLockFile,
			},
		},
		{
			name: PoetryName,
			files: []string{
				PoetryLockFile,
			},
		},
		{
			name: PDMName,
			files: []string{
				PDMLockFile,
			},
		},
		{
			name: PipenvName,
			files: []string{
				PipfileFile,
				PipfileLockFile,
			},
		},
	} {
		source, err := detect.FindFirst(fsys, item.files...)
		if err != nil {
			return nil, err
		}

		if _, ok := proj.Tool[item.name]; ok && source == "" {
			source = ProjectFile + " > tool > " + item.name
		}

		if source == "" {
			continue
		}

		results = append(results, detect.Tool(item.name, detect.VersionSource{
			Version: DefaultPackageManagerVersion,
			Source:  source,
		}))
	}

	return results, nil
}

func decode(fsys fs.FS, name string, v any) error {
	data, ok, err := detect.ReadFile(fsys, name)
	if err != nil || !ok {
		return err
	}

	_, err = toml.Decode(string(data), v)
	if err != nil {
		return fmt.Errorf("parse %s: %w", name, err)
	}

	return nil
}
