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

package repositories

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/types"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
)

// ROOT CAUSE:
//
// The Worktree controller runs the bootstrap Job once and records
// CheckoutReady. A Worktree whose CheckoutReady was lost (it predates the
// condition, or its status was rewritten) had its finished Job recreated, and
// the Job ran the checkout again in the populated volume: a no-checkout
// Worktree ran `git clean -ffdx` over the user's files. The controller kept a
// compatibility rule that read Ready=True as checked out.
//
// The Job now records the checkout in the Git directory of the volume and
// skips a volume this Worktree already checked out, so running it again is a
// no-op and the compatibility rule is gone.
func TestWorktreeBootstrapJob(t *testing.T) {
	t.Parallel()

	t.Run("skips a volume this Worktree already checked out", func(t *testing.T) {
		t.Parallel()

		worktree := newBootstrapWorktree("review", "uid-review", true)
		root := newBootstrapRepository(t)

		runBootstrapJob(t, worktree, root)

		userFile := filepath.Join(root, "notes.txt")
		require.NoError(t, os.WriteFile(userFile, []byte("work in progress\n"), 0o600))

		runBootstrapJob(t, worktree, root)

		content, err := os.ReadFile(userFile)
		require.NoError(t, err, "the second run must not clean the checkout")
		require.Equal(t, "work in progress\n", string(content))
	})

	t.Run("checks out a volume another Worktree checked out", func(t *testing.T) {
		t.Parallel()

		root := newBootstrapRepository(t)
		runBootstrapJob(t, newBootstrapWorktree("source", "uid-source", false), root)

		clone := newBootstrapWorktree("clone", "uid-clone", false)
		runBootstrapJob(t, clone, root)

		head := runGit(t, root, "symbolic-ref", "--short", "HEAD")
		require.Equal(t, "clone", head, "a checkout record of another Worktree does not skip the checkout")
	})
}

// ROOT CAUSE:
//
// A volume checked out before the Job wrote its checkout record has no
// record, so the Job ran `git checkout -b <branch>` again. The branch already
// existed, the command failed, and a working Worktree reported a failed
// checkout after an upgrade.
//
// The Job now treats a volume whose HEAD is already the branch it would create
// as checked out, writes the record, and exits successfully.
func TestWorktreeBootstrapJobWithoutRecord(t *testing.T) {
	t.Parallel()

	t.Run("adopts a volume already on the branch it would create", func(t *testing.T) {
		t.Parallel()

		worktree := newBootstrapWorktree("review", "uid-review", false)
		root := newBootstrapRepository(t)
		runGit(t, root, "checkout", "-b", "review")

		userFile := filepath.Join(root, "notes.txt")
		require.NoError(t, os.WriteFile(userFile, []byte("work in progress\n"), 0o600))

		runBootstrapJob(t, worktree, root)

		content, err := os.ReadFile(userFile)
		require.NoError(t, err, "adopting the checkout must keep the user's files")
		require.Equal(t, "work in progress\n", string(content))

		gitDir := runGit(t, root, "rev-parse", "--absolute-git-dir")
		record, err := os.ReadFile(filepath.Join(gitDir, "rc-worktree-checkout"))
		require.NoError(t, err)
		require.Equal(t, "uid-review", string(record))
	})
}

func newBootstrapWorktree(name string, uid types.UID, noCheckout bool) *repositoriesv1alpha1.Worktree {
	return &repositoriesv1alpha1.Worktree{
		Name:      name,
		Namespace: "team",
		UID:       uid,
		Spec: repositoriesv1alpha1.WorktreeSpec{
			RepositoryRef: repositoriesv1alpha1.RepositoryReference{Name: "repository"},
			NoCheckout:    noCheckout,
		},
	}
}

// newBootstrapRepository returns the root of a Git repository with one
// commit, as the clone of a Repository volume looks to the bootstrap Job.
func newBootstrapRepository(t *testing.T) string {
	t.Helper()

	root := filepath.Join(t.TempDir(), "repository")
	runGit(t, filepath.Dir(root), "init", "--initial-branch", "main", root)
	runGit(t, root, "config", "user.name", "RC Test")
	runGit(t, root, "config", "user.email", "rc@example.invalid")
	require.NoError(t, os.WriteFile(filepath.Join(root, "README.md"), []byte("repository\n"), 0o600))
	runGit(t, root, "add", "README.md")
	runGit(t, root, "-c", "commit.gpgsign=false", "commit", "-m", "initial")

	return root
}

// runBootstrapJob runs the container command of the Worktree's bootstrap Job
// in root, which stands in for the mounted volume.
func runBootstrapJob(t *testing.T, worktree *repositoriesv1alpha1.Worktree, root string) {
	t.Helper()

	container := BuildWorktreeBootstrapJob(worktree, "claim", "runner:test").Spec.Template.Spec.Containers[0]
	command := exec.Command(container.Command[0], container.Args...) //nolint:gosec // The test runs the Job's own command.

	command.Env = append(os.Environ(), "HOME="+t.TempDir())
	command.Dir = root

	output, err := command.CombinedOutput()
	require.NoError(t, err, string(output))
}

func runGit(t *testing.T, directory string, arguments ...string) string {
	t.Helper()

	command := exec.Command("git", arguments...)

	command.Env = append(os.Environ(), "HOME="+t.TempDir())
	command.Dir = directory

	output, err := command.CombinedOutput()
	require.NoError(t, err, string(output))

	return strings.TrimSpace(string(output))
}
