package toolchains_test

import (
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/envbuild/pkg/detect"
	"github.com/nekomeowww/rc/envbuild/pkg/toolchains/golang"
	"github.com/nekomeowww/rc/envbuild/pkg/toolchains/mise"
	"github.com/nekomeowww/rc/envbuild/pkg/toolchains/node"
	"github.com/nekomeowww/rc/envbuild/pkg/toolchains/pixi"
	"github.com/nekomeowww/rc/envbuild/pkg/toolchains/proto"
	"github.com/nekomeowww/rc/envbuild/pkg/toolchains/python"
)

func mapFS(files map[string]string) fstest.MapFS {
	fsys := fstest.MapFS{}
	for name, body := range files {
		fsys[name] = &fstest.MapFile{
			Data: []byte(body),
		}
	}

	return fsys
}

func TestToolchainDetectors(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		detector detect.Detector
		files    map[string]string
		want     []detect.Result
		wantErr  string
	}{
		{
			name:     "pixi reports nothing without pixi.toml",
			detector: pixi.Detector{},
			files: map[string]string{
				pixi.LockFile: testPixiLock,
			},
		},
		{
			name:     "pixi reports an overlay with its lockfile",
			detector: pixi.Detector{},
			files: map[string]string{
				pixi.ManifestFile: "[workspace]\n",
				pixi.LockFile:     testPixiLock,
			},
			want: []detect.Result{
				{
					Group:    detect.GroupOverlay,
					Name:     "pixi",
					Source:   "pixi.toml",
					LockFile: "pixi.lock",
					Files: map[string]string{
						"pixi.toml": "[workspace]\n",
						"pixi.lock": testPixiLock,
					},
				},
			},
		},
		{
			name:     "proto reports an overlay holding .prototools",
			detector: proto.Detector{},
			files: map[string]string{
				proto.ToolsFile: testProtoTools,
			},
			want: []detect.Result{
				{
					Group:  detect.GroupOverlay,
					Name:   proto.Name,
					Source: proto.ToolsFile,
					Files: map[string]string{
						proto.ToolsFile: testProtoTools,
					},
				},
			},
		},
		{
			name:     "mise reports the tool manager for a config without tools",
			detector: mise.Detector{},
			files: map[string]string{
				mise.ConfigFile: "[env]\nFOO = \"bar\"\n",
			},
			want: []detect.Result{
				{
					Group:  detect.GroupToolManager,
					Name:   mise.Name,
					Source: mise.ConfigFile,
				},
			},
		},
		{
			name:     "mise reads string and table tools and fills in from .tool-versions",
			detector: mise.Detector{},
			files: map[string]string{
				mise.ConfigFile:       "[tools]\nrust = \"1.84\"\npython = { version = \"3.13\" }\nblank = \"\"\n",
				mise.ToolVersionsFile: "# pinned\nrust 1.80\nnodejs 22.1.0 20 # fallback\n\n",
			},
			want: []detect.Result{
				{
					Group:  detect.GroupToolManager,
					Name:   mise.Name,
					Source: mise.ConfigFile,
				},
				{
					Group:   detect.GroupTool,
					Name:    python.Name,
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
					Name:    "nodejs",
					Version: "22.1.0",
					Source:  ".tool-versions",
				},
			},
		},
		{
			name:     "mise reports a malformed config",
			detector: mise.Detector{},
			files: map[string]string{
				mise.ConfigFile: "[tools\n",
			},
			wantErr: "parse mise.toml",
		},
		{
			name:     "node defaults to lts without engines.node",
			detector: node.Detector{},
			files: map[string]string{
				node.ManifestFile: `{"name":"demo"}`,
			},
			want: []detect.Result{
				{
					Group:   detect.GroupTool,
					Name:    node.Name,
					Version: "lts",
					Source:  node.ManifestFile,
				},
			},
		},
		{
			name:     "node reads engines.node",
			detector: node.Detector{},
			files: map[string]string{
				node.ManifestFile: `{"engines":{"node":" >=22 "}}`,
			},
			want: []detect.Result{
				{
					Group:   detect.GroupTool,
					Name:    node.Name,
					Version: ">=22",
					Source:  "package.json > engines > node",
				},
			},
		},
		{
			name:     "node reports malformed package.json",
			detector: node.Detector{},
			files: map[string]string{
				node.ManifestFile: `{`,
			},
			wantErr: "parse package.json",
		},
		{
			name:     "go reads the go directive",
			detector: golang.Detector{},
			files: map[string]string{
				golang.ModFile: testGoMod,
			},
			want: []detect.Result{
				{
					Group:   detect.GroupTool,
					Name:    "go",
					Version: testGoVersion,
					Source:  "go.mod > go",
				},
			},
		},
		{
			name:     "go prefers the toolchain directive",
			detector: golang.Detector{},
			files: map[string]string{
				golang.ModFile: "module example.com/demo\n\ngo 1.25.0\n\ntoolchain go1.26.1\n\nrequire example.com/dep v1.0.0\n",
			},
			want: []detect.Result{
				{
					Group:   detect.GroupTool,
					Name:    "go",
					Version: "1.26.1",
					Source:  "go.mod > toolchain",
				},
			},
		},
		{
			name:     "go drops a custom toolchain suffix",
			detector: golang.Detector{},
			files: map[string]string{
				golang.ModFile: "module example.com/demo\n\ngo 1.25.0\n\ntoolchain go1.26.1-custom\n",
			},
			want: []detect.Result{
				{
					Group:   detect.GroupTool,
					Name:    "go",
					Version: "1.26.1",
					Source:  "go.mod > toolchain",
				},
			},
		},
		{
			name:     "go defaults to latest without a go directive",
			detector: golang.Detector{},
			files: map[string]string{
				golang.ModFile: "module example.com/demo\n",
			},
			want: []detect.Result{
				{
					Group:   detect.GroupTool,
					Name:    "go",
					Version: testLatest,
					Source:  golang.ModFile,
				},
			},
		},
		{
			name:     "go reports a malformed go.mod",
			detector: golang.Detector{},
			files: map[string]string{
				golang.ModFile: "module example.com/demo\n\ngo 1.26 1.27\n",
			},
			wantErr: "parse go.mod",
		},
		{
			name:     "python defaults the version and reports uv from uv.lock",
			detector: python.Detector{},
			files: map[string]string{
				python.ProjectFile: "[project]\nname = \"demo\"\n",
				python.UVLockFile:  "version = 1\n",
			},
			want: []detect.Result{
				{
					Group:   detect.GroupTool,
					Name:    python.Name,
					Version: "3.12",
					Source:  "pyproject.toml",
				},
				{
					Group:   detect.GroupTool,
					Name:    "uv",
					Version: testLatest,
					Source:  "uv.lock",
				},
			},
		},
		{
			name:     "python reads the lower bound of requires-python",
			detector: python.Detector{},
			files: map[string]string{
				python.ProjectFile: "[project]\nrequires-python = \">=3.11, <4\"\n",
			},
			want: []detect.Result{
				{
					Group:   detect.GroupTool,
					Name:    python.Name,
					Version: "3.11",
					Source:  "pyproject.toml > project > requires-python",
				},
			},
		},
		{
			name:     "python reports a malformed pyproject.toml",
			detector: python.Detector{},
			files: map[string]string{
				python.ProjectFile: "[project\n",
			},
			wantErr: "parse pyproject.toml",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, err := tc.detector.Detect(t.Context(), mapFS(tc.files))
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
