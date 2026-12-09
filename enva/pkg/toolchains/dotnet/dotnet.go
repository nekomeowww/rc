// Package dotnet detects .NET projects.
package dotnet

import (
	"cmp"
	"context"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io/fs"
	"regexp"
	"strings"

	"github.com/tailscale/hujson"

	"github.com/nekomeowww/rc/enva/pkg/detect"
)

const (
	// Name is the toolchain name, also the tool it reports.
	Name = "dotnet"
	// GlobalFile is the .NET SDK selection file.
	GlobalFile = "global.json"
	// ProjectPattern matches C# project files at the repository root.
	ProjectPattern = "*.csproj"
	// DefaultVersion is the dotnet version when the repository asks for
	// none.
	// Source: https://github.com/railwayapp/railpack/blob/v0.45.0/core/providers/dotnet/dotnet.go#L19
	DefaultVersion = "8.0"
)

// global is the part of global.json the detector reads.
// Reference: https://learn.microsoft.com/en-us/dotnet/core/tools/global-json
type global struct {
	SDK struct {
		Version string `json:"version"`
	} `json:"sdk"`
}

// project is the part of a .csproj file the detector reads.
// Source: https://github.com/railwayapp/railpack/blob/v0.45.0/core/providers/dotnet/dotnet.go#L241-L250
type project struct {
	PropertyGroups []struct {
		TargetFramework  string `xml:"TargetFramework"`
		TargetFrameworks string `xml:"TargetFrameworks"`
	} `xml:"PropertyGroup"`
}

// frameworkPattern matches the .NET version of a target framework moniker
// such as "net8.0", "net8.0-windows", or "netcoreapp3.1".
// Source: https://github.com/railwayapp/railpack/blob/v0.45.0/core/providers/dotnet/dotnet.go#L257-L266
// License: MIT, see enva/third_party/railpack/LICENSE.
var frameworkPattern = regexp.MustCompile(`(?:net|netcoreapp)(\d+\.\d+)`)

// Detector reports the dotnet tool when the repository has a .csproj file
// or a global.json that names an SDK version. The version comes from global.json sdk.version, which the
// .NET host and mise honor exactly, then the first target framework of the
// first .csproj file, then DefaultVersion.
// Source: https://github.com/railwayapp/railpack/blob/v0.45.0/core/providers/dotnet/dotnet.go#L183-L230
// Source: https://github.com/jdx/mise/blob/v2026.12.2/src/plugins/core/dotnet.rs#L213-L225
// License: MIT, see enva/third_party/railpack/LICENSE.
type Detector struct{}

// Name returns the detector name.
func (Detector) Name() string {
	return Name
}

// Detect reads global.json and the .csproj files from the repository root.
func (Detector) Detect(_ context.Context, fsys fs.FS) ([]detect.Result, error) {
	projects, err := fs.Glob(fsys, ProjectPattern)
	if err != nil {
		return nil, fmt.Errorf("find %s: %w", ProjectPattern, err)
	}

	sdk, err := sdkVersion(fsys)
	if err != nil {
		return nil, err
	}
	// A global.json that names no SDK only configures tests or MSBuild
	// project SDKs, so alone it does not ask for a dotnet version.
	if len(projects) == 0 && sdk == "" {
		return nil, nil
	}

	signal := GlobalFile

	var framework detect.VersionSource

	if len(projects) > 0 {
		signal = projects[0]

		framework, err = frameworkVersion(fsys, projects[0])
		if err != nil {
			return nil, err
		}
	}

	return []detect.Result{
		detect.Tool(Name,
			detect.VersionSource{
				Version: sdk,
				Source:  GlobalFile + " > sdk > version",
			},
			framework,
			detect.VersionSource{
				Version: DefaultVersion,
				Source:  signal,
			},
		),
	}, nil
}

// sdkVersion reads the SDK version of global.json, which the .NET host
// parses with comments allowed. It returns an empty string without
// global.json or without an SDK version in it.
func sdkVersion(fsys fs.FS) (string, error) {
	data, ok, err := detect.ReadFile(fsys, GlobalFile)
	if err != nil || !ok {
		return "", err
	}

	data, err = hujson.Standardize(data)
	if err != nil {
		return "", fmt.Errorf("parse %s: %w", GlobalFile, err)
	}

	var g global

	err = json.Unmarshal(data, &g)
	if err != nil {
		return "", fmt.Errorf("parse %s: %w", GlobalFile, err)
	}

	return strings.TrimSpace(g.SDK.Version), nil
}

func frameworkVersion(fsys fs.FS, name string) (detect.VersionSource, error) {
	data, _, err := detect.ReadFile(fsys, name)
	if err != nil {
		return detect.VersionSource{}, err
	}

	var p project

	err = xml.Unmarshal(data, &p)
	if err != nil {
		return detect.VersionSource{}, fmt.Errorf("parse %s: %w", name, err)
	}

	for _, group := range p.PropertyGroups {
		framework, _, _ := strings.Cut(cmp.Or(group.TargetFramework, group.TargetFrameworks), ";")
		if match := frameworkPattern.FindStringSubmatch(framework); match != nil {
			return detect.VersionSource{
				Version: match[1],
				Source:  name + " > TargetFramework",
			}, nil
		}
	}

	return detect.VersionSource{}, nil
}
