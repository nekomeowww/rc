// Package python detects Python projects from pyproject.toml.
package python

import (
	"context"
	"fmt"
	"io/fs"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/nekomeowww/rc/envbuild/pkg/detect"
)

const (
	// Name is the toolchain name, also the tool it reports.
	Name = "python"
	// ProjectFile is the project file at the repository root.
	ProjectFile = "pyproject.toml"
	// UVName is the uv tool, reported for projects that use it.
	UVName = "uv"
	// UVLockFile is the uv lockfile at the repository root.
	UVLockFile = "uv.lock"
	// DefaultVersion is the version reported when pyproject.toml does not set
	// project.requires-python.
	DefaultVersion = "3.12"
)

// Detector reports the python tool when the repository has pyproject.toml,
// at the lowest version project.requires-python allows, and the uv tool when
// the project configures [tool.uv] or has uv.lock.
type Detector struct{}

// Name returns the detector name.
func (Detector) Name() string {
	return Name
}

// Detect parses pyproject.toml from the repository root.
func (Detector) Detect(_ context.Context, fsys fs.FS) ([]detect.Result, error) {
	data, ok, err := detect.ReadFile(fsys, ProjectFile)
	if err != nil || !ok {
		return nil, err
	}

	var cfg struct {
		Project struct {
			RequiresPython string `toml:"requires-python"`
		} `toml:"project"`
		Tool map[string]any `toml:"tool"`
	}
	if _, err := toml.Decode(string(data), &cfg); err != nil {
		return nil, fmt.Errorf("parse %s: %w", ProjectFile, err)
	}

	python := detect.Result{
		Group:   detect.GroupTool,
		Name:    Name,
		Version: DefaultVersion,
		Source:  ProjectFile,
	}
	if version := lowestVersion(cfg.Project.RequiresPython); version != "" {
		python.Version = version
		python.Source = ProjectFile + " > project > requires-python"
	}
	results := []detect.Result{
		python,
	}

	_, hasToolUV := cfg.Tool[UVName]
	_, hasUVLock, err := detect.ReadFile(fsys, UVLockFile)
	if err != nil {
		return nil, err
	}
	switch {
	case hasToolUV:
		results = append(results, detect.Result{
			Group:   detect.GroupTool,
			Name:    UVName,
			Version: "latest",
			Source:  ProjectFile + " > tool > uv",
		})
	case hasUVLock:
		results = append(results, detect.Result{
			Group:   detect.GroupTool,
			Name:    UVName,
			Version: "latest",
			Source:  UVLockFile,
		})
	}

	return results, nil
}

// lowestVersion returns the version of the first clause of a version
// specifier such as ">=3.11,<4", dropping its operator.
//
// NOTICE: this reads the specifier as text rather than evaluating it, so
// "<3.13" yields "3.13" and "!=3.12" yields "3.12". Projects nearly always
// write a lower bound first, and mise accepts the result as a version prefix.
// Evaluating PEP 440 specifiers needs a version index to pick from.
// Reference: https://packaging.python.org/en/latest/specifications/version-specifiers/
func lowestVersion(specifier string) string {
	cleaned := strings.TrimLeft(strings.TrimSpace(specifier), "><=~!^ ")
	if idx := strings.IndexAny(cleaned, ", "); idx != -1 {
		cleaned = cleaned[:idx]
	}

	return cleaned
}
