package mise

import (
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/enva/pkg/detect"
	"github.com/nekomeowww/rc/enva/pkg/toolchains/packagejson"
	"github.com/nekomeowww/rc/enva/pkg/toolchains/toolversions"
)

const (
	testNode   = "node"
	testPython = "python"
)

func TestDetector(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		files   map[string]string
		want    []detect.Result
		wantErr string
	}{
		{
			name: "reports nothing without mise files",
			files: map[string]string{
				packagejson.JSONFile: `{}`,
			},
		},
		{
			name: "reports the tool manager for a config without tools",
			files: map[string]string{
				ConfigFile: "[env]\nFOO = \"bar\"\n",
			},
			want: []detect.Result{
				{
					Group:  detect.GroupToolManager,
					Name:   Name,
					Source: ConfigFile,
					Env: map[string]string{
						"FOO": "bar",
					},
				},
			},
		},
		{
			name: "reads string, array, and table tools and fills in from .tool-versions",
			files: map[string]string{
				ConfigFile: "[tools]\nrust = \"1.84\"\npython = { version = \"3.13\" }\n" +
					"\"core:go\" = [\"1.26\", \"1.25\"]\nblank = \"\"\n",
				toolversions.File: "# pinned\nrust 1.80\nnodejs 22.1.0 20 # fallback\n\n",
			},
			want: []detect.Result{
				{
					Group:  detect.GroupToolManager,
					Name:   Name,
					Source: ConfigFile,
				},
				{
					Group:   detect.GroupTool,
					Name:    "go",
					Version: "1.26",
					ExtraVersions: []string{
						"1.25",
					},
					Source: "mise.toml > tools > core:go",
				},
				{
					Group:   detect.GroupTool,
					Name:    testPython,
					Version: "3.13",
					Source:  "mise.toml > tools > python",
				},
				{
					Group:   detect.GroupTool,
					Name:    "rust",
					Version: "1.84",
					Source:  "mise.toml > tools > rust",
				},
				{
					Group:   detect.GroupTool,
					Name:    testNode,
					Version: "22.1.0",
					ExtraVersions: []string{
						"20",
					},
					Source: toolversions.File,
				},
			},
		},
		{
			name: "takes a tool from the dotfile over mise.toml",
			files: map[string]string{
				ConfigFile:   "[tools]\nnode = \"20\"\n",
				".mise.toml": "[tools]\nnode = \"22\"\n",
			},
			want: []detect.Result{
				{
					Group:  detect.GroupToolManager,
					Name:   Name,
					Source: ".mise.toml",
				},
				{
					Group:   detect.GroupTool,
					Name:    testNode,
					Version: "22",
					Source:  ".mise.toml > tools > node",
				},
			},
		},
		{
			name: "reports mise for .tool-versions alone",
			files: map[string]string{
				toolversions.File: "golang 1.26.0\n",
			},
			want: []detect.Result{
				{
					Group:  detect.GroupToolManager,
					Name:   Name,
					Source: toolversions.File,
				},
				{
					Group:   detect.GroupTool,
					Name:    "go",
					Version: "1.26.0",
					Source:  toolversions.File,
				},
			},
		},
		{
			name: "leaves a template version to mise",
			files: map[string]string{
				ConfigFile: "[tools]\ngo = '{{ exec(command=\"cat .go-version\") }}'\n" +
					"python = { version = \"{{ env.PY }}\" }\n",
				toolversions.File: "golang 1.26.0\n",
			},
			want: []detect.Result{
				{
					Group:  detect.GroupToolManager,
					Name:   Name,
					Source: ConfigFile,
				},
				{
					Group:           detect.GroupTool,
					Name:            "go",
					ResolvedAtBuild: true,
					Source:          "mise.toml > tools > go",
				},
				{
					Group:           detect.GroupTool,
					Name:            testPython,
					ResolvedAtBuild: true,
					Source:          "mise.toml > tools > python",
				},
			},
		},
		{
			name: "reads idiomatic version files only for the tools the settings enable",
			files: map[string]string{
				ConfigFile: "[tools]\nruby = \"3.4\"\n\n[settings]\n" +
					"idiomatic_version_file_enable_tools = [\"node\", \"pnpm\", \"ruby\", \"go\"]\n",
				".node-version":      "22\n",
				".python-version":    "3.13\n",
				".ruby-version":      "3.3\n",
				packagejson.JSONFile: `{"packageManager":"pnpm@10.0.0"}`,
			},
			want: []detect.Result{
				{
					Group:  detect.GroupToolManager,
					Name:   Name,
					Source: ConfigFile,
				},
				{
					Group:   detect.GroupTool,
					Name:    "ruby",
					Version: "3.4",
					Source:  "mise.toml > tools > ruby",
				},
				{
					Group:           detect.GroupTool,
					Name:            testNode,
					ResolvedAtBuild: true,
					Source:          ".node-version",
				},
				{
					Group:           detect.GroupTool,
					Name:            "pnpm",
					ResolvedAtBuild: true,
					Source:          "package.json",
				},
			},
		},
		{
			name: "reads [env] values as written",
			files: map[string]string{
				ConfigFile: "[env]\n" +
					"PLAIN = \"x\"\n" +
					"TEMPLATE = \"{{ config_root }}/bin\"\n" +
					"PORT = 4000\n" +
					"DEBUG = true\n" +
					"UNSET = false\n" +
					"SECRET = { value = \"dev\", redact = true }\n" +
					"FALLBACK = { default = \"on\" }\n" +
					"NEEDED = { required = true }\n" +
					"_.path = [\"bin\"]\n",
			},
			want: []detect.Result{
				{
					Group:  detect.GroupToolManager,
					Name:   Name,
					Source: ConfigFile,
					Env: map[string]string{
						"PLAIN":    "x",
						"TEMPLATE": "{{ config_root }}/bin",
						"PORT":     "4000",
						"DEBUG":    "true",
						"SECRET":   "dev",
						"FALLBACK": "on",
					},
				},
			},
		},
		{
			name: "keeps the platforms a tool is limited to and the plugins",
			files: map[string]string{
				ConfigFile: "[plugins]\ngodot = \"https://example.com/vfox-godot.git\"\n\n[tools]\n" +
					"godot = \"4.7.2-stable_mono\"\n" +
					"swiftlint = { version = \"0.62.2\", os = [\"macos\", \"linux\"] }\n" +
					"xcodegen = { version = \"2.46.0\", os = [\"darwin\"] }\n" +
					"hk = { version = \"1\", os = [\"unix/x86_64\", \"win\", \"macos/aarch64\"] }\n",
			},
			want: []detect.Result{
				{
					Group:  detect.GroupToolManager,
					Name:   Name,
					Source: ConfigFile,
					Plugins: map[string]string{
						"godot": "https://example.com/vfox-godot.git",
					},
				},
				{
					Group:   detect.GroupTool,
					Name:    "godot",
					Version: "4.7.2-stable_mono",
					Source:  "mise.toml > tools > godot",
				},
				{
					Group:   detect.GroupTool,
					Name:    "hk",
					Version: "1",
					Source:  "mise.toml > tools > hk",
					Platforms: []string{
						"linux/amd64",
						"darwin/amd64",
						"windows",
						"darwin/arm64",
					},
				},
				{
					Group:   detect.GroupTool,
					Name:    "swiftlint",
					Version: "0.62.2",
					Source:  "mise.toml > tools > swiftlint",
					Platforms: []string{
						"darwin",
						"linux",
					},
				},
				{
					Group:   detect.GroupTool,
					Name:    "xcodegen",
					Version: "2.46.0",
					Source:  "mise.toml > tools > xcodegen",
					Platforms: []string{
						"darwin",
					},
				},
			},
		},
		{
			name: "reports a malformed config",
			files: map[string]string{
				ConfigFile: "[tools\n",
			},
			wantErr: "parse mise.toml",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			fsys := fstest.MapFS{}
			for name, body := range tc.files {
				fsys[name] = &fstest.MapFile{
					Data: []byte(body),
				}
			}

			got, err := Detector{}.Detect(t.Context(), fsys)
			if tc.wantErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.wantErr)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestToolName(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		tool string
		want string
	}{
		{
			name: "renames the asdf node plugin",
			tool: "nodejs",
			want: "node",
		},
		{
			name: "renames the asdf go plugin",
			tool: "golang",
			want: "go",
		},
		{
			name: "renames the legacy dotnet name",
			tool: "dotnet-core",
			want: "dotnet",
		},
		{
			name: "drops the core backend prefix",
			tool: "core:python",
			want: "python",
		},
		{
			name: "keeps another backend",
			tool: "npm:prettier",
			want: "npm:prettier",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, ToolName(tc.tool))
		})
	}
}
