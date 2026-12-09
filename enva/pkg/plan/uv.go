package plan

import (
	"fmt"
	"io/fs"
	"path"

	"github.com/BurntSushi/toml"

	"github.com/nekomeowww/rc/enva/pkg/detect"
	"github.com/nekomeowww/rc/enva/pkg/toolchains/python"
)

// uvConfigFile holds uv settings next to pyproject.toml.
// Reference: https://docs.astral.sh/uv/concepts/configuration-files/
const uvConfigFile = "uv.toml"

// uvProject is the part of pyproject.toml that decides whether uv sync
// installs from the project's directory.
// Reference: https://docs.astral.sh/uv/concepts/projects/config/#project-packaging
// Reference: https://docs.astral.sh/uv/concepts/projects/dependencies/#dependency-sources
type uvProject struct {
	BuildSystem map[string]any `toml:"build-system"`
	Tool        struct {
		UV struct {
			Package   *bool          `toml:"package"`
			Workspace map[string]any `toml:"workspace"`
			Sources   map[string]any `toml:"sources"`
		} `toml:"uv"`
	} `toml:"tool"`
}

// computeUVUnit returns the UnitKindUV unit of the uv project in the
// slash-separated dir, or nil when the directory has no uv.lock.
//
// uv sync installs the project itself, workspace members, and path
// sources as editable packages whose .pth files record the checkout path,
// so such a project needs the source and is path dependent. A virtual
// project whose dependencies all come from an index needs neither.
func computeUVUnit(fsys fs.FS, dir string) (*Unit, error) {
	inputs, err := digestInputs(fsys, dir,
		python.ProjectFile,
		python.UVLockFile,
		python.VersionFile,
		uvConfigFile,
	)
	if err != nil {
		return nil, err
	}

	if _, ok := inputs[python.UVLockFile]; !ok {
		return nil, nil
	}

	var project uvProject

	data, _, err := detect.ReadFile(fsys, path.Join(dir, python.ProjectFile))
	if err != nil {
		return nil, err
	}

	if _, err := toml.Decode(string(data), &project); err != nil {
		return nil, fmt.Errorf("parse %s: %w", python.ProjectFile, err)
	}

	uv := project.Tool.UV

	packaged := project.BuildSystem != nil

	if uv.Package != nil {
		packaged = *uv.Package
	}

	local := packaged || uv.Workspace != nil || hasLocalSource(uv.Sources)

	return &Unit{
		Kind:          UnitKindUV,
		Dir:           dir,
		Inputs:        inputs,
		LockFile:      python.UVLockFile,
		NeedsSource:   local,
		PathDependent: local,
	}, nil
}

// hasLocalSource reports whether a [tool.uv.sources] entry installs a
// package from a path or a workspace member. An entry is a table, or a
// list of tables with markers.
func hasLocalSource(sources map[string]any) bool {
	isLocal := func(source any) bool {
		table, ok := source.(map[string]any)
		return ok && (table["path"] != nil || table["workspace"] != nil)
	}
	for _, source := range sources {
		if isLocal(source) {
			return true
		}

		list, _ := source.([]map[string]any)
		for _, s := range list {
			if isLocal(s) {
				return true
			}
		}
	}

	return false
}
