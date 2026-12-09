package dotnet

import (
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/enva/pkg/detect"
)

const testProject = "Demo.csproj"

func TestDetector(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		files   map[string]string
		want    []detect.Result
		wantErr string
	}{
		{
			name: "reports nothing without .NET files",
			files: map[string]string{
				"package.json": `{}`,
			},
		},
		{
			name: "reads the target framework",
			files: map[string]string{
				testProject: "<Project><PropertyGroup><TargetFramework>net9.0</TargetFramework></PropertyGroup></Project>",
			},
			want: []detect.Result{
				{
					Group:   detect.GroupTool,
					Name:    Name,
					Version: "9.0",
					Source:  testProject + " > TargetFramework",
				},
			},
		},
		{
			name: "takes the first of several target frameworks",
			files: map[string]string{
				testProject: "<Project><PropertyGroup>" +
					"<TargetFrameworks>netcoreapp3.1;net8.0</TargetFrameworks>" +
					"</PropertyGroup></Project>",
			},
			want: []detect.Result{
				{
					Group:   detect.GroupTool,
					Name:    Name,
					Version: "3.1",
					Source:  testProject + " > TargetFramework",
				},
			},
		},
		{
			name: "reports nothing for a global.json that names no SDK",
			files: map[string]string{
				GlobalFile: "{\"test\": {\"runner\": \"Microsoft.Testing.Platform\"}}\n",
			},
		},
		{
			name: "prefers global.json with comments",
			files: map[string]string{
				testProject: "<Project/>",
				GlobalFile:  "{\n  // pinned\n  \"sdk\": {\"version\": \"8.0.404\"}\n}\n",
			},
			want: []detect.Result{
				{
					Group:   detect.GroupTool,
					Name:    Name,
					Version: "8.0.404",
					Source:  "global.json > sdk > version",
				},
			},
		},
		{
			name: "defaults the version",
			files: map[string]string{
				testProject: "<Project/>",
			},
			want: []detect.Result{
				{
					Group:   detect.GroupTool,
					Name:    Name,
					Version: DefaultVersion,
					Source:  testProject,
				},
			},
		},
		{
			name: "reports a malformed project file",
			files: map[string]string{
				testProject: "<Project>",
			},
			wantErr: "parse Demo.csproj",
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
