package packagejson

import (
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testNode = "node"

func TestRead(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		files   map[string]string
		want    *Manifest
		wantErr string
	}{
		{
			name: "reads nothing without a manifest",
		},
		{
			name: "reads engines, packageManager, and scripts from package.json",
			files: map[string]string{
				JSONFile: `{"engines":{"node":">=22"},"packageManager":"pnpm@10.1.0+sha512.abc","scripts":{"dev":"vite"}}`,
			},
			want: &Manifest{
				File: JSONFile,
				Engines: map[string]string{
					testNode: ">=22",
				},
				PackageManager: "pnpm@10.1.0+sha512.abc",
				Scripts: map[string]string{
					"dev": "vite",
				},
			},
		},
		{
			name: "takes the first entry of a devEngines array",
			files: map[string]string{
				JSONFile: `{"devEngines":{"runtime":[{"name":"node","version":"24"},{"name":"bun"}],` +
					`"packageManager":{"name":"pnpm","version":"10"}}}`,
			},
			want: &Manifest{
				File: JSONFile,
				DevEngines: DevEngines{
					Runtime: Engine{
						Name:    testNode,
						Version: "24",
					},
					PackageManager: Engine{
						Name:    "pnpm",
						Version: "10",
					},
				},
			},
		},
		{
			name: "prefers package.json over the pnpm variants",
			files: map[string]string{
				JSONFile:  `{}`,
				YAMLFile:  "engines:\n  node: '20'\n",
				JSON5File: `{}`,
			},
			want: &Manifest{
				File: JSONFile,
			},
		},
		{
			name: "reads package.json5 with comments and trailing commas",
			files: map[string]string{
				JSON5File: "{\n  // pinned\n  \"engines\": {\"node\": \"22\",},\n}\n",
			},
			want: &Manifest{
				File: JSON5File,
				Engines: map[string]string{
					testNode: "22",
				},
			},
		},
		{
			name: "reads package.yaml",
			files: map[string]string{
				YAMLFile: "engines:\n  node: '20'\ndevEngines:\n  runtime:\n    name: node\n    version: '22'\n",
			},
			want: &Manifest{
				File: YAMLFile,
				Engines: map[string]string{
					testNode: "20",
				},
				DevEngines: DevEngines{
					Runtime: Engine{
						Name:    testNode,
						Version: "22",
					},
				},
			},
		},
		{
			name: "reads an empty package.yaml",
			files: map[string]string{
				YAMLFile: "",
			},
			want: &Manifest{
				File: YAMLFile,
			},
		},
		{
			name: "reports malformed package.json",
			files: map[string]string{
				JSONFile: `{`,
			},
			wantErr: "parse package.json",
		},
		{
			name: "reports package.json5 syntax outside HuJSON",
			files: map[string]string{
				JSON5File: `{engines: {node: '22'}}`,
			},
			wantErr: "parse package.json5",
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

			got, err := Read(fsys)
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

func TestManifestPackageManager(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		declared    string
		wantName    string
		wantVersion string
	}{
		{
			name: "drops the Corepack checksum",
			declared: "pnpm@9.15.4+sha512.b2dc20e2fc72b3e18848459b37359a32064663e5627a51e4c74b2c29dd8e8e0" +
				"491483c3abb40789cfd578bf362fb6ba8261b05f0387d76792ed6e23ea3b1b6a0",
			wantName:    "pnpm",
			wantVersion: "9.15.4",
		},
		{
			name:        "reads a declaration without a checksum",
			declared:    "yarn@4.6.0",
			wantName:    "yarn",
			wantVersion: "4.6.0",
		},
		{
			name:     "reads nothing from a name without a version",
			declared: "npm",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			m := &Manifest{
				PackageManager: tc.declared,
			}
			assert.Equal(t, tc.wantName, m.PackageManagerName())
			assert.Equal(t, tc.wantVersion, m.PackageManagerVersion(tc.wantName))
			assert.Empty(t, m.PackageManagerVersion("bun"))
		})
	}
}

func TestEngineVersionOf(t *testing.T) {
	t.Parallel()

	e := Engine{
		Name:    testNode,
		Version: " 24 ",
	}
	assert.Equal(t, "24", e.VersionOf(testNode))
	assert.Empty(t, e.VersionOf("bun"))
}
