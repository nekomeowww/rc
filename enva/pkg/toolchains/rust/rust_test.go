package rust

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
			name: "reports nothing without Cargo.toml",
			files: map[string]string{
				"go.mod": "",
			},
		},
		{
			name: "maps the edition to a release",
			files: map[string]string{
				ManifestFile: "[package]\nname = \"demo\"\nedition = \"2021\"\n",
			},
			want: []detect.Result{
				{
					Group:   detect.GroupTool,
					Name:    Name,
					Version: "1.84.0",
					Source:  "Cargo.toml > package > edition",
				},
			},
		},
		{
			name: "prefers rust-version over the edition",
			files: map[string]string{
				ManifestFile:    "[package]\nedition = \"2024\"\nrust-version = \"1.86\"\n",
				".rust-version": "1.80\n",
			},
			want: []detect.Result{
				{
					Group:   detect.GroupTool,
					Name:    Name,
					Version: "1.86",
					Source:  "Cargo.toml > package > rust-version",
				},
			},
		},
		{
			name: "reads package keys inherited from the workspace",
			files: map[string]string{
				ManifestFile: "[workspace.package]\nedition = \"2024\"\nrust-version = \"1.89\"\n\n" +
					"[package]\nname = \"demo\"\nedition.workspace = true\nrust-version.workspace = true\n\n" +
					"[workspace]\nmembers = [\".\"]\n",
			},
			want: []detect.Result{
				{
					Group:   detect.GroupTool,
					Name:    Name,
					Version: "1.89",
					Source:  "Cargo.toml > workspace > package > rust-version",
				},
			},
		},
		{
			name: "maps an edition inherited from the workspace",
			files: map[string]string{
				ManifestFile: "[workspace.package]\nedition = \"2024\"\n\n[package]\nedition.workspace = true\n",
			},
			want: []detect.Result{
				{
					Group:   detect.GroupTool,
					Name:    Name,
					Version: "1.85.1",
					Source:  "Cargo.toml > workspace > package > edition",
				},
			},
		},
		{
			name: "reads a rust-toolchain file written in TOML",
			files: map[string]string{
				LegacyToolchainFile: "# rustup 1.23 or newer reads TOML here.\n\n[toolchain]\nchannel = \"1.98.1\"\n",
			},
			want: []detect.Result{
				{
					Group:   detect.GroupTool,
					Name:    Name,
					Version: "1.98.1",
					Source:  "rust-toolchain > toolchain > channel",
				},
			},
		},
		{
			name: "prefers the toolchain channel",
			files: map[string]string{
				ManifestFile:  "[package]\nrust-version = \"1.86\"\n",
				ToolchainFile: "[toolchain]\nchannel = \"nightly-2026-01-15\"\n",
			},
			want: []detect.Result{
				{
					Group:   detect.GroupTool,
					Name:    Name,
					Version: "nightly-2026-01-15",
					Source:  "rust-toolchain.toml > toolchain > channel",
				},
			},
		},
		{
			name: "reads the legacy toolchain file",
			files: map[string]string{
				LegacyToolchainFile: "stable\n",
			},
			want: []detect.Result{
				{
					Group:   detect.GroupTool,
					Name:    Name,
					Version: "stable",
					Source:  LegacyToolchainFile,
				},
			},
		},
		{
			name: "defaults the version",
			files: map[string]string{
				ManifestFile: "[package]\nname = \"demo\"\n",
			},
			want: []detect.Result{
				{
					Group:   detect.GroupTool,
					Name:    Name,
					Version: DefaultVersion,
					Source:  ManifestFile,
				},
			},
		},
		{
			name: "reports a malformed Cargo.toml",
			files: map[string]string{
				ManifestFile: "[package\n",
			},
			wantErr: "parse Cargo.toml",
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
