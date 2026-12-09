// Package plan lists what a repository's projects install, so each can be
// cached as an artifact of its own and reused by every checkout that needs
// the same thing.
//
// Compute detects every project directory, nested ones included, and
// returns its Units: the toolchains a project asks for, which projects
// share, and the environments that belong to one project, such as a pixi
// environment, a uv virtual environment, or a pnpm store. Each Unit names
// the files its install reads by digest, so a cache key can be computed
// without the files, and reports whether the install needs the project's
// source and whether its result depends on the checkout path. Keys,
// storage, and when to rebuild belong to the caller.
package plan

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path"
	"slices"

	"github.com/opencontainers/go-digest"
	"github.com/samber/lo"

	"github.com/nekomeowww/rc/enva/pkg/detect"
	"github.com/nekomeowww/rc/enva/pkg/envspec"
	"github.com/nekomeowww/rc/enva/pkg/toolchains"
	"github.com/nekomeowww/rc/enva/pkg/toolchains/pixi"
)

// Option configures Compute.
type Option func(*options)

type options struct {
	platform envspec.PlatformSpec
}

// WithPlatform sets the platform the units install for. Tools a repository
// limits to other platforms are left out. Without it the platform is
// linux/amd64.
func WithPlatform(platform envspec.PlatformSpec) Option {
	return func(o *options) {
		o.platform = platform
	}
}

// Compute returns the units the projects of fsys, the repository root,
// install: the root project and every project WalkNestedDirs of package
// toolchains finds below it. Units are ordered by directory, the root
// first, then toolchains before project environments, then by kind and
// name.
//
// A failing detector or an unreadable manifest does not stop the others:
// Compute returns the units it planned together with the joined errors.
func Compute(ctx context.Context, fsys fs.FS, opts ...Option) ([]Unit, error) {
	optsItem := options{
		platform: envspec.PlatformSpec{
			OS:   envspec.OSLinux,
			Arch: envspec.ArchAMD64,
		},
	}
	for _, opt := range opts {
		opt(&optsItem)
	}

	results, err := toolchains.Detect(ctx, fsys)
	errs := []error{
		err,
	}

	var units []Unit

	byDir := lo.GroupBy(results, func(r detect.Result) string {
		return r.Dir
	})
	for _, dir := range slices.Sorted(maps.Keys(byDir)) {
		found, err := computeToolUnits(fsys, dir, byDir[dir], optsItem.platform)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", cmp.Or(dir, "."), err))
		}

		units = append(units, found...)

		for _, r := range byDir[dir].FilterByGroup(detect.GroupOverlay) {
			// TODO: plan proto overlays once a proto toolchain has an
			// installer that takes a target path; mise installs the same
			// tools today.
			if r.Name != pixi.Name {
				continue
			}

			u, err := newPixiUnit(r)
			if err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", cmp.Or(dir, "."), err))
				continue
			}

			units = append(units, u)
		}
	}

	dirs := []string{
		"",
	}
	err = toolchains.WalkNestedDirs(fsys, func(dir string) error {
		dirs = append(dirs, dir)
		return nil
	})
	errs = append(errs, err)

	for _, dir := range dirs {
		for _, compute := range []func(fs.FS, string) (*Unit, error){
			computePNPMUnit,
			computeUVUnit,
		} {
			u, err := compute(fsys, dir)
			if err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", cmp.Or(dir, "."), err))
				continue
			}

			if u != nil {
				units = append(units, *u)
			}
		}
	}

	for i, u := range units {
		units[i].Requires = resolveRequires(units, u.Dir, requiredTools[u.Kind])
	}

	slices.SortFunc(units, func(a, b Unit) int {
		return cmp.Or(
			cmp.Compare(a.Dir, b.Dir),
			cmp.Compare(a.Kind.Layer(), b.Kind.Layer()),
			cmp.Compare(a.Kind, b.Kind),
			cmp.Compare(a.Name, b.Name),
		)
	})

	return units, errors.Join(errs...)
}

// requiredTools lists, by kind, the tools a unit's install runs with.
var requiredTools = map[UnitKind][]string{
	UnitKindUV: {
		"python",
		"uv",
	},
	UnitKindPNPM: {
		"node",
		"pnpm",
	},
}

// resolveRequires returns the IDs of the tool units named tools, each from
// dir or the nearest directory above it with a tool unit of that name. A
// tool no directory has is left out: the install finds it on PATH.
func resolveRequires(units []Unit, dir string, tools []string) []string {
	var ids []string

	for _, tool := range tools {
		for d := dir; ; d = parentDir(d) {
			i := slices.IndexFunc(units, func(u Unit) bool {
				return u.Kind == UnitKindTool && u.Dir == d && u.Tool() == tool
			})
			if i >= 0 {
				ids = append(ids, units[i].ID())
				break
			}

			if d == "" {
				break
			}
		}
	}

	return ids
}

// parentDir returns the directory above the slash-separated dir, empty for
// the root.
func parentDir(dir string) string {
	parent := path.Dir(dir)
	if parent == "." {
		return ""
	}

	return parent
}

// digestInputs returns, by name, the digests of the files among names,
// relative to the slash-separated dir, that exist in fsys; nil when none
// does.
func digestInputs(fsys fs.FS, dir string, names ...string) (map[string]string, error) {
	inputs := make(map[string]string)

	for _, name := range names {
		data, ok, err := detect.ReadFile(fsys, path.Join(dir, name))
		if err != nil {
			return nil, err
		}

		if ok {
			inputs[name] = digest.FromBytes(data).String()
		}
	}

	if len(inputs) == 0 {
		return nil, nil
	}

	return inputs, nil
}
