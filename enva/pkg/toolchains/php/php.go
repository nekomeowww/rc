// Package php detects PHP projects.
package php

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"strings"

	"deps.dev/util/semver"

	"github.com/nekomeowww/rc/enva/pkg/detect"
	"github.com/nekomeowww/rc/enva/pkg/toolchains/versionrange"
)

const (
	// Name is the toolchain name, also the tool it reports.
	Name = "php"
	// ComposerFile is the Composer manifest.
	ComposerFile = "composer.json"
	// IndexFile is a PHP entry point at the repository root.
	IndexFile = "index.php"
	// DefaultVersion is the php version when the repository asks for none.
	// Source: https://github.com/railwayapp/railpack/blob/v0.45.0/core/providers/php/php.go#L23
	DefaultVersion = "8.4"
)

// composer is the part of composer.json the detector reads.
// Reference: https://getcomposer.org/doc/04-schema.md#require
type composer struct {
	Require map[string]string `json:"require"`
}

// Detector reports the php tool when the repository has composer.json or
// index.php, as railpack and new-dockerfile detect PHP. The version is the
// lowest minor version composer.json require.php allows, then
// DefaultVersion.
//
// NOTICE: Composer itself is not reported. railpack copies it from the
// composer image, and the mise registry has no composer tool to install.
// Source: https://github.com/railwayapp/railpack/blob/v0.45.0/core/providers/php/php.go#L60-L63
// Source: https://github.com/railwayapp/railpack/blob/v0.45.0/core/providers/php/php.go#L509-L520
// Source: https://github.com/flexstack/new-dockerfile/blob/v0.5.2/runtime/php.go#L180-L255
// License: MIT, see enva/third_party/railpack/LICENSE and
// enva/third_party/new-dockerfile/LICENSE.
type Detector struct{}

// Name returns the detector name.
func (Detector) Name() string {
	return Name
}

// Detect reads composer.json from the repository root.
func (Detector) Detect(_ context.Context, fsys fs.FS) ([]detect.Result, error) {
	signal, err := detect.FindFirst(fsys, ComposerFile, IndexFile)
	if err != nil || signal == "" {
		return nil, err
	}

	data, ok, err := detect.ReadFile(fsys, ComposerFile)
	if err != nil {
		return nil, err
	}

	var manifest composer
	if ok {
		err := json.Unmarshal(data, &manifest)
		if err != nil {
			return nil, fmt.Errorf("parse %s: %w", ComposerFile, err)
		}
	}

	version, _ := versionrange.Resolve(semver.NPM, npmConstraint(manifest.Require[Name]), versionrange.WithParts(2))

	return []detect.Result{
		detect.Tool(Name,
			detect.VersionSource{
				Version: version,
				Source:  ComposerFile + " > require > php",
			},
			detect.VersionSource{
				Version: DefaultVersion,
				Source:  signal,
			},
		),
	}, nil
}

// npmConstraint rewrites a Composer version constraint in npm syntax, which
// differs only in its separators: Composer joins alternatives with "|" or
// "||" and requirements with "," or a space, npm with "||" and a space.
//
// WORKAROUND: Composer constraints are matched with the npm grammar.
// Root cause: deps.dev/util/semver declares a Composer system, but
// ParseConstraint panics with an index out of range for it, because its
// token table has no Composer entry.
// Reference: https://github.com/google/deps.dev/blob/319c5d33029f43811d1516f3b0e4c708eb7f0b61/util/semver/token.go#L195
// Reference: https://getcomposer.org/doc/articles/versions.md#writing-version-constraints
// Remove when: semver.Composer.ParseConstraint parses "^8.2" without
// panicking.
func npmConstraint(constraint string) string {
	constraint = strings.ReplaceAll(constraint, "||", "|")
	constraint = strings.ReplaceAll(constraint, "|", " || ")

	return strings.ReplaceAll(constraint, ",", " ")
}
