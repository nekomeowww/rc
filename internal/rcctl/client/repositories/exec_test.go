package repositories

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
)

const (
	execTestNamespace     = "development"
	execTestRepository    = "auv"
	execTestRepositoryUID = types.UID("repository-uid")
	execTestWorktree      = "feature"
	execTestWorktreeUID   = types.UID("worktree-uid")
	execTestGit           = "git"
	execTestStatus        = "status"
	execTestShort         = "--short"
)

func TestExecClientStartPreservesArgv(t *testing.T) {
	t.Parallel()

	scheme := runtime.NewScheme()
	require.NoError(t, repositoriesv1alpha1.AddToScheme(scheme))

	repository := &repositoriesv1alpha1.Repository{
		Name:      execTestRepository,
		Namespace: execTestNamespace,
		UID:       execTestRepositoryUID,
	}
	kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(repository).Build()
	execClient := &ExecClient{Client: kubeClient}

	exec, err := execClient.Start(context.Background(), ExecRequest{
		Namespace:  execTestNamespace,
		Repository: execTestRepository,
		Command:    []string{execTestGit, execTestStatus, execTestShort},
	})
	require.NoError(t, err)
	assert.NotEmpty(t, exec.Name)

	persisted := new(repositoriesv1alpha1.RepositoryExec)
	require.NoError(t, kubeClient.Get(context.Background(), types.NamespacedName{
		Name:      exec.Name,
		Namespace: execTestNamespace,
	}, persisted))
	assert.Equal(t, execTestRepository, persisted.Spec.RepositoryRef.Name)
	assert.Equal(t, []string{execTestGit, execTestStatus, execTestShort}, persisted.Spec.Command)
}

// ROOT CAUSE:
//
// ExecClient.Start created RepositoryExec objects without an OwnerReference to
// the parent Repository. Deleting the Repository left RepositoryExec objects
// and their Jobs/Pods behind, which could strand the parent PVC in Terminating
// under kubernetes.io/pvc-protection.
//
// ExecClient.Start now fetches the parent Repository and attaches a
// non-controller OwnerReference before creating the RepositoryExec, failing
// fast when the parent Repository does not exist.
func TestExecClientStart(t *testing.T) {
	t.Parallel()

	t.Run("attaches non-controller OwnerReference to parent Repository", func(t *testing.T) {
		t.Parallel()

		scheme := runtime.NewScheme()
		require.NoError(t, repositoriesv1alpha1.AddToScheme(scheme))

		repository := &repositoriesv1alpha1.Repository{
			Name:      execTestRepository,
			Namespace: execTestNamespace,
			UID:       execTestRepositoryUID,
		}
		kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(repository).Build()
		execClient := &ExecClient{Client: kubeClient}

		exec, err := execClient.Start(t.Context(), ExecRequest{
			Namespace:  execTestNamespace,
			Repository: repository.Name,
			Command:    []string{execTestGit, execTestStatus},
		})
		require.NoError(t, err)

		persisted := new(repositoriesv1alpha1.RepositoryExec)
		require.NoError(t, kubeClient.Get(t.Context(), client.ObjectKeyFromObject(exec), persisted))
		require.Len(t, persisted.OwnerReferences, 1, "deleting the Repository must garbage-collect its exec requests")

		owner := persisted.OwnerReferences[0]
		assert.Equal(t, repositoriesv1alpha1.GroupVersion.String(), owner.APIVersion)
		assert.Equal(t, "Repository", owner.Kind)
		assert.Equal(t, repository.Name, owner.Name)
		assert.Equal(t, repository.UID, owner.UID)
		assert.Nil(t, owner.Controller)
		assert.Nil(t, owner.BlockOwnerDeletion)
	})

	t.Run("fails fast without creating RepositoryExec when parent Repository is missing", func(t *testing.T) {
		t.Parallel()

		scheme := runtime.NewScheme()
		require.NoError(t, repositoriesv1alpha1.AddToScheme(scheme))

		kubeClient := fake.NewClientBuilder().WithScheme(scheme).Build()
		execClient := &ExecClient{Client: kubeClient}

		_, err := execClient.Start(t.Context(), ExecRequest{
			Namespace:  execTestNamespace,
			Repository: execTestRepository,
			Command:    []string{execTestGit, execTestStatus},
		})
		require.ErrorContains(t, err, `get Repository "auv"`)

		execs := new(repositoriesv1alpha1.RepositoryExecList)
		require.NoError(t, kubeClient.List(t.Context(), execs))
		assert.Empty(t, execs.Items, "an exec request for a missing Repository must not be left behind")
	})
}
