package repositories

import (
	"context"
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	"github.com/nekomeowww/rc/pkg/k8s/volumeclaim"
)

const (
	repositoryTestNamespace    = "default"
	repositoryTestName         = "gitlab-com-acme-tools"
	repositoryCloneTestURL     = "https://gitlab.com/acme/platform/tools.git"
	repositoryTestStorageClass = "standard"
)

func TestRepositoryClientCloneCreatesRepository(t *testing.T) {
	t.Parallel()

	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, repositoriesv1alpha1.AddToScheme(scheme))
	kubeClient := fake.NewClientBuilder().WithScheme(scheme).Build()
	repositoryClient := &RepositoryClient{Client: kubeClient}

	repository, err := repositoryClient.Clone(context.Background(), CloneRequest{
		Namespace:     repositoryTestNamespace,
		URL:           repositoryCloneTestURL,
		Ref:           "refs/heads/main",
		StorageClass:  repositoryTestStorageClass,
		Size:          resource.MustParse("10Gi"),
		CredentialRef: "gitlab-token",
	})

	require.NoError(t, err)
	assert.Equal(t, "gitlab-com-acme-platform-tools", repository.Name)

	persisted := new(repositoriesv1alpha1.Repository)
	require.NoError(t, kubeClient.Get(context.Background(), client.ObjectKeyFromObject(repository), persisted))
	assert.Equal(t, repositoryCloneTestURL, persisted.Spec.Remote.URL)
	assert.Equal(t, "refs/heads/main", persisted.Spec.Ref)
	assert.Equal(t, repositoryTestStorageClass, persisted.Spec.Storage.StorageClassName)
	assert.Equal(t, resource.MustParse("10Gi"), persisted.Spec.Storage.Size)
	assert.Equal(t, &repositoriesv1alpha1.RepositoryCredentialReference{Name: "gitlab-token"}, persisted.Spec.Remote.CredentialRef)
}

func TestRepositoryClientCloneUsesCustomName(t *testing.T) {
	t.Parallel()

	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, repositoriesv1alpha1.AddToScheme(scheme))
	kubeClient := fake.NewClientBuilder().WithScheme(scheme).Build()

	repository, err := (&RepositoryClient{Client: kubeClient}).Clone(context.Background(), CloneRequest{
		Namespace:    repositoryTestNamespace,
		URL:          repositoryCloneTestURL,
		Name:         "tools-main",
		StorageClass: repositoryTestStorageClass,
		Size:         resource.MustParse("10Gi"),
	})

	require.NoError(t, err)
	assert.Equal(t, "tools-main", repository.Name)
}

func TestRepositoryClientCloneMapsSubmoduleOptions(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name                string
		withSubmodules      bool
		recursiveSubmodules bool
		continueSubmodules  bool
		wantSubmodules      *repositoriesv1alpha1.RepositorySubmodulesSpec
	}{
		{name: "Disabled"},
		{name: "Direct", withSubmodules: true, wantSubmodules: &repositoriesv1alpha1.RepositorySubmodulesSpec{}},
		{name: "RecursiveImpliesEnabled", recursiveSubmodules: true, wantSubmodules: &repositoriesv1alpha1.RepositorySubmodulesSpec{Recursive: true}},
		{name: "Continue", withSubmodules: true, continueSubmodules: true, wantSubmodules: &repositoriesv1alpha1.RepositorySubmodulesSpec{
			FailurePolicy: repositoriesv1alpha1.RepositorySubmoduleFailurePolicyContinue,
		}},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			scheme := runtime.NewScheme()
			require.NoError(t, corev1.AddToScheme(scheme))
			require.NoError(t, repositoriesv1alpha1.AddToScheme(scheme))
			kubeClient := fake.NewClientBuilder().WithScheme(scheme).Build()
			repositoryClient := &RepositoryClient{Client: kubeClient}

			repository, err := repositoryClient.Clone(context.Background(), CloneRequest{
				Namespace:           repositoryTestNamespace,
				URL:                 repositoryCloneTestURL,
				Name:                "tools-" + strings.ToLower(testCase.name),
				StorageClass:        repositoryTestStorageClass,
				Size:                resource.MustParse("10Gi"),
				WithSubmodules:      testCase.withSubmodules,
				RecursiveSubmodules: testCase.recursiveSubmodules,
				ContinueSubmodules:  testCase.continueSubmodules,
			})

			require.NoError(t, err)
			assert.Equal(t, testCase.wantSubmodules, repository.Spec.Submodules)
		})
	}
}

func TestRepositoryClientWaitReturnsWhenRepositoryIsReady(t *testing.T) {
	t.Parallel()

	repository := &repositoriesv1alpha1.Repository{
		Name: repositoryTestName, Namespace: repositoryTestNamespace,
		Status: repositoriesv1alpha1.RepositoryStatus{
			VolumeClaimName: repositoryTestName,
			Conditions: []metav1.Condition{{
				Type:   repositoriesv1alpha1.RepositoryConditionStorageReady,
				Status: metav1.ConditionTrue,
			}},
		},
	}
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, repositoriesv1alpha1.AddToScheme(scheme))
	kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(repository).Build()

	err := (&RepositoryClient{Client: kubeClient}).Wait(context.Background(), repository, io.Discard)

	require.NoError(t, err)
}

func TestRepositoryClientWaitReturnsBootstrapFailure(t *testing.T) {
	t.Parallel()

	repository := &repositoriesv1alpha1.Repository{
		Name: repositoryTestName, Namespace: repositoryTestNamespace,
		Status: repositoriesv1alpha1.RepositoryStatus{
			Conditions: []metav1.Condition{{
				Type:    repositoriesv1alpha1.RepositoryConditionStorageReady,
				Status:  metav1.ConditionFalse,
				Reason:  string(repositoriesv1alpha1.RepositoryStorageReasonBootstrapFailed),
				Message: "remote rejected the request",
			}},
		},
	}
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, repositoriesv1alpha1.AddToScheme(scheme))
	kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(repository).Build()

	err := (&RepositoryClient{Client: kubeClient}).Wait(context.Background(), repository, io.Discard)

	assert.EqualError(t, err, "repository failed: remote rejected the request")
}

func TestRepositoryClientCloneSetsLabels(t *testing.T) {
	t.Parallel()

	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, repositoriesv1alpha1.AddToScheme(scheme))
	kubeClient := fake.NewClientBuilder().WithScheme(scheme).Build()
	labels := map[string]string{
		"example.com/team": "platform",
	}

	repository, err := (&RepositoryClient{Client: kubeClient}).Clone(context.Background(), CloneRequest{
		Namespace:    repositoryTestNamespace,
		URL:          repositoryCloneTestURL,
		StorageClass: repositoryTestStorageClass,
		Size:         resource.MustParse("10Gi"),
		Labels:       labels,
	})

	require.NoError(t, err)

	persisted := new(repositoriesv1alpha1.Repository)
	require.NoError(t, kubeClient.Get(context.Background(), client.ObjectKeyFromObject(repository), persisted))
	assert.Equal(t, labels, persisted.Labels, "copy --label values into metadata.labels")
}

func TestCreationRejectsPVCConflictBeforeCreatingCR(t *testing.T) {
	t.Parallel()

	for _, kind := range []string{"repository", "worktree"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()

			scheme := runtime.NewScheme()
			require.NoError(t, corev1.AddToScheme(scheme))
			require.NoError(t, repositoriesv1alpha1.AddToScheme(scheme))

			source := &repositoriesv1alpha1.Repository{Name: "source", Namespace: repositoryTestNamespace}
			pvc := &corev1.PersistentVolumeClaim{Name: kind + "-blocked", Namespace: repositoryTestNamespace}
			kube := fake.NewClientBuilder().WithScheme(scheme).WithObjects(source, pvc).Build()

			var err error

			if kind == "repository" {
				_, err = (&RepositoryClient{Client: kube}).Clone(t.Context(), CloneRequest{Namespace: repositoryTestNamespace, Name: "blocked", URL: repositoryCloneTestURL})
			} else {
				_, err = (&WorktreeClient{Client: kube}).Start(t.Context(), WorktreeAddRequest{Namespace: repositoryTestNamespace, Name: "blocked", Repository: source.Name})
			}

			require.True(t, volumeclaim.IsConflict(err))
			require.ErrorContains(t, err, pvc.Name)

			parents := new(repositoriesv1alpha1.RepositoryList)
			require.NoError(t, kube.List(t.Context(), parents))
			require.Len(t, parents.Items, 1, "failed preflight must not leave an unhealthy Repository")

			children := new(repositoriesv1alpha1.WorktreeList)
			require.NoError(t, kube.List(t.Context(), children))
			require.Empty(t, children.Items, "failed preflight must not leave an unhealthy Worktree")
		})
	}
}

func TestCloneAcceptsTerminatingClaimOfDeletedRepository(t *testing.T) {
	t.Parallel()

	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, repositoriesv1alpha1.AddToScheme(scheme))

	pvc := &corev1.PersistentVolumeClaim{
		Name:       volumeclaim.Name(volumeclaim.Repository, "recloned", 0),
		Namespace:  repositoryTestNamespace,
		Finalizers: []string{"kubernetes.io/pvc-protection"}}
	kube := fake.NewClientBuilder().WithScheme(scheme).WithObjects(pvc).Build()
	require.NoError(t, kube.Delete(t.Context(), pvc))

	repository, err := (&RepositoryClient{Client: kube}).Clone(t.Context(), CloneRequest{Namespace: repositoryTestNamespace, Name: "recloned", URL: repositoryCloneTestURL})
	require.NoError(t, err, "the controller waits for the old PVC to be deleted")
	require.NoError(t, kube.Get(t.Context(), client.ObjectKeyFromObject(repository), new(repositoriesv1alpha1.Repository)))
}
