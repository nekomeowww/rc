package python

import (
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/enva/pkg/detect"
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
			name: "reports nothing without python files",
			files: map[string]string{
				"go.mod": "",
			},
		},
		{
			name: "defaults the version for requirements.txt",
			files: map[string]string{
				RequirementsFile: "flask\n",
			},
			want: []detect.Result{
				{
					Group:   detect.GroupTool,
					Name:    Name,
					Version: DefaultVersion,
					Source:  RequirementsFile,
				},
			},
		},
		{
			name: "resolves requires-python to its lowest minor",
			files: map[string]string{
				ProjectFile: "[project]\nrequires-python = \">=3.11, <4\"\n",
			},
			want: []detect.Result{
				{
					Group:   detect.GroupTool,
					Name:    Name,
					Version: "3.11",
					Source:  "pyproject.toml > project > requires-python",
				},
			},
		},
		{
			name: "takes the minor below an upper-bound-only requires-python",
			files: map[string]string{
				ProjectFile: "[project]\nrequires-python = \"<3.13\"\n",
			},
			want: []detect.Result{
				{
					Group:   detect.GroupTool,
					Name:    Name,
					Version: "3.12",
					Source:  "pyproject.toml > project > requires-python",
				},
			},
		},
		{
			name: "keeps the default for requires-python without bounds",
			files: map[string]string{
				ProjectFile: "[project]\nrequires-python = \"!=3.12\"\n",
			},
			want: []detect.Result{
				{
					Group:   detect.GroupTool,
					Name:    Name,
					Version: DefaultVersion,
					Source:  ProjectFile,
				},
			},
		},
		{
			name: "prefers the Pipfile over requires-python",
			files: map[string]string{
				ProjectFile: "[project]\nrequires-python = \">=3.10\"\n",
				PipfileFile: "[requires]\npython_version = \"3.12\"\n",
			},
			want: []detect.Result{
				{
					Group:   detect.GroupTool,
					Name:    Name,
					Version: "3.12",
					Source:  "Pipfile > requires > python_version",
				},
				{
					Group:   detect.GroupTool,
					Name:    PipenvName,
					Version: DefaultPackageManagerVersion,
					Source:  PipfileFile,
				},
			},
		},
		{
			name: "prefers runtime.txt over the Pipfile",
			files: map[string]string{
				PipfileFile: "[requires]\npython_full_version = \"3.12.1\"\n",
				RuntimeFile: "python-3.11.9\n",
			},
			want: []detect.Result{
				{
					Group:   detect.GroupTool,
					Name:    Name,
					Version: "3.11.9",
					Source:  RuntimeFile,
				},
				{
					Group:   detect.GroupTool,
					Name:    PipenvName,
					Version: DefaultPackageManagerVersion,
					Source:  PipfileFile,
				},
			},
		},
		{
			name: "prefers .python-version over everything",
			files: map[string]string{
				VersionFile: "3.13.2\n",
				RuntimeFile: "python-3.11.9\n",
			},
			want: []detect.Result{
				{
					Group:   detect.GroupTool,
					Name:    Name,
					Version: "3.13.2",
					Source:  VersionFile,
				},
			},
		},
		{
			name: "reports uv from uv.lock and poetry from the tool table",
			files: map[string]string{
				ProjectFile: "[tool.poetry]\nname = \"demo\"\n",
				UVLockFile:  "version = 1\n",
			},
			want: []detect.Result{
				{
					Group:   detect.GroupTool,
					Name:    Name,
					Version: DefaultVersion,
					Source:  ProjectFile,
				},
				{
					Group:   detect.GroupTool,
					Name:    UVName,
					Version: DefaultPackageManagerVersion,
					Source:  UVLockFile,
				},
				{
					Group:   detect.GroupTool,
					Name:    PoetryName,
					Version: DefaultPackageManagerVersion,
					Source:  "pyproject.toml > tool > poetry",
				},
			},
		},
		{
			name: "reports pdm from pdm.lock",
			files: map[string]string{
				ProjectFile: "[project]\n",
				PDMLockFile: "",
			},
			want: []detect.Result{
				{
					Group:   detect.GroupTool,
					Name:    Name,
					Version: DefaultVersion,
					Source:  ProjectFile,
				},
				{
					Group:   detect.GroupTool,
					Name:    PDMName,
					Version: DefaultPackageManagerVersion,
					Source:  PDMLockFile,
				},
			},
		},
		{
			name: "reports a malformed pyproject.toml",
			files: map[string]string{
				ProjectFile: "[project\n",
			},
			wantErr: "parse pyproject.toml",
		},
		{
			name: "reports a malformed Pipfile",
			files: map[string]string{
				PipfileFile: "[requires\n",
			},
			wantErr: "parse Pipfile",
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
