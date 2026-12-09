package bun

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
			name: "reports nothing without bun files",
			files: map[string]string{
				packagejson.JSONFile: `{}`,
			},
		},
		{
			name: "detects bun from a lockfile",
			files: map[string]string{
				"bun.lockb": "",
			},
			want: []detect.Result{
				{
					Group:   detect.GroupTool,
					Name:    Name,
					Version: DefaultVersion,
					Source:  "bun.lockb",
				},
			},
		},
		{
			name: "detects bun from a package script",
			files: map[string]string{
				packagejson.JSONFile: `{"scripts":{"dev":"bun run index.ts"}}`,
			},
			want: []detect.Result{
				{
					Group:   detect.GroupTool,
					Name:    Name,
					Version: DefaultVersion,
					Source:  "package.json > scripts",
				},
			},
		},
		{
			name: "reads the version from packageManager",
			files: map[string]string{
				packagejson.JSONFile: `{"packageManager":"bun@1.2.3"}`,
			},
			want: []detect.Result{
				{
					Group:   detect.GroupTool,
					Name:    Name,
					Version: "1.2.3",
					Source:  "package.json > packageManager",
				},
			},
		},
		{
			name: "prefers devEngines.runtime over packageManager",
			files: map[string]string{
				packagejson.JSONFile: `{"packageManager":"bun@1.1.0","devEngines":{"runtime":{"name":"bun","version":"^1.2.0"}}}`,
			},
			want: []detect.Result{
				{
					Group:   detect.GroupTool,
					Name:    Name,
					Version: "1",
					Source:  "package.json > devEngines > runtime",
				},
			},
		},
		{
			name: "prefers .bun-version over the manifest",
			files: map[string]string{
				VersionFile:          "v1.3.0\n",
				packagejson.JSONFile: `{"engines":{"bun":">=1.1"}}`,
			},
			want: []detect.Result{
				{
					Group:   detect.GroupTool,
					Name:    Name,
					Version: "1.3.0",
					Source:  VersionFile,
				},
			},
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
