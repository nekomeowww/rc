package golang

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
			name: "reads the go directive",
			files: map[string]string{
				ModFile: "module example.com/demo\n\ngo 1.26.0\n",
			},
			want: []detect.Result{
				{
					Group:   detect.GroupTool,
					Name:    Name,
					Version: "1.26.0",
					Source:  "go.mod > go",
				},
			},
		},
		{
			name: "prefers the toolchain directive",
			files: map[string]string{
				ModFile: "module example.com/demo\n\ngo 1.25.0\n\ntoolchain go1.26.1-custom\n",
			},
			want: []detect.Result{
				{
					Group:   detect.GroupTool,
					Name:    Name,
					Version: "1.26.1",
					Source:  "go.mod > toolchain",
				},
			},
		},
		{
			name: "prefers go.work over go.mod",
			files: map[string]string{
				ModFile:  "module example.com/demo\n\ngo 1.25.0\n",
				WorkFile: "go 1.26.2\n\nuse .\n",
			},
			want: []detect.Result{
				{
					Group:   detect.GroupTool,
					Name:    Name,
					Version: "1.26.2",
					Source:  "go.work > go",
				},
			},
		},
		{
			name: "prefers .go-version over go.mod",
			files: map[string]string{
				ModFile:     "module example.com/demo\n\ngo 1.25.0\n",
				VersionFile: "v1.26.3\n",
			},
			want: []detect.Result{
				{
					Group:   detect.GroupTool,
					Name:    Name,
					Version: "1.26.3",
					Source:  VersionFile,
				},
			},
		},
		{
			name: "defaults the version for main.go alone",
			files: map[string]string{
				MainFile: "package main\n",
			},
			want: []detect.Result{
				{
					Group:   detect.GroupTool,
					Name:    Name,
					Version: DefaultVersion,
					Source:  MainFile,
				},
			},
		},
		{
			name: "reports a malformed go.mod",
			files: map[string]string{
				ModFile: "module example.com/demo\n\ngo 1.26 1.27\n",
			},
			wantErr: "parse go.mod",
		},
		{
			name: "reports a malformed go.work",
			files: map[string]string{
				WorkFile: "go 1.26 1.27\n",
			},
			wantErr: "parse go.work",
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
