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

	"github.com/nekomeowww/rc/enva/pkg/detect"
)

const (
	// Name is the toolchain name, also the overlay kind and the name of the
	// detected overlay.
	Name = "pixi"
	// ManifestFile is the manifest a pixi overlay is built from.
	ManifestFile = "pixi.toml"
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

// Detector reports a pixi overlay for each environment of pixi.toml, the
// implicit default environment included, holding pixi.toml and pixi.lock
// when the repository has one. Each overlay lists the tools its environment
// provides.
type Detector struct{}

// Name returns the detector name.
func (Detector) Name() string {
	return Name
}

// Detect reads pixi.toml and pixi.lock from the repository root.
func (Detector) Detect(_ context.Context, fsys fs.FS) ([]detect.Result, error) {
	data, ok, err := detect.ReadFile(fsys, ManifestFile)
	if err != nil || !ok {
		return nil, err
	}

	var m manifest
	md, err := toml.Decode(string(data), &m)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", ManifestFile, err)
	}

	envs := map[string]environment{
		DefaultEnvName: {},
	}
	for name, prim := range m.Environments {
		var env environment
		if err := md.PrimitiveDecode(prim, &env.Features); err != nil {
			if err := md.PrimitiveDecode(prim, &env); err != nil {
				return nil, fmt.Errorf("parse %s: environment %q: %w", ManifestFile, name, err)
			}
		}
		envs[name] = env
	}

	files := map[string]string{
		ManifestFile: string(data),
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
			features = append(features, m.feature)
		}
		for _, f := range env.Features {
			features = append(features, m.Feature[f])
		}

		var envName string
		if name != DefaultEnvName {
			envName = name
		}
		results = append(results, detect.Result{
			Group:    detect.GroupOverlay,
			Name:     Name,
			Source:   ManifestFile,
			Files:    maps.Clone(files),
			LockFile: lockFile,
			EnvName:  envName,
			Provides: provides(features),
		})
	}

	return results, nil
}

// provides returns, sorted, the tools the dependencies of features install
// on linux-64, under the names the other detectors use.
func provides(features []feature) []string {
	tools := make(map[string]struct{})
	add := func(deps dependencies) {
		for name := range deps.Dependencies {
			tools[cmp.Or(toolNames[name], name)] = struct{}{}
		}
		for name := range deps.PypiDependencies {
			tools[pypiSeparators.ReplaceAllString(strings.ToLower(name), "-")] = struct{}{}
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

	return slices.Sorted(maps.Keys(tools))
}
