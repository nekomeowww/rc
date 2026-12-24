// Package pixi detects pixi environments (https://pixi.sh) and names the
// files a pixi overlay is built from.
package pixi

import (
	"cmp"
	"context"
	"fmt"
	"io/fs"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"
	"golang.org/x/exp/collection/set"

	"github.com/nekomeowww/rc/enva/pkg/detect"
)

const (
	// Name is the toolchain name, also the overlay kind and the name of the
	// detected overlay.
	Name = "pixi"
	// ManifestFile is the manifest a pixi overlay is built from.
	ManifestFile = "pixi.toml"
	// PyProjectFile is the Python project file pixi reads its manifest from,
	// under [tool.pixi], when the repository has no pixi.toml.
	// Reference: https://github.com/prefix-dev/pixi/blob/v0.86.0/docs/python/pyproject_toml.md
	PyProjectFile = "pyproject.toml"
	// LockFile is the default lockfile of a pixi overlay.
	LockFile = "pixi.lock"
	// DefaultEnvName is the environment pixi uses when none is named. Its
	// result has an empty EnvName.
	DefaultEnvName = "default"
)

// linuxSelectors are the target selectors that apply to linux-64, the
// platform an EnvSpec targets by default.
// Reference: https://github.com/prefix-dev/pixi/blob/v0.86.0/docs/reference/pixi_manifest.md#the-target-table
//
// NOTICE: Provides covers linux-64 only, since detection does not know the
// platform the EnvSpec is built for. It only decides which inferred tools
// are ignored, so a missed dependency adds a tool and loses nothing.
var linuxSelectors = []string{
	"unix",
	"linux",
	"linux-64",
}

// toolNames maps the conda package names whose tool other detectors report
// under another name.
var toolNames = map[string]string{
	"nodejs":  "node",
	"openjdk": "java",
}

// pypiSeparators are the runs of characters PEP 503 normalizes to "-".
// Reference: https://peps.python.org/pep-0503/#normalized-names
var pypiSeparators = regexp.MustCompile(`[-_.]+`)

// dependencies are the dependency tables of a feature, including the
// default feature at the top level of the manifest.
type dependencies struct {
	Dependencies     map[string]toml.Primitive `toml:"dependencies"`
	PypiDependencies map[string]toml.Primitive `toml:"pypi-dependencies"`
}

type feature struct {
	dependencies

	Target map[string]dependencies `toml:"target"`
}

// environment is the table form of an [environments] entry. An entry can
// also be a list of feature names, and it can declare dependencies inline.
// Reference: https://github.com/prefix-dev/pixi/blob/v0.86.0/docs/reference/pixi_manifest.md#the-environments-table
type environment struct {
	feature

	Features         []string `toml:"features"`
	NoDefaultFeature bool     `toml:"no-default-feature"`
}

type manifest struct {
	feature

	Feature      map[string]feature        `toml:"feature"`
	Environments map[string]toml.Primitive `toml:"environments"`
}

// pyproject is the part of pyproject.toml the detector reads. pixi adds
// the project's dependencies to the default feature as PyPI dependencies,
// and python from requires-python as a conda dependency.
//
// NOTICE: optional dependencies, which pixi turns into features of the same
// name, are not read; Provides only decides which inferred tools are
// ignored.
type pyproject struct {
	Project struct {
		RequiresPython string   `toml:"requires-python"`
		Dependencies   []string `toml:"dependencies"`
	} `toml:"project"`
	Tool struct {
		Pixi *manifest `toml:"pixi"`
	} `toml:"tool"`
}

// requirementName matches the distribution name at the start of a PEP 508
// requirement, such as "numpy" in "numpy>=2".
// Reference: https://peps.python.org/pep-0508/#names
var requirementName = regexp.MustCompile(`^\s*([A-Za-z0-9][A-Za-z0-9._-]*)`)

// Detector reports a pixi overlay for each environment of pixi.toml, the
// implicit default environment included, holding pixi.toml and pixi.lock
// when the repository has one. Each overlay lists the tools its environment
// provides. Without pixi.toml, the manifest is the [tool.pixi] table of
// pyproject.toml, and the overlays hold pyproject.toml instead.
type Detector struct{}

// Name returns the detector name.
func (Detector) Name() string {
	return Name
}

// Detect reads pixi.toml, or pyproject.toml, and pixi.lock from the
// repository root.
func (Detector) Detect(_ context.Context, fsys fs.FS) ([]detect.Result, error) {
	file, source := ManifestFile, ManifestFile

	data, ok, err := detect.ReadFile(fsys, ManifestFile)
	if err != nil {
		return nil, err
	}

	if !ok {
		file, source = PyProjectFile, PyProjectFile+" > tool > pixi"

		data, ok, err = detect.ReadFile(fsys, PyProjectFile)
		if err != nil || !ok {
			return nil, err
		}
	}

	var (
		item = &manifest{}
		meta toml.MetaData
	)

	if file == ManifestFile {
		meta, err = toml.Decode(string(data), item)
	} else {
		item, meta, err = decodePyProject(data)
	}

	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", file, err)
	}

	if item == nil {
		return nil, nil
	}

	envs := map[string]environment{
		DefaultEnvName: {},
	}

	for name, prim := range item.Environments {
		var env environment

		err := meta.PrimitiveDecode(prim, &env.Features)
		if err != nil {
			err := meta.PrimitiveDecode(prim, &env)
			if err != nil {
				return nil, fmt.Errorf("parse %s: environment %q: %w", ManifestFile, name, err)
			}
		}

		envs[name] = env
	}

	files := map[string]string{
		file: string(data),
	}

	lock, ok, err := detect.ReadFile(fsys, LockFile)
	if err != nil {
		return nil, err
	}

	var lockFile string

	if ok {
		files[LockFile] = string(lock)
		lockFile = LockFile
	}

	names := slices.Sorted(maps.Keys(envs))
	names = slices.DeleteFunc(names, func(name string) bool {
		return name == DefaultEnvName
	})
	names = append([]string{DefaultEnvName}, names...)

	results := make([]detect.Result, 0, len(names))

	for _, name := range names {
		env := envs[name]

		features := []feature{
			env.feature,
		}

		if !env.NoDefaultFeature {
			features = append(features, item.feature)
		}

		for _, f := range env.Features {
			features = append(features, item.Feature[f])
		}

		var envName string
		if name != DefaultEnvName {
			envName = name
		}

		results = append(results, detect.Result{
			Group:    detect.GroupOverlay,
			Name:     Name,
			Source:   source,
			Files:    maps.Clone(files),
			LockFile: lockFile,
			EnvName:  envName,
			Provides: provides(features),
		})
	}

	return results, nil
}

// decodePyProject reads the [tool.pixi] manifest of pyproject.toml, with
// the project's dependencies and python added to the default feature as
// pixi adds them. It returns a nil manifest without [tool.pixi].
func decodePyProject(data []byte) (*manifest, toml.MetaData, error) {
	var val pyproject

	meta, err := toml.Decode(string(data), &val)
	if err != nil || val.Tool.Pixi == nil {
		if err != nil {
			return nil, meta, fmt.Errorf("decode: %w", err)
		}

		return nil, meta, nil
	}

	m := val.Tool.Pixi
	if m.PypiDependencies == nil {
		m.PypiDependencies = make(map[string]toml.Primitive)
	}

	for _, req := range val.Project.Dependencies {
		if match := requirementName.FindStringSubmatch(req); match != nil {
			m.PypiDependencies[match[1]] = toml.Primitive{}
		}
	}

	if m.Dependencies == nil {
		m.Dependencies = make(map[string]toml.Primitive)
	}

	if _, ok := m.Dependencies["python"]; !ok && val.Project.RequiresPython != "" {
		m.Dependencies["python"] = toml.Primitive{}
	}

	return m, meta, nil
}

// provides returns, sorted, the tools the dependencies of features install
// on linux-64, under the names the other detectors use.
func provides(features []feature) []string {
	tools := make(set.Set[string])

	add := func(deps dependencies) {
		for name := range deps.Dependencies {
			tools.Insert(cmp.Or(toolNames[name], name))
		}

		for name := range deps.PypiDependencies {
			tools.Insert(pypiSeparators.ReplaceAllString(strings.ToLower(name), "-"))
		}
	}
	for _, f := range features {
		add(f.dependencies)

		for _, selector := range linuxSelectors {
			add(f.Target[selector])
		}
	}

	if len(tools) == 0 {
		return nil
	}

	return slices.Sorted(tools.All())
}
