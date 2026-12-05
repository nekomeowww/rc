package plan

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func writeFile(t *testing.T, path, content string) {
	t.Helper()

	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
}

// testRemote is the normalized remote of github.com/example/app.
const testRemote = "github.com/example/app"

const testGitConfig = `[core]
	repositoryformatversion = 0
	bare = false
[remote "upstream"]
	url = https://github.com/example/fork.git
[remote "origin"]
	url = git@github.com:Example/App.git
	fetch = +refs/heads/*:refs/remotes/origin/*
[branch "main"]
	remote = origin
`

func TestReadRemote(t *testing.T) {
	t.Parallel()

	t.Run("reads origin from the config of a .git directory", func(t *testing.T) {
		t.Parallel()

		dir := t.TempDir()
		writeFile(t, filepath.Join(dir, ".git", "config"), testGitConfig)

		remote, err := ReadRemote(dir)
		require.NoError(t, err)
		assert.Equal(t, "github.com/Example/App", remote)
	})

	t.Run("follows a worktree's .git file to the common directory", func(t *testing.T) {
		t.Parallel()

		root := t.TempDir()
		common := filepath.Join(root, "repo.git")
		writeFile(t, filepath.Join(common, "config"), testGitConfig)
		writeFile(t, filepath.Join(common, "worktrees", "wt", "commondir"), "../..\n")
		checkout := filepath.Join(root, "wt")
		writeFile(t, filepath.Join(checkout, ".git"), "gitdir: ../repo.git/worktrees/wt\n")

		remote, err := ReadRemote(checkout)
		require.NoError(t, err)
		assert.Equal(t, "github.com/Example/App", remote)
	})

	t.Run("returns no remote for a repository without origin", func(t *testing.T) {
		t.Parallel()

		dir := t.TempDir()
		writeFile(t, filepath.Join(dir, ".git", "config"), "[core]\n\tbare = false\n")

		remote, err := ReadRemote(dir)
		require.NoError(t, err)
		assert.Empty(t, remote)
	})

	t.Run("fails outside a repository", func(t *testing.T) {
		t.Parallel()

		_, err := ReadRemote(t.TempDir())
		require.ErrorIs(t, err, os.ErrNotExist)
	})
}

func TestNormalizeRemote(t *testing.T) {
	t.Parallel()

	tests := []struct {
		url  string
		want string
	}{
		{
			url:  "https://github.com/example/app.git",
			want: testRemote,
		},
		{
			url:  "https://user:token@GitHub.com:443/example/app/",
			want: testRemote,
		},
		{
			url:  "ssh://git@github.com:22/example/app.git",
			want: testRemote,
		},
		{
			url:  "git@github.com:example/app.git",
			want: testRemote,
		},
		{
			url:  "git://example.com/group/sub/app",
			want: "example.com/group/sub/app",
		},
		{
			url:  "/srv/git/app.git",
			want: "",
		},
		{
			url:  "file:///srv/git/app.git",
			want: "",
		},
		{
			url:  "../app",
			want: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.url, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tt.want, normalizeRemote(tt.url))
		})
	}
}
