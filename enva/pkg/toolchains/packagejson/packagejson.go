// Package packagejson reads the package manifest of a JavaScript project:
// package.json, or the package.json5 and package.yaml variants pnpm reads.
// It models only the fields that name toolchain versions: engines,
// devEngines, packageManager, and scripts.
//
// NOTICE: no maintained Go library models package.json. The package.json
// readers of esbuild (internal/resolver) and typescript-go
// (internal/packagejson) are internal packages that cannot be imported, and
// osv-scalibr's packagejson extractor keeps its manifest type unexported and
// only reports dependencies. The manifest is therefore a typed struct
// decoded with encoding/json.
// Reference: https://docs.npmjs.com/cli/v11/configuring-npm/package-json
package packagejson

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"strings"

	"github.com/tailscale/hujson"
	"go.yaml.in/yaml/v4"

	"github.com/nekomeowww/rc/enva/pkg/detect"
)

const (
	// JSONFile is the package manifest every JavaScript package manager reads.
	JSONFile = "package.json"
	// JSON5File is the JSON5 package manifest pnpm reads.
	JSON5File = "package.json5"
	// YAMLFile is the YAML package manifest pnpm reads.
	YAMLFile = "package.yaml"
)

// Files lists the package manifests in the order pnpm picks the first that
// exists.
// Source: https://github.com/pnpm/pnpm/blob/v12.26.0/pnpm/crates/package-manifest/src/project.rs#L16
// Reference: https://github.com/pnpm/pnpm.io/blob/159eb9bc0fd35c37e6b7766820425dcb6432e79a/docs/package_json.md
var Files = []string{
	JSONFile,
	JSON5File,
	YAMLFile,
}

// Manifest is the toolchain part of a package manifest.
type Manifest struct {
	// File is the manifest file name, one of Files.
	File string `json:"-"`
	// Engines maps a runtime or package manager to the version range the
	// package works with, such as {"node": ">=22"}.
	Engines map[string]string `json:"engines"`
	// DevEngines names the runtime and package manager to develop with.
	// Reference: https://docs.npmjs.com/cli/v11/configuring-npm/package-json#devengines
	DevEngines DevEngines `json:"devEngines"`
	// PackageManager is the Corepack declaration "<name>@<version>", with an
	// optional "+<algorithm>.<digest>" checksum.
	// Reference: https://nodejs.org/docs/latest-v24.x/api/packages.html#packagemanager
	PackageManager string `json:"packageManager"`
	// Scripts maps a script name to its command.
	Scripts map[string]string `json:"scripts"`
}

// DevEngines is the devEngines field.
type DevEngines struct {
	Runtime        Engine `json:"runtime"`
	PackageManager Engine `json:"packageManager"`
}

// Engine is one devEngines entry. npm accepts an object or an array of
// objects; for an array, Engine holds the first entry, as mise does.
// Source: https://github.com/jdx/mise/blob/v2026.12.2/src/config/config_file/idiomatic_version/package_json.rs#L36-L84
type Engine struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

// UnmarshalJSON decodes an object, or the first object of an array.
func (e *Engine) UnmarshalJSON(data []byte) error {
	type engine Engine

	data = bytes.TrimSpace(data)
	if len(data) > 0 && data[0] == '[' {
		var list []engine

		err := json.Unmarshal(data, &list)
		if err != nil {
			return fmt.Errorf("unmarshal: %w", err)
		}

		if len(list) > 0 {
			*e = Engine(list[0])
		}

		return nil
	}

	wrapErr := json.Unmarshal(data, (*engine)(e))
	if wrapErr != nil {
		return fmt.Errorf("unmarshal: %w", wrapErr)
	}

	return nil
}

// VersionOf returns the version of the entry named name, or an empty string.
func (e Engine) VersionOf(name string) string {
	if e.Name != name {
		return ""
	}

	return strings.TrimSpace(e.Version)
}

// PackageManagerName returns the package manager of the packageManager
// field, such as "pnpm".
func (m *Manifest) PackageManagerName() string {
	name, _ := m.packageManager()
	return name
}

// PackageManagerVersion returns the version packageManager declares for the
// package manager name, without its checksum, or an empty string.
//
// Ported from GetPackageManagerInfo in railpack.
// Source: https://github.com/railwayapp/railpack/blob/v0.45.0/core/providers/node/package_json.go#L68-L83
// License: MIT, see enva/third_party/railpack/LICENSE.
func (m *Manifest) PackageManagerVersion(name string) string {
	declared, version := m.packageManager()
	if declared != name {
		return ""
	}

	return version
}

func (m *Manifest) packageManager() (string, string) {
	name, rest, ok := strings.Cut(strings.TrimSpace(m.PackageManager), "@")
	if !ok {
		return "", ""
	}

	version, _, _ := strings.Cut(rest, "+")

	return strings.TrimSpace(name), strings.TrimSpace(version)
}

// Read reads the first package manifest of Files in fsys. It returns nil
// and no error when the repository has none.
func Read(fsys fs.FS) (*Manifest, error) {
	for _, name := range Files {
		data, ok, err := detect.ReadFile(fsys, name)
		if err != nil {
			return nil, err
		}

		if !ok {
			continue
		}

		m, err := Parse(name, data)
		if err != nil {
			return nil, err
		}

		return m, nil
	}

	return nil, nil
}

// Parse decodes data as the package manifest file name, one of Files.
//
// NOTICE: package.json5 is read as HuJSON (JSON with comments and trailing
// commas), the subset railpack accepts. Unquoted keys, single-quoted
// strings, and other JSON5 syntax fail to parse, because no maintained Go
// JSON5 library exists: github.com/titanous/json5 was last changed in
// 2023-01 and github.com/yosuke-furukawa/json5 in 2020-12.
// Source: https://github.com/railwayapp/railpack/blob/v0.45.0/core/app/app.go#L250-L269
func Parse(name string, data []byte) (*Manifest, error) {
	data = bytes.TrimPrefix(data, []byte("\ufeff"))

	var err error

	switch name {
	case JSON5File:
		data, err = hujson.Standardize(data)
	case YAMLFile:
		data, err = yamlToJSON(data)
	}

	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", name, err)
	}

	m := &Manifest{
		File: name,
	}

	err = json.Unmarshal(data, m)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", name, err)
	}

	return m, nil
}

func yamlToJSON(data []byte) ([]byte, error) {
	var doc any

	err := yaml.Unmarshal(data, &doc)
	if err != nil {
		return nil, fmt.Errorf("unmarshal: %w", err)
	}

	if doc == nil {
		return []byte("{}"), nil
	}

	out, err := json.Marshal(doc)
	if err != nil {
		return nil, fmt.Errorf("marshal: %w", err)
	}

	return out, nil
}
