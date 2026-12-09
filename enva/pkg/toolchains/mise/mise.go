// Package mise detects mise (https://mise.jdx.dev) tool configuration.
package mise

import (
	"cmp"
	"context"
	"fmt"
	"io/fs"
	"maps"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/nekomeowww/rc/enva/pkg/detect"
	"github.com/nekomeowww/rc/enva/pkg/toolchains/packagejson"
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

// idiomaticFiles lists, by the name mise keys a tool by, the version files
// of other tools that mise reads for the tool once
// idiomatic_version_file_enable_tools lists it.
//
// Ported from the idiomatic_files of the mise registry entries of the tools
// rc's detectors report.
// Source: https://github.com/jdx/mise/tree/v2026.12.2/registry
// License: MIT, see enva/third_party/mise/LICENSE.
var idiomaticFiles = map[string][]string{
	"bun": {
		".bun-version",
		packagejson.JSONFile,
	},
	"deno": {
		".deno-version",
		packagejson.JSONFile,
	},
	"dotnet": {
		"global.json",
	},
	"elixir": {
		".exenv-version",
	},
	"go": {
		".go-version",
		"go.mod",
		"go.work",
	},
	"java": {
		".java-version",
		".sdkmanrc",
	},
	"node": {
		".nvmrc",
		".node-version",
		packagejson.JSONFile,
	},
	"npm": {
		packagejson.JSONFile,
	},
	"pnpm": {
		packagejson.JSONFile,
	},
	"python": {
		".python-version",
		".python-versions",
	},
	"ruby": {
		".ruby-version",
		"Gemfile",
	},
	"rust": {
		"rust-toolchain.toml",
	},
	"yarn": {
		".yvmrc",
		packagejson.JSONFile,
	},
	"zig": {
		".zig-version",
	},
}

// config is the part of a mise configuration file the detector reads.
// Reference: https://github.com/jdx/mise/blob/v2026.12.2/docs/configuration.md#tools
// Reference: https://github.com/jdx/mise/blob/v2026.12.2/docs/environments/index.md
type config struct {
	Tools    map[string]any    `toml:"tools"`
	Env      any               `toml:"env"`
	Plugins  map[string]string `toml:"plugins"`
	Settings struct {
		IdiomaticVersionFileEnableTools []string `toml:"idiomatic_version_file_enable_tools"`
	} `toml:"settings"`
}

// Detect reads the mise configuration files and .tool-versions from the
// repository root.
//
// A version written as a template, such as {{ exec(command="...") }}, and a
// tool mise reads from an idiomatic version file are reported as resolved at
// build: mise evaluates them when it installs, and rc never does. They carry
// no version, so the version another detector reads for the tool still
// counts. mise reads idiomatic version files only for the tools
// idiomatic_version_file_enable_tools lists.
// Reference: https://github.com/jdx/mise/blob/v2026.12.2/settings.toml
//
// [env] is reported on the tool manager result with its values as written,
// for review; mise evaluates them when it activates the environment.
//
// [plugins] is reported on the tool manager result. A plugin is repository
// code that installs tools, so the project planning slice of the shared
// environment design decides where it runs. A tool's os option is reported
// as the platforms the tool is limited to.
func (Detector) Detect(_ context.Context, fsys fs.FS) ([]detect.Result, error) {
	var (
		tools     []detect.Result
		sources   []string
		idiomatic []string
		env       = make(map[string]string)
		plugins   = make(map[string]string)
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

		var cfg config

		_, err = toml.Decode(string(data), &cfg)
		if err != nil {
			return nil, fmt.Errorf("parse %s: %w", name, err)
		}

		sources = append(sources, name)
		add(toolsOf(name, cfg.Tools))

		for key, value := range envOf(cfg.Env) {
			if _, ok := env[key]; !ok {
				env[key] = value
			}
		}

		for name, source := range cfg.Plugins {
			if _, ok := plugins[name]; !ok {
				plugins[name] = source
			}
		}

		idiomatic = append(idiomatic, cfg.Settings.IdiomaticVersionFileEnableTools...)
	}

	data, ok, err := detect.ReadFile(fsys, toolversions.File)
	if err != nil {
		return nil, err
	}

	if ok {
		sources = append(sources, toolversions.File)

		for _, tool := range toolversions.Parse(data) {
			add([]detect.Result{
				newTool(toolversions.File, ToolName(tool.Name), tool.Versions),
			})
		}
	}

	if len(sources) == 0 {
		return nil, nil
	}

	for _, tool := range idiomatic {
		tool = ToolName(tool)

		file, err := detect.FindFirst(fsys, idiomaticFiles[tool]...)
		if err != nil {
			return nil, err
		}

		if file == "" {
			continue
		}

		add([]detect.Result{
			{
				Group:           detect.GroupTool,
				Name:            tool,
				ResolvedAtBuild: true,
				Source:          file,
			},
		})
	}

	if len(env) == 0 {
		env = nil
	}

	if len(plugins) == 0 {
		plugins = nil
	}

	return append([]detect.Result{
		{
			Group:   detect.GroupToolManager,
			Name:    Name,
			Source:  sources[0],
			Env:     env,
			Plugins: plugins,
		},
	}, tools...), nil
}

// toolsOf reads the [tools] table of the configuration file name. A tool is
// a version string, an array of versions mise installs with the first one
// active, or a table with a version key.
func toolsOf(name string, table map[string]any) []detect.Result {
	var results []detect.Result

	for _, tool := range slices.Sorted(maps.Keys(table)) {
		versions := versionsOf(table[tool])
		if len(versions) == 0 {
			continue
		}

		result := newTool(name+" > tools > "+tool, ToolName(tool), versions)
		if options, ok := table[tool].(map[string]any); ok {
			result.Platforms = platformsOf(options["os"])
		}

		results = append(results, result)
	}

	return results
}

// newTool returns the tool result for versions, the first one active. A
// template is left to mise to resolve.
func newTool(source, name string, versions []string) detect.Result {
	result := detect.Result{
		Group:  detect.GroupTool,
		Name:   name,
		Source: source,
	}
	if slices.ContainsFunc(versions, isTemplate) {
		result.ResolvedAtBuild = true
		return result
	}

	result.Version = versions[0]

	result.ExtraVersions = versions[1:]

	if len(result.ExtraVersions) == 0 {
		result.ExtraVersions = nil
	}

	return result
}

// The GOOS and GOARCH names platforms are reported with.
const (
	goosLinux   = "linux"
	goosDarwin  = "darwin"
	goosWindows = "windows"
	goarchAMD64 = "amd64"
	goarchARM64 = "arm64"
)

// platformOSes and platformArches map the os option's names to GOOS and
// GOARCH. "unix" is every platform except Windows.
//
// Ported from the os option of mise tool options.
// Source: https://github.com/jdx/mise/blob/v2026.12.2/docs/dev-tools/tool-options.md#os-specific-tools
// License: MIT, see enva/third_party/mise/LICENSE.
var (
	platformOSes = map[string][]string{
		"linux": {
			goosLinux,
		},
		"macos": {
			goosDarwin,
		},
		"darwin": {
			goosDarwin,
		},
		"windows": {
			goosWindows,
		},
		"win": {
			goosWindows,
		},
		"unix": {
			goosLinux,
			goosDarwin,
		},
	}
	platformArches = map[string]string{
		"arm64":   goarchARM64,
		"aarch64": goarchARM64,
		"x64":     goarchAMD64,
		"x86_64":  goarchAMD64,
		"amd64":   goarchAMD64,
	}
)

// platformsOf reads the os option of a tool, a list of "os" or "os/arch"
// values, as GOOS and GOARCH platforms. An unknown name is kept as written,
// so it matches no platform.
func platformsOf(value any) []string {
	values, _ := value.([]any)

	var platforms []string

	for _, v := range values {
		s, _ := v.(string)
		goos, arch, hasArch := strings.Cut(strings.ToLower(strings.TrimSpace(s)), "/")

		oses, ok := platformOSes[goos]

		if !ok {
			oses = []string{
				goos,
			}
		}

		for _, o := range oses {
			if hasArch {
				o += "/" + cmp.Or(platformArches[arch], arch)
			}

			platforms = append(platforms, o)
		}
	}

	return platforms
}

// isTemplate reports whether version is a mise template, which mise renders
// with Tera before it uses the version.
// Reference: https://github.com/jdx/mise/blob/v2026.12.2/docs/templates.md
func isTemplate(version string) bool {
	return strings.Contains(version, "{{") || strings.Contains(version, "{%")
}

func versionsOf(value any) []string {
	var versions []string

	switch v := value.(type) {
	case string:
		versions = append(versions, strings.TrimSpace(v))
	case []any:
		for _, item := range v {
			versions = append(versions, versionsOf(item)...)
		}
	case map[string]any:
		version, _ := v["version"].(string)
		versions = append(versions, strings.TrimSpace(version))
	}

	return slices.DeleteFunc(versions, func(v string) bool {
		return v == ""
	})
}

// envOf reads an [env] table, or the tables of a repeated [[env]] in order,
// as written. A value can be a string, a number, a boolean, or a table with
// value or default. false unsets a variable and required declares one
// something else sets, so neither has a value.
//
// NOTICE: the "_" directives (_.path, _.file, _.source, _.python.venv) are
// skipped. They load values from files and scripts that only mise env can
// evaluate.
func envOf(value any) map[string]string {
	env := make(map[string]string)

	tables, ok := value.([]map[string]any)
	if !ok {
		if table, ok := value.(map[string]any); ok {
			tables = []map[string]any{
				table,
			}
		}
	}

	for _, table := range tables {
		for key, raw := range table {
			if key == "_" {
				continue
			}

			switch v := raw.(type) {
			case string:
				env[key] = v
			case int64, float64:
				env[key] = fmt.Sprint(v)
			case bool:
				if v {
					env[key] = "true"
				}
			case map[string]any:
				if s, ok := v["value"].(string); ok {
					env[key] = s
				} else if s, ok := v["default"].(string); ok {
					env[key] = s
				}
			}
		}
	}

	return env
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
