//go:build !windows

package worktrees

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/internal/common/lifecycle"
	lifecycleactions "github.com/nekomeowww/rc/internal/rckube/actions"
)

// ROOT CAUSE:
//
// The nested if statements in generatedCheckoutScript end with two consecutive
// `fi` lines. The dupword linter reads them as a duplicate word, and its
// automatic fix (`make lint-fix`) deletes the second one. The line was lost in
// the pull request that enabled this linter. The shell rejects the script with
// "unexpected end of file", so the init container that runs Action fails before
// it checks out a branch. The existing test only searched the script text for
// substrings, so it still passed.
//
// The fix restores the line and excludes the script from dupword. This test
// runs the real action with /bin/sh against a temporary Git repository, so a
// script that does not parse fails the test.
// Reference: https://github.com/nekomeowww/rc/pull/309
func TestAction(t *testing.T) {
	t.Parallel()

	newRepository := func(t *testing.T) (string, func(args ...string) string) {
		t.Helper()

		root := t.TempDir()
		git := func(args ...string) string {
			command := exec.Command("git", args...)
			command.Dir = root
			// Keep the developer's Git configuration (commit signing,
			// init.defaultBranch) out of the repository setup.
			command.Env = append(
				os.Environ(),
				"GIT_CONFIG_GLOBAL="+os.DevNull,
				"GIT_CONFIG_NOSYSTEM=1",
			)
			output, err := command.CombinedOutput()
			require.NoError(t, err, "%s", output)

			return string(output)
		}

		git("init", "--initial-branch=main")
		git(
			"-c", "user.name=Test",
			"-c", "user.email=test@example.invalid",
			"-c", "commit.gpgsign=false",
			"commit", "--allow-empty", "-m", "initial",
		)

		return root, git
	}

	run := func(root, branch string) error {
		var stderr bytes.Buffer

		action := Action(branch, root)

		err := lifecycleactions.Run(context.Background(), []lifecycle.Action{action}, nil, io.Discard, &stderr)
		if err != nil {
			return fmt.Errorf("%w: %s", err, stderr.String())
		}

		return nil
	}

	t.Run("it creates a missing branch", func(t *testing.T) {
		t.Parallel()

		assert := assert.New(t)
		require := require.New(t)

		root, git := newRepository(t)

		require.NoError(run(root, "feature/new"))
		assert.Equal("feature/new\n", git("branch", "--show-current"))
	})

	t.Run("it checks out an existing branch", func(t *testing.T) {
		t.Parallel()

		assert := assert.New(t)
		require := require.New(t)

		root, git := newRepository(t)
		git("branch", "feature/existing")

		require.NoError(run(root, "feature/existing"))
		assert.Equal("feature/existing\n", git("branch", "--show-current"))
	})

	t.Run("it keeps uncommitted files when it runs again on the same branch", func(t *testing.T) {
		t.Parallel()

		assert := assert.New(t)
		require := require.New(t)

		root, git := newRepository(t)

		require.NoError(run(root, "feature/keep"))

		marker := filepath.Join(root, "dirty.txt")
		require.NoError(os.WriteFile(marker, []byte("keep"), 0o600))

		require.NoError(run(root, "feature/keep"))

		data, err := os.ReadFile(marker)
		require.NoError(err)
		assert.Equal("keep", string(data))
		assert.Equal("feature/keep\n", git("branch", "--show-current"))
	})

	t.Run("it returns an error for an invalid branch name", func(t *testing.T) {
		t.Parallel()

		root, _ := newRepository(t)

		err := run(root, "invalid..branch")

		// Git exits with 128 when it rejects the name. The shell exits with 2
		// when it cannot parse the script, so the code tells the two apart in
		// every locale.
		var exitErr *exec.ExitError

		require.ErrorAs(t, err, &exitErr)
		assert.Equal(t, 128, exitErr.ExitCode(), "%v", err)
	})
}
