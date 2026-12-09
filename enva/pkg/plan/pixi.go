package plan

import (
	"cmp"
	"fmt"
	"strings"

	"github.com/BurntSushi/toml"
	"github.com/opencontainers/go-digest"

	"github.com/nekomeowww/rc/enva/pkg/detect"
	"github.com/nekomeowww/rc/enva/pkg/toolchains/pixi"
)

// newPixiUnit returns the UnitKindPixi unit of the pixi environment r, an
// overlay result of the pixi detector, keyed by the manifest and lockfile
// r holds.
//
// A pixi environment is always path dependent: pixi names a detached
// environment after the manifest path and records the project root in its
// activation. It needs the source when a dependency is installed from a
// path, such as the project itself as an editable PyPI package.
// Reference: https://github.com/prefix-dev/pixi/blob/v0.86.0/docs/reference/pixi_configuration.md#detached-environments
func newPixiUnit(r detect.Result) (Unit, error) {
	unit := Unit{
		Kind:          UnitKindPixi,
		Dir:           r.Dir,
		Name:          cmp.Or(r.EnvName, pixi.DefaultEnvName),
		Inputs:        make(map[string]string, len(r.Files)),
		LockFile:      r.LockFile,
		PathDependent: true,
	}
	for name, content := range r.Files {
		unit.Inputs[name] = digest.FromString(content).String()
	}

	manifest, ok := r.Files[pixi.ManifestFile]

	file := pixi.ManifestFile

	if !ok {
		manifest, file = r.Files[pixi.PyProjectFile], pixi.PyProjectFile
	}

	var table map[string]any

	_, err := toml.Decode(manifest, &table)
	if err != nil {
		return Unit{}, fmt.Errorf("parse %s: %w", file, err)
	}

	if file == pixi.PyProjectFile {
		tool, _ := table["tool"].(map[string]any)
		table, _ = tool["pixi"].(map[string]any)
	}

	unit.NeedsSource = hasPathDependency(table)

	return unit, nil
}

// hasPathDependency reports whether a dependency table anywhere in the
// pixi manifest table, such as [pypi-dependencies] or
// [feature.<name>.target.<platform>.dependencies], installs a dependency
// from a path.
// Reference: https://github.com/prefix-dev/pixi/blob/v0.86.0/docs/reference/pixi_manifest.md#pypi-dependencies
func hasPathDependency(table map[string]any) bool {
	for key, value := range table {
		value, ok := value.(map[string]any)
		if !ok {
			continue
		}

		if !strings.HasSuffix(key, "dependencies") {
			if hasPathDependency(value) {
				return true
			}

			continue
		}

		for _, spec := range value {
			if spec, ok := spec.(map[string]any); ok && spec["path"] != nil {
				return true
			}
		}
	}

	return false
}
