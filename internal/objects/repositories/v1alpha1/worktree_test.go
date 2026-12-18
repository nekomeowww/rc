package repositories

import (
	"testing"

	"github.com/stretchr/testify/assert"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	"github.com/nekomeowww/rc/internal/worktrees"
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

	claim := WorktreeVolumeClaim(&repositoriesv1alpha1.Worktree{Name: ownershipWorktreeName, Namespace: ownershipNamespace}, volumeclaim.Name(volumeclaim.Worktree, ownershipWorktreeName, 0), "repo", worktrees.Plan{StorageClassName: ownershipStorageClass, Size: resource.MustParse("1Gi"), AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce}}, false)
	assert.Contains(t, claim.Finalizers, worktrees.VolumeProtectionFinalizer)
}
