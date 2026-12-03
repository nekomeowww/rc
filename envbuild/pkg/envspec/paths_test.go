package envspec_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/envbuild/pkg/envspec"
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
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				err := envspec.ValidateInlineFilePath(tc.path)
				require.Error(t, err, "path %q should be rejected", tc.path)
			})
		}
	})
}
