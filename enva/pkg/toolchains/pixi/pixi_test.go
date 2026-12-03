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

			fsys := fstest.MapFS{}
			for name, body := range tc.files {
				fsys[name] = &fstest.MapFile{
					Data: []byte(body),
				}
			}

			got, err := Detector{}.Detect(t.Context(), fsys)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}
