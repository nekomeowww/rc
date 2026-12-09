// Package ruby detects Ruby projects.
package ruby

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
	// Name is the toolchain name, also the tool it reports.
	Name = "ruby"
	// GemfileFile is the Bundler dependency file.
	GemfileFile = "Gemfile"
	// GemfileLockFile is the Bundler lockfile.
	GemfileLockFile = "Gemfile.lock"
	// VersionFile is the rbenv and chruby version file.
	VersionFile = ".ruby-version"
	// DefaultVersion is the ruby version when the repository asks for none.
	// Source: https://github.com/railwayapp/railpack/blob/v0.45.0/core/providers/ruby/ruby.go#L19
	DefaultVersion = "3.4"
)

// Files mark a Ruby project, as railpack and new-dockerfile detect it, and
// the version file mise reads.
// Source: https://github.com/railwayapp/railpack/blob/v0.45.0/core/providers/ruby/ruby.go#L32-L35
// Source: https://github.com/flexstack/new-dockerfile/blob/v0.5.2/runtime/ruby.go#L25-L41
var Files = []string{
	GemfileFile,
	GemfileLockFile,
	VersionFile,
	"Rakefile",
	"config.ru",
	"config/environment.rb",
}

// Detector reports the ruby tool when the repository has one of Files. The
// version comes from, in order: .ruby-version and the Gemfile ruby
// directive, which mise reads, then the RUBY VERSION section of
// Gemfile.lock, which railpack falls back to, then DefaultVersion.
// Source: https://github.com/railwayapp/railpack/blob/v0.45.0/core/providers/ruby/ruby.go#L250-L270
// Source: https://github.com/jdx/mise/blob/v2026.12.2/src/plugins/core/ruby.rs#L945-L961
// License: MIT, see enva/third_party/railpack/LICENSE and
// enva/third_party/mise/LICENSE.
type Detector struct{}

// Name returns the detector name.
func (Detector) Name() string {
	return Name
}

// Detect reads Ruby's files from the repository root.
func (Detector) Detect(_ context.Context, fsys fs.FS) ([]detect.Result, error) {
	signal, err := detect.FindFirst(fsys, Files...)
	if err != nil || signal == "" {
		return nil, err
	}

	versionFile, err := versionfile.Read(fsys, VersionFile)
	if err != nil {
		return nil, err
	}

	gemfile, _, err := detect.ReadFile(fsys, GemfileFile)
	if err != nil {
		return nil, err
	}

	lock, _, err := detect.ReadFile(fsys, GemfileLockFile)
	if err != nil {
		return nil, err
	}

	return []detect.Result{
		detect.Tool(Name,
			detect.VersionSource{
				Version: strings.TrimPrefix(strings.TrimPrefix(versionFile, "ruby-"), "v"),
				Source:  VersionFile,
			},
			detect.VersionSource{
				Version: gemfileVersion(string(gemfile)),
				Source:  GemfileFile + " > ruby",
			},
			detect.VersionSource{
				Version: lockVersion(string(lock)),
				Source:  GemfileLockFile + " > RUBY VERSION",
			},
			detect.VersionSource{
				Version: DefaultVersion,
				Source:  signal,
			},
		),
	}, nil
}

var quoted = regexp.MustCompile(`['"]([^'"]*)['"]`)

// gemfileVersion returns the version of the first `ruby "<version>"` line of
// a Gemfile. A requirement such as "~> 3.2" resolves to its lowest allowed
// minor version.
//
// Ported in part from gemfile_ruby_directive and parse_gemfile_contents in
// mise.
// Source: https://github.com/jdx/mise/blob/v2026.12.2/src/plugins/core/ruby_common.rs#L131-L165
// License: MIT, see enva/third_party/mise/LICENSE.
// NOTICE: mise also reads an engine (`engine: "jruby"`) and a `file:`
// option. rc installs CRuby only, and a `file:` option names .ruby-version,
// which the detector already reads, so neither is read.
func gemfileVersion(gemfile string) string {
	for line := range strings.Lines(gemfile) {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "ruby ") {
			continue
		}

		match := quoted.FindStringSubmatch(line)
		if match == nil {
			return ""
		}

		return versionrange.Installable(semver.RubyGems, match[1], versionrange.WithParts(2))
	}

	return ""
}

// lockVersion returns the version Bundler records under RUBY VERSION, such
// as "3.1.2" for "ruby 3.1.2p20".
//
// Ported from parseRubyVersionFromGemfileLock in railpack.
// Source: https://github.com/railwayapp/railpack/blob/v0.45.0/core/providers/ruby/ruby.go#L346-L368
// License: MIT, see enva/third_party/railpack/LICENSE.
func lockVersion(lock string) string {
	found := false

	for line := range strings.Lines(lock) {
		line = strings.TrimSpace(line)
		if found {
			return versionfile.FindNumber(line)
		}

		found = line == "RUBY VERSION"
	}

	return ""
}
