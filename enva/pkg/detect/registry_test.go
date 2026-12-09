package detect

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	testPixi   = "pixi"
	testMise   = "mise"
	testNode   = "node"
	testPython = "python"
	testFirst  = "first"
	testSecond = "second"

	testGoMod       = "go.mod"
	testPackageJSON = "package.json"
)

type fakeDetector struct {
	name    string
	results []Result
	err     error
	calls   int
}

func (d *fakeDetector) Name() string {
	return d.name
}

func (d *fakeDetector) Detect(context.Context, fs.FS) ([]Result, error) {
	d.calls++
	return d.results, d.err
}

func TestRegistryRun(t *testing.T) {
	t.Parallel()

	t.Run("runs every detector when one fails and joins the errors", func(t *testing.T) {
		t.Parallel()

		errPixi := errors.New("parse pixi.toml")
		errNode := errors.New("parse package.json")
		pixi := &fakeDetector{
			name: testPixi,
			err:  errPixi,
		}
		mise := &fakeDetector{
			name: testMise,
			results: []Result{
				{
					Group: GroupToolManager,
					Name:  testMise,
				},
			},
		}
		node := &fakeDetector{
			name: testNode,
			err:  errNode,
		}

		reg, err := NewRegistry(pixi, mise, node)
		require.NoError(t, err)

		results, err := reg.Run(t.Context(), fstest.MapFS{})
		require.Error(t, err)
		require.ErrorIs(t, err, errPixi)
		require.ErrorIs(t, err, errNode)
		assert.Contains(t, err.Error(), `detector "pixi"`)
		assert.Contains(t, err.Error(), `detector "node"`)

		assert.Equal(t, 1, pixi.calls)
		assert.Equal(t, 1, mise.calls)
		assert.Equal(t, 1, node.calls)
		assert.Equal(t, Results{
			{
				Detector: testMise,
				Group:    GroupToolManager,
				Name:     testMise,
			},
		}, results)
	})

	t.Run("orders results by group, then registration, then detector order", func(t *testing.T) {
		t.Parallel()

		first := &fakeDetector{
			name: testFirst,
			results: []Result{
				{
					Group:   GroupTool,
					Name:    "rust",
					Version: "1.84",
				},
				{
					Group: GroupToolManager,
					Name:  testMise,
				},
				{
					Group:   GroupTool,
					Name:    testNode,
					Version: "22",
				},
			},
		}
		second := &fakeDetector{
			name: testSecond,
			results: []Result{
				{
					Group:   GroupTool,
					Name:    "go",
					Version: "1.26.0",
				},
				{
					Group: GroupOverlay,
					Name:  testPixi,
					Files: map[string]string{
						"pixi.toml": "[workspace]\n",
					},
				},
			},
		}

		reg, err := NewRegistry(first, second)
		require.NoError(t, err)

		results, err := reg.Run(t.Context(), fstest.MapFS{})
		require.NoError(t, err)

		type key struct {
			Detector string
			Group    Group
			Name     string
		}

		got := make([]key, 0, len(results))
		for _, r := range results {
			got = append(got, key{
				Detector: r.Detector,
				Group:    r.Group,
				Name:     r.Name,
			})
		}

		assert.Equal(t, []key{
			{
				Detector: testSecond,
				Group:    GroupOverlay,
				Name:     testPixi,
			},
			{
				Detector: testFirst,
				Group:    GroupToolManager,
				Name:     testMise,
			},
			{
				Detector: testFirst,
				Group:    GroupTool,
				Name:     "rust",
			},
			{
				Detector: testFirst,
				Group:    GroupTool,
				Name:     testNode,
			},
			{
				Detector: testSecond,
				Group:    GroupTool,
				Name:     "go",
			},
		}, got)

		assert.Len(t, results.FilterByGroup(GroupTool), 3)
		assert.Len(t, results.FilterByGroup(GroupOverlay), 1)
	})

	t.Run("drops an invalid result and reports it as an error of its detector", func(t *testing.T) {
		t.Parallel()

		d := &fakeDetector{
			name: "broken",
			results: []Result{
				{
					Group: GroupTool,
					Name:  testNode,
				},
				{
					Group:   GroupTool,
					Name:    "go",
					Version: "1.26.0",
				},
				{
					Group: Group("unknown"),
					Name:  "x",
				},
				{
					Group:    GroupOverlay,
					Name:     testPixi,
					LockFile: "pixi.lock",
				},
			},
		}
		reg, err := NewRegistry(d)
		require.NoError(t, err)

		results, err := reg.Run(t.Context(), fstest.MapFS{})
		require.Error(t, err)
		assert.Contains(t, err.Error(), `tool "node" has an empty version`)
		assert.Contains(t, err.Error(), `unknown group "unknown"`)
		assert.Contains(t, err.Error(), `lockfile "pixi.lock"`)
		require.Len(t, results, 1)
		assert.Equal(t, "go", results[0].Name)
	})

	t.Run("ignores inferred tools the default environment of an overlay provides", func(t *testing.T) {
		t.Parallel()

		pixi := &fakeDetector{
			name: testPixi,
			results: []Result{
				{
					Group: GroupOverlay,
					Name:  testPixi,
					Provides: []string{
						testPython,
					},
				},
				{
					Group:   GroupOverlay,
					Name:    testPixi,
					EnvName: "docs",
					Provides: []string{
						"ruby",
					},
				},
			},
		}
		mise := &fakeDetector{
			name: testMise,
			results: []Result{
				{
					Group: GroupToolManager,
					Name:  testMise,
				},
				{
					Group:   GroupTool,
					Name:    testPython,
					Version: "3.13",
				},
			},
		}
		language := &fakeDetector{
			name: "language",
			results: []Result{
				{
					Group:   GroupTool,
					Name:    testPython,
					Version: "3.12",
				},
				{
					Group:   GroupTool,
					Name:    "ruby",
					Version: "3.4",
				},
			},
		}

		reg, err := NewRegistry(pixi, mise, language)
		require.NoError(t, err)

		results, err := reg.Run(t.Context(), fstest.MapFS{})
		require.NoError(t, err)

		tools := results.FilterByGroup(GroupTool)
		require.Len(t, tools, 3)
		assert.Empty(t, tools[0].Ignored, "a tool manager pin is kept")
		assert.Equal(t, "provided by overlay pixi", tools[1].Ignored)
		assert.Empty(t, tools[2].Ignored, "only the default environment counts")
	})

	t.Run("accepts a tool resolved at build without a version", func(t *testing.T) {
		t.Parallel()

		d := &fakeDetector{
			name: testMise,
			results: []Result{
				{
					Group:           GroupTool,
					Name:            "go",
					ResolvedAtBuild: true,
				},
				{
					Group:           GroupTool,
					Name:            testNode,
					Version:         "22",
					ResolvedAtBuild: true,
				},
			},
		}
		reg, err := NewRegistry(d)
		require.NoError(t, err)

		results, err := reg.Run(t.Context(), fstest.MapFS{})
		require.ErrorContains(t, err, `tool "node" is resolved at build and has version "22"`)
		require.Len(t, results, 1)
		assert.Equal(t, "go", results[0].Name)
	})

	t.Run("reports every detector as failed when the context is canceled", func(t *testing.T) {
		t.Parallel()

		d := &fakeDetector{
			name: testNode,
		}
		reg, err := NewRegistry(d)
		require.NoError(t, err)

		ctx, cancel := context.WithCancel(t.Context())
		cancel()

		_, err = reg.Run(ctx, fstest.MapFS{})
		require.ErrorIs(t, err, context.Canceled)
		assert.Equal(t, 0, d.calls)
	})
}

func TestRegistryRegister(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		detectors []Detector
		wantErr   string
	}{
		{
			name: "rejects a detector registered twice",
			detectors: []Detector{
				&fakeDetector{
					name: testNode,
				},
				&fakeDetector{
					name: testNode,
				},
			},
			wantErr: `detector "node" is already registered`,
		},
		{
			name: "rejects a detector without a name",
			detectors: []Detector{
				&fakeDetector{},
			},
			wantErr: "empty name",
		},
		{
			name: "rejects a nil detector",
			detectors: []Detector{
				nil,
			},
			wantErr: "detector is nil",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			_, err := NewRegistry(tc.detectors...)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantErr)
		})
	}
}

func TestReadFile(t *testing.T) {
	t.Parallel()

	fsys := fstest.MapFS{
		testGoMod: &fstest.MapFile{
			Data: []byte("module example.com/demo\n"),
		},
		"dir/inner": &fstest.MapFile{
			Data: []byte("x"),
		},
	}

	tests := []struct {
		name     string
		file     string
		wantOK   bool
		wantData string
	}{
		{
			name:     "reads a file that exists",
			file:     testGoMod,
			wantOK:   true,
			wantData: "module example.com/demo\n",
		},
		{
			name: "reports a missing file as absent",
			file: testPackageJSON,
		},
		{
			name: "reports a directory as absent",
			file: "dir",
		},
	}

	t.Run("reports a file under a path that is a file as absent", func(t *testing.T) {
		t.Parallel()

		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, testMise), []byte(testMise), 0o755))
		data, ok, err := ReadFile(os.DirFS(dir), "mise/config.toml")
		require.NoError(t, err)
		assert.False(t, ok)
		assert.Empty(t, data)
	})

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			data, ok, err := ReadFile(fsys, tc.file)
			require.NoError(t, err)
			assert.Equal(t, tc.wantOK, ok)
			assert.Equal(t, tc.wantData, string(data))
		})
	}
}
