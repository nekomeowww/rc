package elixir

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
			name: "reports nothing without mix.exs",
			files: map[string]string{
				"package.json": `{}`,
			},
		},
		{
			name: "resolves the mix.exs requirement and its OTP",
			files: map[string]string{
				MixFile: "def project do\n  [app: :demo, elixir: \"~> 1.15\"]\nend\n",
			},
			want: []detect.Result{
				{
					Group:   detect.GroupTool,
					Name:    Name,
					Version: "1.15",
					Source:  "mix.exs > elixir",
				},
				{
					Group:   detect.GroupTool,
					Name:    ErlangName,
					Version: "26",
					Source:  "mix.exs > elixir",
				},
			},
		},
		{
			name: "takes the OTP of an -otp- version",
			files: map[string]string{
				MixFile:     "",
				VersionFile: "1.17.3-otp-27\n",
			},
			want: []detect.Result{
				{
					Group:   detect.GroupTool,
					Name:    Name,
					Version: "1.17.3-otp-27",
					Source:  VersionFile,
				},
				{
					Group:   detect.GroupTool,
					Name:    ErlangName,
					Version: "27",
					Source:  VersionFile,
				},
			},
		},
		{
			name: "prefers .erlang-version",
			files: map[string]string{
				MixFile:           "",
				ErlangVersionFile: "26.2.5\n",
			},
			want: []detect.Result{
				{
					Group:   detect.GroupTool,
					Name:    Name,
					Version: DefaultVersion,
					Source:  MixFile,
				},
				{
					Group:   detect.GroupTool,
					Name:    ErlangName,
					Version: "26.2.5",
					Source:  ErlangVersionFile,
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
