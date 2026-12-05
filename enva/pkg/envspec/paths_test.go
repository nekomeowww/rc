package envspec

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestValidateInlineFilePath(t *testing.T) {
	t.Parallel()

	t.Run("rejects invalid inline file paths", func(t *testing.T) {
		t.Parallel()

		cases := []struct {
			name string
			path string
		}{
			{
				name: "empty",
				path: "",
			},
			{
				name: "path outside workspace and home",
				path: testEtcPasswd,
			},
			{
				name: "relative path",
				path: "foo/bar",
			},
			{
				name: "traversal out of home",
				path: "~/../etc/shadow",
			},
			{
				name: "nested traversal out of home",
				path: "~/.config/../../etc/passwd",
			},
			{
				name: "traversal out of workspace",
				path: "/workspace/../root/.ssh/id_rsa",
			},
			{
				name: "workspace root only",
				path: "/workspace/",
			},
			{
				name: "home root only",
				path: "~/",
			},
			{
				name: "backslash",
				path: `~/foo\bar`,
			},
			{
				name: "dot segment",
				path: "/workspace/./file",
			},
			{
				name: "workspace dot",
				path: "/workspace/.",
			},
			{
				name: "trailing slash",
				path: "/workspace/dir/",
			},
			{
				name: "backslash traversal under home",
				path: `~/..\..\secret`,
			},
			{
				name: "drive volume under home",
				path: "~/D:secret",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				err := ValidateInlineFilePath(tc.path)
				require.Error(t, err, "path %q should be rejected", tc.path)
			})
		}
	})

	t.Run("accepts valid inline file paths", func(t *testing.T) {
		t.Parallel()

		for _, p := range []string{
			"~/.bashrc",
			"~/.config/rc/settings.json",
			"/workspace/app/config.yaml",
		} {
			require.NoError(t, ValidateInlineFilePath(p), "path %q", p)
		}
	})
}

func TestValidateEnvPath(t *testing.T) {
	t.Parallel()

	t.Run("accepts valid env paths", func(t *testing.T) {
		t.Parallel()

		for _, p := range []string{
			"~",
			"~/.config",
			"/workspace",
			"/workspace/app",
			"/opt/tools",
			"subdir",
			"a/b",
		} {
			require.NoError(t, validateEnvPath(p), "path %q", p)
		}
	})

	t.Run("rejects escaping or non-slash env paths", func(t *testing.T) {
		t.Parallel()

		for _, p := range []string{
			"",
			`..\..\secret`,
			`~/..\..\secret`,
			"/workspace/../secret",
			`C:\Windows`,
			"D:secret",
			"a\x00b",
		} {
			require.Error(t, validateEnvPath(p), "path %q", p)
		}
	})

	t.Run("validates dotfiles targetPath and runtime workdir with fspath", func(t *testing.T) {
		t.Parallel()

		for _, target := range []string{
			`~/..\..\dotfiles`,
			`C:\dotfiles`,
		} {
			spec := minimalSpec()
			spec.UserSpace = &UserSpec{
				Dotfiles: &DotfilesSpec{
					Repository: "https://example.com/dotfiles.git",
					TargetPath: target,
				},
			}
			requireFieldError(t, spec.Validate(), "userSpace.dotfiles.targetPath", RulePath)
		}

		for _, workdir := range []string{
			`C:\workspace`,
			"/workspace/../secret",
			`/workspace/a\b`,
			"/workspace/",
		} {
			spec := minimalSpec()
			spec.Runtime = RuntimeSpec{
				Workdir: workdir,
			}
			requireFieldError(t, spec.Validate(), "runtime.workdir", RulePath)
		}
	})
}
