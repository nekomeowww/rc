package pixi

import (
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/enva/pkg/detect"
)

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
				"python",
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
				"python",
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
