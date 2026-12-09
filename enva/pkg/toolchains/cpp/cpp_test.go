package cpp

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
			name: "reports nothing without a build system",
			files: map[string]string{
				"main.c": "",
			},
		},
		{
			name: "reports cmake with ninja",
			files: map[string]string{
				CMakeFile: "",
			},
			want: []detect.Result{
				{
					Group:   detect.GroupTool,
					Name:    CMakeName,
					Version: DefaultVersion,
					Source:  CMakeFile,
				},
				{
					Group:   detect.GroupTool,
					Name:    NinjaName,
					Version: DefaultVersion,
					Source:  CMakeFile,
				},
			},
		},
		{
			name: "reports both build systems once with ninja",
			files: map[string]string{
				CMakeFile: "",
				MesonFile: "",
			},
			want: []detect.Result{
				{
					Group:   detect.GroupTool,
					Name:    CMakeName,
					Version: DefaultVersion,
					Source:  CMakeFile,
				},
				{
					Group:   detect.GroupTool,
					Name:    MesonName,
					Version: DefaultVersion,
					Source:  MesonFile,
				},
				{
					Group:   detect.GroupTool,
					Name:    NinjaName,
					Version: DefaultVersion,
					Source:  CMakeFile,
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
