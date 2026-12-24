package plan

import (
	"io/fs"
	"slices"
	"strings"

	"github.com/nekomeowww/rc/enva/pkg/detect"
	"github.com/nekomeowww/rc/enva/pkg/envspec"
	"github.com/nekomeowww/rc/enva/pkg/toolchains/mise"
	"github.com/nekomeowww/rc/enva/pkg/toolchains/rust"
	"github.com/nekomeowww/rc/enva/pkg/toolchains/toolversions"
	"golang.org/x/exp/collection/set"
)

// miseLockFile is the lockfile mise writes next to its configuration.
// Reference: https://github.com/jdx/mise/blob/v2026.12.2/docs/dev-tools/mise-lock.md
const miseLockFile = "mise.lock"

// computeToolUnits returns a UnitKindTool unit for each tool the results of
// the slash-separated dir ask for on platform. A tool an overlay of the
// directory provides is left out, and so is a second tool of the same name,
// as envspec.NewFromDetection leaves them out.
//
// A tool that a mise plugin of the repository installs, or whose version
// mise resolves, possibly with a template that runs code, is scoped to the
// project and keyed by the directory's mise configuration. The rust
// toolchain is keyed by its toolchain file, which names the components and
// targets to install with it.
//
// NOTICE: a mise template can read any file, such as `exec(command='cat
// .go-version')`, and only the mise configuration is an input; such a
// file's change keeps the key until the configuration changes too.
//
// TODO: install the extra versions a .tool-versions line lists after the
// active one; only the active version is a unit until a project needs the
// others.
func computeToolUnits(fsys fs.FS, dir string, results detect.Results, platform envspec.PlatformSpec) ([]Unit, error) {
	platforms := []string{
		platform.OS.String(),
		platform.OS.String() + "/" + platform.Arch.String(),
	}
	plugins := make(set.Set[string])

	for _, r := range results.FilterByGroup(detect.GroupToolManager) {
		for name := range r.Plugins {
			plugins.Insert(name)
		}
	}

	configFiles := append(slices.Clone(mise.ConfigFiles), toolversions.File, miseLockFile)

	var units []Unit

	seen := make(set.Set[string])

	for _, res := range results.FilterByGroup(detect.GroupTool) {
		if res.Ignored != "" {
			continue
		}

		if len(res.Platforms) > 0 && !slices.ContainsFunc(res.Platforms, func(p string) bool {
			return slices.Contains(platforms, p)
		}) {
			continue
		}

		unit := Unit{
			Kind:          UnitKindTool,
			Dir:           dir,
			Name:          res.Name,
			Version:       res.Version,
			ProjectScoped: res.ResolvedAtBuild || plugins.Contains(res.Name),
		}
		if seen.Contains(unit.Tool()) {
			continue
		}

		seen.Insert(unit.Tool())

		var inputs []string

		switch {
		case unit.ProjectScoped:
			inputs = configFiles
			// A version file mise reads for the tool, such as .nvmrc, is
			// named as the source.
			if file, _, _ := strings.Cut(res.Source, " > "); !slices.Contains(inputs, file) {
				inputs = append(slices.Clone(inputs), file)
			}
		case unit.Tool() == rust.Name:
			inputs = []string{
				rust.ToolchainFile,
				rust.LegacyToolchainFile,
			}
		}

		digests, err := digestInputs(fsys, dir, inputs...)
		if err != nil {
			return units, err
		}

		unit.Inputs = digests
		units = append(units, unit)
	}

	return units, nil
}
