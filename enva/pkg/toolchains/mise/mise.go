// Package mise detects mise (https://mise.jdx.dev) tool configuration.
package mise

import (
	"context"
	"fmt"
	"io/fs"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/nekomeowww/rc/enva/pkg/detect"
	"github.com/nekomeowww/rc/enva/pkg/toolchains/toolversions"
)

const (
	// Name is the toolchain name, also the tool manager it reports.
	Name = "mise"
	// ConfigFile is the mise configuration file at the repository root.
	ConfigFile = "mise.toml"
)

// ConfigFiles lists the project configuration files mise loads from the
// repository root, in the order a tool pinned in several takes its version
// from the first: the dotfile overrides the plain file in the same
// directory.
//
// Source: https://github.com/jdx/mise/blob/v2026.12.2/docs/configuration.md#L127-L173
// Source: https://github.com/railwayapp/railpack/blob/v0.45.0/core/generate/mise_step_builder.go#L378-L391
// NOTICE: mise also loads conf.d fragments, local files, and environment
// files such as mise.production.toml. They hold machine- or
// environment-specific overrides rather than the project's tools, so they
// are not read.
var ConfigFiles = []string{
	".mise.toml",
	ConfigFile,
	".config/mise.toml",
	".config/mise/config.toml",
	".config/mise/mise.toml",
	".mise/config.toml",
	"mise/config.toml",
}

// Detector reports mise as the tool manager when the repository has a mise
// configuration file or .tool-versions, and the tools they pin. A tool in
// both takes its version from the configuration file, as mise itself does.
//
// mise is reported for a repository with only .tool-versions because it is
// the only tool manager rc installs tools with that reads the file as its
// own configuration. asdf owns the format and vfox falls back to it, but
// neither is a tool manager rc runs; proto reads it only for tools that use
// its asdf backend.
// Reference: https://github.com/version-fox/vfox/blob/v1.1.0/internal/pathmeta/config_loader.go#L36-L100
// Reference: detect_version_files and parse_version_file in
// https://github.com/moonrepo/plugins/blob/e1287311ff5251866121117aaf48fe0e88d69065/backends/asdf/src/proto.rs
type Detector struct{}

// Name returns the detector name.
func (Detector) Name() string {
	return Name
}

// Detect reads the mise configuration files and .tool-versions from the
// repository root.
func (Detector) Detect(_ context.Context, fsys fs.FS) ([]detect.Result, error) {
	var (
		tools   []detect.Result
		sources []string
	)
	add := func(found []detect.Result) {
		for _, tool := range found {
			if !slices.ContainsFunc(tools, func(r detect.Result) bool {
				return r.Name == tool.Name
			}) {
				tools = append(tools, tool)
			}
		}
	}

	for _, name := range ConfigFiles {
		data, ok, err := detect.ReadFile(fsys, name)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		found, err := parseConfig(name, data)
		if err != nil {
			return nil, err
		}
		sources = append(sources, name)
		add(found)
	}

	data, ok, err := detect.ReadFile(fsys, toolversions.File)
	if err != nil {
		return nil, err
	}
	if ok {
		sources = append(sources, toolversions.File)
		for _, tool := range toolversions.Parse(data) {
			add([]detect.Result{
				{
					Group:   detect.GroupTool,
					Name:    ToolName(tool.Name),
					Version: tool.Version(),
					Source:  toolversions.File,
				},
			})
		}
	}

	if len(sources) == 0 {
		return nil, nil
	}

	return append([]detect.Result{
		{
			Group:  detect.GroupToolManager,
			Name:   Name,
			Source: sources[0],
		},
	}, tools...), nil
}

// parseConfig reads the [tools] table of a mise configuration file. A tool
// is a version string, an array of versions whose first one mise installs,
// or a table with a version key.
// Reference: https://github.com/jdx/mise/blob/v2026.12.2/docs/configuration.md#tools
func parseConfig(name string, data []byte) ([]detect.Result, error) {
	var cfg struct {
		Tools map[string]any `toml:"tools"`
	}
	if _, err := toml.Decode(string(data), &cfg); err != nil {
		return nil, fmt.Errorf("parse %s: %w", name, err)
	}

	names := make([]string, 0, len(cfg.Tools))
	for tool := range cfg.Tools {
		names = append(names, tool)
	}
	slices.Sort(names)

	var results []detect.Result
	for _, tool := range names {
		version := strings.TrimSpace(versionOf(cfg.Tools[tool]))
		if version == "" {
			continue
		}
		results = append(results, detect.Result{
			Group:   detect.GroupTool,
			Name:    ToolName(tool),
			Version: version,
			Source:  name + " > tools > " + tool,
		})
	}

	return results, nil
}

func versionOf(value any) string {
	switch v := value.(type) {
	case string:
		return v
	case []any:
		if len(v) > 0 {
			return versionOf(v[0])
		}
	case map[string]any:
		version, _ := v["version"].(string)
		return version
	}

	return ""
}

// ToolName returns the name mise keys a tool by, so a tool spelled the asdf
// way, such as "nodejs" in .tool-versions, matches the tool other detectors
// report as "node".
//
// Ported from unalias_backend in mise.
// Source: https://github.com/jdx/mise/blob/v2026.12.2/crates/mise-config/src/tools.rs#L21-L31
// License: MIT, see enva/third_party/mise/LICENSE.
func ToolName(name string) string {
	name = strings.TrimPrefix(name, "core:")
	switch name {
	case "dotnet-core":
		return "dotnet"
	case "nodejs":
		return "node"
	case "golang":
		return "go"
	default:
		return name
	}
}
