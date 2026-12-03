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
	"io/fs"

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

// Detect runs every detector of Detectors over fsys, the repository root.
// A failing detector does not stop the others: Detect returns the results
// of those that succeeded together with the joined errors of those that
// failed. See detect.Registry.Run for the order of the results.
func Detect(ctx context.Context, fsys fs.FS) (detect.Results, error) {
	reg, err := detect.NewRegistry(Detectors()...)
	if err != nil {
		return nil, err
	}

	return reg.Run(ctx, fsys)
}
