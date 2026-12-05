package pixi

import (
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/enva/pkg/detect"
)

const testPython = "python"

func TestDetector(t *testing.T) {
	t.Parallel()

	const (
		lock     = "version: 6\n"
		manifest = "[workspace]\n"
	)

	tests := []struct {
		name  string
		files map[string]string
		want  []detect.Result
	}{
		{
			name: "reports nothing without pixi.toml",
			files: map[string]string{
				LockFile: lock,
			},
		},
		{
			name: "reports an overlay without a lockfile",
			files: map[string]string{
				ManifestFile: manifest,
			},
			want: []detect.Result{
				{
					Group:  detect.GroupOverlay,
					Name:   Name,
					Source: ManifestFile,
					Files: map[string]string{
						ManifestFile: manifest,
					},
				},
			},
		},
		{
			name: "reports an overlay with its lockfile",
			files: map[string]string{
				ManifestFile: manifest,
				LockFile:     lock,
			},
			want: []detect.Result{
				{
					Group:    detect.GroupOverlay,
					Name:     Name,
					Source:   ManifestFile,
					LockFile: LockFile,
					Files: map[string]string{
						ManifestFile: manifest,
						LockFile:     lock,
					},
				},
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, err := Detector{}.Detect(t.Context(), mapFS(tc.files))
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestDetectorEnvironments(t *testing.T) {
	t.Parallel()

	const manifest = `[workspace]
channels = ["conda-forge"]

[dependencies]
nodejs = ">=22"
openjdk = "21.*"

[pypi-dependencies]
Ruamel_Yaml = "*"

[target.linux-64.dependencies]
cmake = "*"

[target.osx-arm64.dependencies]
ninja = "*"

[target.unix.pypi-dependencies]
uv = "*"

[feature.py.dependencies]
python = "3.12.*"

[feature.py.target.linux.dependencies]
go = "*"

[environments]
test = ["py"]
bare = { features = ["py"], no-default-feature = true, solve-group = "default" }
docs = { no-default-feature = true, dependencies = { mkdocs = "*" } }
`

	got, err := Detector{}.Detect(t.Context(), mapFS(map[string]string{
		ManifestFile: manifest,
	}))
	require.NoError(t, err)

	files := map[string]string{
		ManifestFile: manifest,
	}
	assert.Equal(t, []detect.Result{
		{
			Group:  detect.GroupOverlay,
			Name:   Name,
			Source: ManifestFile,
			Files:  files,
			Provides: []string{
				"cmake",
				"java",
				"node",
				"ruamel-yaml",
				"uv",
			},
		},
		{
			Group:   detect.GroupOverlay,
			Name:    Name,
			Source:  ManifestFile,
			Files:   files,
			EnvName: "bare",
			Provides: []string{
				"go",
				testPython,
			},
		},
		{
			Group:   detect.GroupOverlay,
			Name:    Name,
			Source:  ManifestFile,
			Files:   files,
			EnvName: "docs",
			Provides: []string{
				"mkdocs",
			},
		},
		{
			Group:   detect.GroupOverlay,
			Name:    Name,
			Source:  ManifestFile,
			Files:   files,
			EnvName: "test",
			Provides: []string{
				"cmake",
				"go",
				"java",
				"node",
				testPython,
				"ruamel-yaml",
				"uv",
			},
		},
	}, got)

	_, err = Detector{}.Detect(t.Context(), mapFS(map[string]string{
		ManifestFile: "[environments]\ntest = 1\n",
	}))
	require.ErrorContains(t, err, `environment "test"`)
}

func mapFS(files map[string]string) fstest.MapFS {
	fsys := fstest.MapFS{}
	for name, body := range files {
		fsys[name] = &fstest.MapFile{
			Data: []byte(body),
		}
	}

	return fsys
}

func TestDetectorPyProject(t *testing.T) {
	t.Parallel()

	const pyproject = `[project]
name = "demo"
requires-python = ">= 3.11"
dependencies = [
  "Ultralytics>=8.4,<9",
  "numpy",
]

[tool.pixi.workspace]
channels = ["conda-forge"]
platforms = ["linux-64"]

[tool.pixi.dependencies]
ruff = "*"

[tool.pixi.target.linux-64.pypi-dependencies]
torch = "*"

[tool.pixi.environments]
gpu = ["cuda"]

[tool.pixi.feature.cuda.dependencies]
cuda-version = "12.*"
`

	t.Run("reads a pixi manifest in pyproject.toml", func(t *testing.T) {
		t.Parallel()

		got, err := Detector{}.Detect(t.Context(), mapFS(map[string]string{
			PyProjectFile: pyproject,
			LockFile:      "version: 6\n",
		}))
		require.NoError(t, err)

		files := map[string]string{
			PyProjectFile: pyproject,
			LockFile:      "version: 6\n",
		}
		assert.Equal(t, []detect.Result{
			{
				Group:    detect.GroupOverlay,
				Name:     Name,
				Source:   PyProjectFile + " > tool > pixi",
				Files:    files,
				LockFile: LockFile,
				Provides: []string{
					"numpy",
					testPython,
					"ruff",
					"torch",
					"ultralytics",
				},
			},
			{
				Group:    detect.GroupOverlay,
				Name:     Name,
				Source:   PyProjectFile + " > tool > pixi",
				Files:    files,
				LockFile: LockFile,
				EnvName:  "gpu",
				Provides: []string{
					"cuda-version",
					"numpy",
					testPython,
					"ruff",
					"torch",
					"ultralytics",
				},
			},
		}, got)
	})

	t.Run("prefers pixi.toml", func(t *testing.T) {
		t.Parallel()

		got, err := Detector{}.Detect(t.Context(), mapFS(map[string]string{
			ManifestFile:  "[workspace]\n",
			PyProjectFile: pyproject,
		}))
		require.NoError(t, err)
		require.Len(t, got, 1)
		assert.Equal(t, ManifestFile, got[0].Source)
	})

	t.Run("reports nothing for a pyproject.toml without pixi", func(t *testing.T) {
		t.Parallel()

		got, err := Detector{}.Detect(t.Context(), mapFS(map[string]string{
			PyProjectFile: "[project]\nname = \"demo\"\n",
		}))
		require.NoError(t, err)
		assert.Empty(t, got)
	})
}
