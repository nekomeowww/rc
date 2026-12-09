// Package toolchains lists every toolchain detector and runs them over a
// repository.
//
// Each toolchain lives in its own subpackage with its detector and the file
// names it owns, and file formats several toolchains read (package.json,
// .tool-versions, plain version files) have packages of their own. To
// support a new toolchain, add a subpackage whose Detector implements
// detect.Detector and list it in Detectors.
package toolchains

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"

	"github.com/nekomeowww/rc/enva/pkg/detect"
	"github.com/nekomeowww/rc/enva/pkg/toolchains/bun"
	"github.com/nekomeowww/rc/enva/pkg/toolchains/cpp"
	"github.com/nekomeowww/rc/enva/pkg/toolchains/deno"
	"github.com/nekomeowww/rc/enva/pkg/toolchains/dotnet"
	"github.com/nekomeowww/rc/enva/pkg/toolchains/elixir"
	"github.com/nekomeowww/rc/enva/pkg/toolchains/gleam"
	"github.com/nekomeowww/rc/enva/pkg/toolchains/golang"
	"github.com/nekomeowww/rc/enva/pkg/toolchains/java"
	"github.com/nekomeowww/rc/enva/pkg/toolchains/mise"
	"github.com/nekomeowww/rc/enva/pkg/toolchains/node"
	"github.com/nekomeowww/rc/enva/pkg/toolchains/php"
	"github.com/nekomeowww/rc/enva/pkg/toolchains/pixi"
	"github.com/nekomeowww/rc/enva/pkg/toolchains/proto"
	"github.com/nekomeowww/rc/enva/pkg/toolchains/python"
	"github.com/nekomeowww/rc/enva/pkg/toolchains/ruby"
	"github.com/nekomeowww/rc/enva/pkg/toolchains/rust"
	"github.com/nekomeowww/rc/enva/pkg/toolchains/zig"
)

// Detectors returns every toolchain detector in precedence order. When two
// detectors report the same tool, the earlier one wins, so the mise
// configuration, which pins exact versions, comes before the language
// detectors, and elixir's Erlang/OTP choice comes before gleam's.
//
// The language detectors port the offline detection of railpack's
// providers and new-dockerfile's runtimes. railpack itself is not a
// dependency: its build planner resolves versions by running the mise
// binary, which downloads release indexes, and it plans one language
// provider per repository, so a repository with both go.mod and
// package.json would lose node.
// Reference: https://github.com/railwayapp/railpack/blob/v0.45.0/core/resolver/resolver.go#L71-L120
// Reference: https://github.com/flexstack/new-dockerfile/blob/v0.5.2/runtime/main.go
func Detectors() []detect.Detector {
	return []detect.Detector{
		pixi.Detector{},
		proto.Detector{},
		mise.Detector{},
		node.Detector{},
		bun.Detector{},
		deno.Detector{},
		golang.Detector{},
		python.Detector{},
		ruby.Detector{},
		rust.Detector{},
		java.Detector{},
		php.Detector{},
		elixir.Detector{},
		gleam.Detector{},
		dotnet.Detector{},
		zig.Detector{},
		cpp.Detector{},
	}
}

// NestedDetectors returns the detectors Detect runs in the directories
// below the repository root. They find projects that set up an environment
// of their own, such as a pixi workspace or a mise configuration in a
// monorepo app; the language detectors stay at the root, where a manifest
// in every package would only repeat the root's tools.
func NestedDetectors() []detect.Detector {
	return []detect.Detector{
		pixi.Detector{},
		proto.Detector{},
		mise.Detector{},
	}
}

// MaxNestedDepth is how many directories below the repository root Detect
// looks for nested projects, enough for layouts such as crates/ports/<name>.
const MaxNestedDepth = 4

// skippedDirs are directories that hold dependencies or build output rather
// than the repository's own projects. Hidden directories, such as .git and
// .pixi, are skipped too.
var skippedDirs = []string{
	"node_modules",
	"target",
	"vendor",
}

// Detect runs every detector of Detectors over fsys, the repository root,
// then the NestedDetectors in each directory WalkNestedDirs visits. A
// nested result has Dir set and comes after the root results, ordered by
// directory; each directory is a project of its own, so its results are
// never merged into the root's.
//
// A failing detector does not stop the others: Detect returns the results
// of those that succeeded together with the joined errors of those that
// failed. See detect.Registry.Run for the order of the results within one
// directory.
func Detect(ctx context.Context, fsys fs.FS) (detect.Results, error) {
	reg, err := detect.NewRegistry(Detectors()...)
	if err != nil {
		return nil, err
	}

	nested, err := detect.NewRegistry(NestedDetectors()...)
	if err != nil {
		return nil, err
	}

	results, err := reg.Run(ctx, fsys)
	errs := []error{
		err,
	}
	err = WalkNestedDirs(fsys, func(dir string) error {
		sub, err := fs.Sub(fsys, dir)
		if err != nil {
			return fmt.Errorf("sub: %w", err)
		}

		found, err := nested.Run(ctx, sub)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", dir, err))
		}

		for _, r := range found {
			r.Dir = dir
			results = append(results, r)
		}

		return nil
	})

	return results, errors.Join(append(errs, err)...)
}

// WalkNestedDirs calls fn, in lexical order, with the slash-separated path
// of each directory up to MaxNestedDepth below the root of fsys, the
// directories that can hold a nested project. It skips hidden directories
// and skippedDirs, and stops at the first error fn returns.
func WalkNestedDirs(fsys fs.FS, fn func(dir string) error) error {
	wrapErr := fs.WalkDir(fsys, ".", func(dir string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() || dir == "." {
			return err
		}

		if strings.HasPrefix(d.Name(), ".") || slices.Contains(skippedDirs, d.Name()) {
			return fs.SkipDir
		}

		if strings.Count(dir, "/")+1 > MaxNestedDepth {
			return fs.SkipDir
		}

		return fn(dir)
	})
	if wrapErr != nil {
		return fmt.Errorf("walk dir: %w", wrapErr)
	}

	return nil
}
