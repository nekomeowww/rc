package builder

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/enva/pkg/envspec"
	"github.com/nekomeowww/rc/enva/pkg/fspath"
)

func TestHostPath(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	opts := Options{
		Root:         filepath.Join(root, "root"),
		HomeDir:      filepath.Join(root, "home"),
		WorkspaceDir: filepath.Join(root, "ws"),
	}

	t.Run("resolves valid envspec paths under their roots", func(t *testing.T) {
		t.Parallel()

		cases := []struct {
			input string
			want  string
		}{
			{
				input: "",
				want:  opts.HomeDir,
			},
			{
				input: "~",
				want:  opts.HomeDir,
			},
			{
				input: "~/.config/rc",
				want:  filepath.Join(opts.HomeDir, ".config", "rc"),
			},
			{
				input: envspec.DefaultWorkdir,
				want:  opts.WorkspaceDir,
			},
			{
				input: "/workspace/app",
				want:  filepath.Join(opts.WorkspaceDir, "app"),
			},
			{
				input: "/workspace2/app",
				want:  filepath.Join(opts.Root, "workspace2", "app"),
			},
			{
				input: "/opt/rc/envs/py",
				want:  filepath.Join(opts.Root, "opt", "rc", "envs", "py"),
			},
			{
				input: "subdir/file",
				want:  filepath.Join(opts.HomeDir, "subdir", "file"),
			},
		}
		for _, tc := range cases {
			got, err := opts.hostPath(tc.input)
			require.NoError(t, err, "input %q", tc.input)
			assert.Equal(t, tc.want, got, "input %q", tc.input)
		}
	})

	t.Run("rejects paths that escape their root", func(t *testing.T) {
		t.Parallel()

		cases := []struct {
			input   string
			wantErr error
		}{
			{
				input:   "../../escape",
				wantErr: fspath.ErrNotLocal,
			},
			{
				input:   `..\..\escape`,
				wantErr: fspath.ErrForbidden,
			},
			{
				input:   "~/../escape",
				wantErr: fspath.ErrNotLocal,
			},
			{
				input:   `~/..\..\escape`,
				wantErr: fspath.ErrForbidden,
			},
			{
				input:   "/workspace/../escape",
				wantErr: fspath.ErrNotClean,
			},
			{
				input:   `/workspace/..\..\escape`,
				wantErr: fspath.ErrForbidden,
			},
			{
				input:   "/../escape",
				wantErr: fspath.ErrNotClean,
			},
			{
				input:   `C:\Windows`,
				wantErr: fspath.ErrForbidden,
			},
			{
				input:   "C:escape",
				wantErr: fspath.ErrNotLocal,
			},
			{
				input:   "a\x00b",
				wantErr: fspath.ErrForbidden,
			},
		}
		for _, tc := range cases {
			_, err := opts.hostPath(tc.input)
			require.ErrorIs(t, err, tc.wantErr, "input %q", tc.input)
		}
	})
}
