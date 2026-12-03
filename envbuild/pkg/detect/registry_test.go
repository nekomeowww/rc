package detect_test

import (
	"context"
	"errors"
	"io/fs"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/envbuild/pkg/detect"
)

const (
	testPixi   = "pixi"
	testMise   = "mise"
	testNode   = "node"
	testFirst  = "first"
	testSecond = "second"
)

type fakeDetector struct {
	name    string
	results []detect.Result
	err     error
	calls   int
}

func (d *fakeDetector) Name() string {
	return d.name
}

func (d *fakeDetector) Detect(context.Context, fs.FS) ([]detect.Result, error) {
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
			results: []detect.Result{
				{
					Group: detect.GroupToolManager,
					Name:  testMise,
				},
			},
		}
		node := &fakeDetector{
			name: testNode,
			err:  errNode,
		}

		reg, err := detect.NewRegistry(pixi, mise, node)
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
		assert.Equal(t, detect.Results{
			{
				Detector: testMise,
				Group:    detect.GroupToolManager,
				Name:     testMise,
			},
		}, results)
	})

	t.Run("orders results by group, then registration, then detector order", func(t *testing.T) {
		t.Parallel()

		first := &fakeDetector{
			name: testFirst,
			results: []detect.Result{
				{
					Group:   detect.GroupTool,
					Name:    "rust",
					Version: "1.84",
				},
				{
					Group: detect.GroupToolManager,
					Name:  testMise,
				},
				{
					Group:   detect.GroupTool,
					Name:    testNode,
					Version: "22",
				},
			},
		}
		second := &fakeDetector{
			name: testSecond,
			results: []detect.Result{
				{
					Group:   detect.GroupTool,
					Name:    "go",
					Version: "1.26.0",
				},
				{
					Group: detect.GroupOverlay,
					Name:  testPixi,
					Files: map[string]string{
						"pixi.toml": "[workspace]\n",
					},
				},
			},
		}

		reg, err := detect.NewRegistry(first, second)
		require.NoError(t, err)

		results, err := reg.Run(t.Context(), fstest.MapFS{})
		require.NoError(t, err)

		type key struct {
			Detector string
			Group    detect.Group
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
				Group:    detect.GroupOverlay,
				Name:     testPixi,
			},
			{
				Detector: testFirst,
				Group:    detect.GroupToolManager,
				Name:     testMise,
			},
			{
				Detector: testFirst,
				Group:    detect.GroupTool,
				Name:     "rust",
			},
			{
				Detector: testFirst,
				Group:    detect.GroupTool,
				Name:     testNode,
			},
			{
				Detector: testSecond,
				Group:    detect.GroupTool,
				Name:     "go",
			},
		}, got)

		assert.Len(t, results.Group(detect.GroupTool), 3)
		assert.Len(t, results.Group(detect.GroupOverlay), 1)
	})

	t.Run("drops an invalid result and reports it as an error of its detector", func(t *testing.T) {
		t.Parallel()

		d := &fakeDetector{
			name: "broken",
			results: []detect.Result{
				{
					Group: detect.GroupTool,
					Name:  testNode,
				},
				{
					Group:   detect.GroupTool,
					Name:    "go",
					Version: "1.26.0",
				},
				{
					Group: detect.Group("unknown"),
					Name:  "x",
				},
				{
					Group:    detect.GroupOverlay,
					Name:     testPixi,
					LockFile: "pixi.lock",
				},
			},
		}
		reg, err := detect.NewRegistry(d)
		require.NoError(t, err)

		results, err := reg.Run(t.Context(), fstest.MapFS{})
		require.Error(t, err)
		assert.Contains(t, err.Error(), `tool "node" has an empty version`)
		assert.Contains(t, err.Error(), `unknown group "unknown"`)
		assert.Contains(t, err.Error(), `lockfile "pixi.lock"`)
		require.Len(t, results, 1)
		assert.Equal(t, "go", results[0].Name)
	})

	t.Run("reports every detector as failed when the context is canceled", func(t *testing.T) {
		t.Parallel()

		d := &fakeDetector{
			name: testNode,
		}
		reg, err := detect.NewRegistry(d)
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
		detectors []detect.Detector
		wantErr   string
	}{
		{
			name: "rejects a detector registered twice",
			detectors: []detect.Detector{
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
			detectors: []detect.Detector{
				&fakeDetector{},
			},
			wantErr: "empty name",
		},
		{
			name: "rejects a nil detector",
			detectors: []detect.Detector{
				nil,
			},
			wantErr: "detector is nil",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			_, err := detect.NewRegistry(tc.detectors...)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantErr)
		})
	}
}

func TestReadFile(t *testing.T) {
	t.Parallel()

	fsys := fstest.MapFS{
		"go.mod": &fstest.MapFile{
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
			file:     "go.mod",
			wantOK:   true,
			wantData: "module example.com/demo\n",
		},
		{
			name: "reports a missing file as absent",
			file: "package.json",
		},
		{
			name: "reports a directory as absent",
			file: "dir",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			data, ok, err := detect.ReadFile(fsys, tc.file)
			require.NoError(t, err)
			assert.Equal(t, tc.wantOK, ok)
			assert.Equal(t, tc.wantData, string(data))
		})
	}
}
