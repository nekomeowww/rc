package node

import (
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/enva/pkg/detect"
	"github.com/nekomeowww/rc/enva/pkg/toolchains/packagejson"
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
			name: "reports nothing without node files",
			files: map[string]string{
				"go.mod": "module example.com/demo\n",
			},
		},
		{
			name: "defaults to lts without a version",
			files: map[string]string{
				packagejson.JSONFile: `{"name":"demo"}`,
			},
			want: []detect.Result{
				{
					Group:   detect.GroupTool,
					Name:    Name,
					Version: DefaultVersion,
					Source:  packagejson.JSONFile,
				},
			},
		},
		{
			name: "resolves engines.node to its lowest major",
			files: map[string]string{
				packagejson.JSONFile: `{"engines":{"node":" >=22.1 <25 "}}`,
			},
			want: []detect.Result{
				{
					Group:   detect.GroupTool,
					Name:    Name,
					Version: "22",
					Source:  "package.json > engines > node",
				},
			},
		},
		{
			name: "prefers devEngines.runtime over engines.node",
			files: map[string]string{
				packagejson.JSONFile: `{"engines":{"node":">=20"},"devEngines":{"runtime":{"name":"node","version":"^24.1.0"}}}`,
			},
			want: []detect.Result{
				{
					Group:   detect.GroupTool,
					Name:    Name,
					Version: "24",
					Source:  "package.json > devEngines > runtime",
				},
			},
		},
		{
			name: "prefers .nvmrc over .node-version and the manifest",
			files: map[string]string{
				NvmrcFile:            "lts/*\n",
				NodeVersionFile:      "v20.11.0\n",
				packagejson.JSONFile: `{"engines":{"node":"18"}}`,
			},
			want: []detect.Result{
				{
					Group:   detect.GroupTool,
					Name:    Name,
					Version: "lts",
					Source:  NvmrcFile,
				},
			},
		},
		{
			name: "detects node from .node-version alone",
			files: map[string]string{
				NodeVersionFile: "v20.11.0\n",
			},
			want: []detect.Result{
				{
					Group:   detect.GroupTool,
					Name:    Name,
					Version: "20.11.0",
					Source:  NodeVersionFile,
				},
			},
		},
		{
			name: "reads the pnpm version from packageManager over the lockfile",
			files: map[string]string{
				packagejson.JSONFile: `{"packageManager":"pnpm@10.4.1+sha512.c753b6c3ad7afa13af388fa6d808035a` +
					`008e30ea9993f58c6663e2bc5ff21679aa834db094987129aa4d488b86df57f7b634981b2f827cdcacc698cc0cfb88af"}`,
				PNPMLockFile: "lockfileVersion: '9.0'\n",
			},
			want: []detect.Result{
				{
					Group:   detect.GroupTool,
					Name:    Name,
					Version: DefaultVersion,
					Source:  packagejson.JSONFile,
				},
				{
					Group:   detect.GroupTool,
					Name:    PNPMName,
					Version: "10.4.1",
					Source:  "package.json > packageManager",
				},
			},
		},
		{
			name: "leaves pnpm unpinned when only the lockfile names a format version",
			files: map[string]string{
				packagejson.JSONFile: `{}`,
				PNPMLockFile:         "lockfileVersion: '9.0'\n",
			},
			want: []detect.Result{
				{
					Group:   detect.GroupTool,
					Name:    Name,
					Version: DefaultVersion,
					Source:  packagejson.JSONFile,
				},
				{
					Group:   detect.GroupTool,
					Name:    PNPMName,
					Version: LatestPNPMVersion,
					Source:  PNPMLockFile,
				},
			},
		},
		{
			name: "prefers devEngines.packageManager over packageManager",
			files: map[string]string{
				packagejson.JSONFile: `{"packageManager":"pnpm@9.0.0",` +
					`"devEngines":{"packageManager":{"name":"pnpm","version":"10.2.0"}}}`,
			},
			want: []detect.Result{
				{
					Group:   detect.GroupTool,
					Name:    Name,
					Version: DefaultVersion,
					Source:  packagejson.JSONFile,
				},
				{
					Group:   detect.GroupTool,
					Name:    PNPMName,
					Version: "10.2.0",
					Source:  "package.json > devEngines > packageManager",
				},
			},
		},
		{
			name: "defaults Yarn classic for a yarn.lock",
			files: map[string]string{
				packagejson.JSONFile: `{}`,
				YarnLockFile:         "# yarn lockfile v1\n",
			},
			want: []detect.Result{
				{
					Group:   detect.GroupTool,
					Name:    Name,
					Version: DefaultVersion,
					Source:  packagejson.JSONFile,
				},
				{
					Group:   detect.GroupTool,
					Name:    YarnName,
					Version: DefaultYarnClassicVersion,
					Source:  YarnLockFile,
				},
			},
		},
		{
			name: "defaults Yarn Berry with .yarnrc.yml and prefers .yvmrc",
			files: map[string]string{
				packagejson.JSONFile: `{"engines":{"yarn":"^4.1.0"}}`,
				".yarnrc.yml":        "nodeLinker: node-modules\n",
				YVMRCFile:            "4.6.0\n",
			},
			want: []detect.Result{
				{
					Group:   detect.GroupTool,
					Name:    Name,
					Version: DefaultVersion,
					Source:  packagejson.JSONFile,
				},
				{
					Group:   detect.GroupTool,
					Name:    YarnName,
					Version: "4.6.0",
					Source:  YVMRCFile,
				},
			},
		},
		{
			name: "reports npm only when a version is pinned",
			files: map[string]string{
				packagejson.JSONFile: `{"packageManager":"npm@11.0.0"}`,
				NPMLockFile:          "{}",
			},
			want: []detect.Result{
				{
					Group:   detect.GroupTool,
					Name:    Name,
					Version: DefaultVersion,
					Source:  packagejson.JSONFile,
				},
				{
					Group:   detect.GroupTool,
					Name:    NPMName,
					Version: "11.0.0",
					Source:  "package.json > packageManager",
				},
			},
		},
		{
			name: "leaves the bun package manager to the bun detector",
			files: map[string]string{
				packagejson.JSONFile: `{}`,
				"bun.lock":           "{}",
			},
			want: []detect.Result{
				{
					Group:   detect.GroupTool,
					Name:    Name,
					Version: DefaultVersion,
					Source:  packagejson.JSONFile,
				},
			},
		},
		{
			name: "reads package.yaml",
			files: map[string]string{
				packagejson.YAMLFile: "engines:\n  node: '20'\n",
			},
			want: []detect.Result{
				{
					Group:   detect.GroupTool,
					Name:    Name,
					Version: "20",
					Source:  "package.yaml > engines > node",
				},
			},
		},
		{
			name: "reports a malformed manifest",
			files: map[string]string{
				packagejson.JSONFile: `{`,
			},
			wantErr: "parse package.json",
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

func TestPackageManagerOf(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		files map[string]string
		want  string
	}{
		{
			name: "takes packageManager over a lockfile",
			files: map[string]string{
				packagejson.JSONFile: `{"packageManager":"yarn@4.0.0"}`,
				PNPMLockFile:         "",
			},
			want: YarnName,
		},
		{
			name: "takes the pnpm lockfile over the bun lockfile",
			files: map[string]string{
				packagejson.JSONFile: `{}`,
				PNPMLockFile:         "",
				"bun.lockb":          "",
			},
			want: PNPMName,
		},
		{
			name: "falls back to engines",
			files: map[string]string{
				packagejson.JSONFile: `{"engines":{"pnpm":">=9"}}`,
			},
			want: PNPMName,
		},
		{
			name: "falls back to npm",
			files: map[string]string{
				packagejson.JSONFile: `{}`,
			},
			want: NPMName,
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

			manifest, err := packagejson.Read(fsys)
			require.NoError(t, err)
			got, err := PackageManagerOf(fsys, manifest)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}
