// Package rust detects Rust projects.
package rust

import (
	"context"
	"fmt"
	"io/fs"
	"regexp"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/nekomeowww/rc/enva/pkg/detect"
	"github.com/nekomeowww/rc/enva/pkg/toolchains/versionfile"
)

const (
	// Name is the toolchain name, also the tool it reports.
	Name = "rust"
	// ManifestFile is the Cargo manifest.
	ManifestFile = "Cargo.toml"
	// ToolchainFile is the rustup toolchain file.
	ToolchainFile = "rust-toolchain.toml"
	// LegacyToolchainFile is the plain-text rustup toolchain file.
	LegacyToolchainFile = "rust-toolchain"
	// DefaultVersion is the rust version when the repository asks for none.
	// Source: https://github.com/railwayapp/railpack/blob/v0.45.0/core/providers/rust/rust.go#L20
	DefaultVersion = "1.98"
)

// tomlTable matches the [toolchain] table header of a rust-toolchain file
// written in TOML.
var tomlTable = regexp.MustCompile(`(?m)^\s*\[toolchain\]\s*$`)

// versionFiles are the plain version files railpack reads.
var versionFiles = []string{
	".rust-version",
	"rust-version.txt",
}

// editionVersions maps a Rust edition to a release that supports it.
// Source: https://github.com/railwayapp/railpack/blob/v0.45.0/core/providers/rust/rust.go#L323-L342
// Reference: https://doc.rust-lang.org/edition-guide/editions/index.html
// License: MIT, see enva/third_party/railpack/LICENSE.
var editionVersions = map[string]string{
	"2015": "1.30.0",
	"2018": "1.55.0",
	"2021": "1.84.0",
	"2024": "1.85.1",
}

// manifest is the part of Cargo.toml the detector reads. A package key can
// be inherited from the workspace with "key.workspace = true", so the
// package keys hold either a string or that table.
// Reference: https://doc.rust-lang.org/cargo/reference/manifest.html
// Reference: https://doc.rust-lang.org/cargo/reference/workspaces.html#the-package-table
type manifest struct {
	Package struct {
		RustVersion any `toml:"rust-version"`
		Edition     any `toml:"edition"`
	} `toml:"package"`
	Workspace struct {
		Package struct {
			RustVersion string `toml:"rust-version"`
			Edition     string `toml:"edition"`
		} `toml:"package"`
	} `toml:"workspace"`
}

// packageKey returns the value of the package key, or of the workspace
// package key the package inherits, and where it comes from. It does not
// follow a workspace root in another directory.
func packageKey(value any, inherited, key string) detect.VersionSource {
	switch v := value.(type) {
	case string:
		return detect.VersionSource{
			Version: v,
			Source:  ManifestFile + " > package > " + key,
		}
	case map[string]any:
		if v["workspace"] == true {
			return detect.VersionSource{
				Version: inherited,
				Source:  ManifestFile + " > workspace > package > " + key,
			}
		}
	}

	return detect.VersionSource{}
}

// toolchain is the part of rust-toolchain.toml the detector reads. Version
// is the deprecated spelling of Channel.
// Reference: https://rust-lang.github.io/rustup/overrides.html#the-toolchain-file
type toolchain struct {
	Toolchain struct {
		Channel string `toml:"channel"`
		Version string `toml:"version"`
	} `toml:"toolchain"`
}

// Detector reports the rust tool when the repository has Cargo.toml or a
// rustup toolchain file.
//
// The version comes from, in order: the toolchain channel, which rustup and
// mise use, the package rust-version, .rust-version and rust-version.txt, a
// release that supports the package edition, then DefaultVersion. A
// channel such as "stable" or "nightly-2026-01-01" is kept as is, since mise
// installs rustup channels.
// Source: https://github.com/railwayapp/railpack/blob/v0.45.0/core/providers/rust/rust.go#L318-L378
// Source: https://github.com/railwayapp/railpack/blob/v0.45.0/core/providers/rust/rust.go#L607-L630
// Source: https://github.com/jdx/mise/blob/v2026.12.2/src/plugins/core/rust.rs#L1304-L1327
// License: MIT, see enva/third_party/railpack/LICENSE.
type Detector struct{}

// Name returns the detector name.
func (Detector) Name() string {
	return Name
}

// Detect reads Cargo.toml, the toolchain files, and the version files from
// the repository root.
func (Detector) Detect(_ context.Context, fsys fs.FS) ([]detect.Result, error) {
	signal, err := detect.FindFirst(fsys, ManifestFile, ToolchainFile, LegacyToolchainFile)
	if err != nil || signal == "" {
		return nil, err
	}

	var (
		cargo         manifest
		toolchainItem toolchain
		legacyTC      toolchain
	)

	err = decode(fsys, ManifestFile, &cargo)
	if err != nil {
		return nil, err
	}

	err = decode(fsys, ToolchainFile, &toolchainItem)
	if err != nil {
		return nil, err
	}

	// rust-toolchain holds either a bare channel name or the TOML of
	// rust-toolchain.toml; a [toolchain] table tells them apart.
	// Reference: https://rust-lang.github.io/rustup/overrides.html#the-toolchain-file
	data, _, err := detect.ReadFile(fsys, LegacyToolchainFile)
	if err != nil {
		return nil, err
	}

	var legacy string

	if tomlTable.Match(data) {
		err := decode(fsys, LegacyToolchainFile, &legacyTC)
		if err != nil {
			return nil, err
		}
	} else if versions := versionfile.Parse(data); len(versions) > 0 {
		legacy = versions[0]
	}

	rustVersion := packageKey(cargo.Package.RustVersion, cargo.Workspace.Package.RustVersion, "rust-version")
	edition := packageKey(cargo.Package.Edition, cargo.Workspace.Package.Edition, "edition")
	sources := []detect.VersionSource{
		{
			Version: toolchainItem.Toolchain.Channel,
			Source:  ToolchainFile + " > toolchain > channel",
		},
		{
			Version: toolchainItem.Toolchain.Version,
			Source:  ToolchainFile + " > toolchain > version",
		},
		{
			Version: legacyTC.Toolchain.Channel,
			Source:  LegacyToolchainFile + " > toolchain > channel",
		},
		{
			Version: legacyTC.Toolchain.Version,
			Source:  LegacyToolchainFile + " > toolchain > version",
		},
		{
			Version: legacy,
			Source:  LegacyToolchainFile,
		},
		{
			Version: versionfile.FindNumber(rustVersion.Version),
			Source:  rustVersion.Source,
		},
		// The workspace's rust-version holds for the members that inherit it,
		// so it is the best guess when the root package does not.
		{
			Version: versionfile.FindNumber(cargo.Workspace.Package.RustVersion),
			Source:  ManifestFile + " > workspace > package > rust-version",
		},
	}

	for _, name := range versionFiles {
		version, err := versionfile.Read(fsys, name)
		if err != nil {
			return nil, err
		}

		sources = append(sources, detect.VersionSource{
			Version: versionfile.FindNumber(version),
			Source:  name,
		})
	}

	return []detect.Result{
		detect.Tool(Name, append(sources,
			detect.VersionSource{
				Version: editionVersions[strings.TrimSpace(edition.Version)],
				Source:  edition.Source,
			},
			detect.VersionSource{
				Version: DefaultVersion,
				Source:  signal,
			},
		)...),
	}, nil
}

func decode(fsys fs.FS, name string, v any) error {
	data, ok, err := detect.ReadFile(fsys, name)
	if err != nil || !ok {
		return err
	}

	_, err = toml.Decode(string(data), v)
	if err != nil {
		return fmt.Errorf("parse %s: %w", name, err)
	}

	return nil
}
