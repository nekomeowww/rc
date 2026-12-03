// Package mise detects mise (https://mise.jdx.dev) tool configuration.
package mise

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io/fs"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/nekomeowww/rc/envbuild/pkg/detect"
)

const (
	// Name is the toolchain name, also the tool manager it reports.
	Name = "mise"
	// ConfigFile is the mise configuration file at the repository root.
	ConfigFile = "mise.toml"
	// ToolVersionsFile is the asdf tool list, which mise also reads.
	ToolVersionsFile = ".tool-versions"
)

// Detector reports mise as the tool manager when the repository has
// mise.toml or .tool-versions, and the tools they pin. A tool in both files
// takes its version from mise.toml, as mise itself does.
type Detector struct{}

// Name returns the detector name.
func (Detector) Name() string {
	return Name
}

// Detect reads mise.toml and .tool-versions from the repository root.
func (Detector) Detect(_ context.Context, fsys fs.FS) ([]detect.Result, error) {
	config, hasConfig, err := detect.ReadFile(fsys, ConfigFile)
	if err != nil {
		return nil, err
	}
	toolVersions, hasToolVersions, err := detect.ReadFile(fsys, ToolVersionsFile)
	if err != nil {
		return nil, err
	}
	if !hasConfig && !hasToolVersions {
		return nil, nil
	}

	source := ConfigFile
	if !hasConfig {
		source = ToolVersionsFile
	}
	results := []detect.Result{
		{
			Group:  detect.GroupToolManager,
			Name:   Name,
			Source: source,
		},
	}

	if hasConfig {
		tools, err := parseConfig(config)
		if err != nil {
			return nil, err
		}
		results = append(results, tools...)
	}
	if hasToolVersions {
		for _, tool := range parseToolVersions(toolVersions) {
			if slices.ContainsFunc(results, func(r detect.Result) bool {
				return r.Group == detect.GroupTool && r.Name == tool.Name
			}) {
				continue
			}
			results = append(results, tool)
		}
	}

	return results, nil
}

// parseConfig reads the [tools] table of mise.toml. A tool is either a
// version string or a table with a version key.
// Reference: https://mise.jdx.dev/configuration.html#tools-dev-tools
func parseConfig(data []byte) ([]detect.Result, error) {
	var cfg struct {
		Tools map[string]any `toml:"tools"`
	}
	if _, err := toml.Decode(string(data), &cfg); err != nil {
		return nil, fmt.Errorf("parse %s: %w", ConfigFile, err)
	}

	names := make([]string, 0, len(cfg.Tools))
	for name := range cfg.Tools {
		names = append(names, name)
	}
	slices.Sort(names)

	var results []detect.Result
	for _, name := range names {
		var version string
		switch v := cfg.Tools[name].(type) {
		case string:
			version = v
		case map[string]any:
			version, _ = v["version"].(string)
		}
		version = strings.TrimSpace(version)
		if version == "" {
			continue
		}
		results = append(results, detect.Result{
			Group:   detect.GroupTool,
			Name:    name,
			Version: version,
			Source:  ConfigFile + " > tools > " + name,
		})
	}

	return results, nil
}

// parseToolVersions reads .tool-versions lines of the form
// "<tool> <version> [<fallback version>...]", taking the first version.
// Reference: https://asdf-vm.com/manage/configuration.html#tool-versions
func parseToolVersions(data []byte) []detect.Result {
	var results []detect.Result
	scanner := bufio.NewScanner(bytes.NewReader(data))
	for scanner.Scan() {
		line, _, _ := strings.Cut(scanner.Text(), "#")
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		results = append(results, detect.Result{
			Group:   detect.GroupTool,
			Name:    fields[0],
			Version: fields[1],
			Source:  ToolVersionsFile,
		})
	}

	return results
}
