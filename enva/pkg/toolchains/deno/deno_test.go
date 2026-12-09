package deno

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
			name: "reports nothing without deno files",
			files: map[string]string{
				packagejson.JSONFile: `{}`,
			},
		},
		{
			name: "detects deno from deno.json",
			files: map[string]string{
				"deno.json": `{}`,
			},
			want: []detect.Result{
				{
					Group:   detect.GroupTool,
					Name:    Name,
					Version: DefaultVersion,
					Source:  "deno.json",
				},
			},
		},
		{
			name: "prefers .deno-version over devEngines",
			files: map[string]string{
				"deno.jsonc":         "{}",
				VersionFile:          "2.1.4\n",
				packagejson.JSONFile: `{"devEngines":{"runtime":{"name":"deno","version":"2.0.0"}}}`,
			},
			want: []detect.Result{
				{
					Group:   detect.GroupTool,
					Name:    Name,
					Version: "2.1.4",
					Source:  VersionFile,
				},
			},
		},
		{
			name: "reads devEngines.runtime",
			files: map[string]string{
				"mod.ts":             "",
				packagejson.JSONFile: `{"devEngines":{"runtime":{"name":"deno","version":"2.0.0"}}}`,
			},
			want: []detect.Result{
				{
					Group:   detect.GroupTool,
					Name:    Name,
					Version: "2.0.0",
					Source:  "package.json > devEngines > runtime",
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
