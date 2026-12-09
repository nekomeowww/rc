// Package elixir detects Elixir projects: the elixir tool and the Erlang/OTP
// it runs on.
package elixir

import (
	"context"
	"io/fs"
	"regexp"
	"strings"

	"deps.dev/util/semver"

	"github.com/nekomeowww/rc/enva/pkg/detect"
	"github.com/nekomeowww/rc/enva/pkg/toolchains/versionfile"
	"github.com/nekomeowww/rc/enva/pkg/toolchains/versionrange"
)

const (
	// Name is the toolchain name, also the elixir tool it reports.
	Name = "elixir"
	// ErlangName is the Erlang/OTP tool.
	ErlangName = "erlang"
	// MixFile is the Mix project file.
	MixFile = "mix.exs"
	// VersionFile is the Elixir version file railpack reads.
	VersionFile = ".elixir-version"
	// ExenvVersionFile is the exenv version file mise reads.
	ExenvVersionFile = ".exenv-version"
	// ErlangVersionFile is the Erlang version file railpack reads.
	ErlangVersionFile = ".erlang-version"
)

// Default versions, ported from railpack.
// Source: https://github.com/railwayapp/railpack/blob/v0.45.0/core/providers/elixir/elixir.go#L20-L21
// License: MIT, see enva/third_party/railpack/LICENSE.
const (
	DefaultVersion       = "1.18"
	DefaultErlangVersion = "27.3"
)

// compatibleOTP maps an Elixir minor version to the newest Erlang/OTP major
// it supports.
// Source: https://github.com/railwayapp/railpack/blob/v0.45.0/core/providers/elixir/elixir.go#L282-L317
// Reference: https://hexdocs.pm/elixir/compatibility-and-deprecations.html#between-elixir-and-erlang-otp
// License: MIT, see enva/third_party/railpack/LICENSE.
var compatibleOTP = map[string]string{
	"1.0":  "18",
	"1.1":  "18",
	"1.2":  "19",
	"1.3":  "19",
	"1.4":  "20",
	"1.5":  "20",
	"1.6":  "21",
	"1.7":  "22",
	"1.8":  "22",
	"1.9":  "22",
	"1.10": "23",
	"1.11": "24",
	"1.12": "24",
	"1.13": "25",
	"1.14": "26",
	"1.15": "26",
	"1.16": "26",
	"1.17": "27",
	"1.18": "27",
	"1.19": "28",
	"1.20": "29",
}

// mixPattern matches the elixir requirement of a Mix project, such as
// `elixir: "~> 1.15"`.
//
// NOTICE: mix.exs is Elixir code, and no Go library evaluates it, so the
// requirement is matched as text, as railpack and new-dockerfile do.
// Source: https://github.com/railwayapp/railpack/blob/v0.45.0/core/providers/elixir/elixir.go#L189
var mixPattern = regexp.MustCompile(`elixir:\s*"([^"]*)"`)

// Detector reports the elixir and erlang tools when the repository has
// mix.exs or an Elixir version file.
//
// The elixir version comes from, in order: .exenv-version and
// .elixir-version, the mix.exs requirement resolved to its lowest allowed
// minor version, then DefaultVersion. The erlang version comes from
// .erlang-version, an "-otp-<major>" suffix of the elixir version, the
// newest OTP the elixir version supports, then DefaultErlangVersion.
// Source: https://github.com/railwayapp/railpack/blob/v0.45.0/core/providers/elixir/elixir.go#L191-L245
// Source: https://github.com/flexstack/new-dockerfile/blob/v0.5.2/runtime/elixir.go#L25-L37
// License: MIT, see enva/third_party/railpack/LICENSE.
type Detector struct{}

// Name returns the detector name.
func (Detector) Name() string {
	return Name
}

// Detect reads mix.exs and the version files from the repository root.
func (Detector) Detect(_ context.Context, fsys fs.FS) ([]detect.Result, error) {
	signal, err := detect.FindFirst(fsys, MixFile, ExenvVersionFile, VersionFile)
	if err != nil || signal == "" {
		return nil, err
	}

	var sources []detect.VersionSource

	for _, name := range []string{
		ExenvVersionFile,
		VersionFile,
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

	mix, _, err := detect.ReadFile(fsys, MixFile)
	if err != nil {
		return nil, err
	}

	var requirement string
	if match := mixPattern.FindStringSubmatch(string(mix)); match != nil {
		// Elixir requirements share the RubyGems "~>" semantics.
		requirement = versionrange.Installable(semver.RubyGems, match[1], versionrange.WithParts(2))
	}

	tool := detect.Tool(Name, append(sources,
		detect.VersionSource{
			Version: requirement,
			Source:  MixFile + " > elixir",
		},
		detect.VersionSource{
			Version: DefaultVersion,
			Source:  signal,
		},
	)...)

	erlangVersion, err := versionfile.Read(fsys, ErlangVersionFile)
	if err != nil {
		return nil, err
	}

	_, otp, _ := strings.Cut(tool.Version, "-otp-")

	return []detect.Result{
		tool,
		detect.Tool(ErlangName,
			detect.VersionSource{
				Version: erlangVersion,
				Source:  ErlangVersionFile,
			},
			detect.VersionSource{
				Version: versionfile.FindNumber(otp),
				Source:  tool.Source,
			},
			detect.VersionSource{
				Version: compatibleOTP[minorOf(tool.Version)],
				Source:  tool.Source,
			},
			detect.VersionSource{
				Version: DefaultErlangVersion,
				Source:  signal,
			},
		),
	}, nil
}

// minorOf returns the "<major>.<minor>" of version, such as "1.15" for
// "1.15.7-otp-26", or an empty string.
func minorOf(version string) string {
	parts := strings.Split(versionfile.FindNumber(version), ".")
	if len(parts) < 2 {
		return ""
	}

	return parts[0] + "." + parts[1]
}
