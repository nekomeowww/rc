/*
Copyright 2026.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package clidoc_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/pkg/refdoc/clidoc"
)

const toolName = "tool"

func newTree(t *testing.T) *cobra.Command {
	t.Helper()

	home, err := os.UserHomeDir()
	require.NoError(t, err)

	root := &cobra.Command{
		Use:     toolName,
		Short:   "Run the tool",
		Version: "1.0.0",
	}
	root.PersistentFlags().StringP("namespace", "n", "", "Namespace for the request")

	group := &cobra.Command{
		Use:     "workspace",
		Short:   "Manage Workspaces",
		Aliases: []string{"ws"},
	}
	group.PersistentFlags().String("workspace", "", "Workspace name")

	get := &cobra.Command{
		Use:     "get NAME",
		Short:   "Show a Workspace named <name>",
		Example: "tool workspace get demo",
		Run:     func(*cobra.Command, []string) {},
	}
	// NOTICE: joined with "/" rather than filepath.Join, so the expected default
	// is the same on Windows, where filepath.Join would use a backslash.
	get.Flags().String("cache", home+"/.tool", "Cache directory")
	get.Flags().String("socket", "/run/tool.sock", "Socket path")
	get.Flags().Bool("secret", false, "Hidden flag")
	require.NoError(t, get.Flags().MarkHidden("secret"))

	hidden := &cobra.Command{
		Use:    "internal",
		Hidden: true,
		Run:    func(*cobra.Command, []string) {},
	}

	group.AddCommand(get)
	root.AddCommand(group, hidden)

	return root
}

func TestRender(t *testing.T) {
	t.Parallel()

	page := string(clidoc.Render(clidoc.Page{
		Title: toolName,
		Roots: []*cobra.Command{
			newTree(t),
		},
		Replacements: []clidoc.Replacement{
			{
				Old: "/run/tool.sock",
				New: "<endpoint>",
			},
		},
	}))

	t.Run("lists every visible command", func(t *testing.T) {
		t.Parallel()

		assert.Contains(t, page, "| [`tool workspace get`](#tool-workspace-get) | Show a Workspace named &lt;name&gt; |")
		assert.Contains(t, page, "[`tool completion`](#tool-completion)")
		assert.NotContains(t, page, "internal")
	})

	t.Run("lists the root persistent flags once as global flags", func(t *testing.T) {
		t.Parallel()

		assert.Contains(t, page, "| `--namespace` | `-n` | string | — | Namespace for the request |")
		assert.Contains(t, page, "| `--version` | `-v` | bool | `false` |")
	})

	t.Run("renders a command section", func(t *testing.T) {
		t.Parallel()

		assert.Contains(t, page, "## tool workspace get {#tool-workspace-get}")
		assert.Contains(t, page, "```text\ntool workspace get NAME [flags]\n```")
		assert.Contains(t, page, "Examples:\n\n```sh\ntool workspace get demo\n```")
		assert.Contains(t, page, "Aliases: `ws`")
		assert.Contains(t, page, "Also accepts the flags of [`tool workspace`](#tool-workspace).")
		assert.NotContains(t, page, "--secret")
	})

	t.Run("replaces machine and page values in defaults", func(t *testing.T) {
		t.Parallel()

		assert.Contains(t, page, "| `--cache` | — | string | `$HOME/.tool` | Cache directory |")
		assert.Contains(t, page, "| `--socket` | — | string | `<endpoint>` | Socket path |")
	})
}

func TestWriteFile(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "cli", "tool.md")

	require.NoError(t, clidoc.WriteFile(path, clidoc.Page{
		Title: toolName,
		Roots: []*cobra.Command{
			newTree(t),
		},
	}))

	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Contains(t, string(data), "# tool {#cli-reference}")
}
