package ruby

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
			name: "reports nothing without ruby files",
			files: map[string]string{
				"package.json": `{}`,
			},
		},
		{
			name: "defaults the version for a Gemfile",
			files: map[string]string{
				GemfileFile: "source \"https://rubygems.org\"\n",
			},
			want: []detect.Result{
				{
					Group:   detect.GroupTool,
					Name:    Name,
					Version: DefaultVersion,
					Source:  GemfileFile,
				},
			},
		},
		{
			name: "reads the Gemfile ruby directive",
			files: map[string]string{
				GemfileFile: "ruby \"~> 3.2\"\n",
			},
			want: []detect.Result{
				{
					Group:   detect.GroupTool,
					Name:    Name,
					Version: "3.2",
					Source:  "Gemfile > ruby",
				},
			},
		},
		{
			name: "prefers .ruby-version over the Gemfile",
			files: map[string]string{
				GemfileFile: "ruby '3.3.0'\n",
				VersionFile: "ruby-3.4.1\n",
			},
			want: []detect.Result{
				{
					Group:   detect.GroupTool,
					Name:    Name,
					Version: "3.4.1",
					Source:  VersionFile,
				},
			},
		},
		{
			name: "falls back to the Gemfile.lock RUBY VERSION",
			files: map[string]string{
				GemfileLockFile: "GEM\n  specs:\n\nRUBY VERSION\n   ruby 3.1.2p20\n\nBUNDLED WITH\n   2.5.0\n",
			},
			want: []detect.Result{
				{
					Group:   detect.GroupTool,
					Name:    Name,
					Version: "3.1.2",
					Source:  "Gemfile.lock > RUBY VERSION",
				},
			},
		},
		{
			name: "detects ruby from config.ru",
			files: map[string]string{
				"config.ru": "run App\n",
			},
			want: []detect.Result{
				{
					Group:   detect.GroupTool,
					Name:    Name,
					Version: DefaultVersion,
					Source:  "config.ru",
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
