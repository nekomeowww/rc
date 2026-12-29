package repositories

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/types"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	worktreeobj "github.com/nekomeowww/rc/internal/objects/repositories/worktree"
	"github.com/nekomeowww/rc/pkg/k8s/volumeclaim"
)

const (
	testCheckoutRef  = "origin/main"
	testWorktreeName = "review"
)

func TestWorktreeCheckoutArgs(t *testing.T) {
	t.Parallel()

	assert.Equal(t, []string{GitCheckoutSubcommand, "-b", "feature/new"}, worktreeCheckoutArgs(&repositoriesv1alpha1.Worktree{
		Spec: repositoriesv1alpha1.WorktreeSpec{Branch: "feature/new"},
	}))
	assert.Equal(t, []string{GitCheckoutSubcommand, "-B", "feature/reset", testCheckoutRef}, worktreeCheckoutArgs(&repositoriesv1alpha1.Worktree{
		Spec: repositoriesv1alpha1.WorktreeSpec{ResetBranch: "feature/reset", Ref: testCheckoutRef},
	}))
	assert.Equal(t, []string{GitCheckoutSubcommand, "--detach", "0123456789abcdef"}, worktreeCheckoutArgs(&repositoriesv1alpha1.Worktree{
		Spec: repositoriesv1alpha1.WorktreeSpec{Detach: true, Ref: "0123456789abcdef"},
	}))
	assert.Equal(t, []string{GitCheckoutSubcommand, "--orphan", testWorktreeName, testCheckoutRef}, worktreeCheckoutArgs(&repositoriesv1alpha1.Worktree{
		Name: testWorktreeName,
		Spec: repositoriesv1alpha1.WorktreeSpec{Orphan: true, Ref: testCheckoutRef},
	}))
	assert.Equal(t, []string{GitCheckoutSubcommand, "-b", testWorktreeName}, worktreeCheckoutArgs(&repositoriesv1alpha1.Worktree{
		Name: testWorktreeName,
	}))
}

func TestWorktreePathPreservesExistingCheckoutLocation(t *testing.T) {
	t.Parallel()

	assert.Equal(t, WorkerMountPath, WorktreePath(&repositoriesv1alpha1.Worktree{}))
	assert.Equal(t, "/repository/worktree/legacy", WorktreePath(&repositoriesv1alpha1.Worktree{
		Status: repositoriesv1alpha1.WorktreeStatus{WorktreePath: "/repository/worktree/legacy"},
	}))
}

const (
	ownershipRunnerImage  = "ownership-runner:test"
	ownershipStorageClass = "standard"
)

const (
	ownershipNamespace     = "test"
	ownershipWorktreeName  = "code"
	ownershipWorkspaceName = "owner"
	ownershipWorkspaceUID  = "owner-uid"
	ownershipWorktreeUID   = "code-uid"
)

func TestWorktreeVolumeIsProtectedFromFirstCreation(t *testing.T) {
	t.Parallel()

	claim := WorktreeVolumeClaim(&repositoriesv1alpha1.Worktree{Name: ownershipWorktreeName, Namespace: ownershipNamespace}, volumeclaim.Name(volumeclaim.Worktree, ownershipWorktreeName, 0), "repo", worktreeobj.Plan{StorageClassName: ownershipStorageClass, Size: resource.MustParse("1Gi"), AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce}}, false)
	assert.Contains(t, claim.Finalizers, worktreeobj.VolumeProtectionFinalizer)
}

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

	t.Run("adopts a no-checkout volume checked out from a ref", func(t *testing.T) {
		t.Parallel()

		worktree := newBootstrapWorktree("review", "uid-review", true)
		worktree.Spec.Branch = "review"
		worktree.Spec.Ref = "v1"
		root := newBootstrapRepository(t)
		runGit(t, root, "checkout", "-b", "review", "v1")
		runGit(t, root, "read-tree", "--empty")
		runGit(t, root, "clean", "-ffdx")

		userFile := filepath.Join(root, "notes.txt")
		require.NoError(t, os.WriteFile(userFile, []byte("work in progress\n"), 0o600))

		runBootstrapJob(t, worktree, root)

		content, err := os.ReadFile(userFile)
		require.NoError(t, err, "adopting the checkout must keep the user's files")
		require.Equal(t, "work in progress\n", string(content))
	})

	t.Run("adopts a volume on the orphan branch it would create", func(t *testing.T) {
		t.Parallel()

		worktree := newBootstrapWorktree("scratch", "uid-scratch", false)
		worktree.Spec.Orphan = true
		root := newBootstrapRepository(t)
		runGit(t, root, "checkout", "--orphan", "scratch")

		runBootstrapJob(t, worktree, root)

		gitDir := runGit(t, root, "rev-parse", "--absolute-git-dir")
		record, err := os.ReadFile(filepath.Join(gitDir, "rc-worktree-checkout"))
		require.NoError(t, err)
		require.Equal(t, "uid-scratch", string(record))
	})
}

// ROOT CAUSE:
//
// The adoption of a volume without a checkout record matched only the branch
// name: a fresh clone of a Repository on main, for a Worktree that asks for
// `branch: main` with an older `ref` and `noCheckout`, was recorded as checked
// out. The Job exited successfully without checking out the ref or cleaning the
// files, and its record kept any later Job from correcting it.
//
// The Job now adopts only a branch that was born in this volume (created by
// `checkout -b`, or the orphan branch the checkout made), which a branch the
// Repository checkout created never is. A fresh clone runs the checkout, which
// fails on the existing branch as the request deserves.
func TestWorktreeBootstrapJobFreshClone(t *testing.T) {
	t.Parallel()

	for _, noCheckout := range []bool{false, true} {
		t.Run(fmt.Sprintf("does not adopt the Repository branch with noCheckout %t", noCheckout), func(t *testing.T) {
			t.Parallel()

			worktree := newBootstrapWorktree("review", "uid-review", noCheckout)
			worktree.Spec.Branch = "main"
			worktree.Spec.Ref = "v1"
			root := newBootstrapRepository(t)

			output, err := runBootstrapJobCommand(t, worktree, root)
			require.Error(t, err, "a fresh clone must run the requested checkout, not adopt the Repository branch: %s", output)
			require.Contains(t, output, "already exists")

			gitDir := runGit(t, root, "rev-parse", "--absolute-git-dir")
			require.NoFileExists(t, filepath.Join(gitDir, "rc-worktree-checkout"))
			require.FileExists(t, filepath.Join(root, "README.md"))
		})
	}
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

// newBootstrapRepository returns the root of a Git repository, as the clone
// of a Repository volume looks to the bootstrap Job: the Repository checkout
// initializes the volume, fetches the remote, and resets the default branch
// to it (see RepositoryCheckoutScript). The remote has the tag v1 and one
// commit after it.
func newBootstrapRepository(t *testing.T) string {
	t.Helper()

	remote := filepath.Join(t.TempDir(), "remote")
	runGit(t, filepath.Dir(remote), "init", "--initial-branch", "main", remote)
	runGit(t, remote, "config", "user.name", "RC Test")
	runGit(t, remote, "config", "user.email", "rc@example.invalid")
	require.NoError(t, os.WriteFile(filepath.Join(remote, "README.md"), []byte("repository\n"), 0o600))
	runGit(t, remote, "add", "README.md")
	runGit(t, remote, "-c", "commit.gpgsign=false", "commit", "-m", "initial")
	runGit(t, remote, "tag", "v1")
	require.NoError(t, os.WriteFile(filepath.Join(remote, "CHANGELOG.md"), []byte("changes\n"), 0o600))
	runGit(t, remote, "add", "CHANGELOG.md")
	runGit(t, remote, "-c", "commit.gpgsign=false", "commit", "-m", "second")

	root := filepath.Join(t.TempDir(), "repository")
	runGit(t, filepath.Dir(root), "init", "--initial-branch", "main", root)
	runGit(t, root, "config", "user.name", "RC Test")
	runGit(t, root, "config", "user.email", "rc@example.invalid")
	runGit(t, root, "remote", "add", "origin", remote)
	runGit(t, root, "fetch", "--tags", "origin")
	runGit(t, root, "reset", "--hard", "origin/main")

	return root
}

// runBootstrapJob runs the container command of the Worktree's bootstrap Job
// in root, which stands in for the mounted volume.
func runBootstrapJob(t *testing.T, worktree *repositoriesv1alpha1.Worktree, root string) {
	t.Helper()

	output, err := runBootstrapJobCommand(t, worktree, root)
	require.NoError(t, err, output)
}

func runBootstrapJobCommand(t *testing.T, worktree *repositoriesv1alpha1.Worktree, root string) (string, error) {
	t.Helper()

	container := BuildWorktreeBootstrapJob(worktree, "claim", "runner:test").Spec.Template.Spec.Containers[0]
	command := exec.Command(container.Command[0], container.Args...) //nolint:gosec // The test runs the Job's own command.

	command.Env = append(os.Environ(), "HOME="+t.TempDir())
	command.Dir = root

	output, err := command.CombinedOutput()

	return string(output), err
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

func TestBuildWorktreeBootstrapJobRetryPolicy(t *testing.T) {
	t.Parallel()

	wt := newBootstrapWorktree("retry-feature", "uid-feature", false)
	wt.Annotations = map[string]string{
		worktreeobj.BootstrapRetryAnnotation: worktreeobj.FormatBootstrapRetry("retry-1", false),
	}

	job := BuildWorktreeBootstrapJob(wt, "claim", "runner:test")
	require.NotNil(t, job.Spec.BackoffLimit)
	assert.Equal(t, WorktreeBootstrapBackoffLimit, *job.Spec.BackoffLimit)
	require.NotNil(t, job.Spec.PodFailurePolicy)
	require.Len(t, job.Spec.PodFailurePolicy.Rules, 1)
	rule := job.Spec.PodFailurePolicy.Rules[0]
	assert.Equal(t, batchv1.PodFailurePolicyActionFailJob, rule.Action)
	require.NotNil(t, rule.OnExitCodes)
	assert.Equal(t, WorktreeBootstrapContainer, *rule.OnExitCodes.ContainerName)
	assert.Equal(t, []int32{WorktreeBootstrapExitGitError}, rule.OnExitCodes.Values)
	assert.Equal(t, "retry-1", job.Annotations[worktreeobj.BootstrapRetryAnnotation])
}

func TestWorktreeBootstrapScriptRetriesAndFastFail(t *testing.T) {
	t.Parallel()

	t.Run("exits 64 on deterministic bad ref", func(t *testing.T) {
		t.Parallel()

		wt := newBootstrapWorktree("bad-ref", "uid-bad-ref", false)
		wt.Spec.Branch = "retry-feature"
		wt.Spec.Ref = "does-not-exist"
		root := newBootstrapRepository(t)

		output, err := runBootstrapJobCommand(t, wt, root)
		require.Error(t, err, output)

		var exitErr *exec.ExitError
		require.ErrorAs(t, err, &exitErr)
		assert.Equal(t, int(WorktreeBootstrapExitGitError), exitErr.ExitCode(), output)
	})

	t.Run("cleans stale index.lock on retry", func(t *testing.T) {
		t.Parallel()

		wt := newBootstrapWorktree("lock-retry", "uid-lock-retry", false)
		wt.Spec.Branch = "retry-branch"
		root := newBootstrapRepository(t)
		gitDir := runGit(t, root, "rev-parse", "--absolute-git-dir")
		require.NoError(t, os.WriteFile(filepath.Join(gitDir, "index.lock"), []byte("stale"), 0o600))

		runBootstrapJob(t, wt, root)
		assert.Equal(t, "retry-branch", runGit(t, root, "symbolic-ref", "--short", "HEAD"))
		assert.NoFileExists(t, filepath.Join(gitDir, "index.lock"))
	})

	t.Run("finishes interrupted noCheckout retry before clean", func(t *testing.T) {
		t.Parallel()

		wt := newBootstrapWorktree("interrupted-nc", "uid-interrupted-nc", true)
		wt.Spec.Branch = "interrupted"
		wt.Spec.Ref = "v1"
		root := newBootstrapRepository(t)
		// Simulate crash right after checkout -b, before read-tree --empty && clean -ffdx.
		runGit(t, root, "checkout", "-b", "interrupted", "v1")
		require.FileExists(t, filepath.Join(root, "README.md"))

		runBootstrapJob(t, wt, root)
		assert.NoFileExists(t, filepath.Join(root, "README.md"), "interrupted noCheckout must still clean tracked files")
		assert.Empty(t, runGit(t, root, "ls-files"))

		gitDir := runGit(t, root, "rev-parse", "--absolute-git-dir")
		record, err := os.ReadFile(filepath.Join(gitDir, "rc-worktree-checkout"))
		require.NoError(t, err)
		assert.Equal(t, "uid-interrupted-nc", string(record))
	})
}
