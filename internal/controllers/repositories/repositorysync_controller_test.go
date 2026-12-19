package repositories

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	batchv1 "k8s.io/api/batch/v1"
	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	repoobj "github.com/nekomeowww/rc/internal/objects/repositories/v1alpha1"
	repositoryaccess "github.com/nekomeowww/rc/internal/repositoryaccess"
	"github.com/nekomeowww/rc/internal/worktrees"
	"github.com/nekomeowww/rc/pkg/k8s/holdset"
)

const (
	testBackoffLimitMessage = "Job has reached the specified backoff limit"
	syncTestRunnerImage     = "sync-runner:test"
	testSyncPodName         = "sync-pod"
)

func syncFixture(t *testing.T) (client.WithWatch, *repositoriesv1alpha1.Repository, *repositoriesv1alpha1.RepositorySync) {
	t.Helper()

	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{batchv1.AddToScheme, coordinationv1.AddToScheme, corev1.AddToScheme, repositoriesv1alpha1.AddToScheme, configsv1alpha1.AddToScheme, workspacesv1alpha1.AddToScheme} {
		require.NoError(t, add(scheme))
	}

	repository := &repositoriesv1alpha1.Repository{Name: "source", Namespace: "default", UID: "repository", Generation: 1, Spec: repositoriesv1alpha1.RepositorySpec{
		Remote: repositoriesv1alpha1.RepositoryRemoteSpec{URL: "https://example.com/project.git"},
		Ref:    "refs/heads/main", Storage: repositoriesv1alpha1.RepositoryStorageSpec{StorageClassName: "csi", Size: resource.MustParse("1Gi")},
	}, Status: repositoriesv1alpha1.RepositoryStatus{ObservedGeneration: 1, VolumeClaimName: "source", Conditions: []metav1.Condition{{Type: repositoriesv1alpha1.RepositoryConditionStorageReady, Status: metav1.ConditionTrue, ObservedGeneration: 1}}}}
	request := &repositoriesv1alpha1.RepositorySync{Name: "source-sync", Namespace: "default", UID: "sync", Generation: 1, Spec: repositoriesv1alpha1.RepositorySyncSpec{RepositoryRef: repositoriesv1alpha1.RepositoryReference{Name: repository.Name}}}
	c := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(repository, request, &batchv1.Job{}, &corev1.Pod{}, &repositoriesv1alpha1.RepositoryExec{}, &repositoriesv1alpha1.Worktree{}, &corev1.PersistentVolumeClaim{}).WithObjects(repository, request).Build()

	return c, repository, request
}

func reconcileSync(t *testing.T, c client.Client, request *repositoriesv1alpha1.RepositorySync) {
	t.Helper()

	r := RepositorySyncReconciler{Client: c, APIReader: c, Scheme: c.Scheme(), RunnerImage: syncTestRunnerImage}
	_, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(request)})
	require.NoError(t, err)
}

func TestSyncRetainsResultAndBlocksExecAndClones(t *testing.T) {
	t.Parallel()
	c, repository, request := syncFixture(t)
	reconcileSync(t, c, request)

	job := new(batchv1.Job)
	require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(request), job))
	require.Nil(t, job.Spec.TTLSecondsAfterFinished, "an unrecorded result must survive long controller outages")
	require.Contains(t, job.Spec.Template.Spec.Containers[0].Args, "refs/heads/main")

	gate := repositoryaccess.Gate{Client: c, Reader: c}
	admitted, err := gate.Acquire(t.Context(), repository, holdset.Holder{Kind: repositoryaccess.KindWorktree, Name: "new-clone", UID: "new-clone-uid", Mode: repositoryaccess.Clone}, true)
	require.NoError(t, err)
	require.Equal(t, repositoryaccess.NotReserved, admitted)

	exec := &repositoriesv1alpha1.RepositoryExec{Name: "other-command", Namespace: repository.Namespace, UID: "other-command", Spec: repositoriesv1alpha1.RepositoryExecSpec{RepositoryRef: repositoriesv1alpha1.RepositoryReference{Name: repository.Name}, Command: []string{"git", "status"}}}
	require.NoError(t, c.Create(t.Context(), exec))
	executor := RepositoryExecReconciler{Client: c, APIReader: c, Scheme: c.Scheme(), RunnerImage: syncTestRunnerImage}
	_, err = executor.Reconcile(t.Context(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(exec)})
	require.NoError(t, err)

	jobs := new(batchv1.JobList)
	require.NoError(t, c.List(t.Context(), jobs))
	require.Len(t, jobs.Items, 1)

	commit := strings.Repeat("a", 40)
	completed := metav1.Now()
	pod := &corev1.Pod{Name: testSyncPodName, Namespace: repository.Namespace, Labels: map[string]string{batchv1.JobNameLabel: job.Name}, Status: corev1.PodStatus{Phase: corev1.PodSucceeded, ContainerStatuses: []corev1.ContainerStatus{{Name: job.Spec.Template.Spec.Containers[0].Name, State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 0, Message: commit + "\n"}}}}}}
	require.NoError(t, controllerutil.SetControllerReference(job, pod, c.Scheme()))
	require.NoError(t, c.Create(t.Context(), pod))

	job.Status.Conditions = []batchv1.JobCondition{{Type: batchv1.JobComplete, Status: corev1.ConditionTrue}}
	job.Status.CompletionTime = &completed
	require.NoError(t, c.Status().Update(t.Context(), job))
	reconcileSync(t, c, request)
	reconcileSync(t, c, request)
	require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(request), request))
	require.Equal(t, commit, request.Status.Commit)
	require.True(t, meta.IsStatusConditionTrue(request.Status.Conditions, repositoriesv1alpha1.RepositorySyncConditionSucceeded))
	require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(repository), repository))
	require.True(t, meta.IsStatusConditionTrue(repository.Status.Conditions, repositoriesv1alpha1.RepositoryConditionStorageReady))
	require.NotNil(t, repository.Status.LastUpdatedAt)
	admitted, err = gate.Acquire(t.Context(), repository, holdset.Holder{Kind: repositoryaccess.KindWorktree, Name: "new-clone", UID: "new-clone-uid", Mode: repositoryaccess.Clone}, true)
	require.NoError(t, err)
	require.Equal(t, repositoryaccess.Admitted, admitted)
	require.NoError(t, c.Delete(t.Context(), job))
	reconcileSync(t, c, request)
	require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(request), request))
	require.Equal(t, commit, request.Status.Commit)
	require.True(t, meta.IsStatusConditionTrue(request.Status.Conditions, repositoriesv1alpha1.RepositorySyncConditionSucceeded))
}

func TestSyncKeepsParentReadyAndReportsFailedSubmodules(t *testing.T) {
	t.Parallel()
	c, repository, request := syncFixture(t)
	repository.Spec.Submodules = &repositoriesv1alpha1.RepositorySubmodulesSpec{FailurePolicy: repositoriesv1alpha1.RepositorySubmoduleFailurePolicyContinue}
	require.NoError(t, c.Update(t.Context(), repository))
	require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(repository), repository))
	repository.Status.ObservedGeneration = repository.Generation
	repository.Status.Conditions[0].ObservedGeneration = repository.Generation
	require.NoError(t, c.Status().Update(t.Context(), repository))
	reconcileSync(t, c, request)

	job := new(batchv1.Job)
	require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(request), job))

	commit := strings.Repeat("b", 40)
	message := commit + "\n" + repoobj.RepositorySubmoduleFailurePrefix + "c545def000000000000000000000000000000000 example-submodule\n"
	pod := &corev1.Pod{Name: testSyncPodName, Namespace: repository.Namespace, Labels: map[string]string{batchv1.JobNameLabel: job.Name}, Status: corev1.PodStatus{Phase: corev1.PodSucceeded, ContainerStatuses: []corev1.ContainerStatus{{Name: job.Spec.Template.Spec.Containers[0].Name, State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 0, Message: message}}}}}}
	require.NoError(t, controllerutil.SetControllerReference(job, pod, c.Scheme()))
	require.NoError(t, c.Create(t.Context(), pod))

	completed := metav1.Now()
	job.Status.Conditions = []batchv1.JobCondition{{Type: batchv1.JobComplete, Status: corev1.ConditionTrue}}
	job.Status.CompletionTime = &completed
	require.NoError(t, c.Status().Update(t.Context(), job))
	reconcileSync(t, c, request)

	require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(request), request))
	require.Equal(t, commit, request.Status.Commit, "parse the commit before submodule results")
	succeeded := meta.FindStatusCondition(request.Status.Conditions, repositoriesv1alpha1.RepositorySyncConditionSucceeded)
	require.NotNil(t, succeeded)
	require.Equal(t, metav1.ConditionTrue, succeeded.Status)
	require.Contains(t, succeeded.Message, "example-submodule at c545def", "warn the sync caller")
	require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(repository), repository))
	require.True(t, meta.IsStatusConditionTrue(repository.Status.Conditions, repositoriesv1alpha1.RepositoryConditionStorageReady), "keep the parent usable")
	submodules := meta.FindStatusCondition(repository.Status.Conditions, repositoriesv1alpha1.RepositoryConditionSubmodulesReady)
	require.NotNil(t, submodules)
	require.Equal(t, metav1.ConditionFalse, submodules.Status)
	require.Equal(t, "SubmoduleUpdateFailed", submodules.Reason)
	require.Contains(t, submodules.Message, "example-submodule at c545def")
}

func TestSyncFailurePolicyFailNamesFailedSubmodules(t *testing.T) {
	t.Parallel()
	c, repository, request := syncFixture(t)
	repository.Spec.Submodules = &repositoriesv1alpha1.RepositorySubmodulesSpec{}
	require.NoError(t, c.Update(t.Context(), repository))
	require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(repository), repository))
	repository.Status.ObservedGeneration = repository.Generation
	repository.Status.Conditions[0].ObservedGeneration = repository.Generation
	require.NoError(t, c.Status().Update(t.Context(), repository))
	reconcileSync(t, c, request)

	job := new(batchv1.Job)
	require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(request), job))

	message := strings.Repeat("b", 40) + "\n" + repoobj.RepositorySubmoduleFailurePrefix + "c545def000000000000000000000000000000000 example-submodule\n"
	pod := &corev1.Pod{Name: testSyncPodName, Namespace: repository.Namespace, Labels: map[string]string{batchv1.JobNameLabel: job.Name}, Status: corev1.PodStatus{Phase: corev1.PodFailed, ContainerStatuses: []corev1.ContainerStatus{{Name: job.Spec.Template.Spec.Containers[0].Name, State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 65, Message: message}}}}}}
	require.NoError(t, controllerutil.SetControllerReference(job, pod, c.Scheme()))
	require.NoError(t, c.Create(t.Context(), pod))

	job.Status.Conditions = []batchv1.JobCondition{{Type: batchv1.JobFailed, Status: corev1.ConditionTrue, Reason: "BackoffLimitExceeded", Message: testBackoffLimitMessage}}
	require.NoError(t, c.Status().Update(t.Context(), job))
	reconcileSync(t, c, request)

	require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(repository), repository))
	ready := meta.FindStatusCondition(repository.Status.Conditions, repositoriesv1alpha1.RepositoryConditionStorageReady)
	require.NotNil(t, ready)
	require.Equal(t, metav1.ConditionFalse, ready.Status, "keep the ADR 0002 default")
	require.Equal(t, repositorySyncFailed, ready.Reason)
	require.Contains(t, ready.Message, "example-submodule at c545def", "replace the generic Job message")
	require.Contains(t, ready.Message, "failurePolicy to Continue")
	require.True(t, meta.IsStatusConditionFalse(repository.Status.Conditions, repositoriesv1alpha1.RepositoryConditionSubmodulesReady))
}

func TestSyncWaitsForAdmittedCloneAndRetryUsesNewRequest(t *testing.T) {
	t.Parallel()
	c, repository, request := syncFixture(t)
	gate := repositoryaccess.Gate{Client: c, Reader: c}
	clone := holdset.Holder{Kind: repositoryaccess.KindWorktree, Name: "pending-clone", UID: "pending-clone-uid", Mode: repositoryaccess.Clone}
	acquired, err := gate.Acquire(t.Context(), repository, clone, true)
	require.NoError(t, err)
	require.Equal(t, repositoryaccess.Admitted, acquired)
	reconcileSync(t, c, request)

	jobs := new(batchv1.JobList)
	require.NoError(t, c.List(t.Context(), jobs))
	require.Empty(t, jobs.Items)
	require.NoError(t, gate.Release(t.Context(), repository, clone.Key()))
	reconcileSync(t, c, request)

	job := new(batchv1.Job)
	require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(request), job))
	job.Status.Conditions = []batchv1.JobCondition{{Type: batchv1.JobFailed, Status: corev1.ConditionTrue, Message: "remote unavailable"}}
	require.NoError(t, c.Status().Update(t.Context(), job))
	reconcileSync(t, c, request)
	reconcileSync(t, c, request)
	retryRequest := &repositoriesv1alpha1.RepositorySync{Name: "retry-sync", Namespace: repository.Namespace, UID: "retry", Generation: 1, Spec: request.Spec}
	require.NoError(t, c.Create(t.Context(), retryRequest))
	reconcileSync(t, c, retryRequest)
	require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(retryRequest), new(batchv1.Job)))
	require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(request), request))
	require.True(t, meta.IsStatusConditionFalse(request.Status.Conditions, repositoriesv1alpha1.RepositorySyncConditionSucceeded))
}

func TestExistingWorktreeRemainsReadyDuringSync(t *testing.T) {
	t.Parallel()
	c, repository, request := syncFixture(t)
	worktree := &repositoriesv1alpha1.Worktree{Name: "existing", Namespace: repository.Namespace, UID: "worktree", Generation: 1, Spec: repositoriesv1alpha1.WorktreeSpec{RepositoryRef: repositoriesv1alpha1.RepositoryReference{Name: repository.Name}}, Status: repositoriesv1alpha1.WorktreeStatus{ObservedGeneration: 1, VolumeClaimName: "existing", WorktreePath: "/repository", Conditions: []metav1.Condition{{Type: repositoriesv1alpha1.WorktreeConditionReady, Status: metav1.ConditionTrue, ObservedGeneration: 1}}}}
	require.NoError(t, c.Create(t.Context(), worktree))
	claim := repoobj.WorktreeVolumeClaim(worktree, worktree.Status.VolumeClaimName, repository.Name, worktrees.Plan{StorageClassName: "csi", Size: resource.MustParse("1Gi"), AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteMany}}, false)
	require.NoError(t, controllerutil.SetControllerReference(worktree, claim, c.Scheme()))
	claim.Status.Phase = corev1.ClaimBound
	require.NoError(t, c.Create(t.Context(), claim))
	reconcileSync(t, c, request)
	controller := WorktreeReconciler{Client: c, APIReader: c, Scheme: c.Scheme(), RunnerImage: syncTestRunnerImage}
	_, err := controller.Reconcile(t.Context(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(worktree)})
	require.NoError(t, err)
	require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(worktree), worktree))
	require.True(t, meta.IsStatusConditionTrue(worktree.Status.Conditions, repositoriesv1alpha1.WorktreeConditionReady))
}

func TestSyncUsesOnlyConfiguredCredential(t *testing.T) {
	t.Parallel()
	c, repository, request := syncFixture(t)
	repository.Spec.Remote.CredentialRef = &repositoriesv1alpha1.RepositoryCredentialReference{Name: "private-source"}
	require.NoError(t, c.Update(t.Context(), repository))
	credential := &configsv1alpha1.Credential{Name: "private-source", Namespace: repository.Namespace, Spec: configsv1alpha1.CredentialSpec{Type: configsv1alpha1.CredentialTypeSSHPrivateKey, SSHPrivateKey: &configsv1alpha1.SSHPrivateKeyCredential{PrivateKeyRef: configsv1alpha1.SecretKeyReference{Name: "source-key", Key: "private-key"}, KnownHostsRef: configsv1alpha1.SecretKeyReference{Name: "source-hosts", Key: "known-hosts"}}}}
	require.NoError(t, c.Create(t.Context(), credential))
	reconcileSync(t, c, request)

	job := new(batchv1.Job)
	require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(request), job))
	require.Len(t, job.Spec.Template.Spec.Volumes, 3)
	require.Equal(t, "source-key", job.Spec.Template.Spec.Volumes[1].Secret.SecretName)
	require.Equal(t, "source-hosts", job.Spec.Template.Spec.Volumes[2].Secret.SecretName)
	require.Contains(t, job.Spec.Template.Spec.Containers[0].Env, corev1.EnvVar{Name: repoobj.RepositoryGitSSHCommand, Value: "ssh -i /run/rc/credentials/ssh-private-key -o UserKnownHostsFile=/run/rc/credentials/ssh-known-hosts -o IdentitiesOnly=yes"})
}

// delayedJobCache reproduces the interval between Create and informer delivery.
type delayedJobCache struct{ client.Client }

func (c delayedJobCache) Get(ctx context.Context, key client.ObjectKey, object client.Object, options ...client.GetOption) error {
	if _, ok := object.(*batchv1.Job); ok {
		return apierrors.NewNotFound(schema.GroupResource{Group: "batch", Resource: "jobs"}, key.Name)
	}

	return c.Client.Get(ctx, key, object, options...)
}

func TestSyncDoesNotTreatInformerDelayAsJobLoss(t *testing.T) {
	t.Parallel()
	c, _, request := syncFixture(t)
	reconcileSync(t, c, request)
	// A cached NotFound previously made the request fail while its real Job ran.
	r := RepositorySyncReconciler{Client: delayedJobCache{Client: c}, APIReader: c, Scheme: c.Scheme(), RunnerImage: syncTestRunnerImage}
	_, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(request)})
	require.NoError(t, err)
	require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(request), request))
	condition := meta.FindStatusCondition(request.Status.Conditions, repositoriesv1alpha1.RepositorySyncConditionSucceeded)
	require.NotNil(t, condition)
	require.Equal(t, metav1.ConditionUnknown, condition.Status)
}

func TestDeletingSyncWaitsForItsPods(t *testing.T) {
	t.Parallel()
	c, repository, request := syncFixture(t)
	reconcileSync(t, c, request)

	job := new(batchv1.Job)
	require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(request), job))
	pod := &corev1.Pod{Name: "running-sync", Namespace: request.Namespace, Labels: map[string]string{batchv1.JobNameLabel: job.Name}, Status: corev1.PodStatus{Phase: corev1.PodRunning}}
	require.NoError(t, c.Create(t.Context(), pod))
	require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(request), request))
	require.NoError(t, c.Delete(t.Context(), request))
	reconcileSync(t, c, request)
	reconcileSync(t, c, request)
	require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(request), request))
	require.Contains(t, request.Finalizers, repositoryOperationFinalizer)

	gate := repositoryaccess.Gate{Client: c, Reader: c}
	busy, err := gate.Busy(t.Context(), repository, "another-writer")
	require.NoError(t, err)
	require.True(t, busy)

	pod.Status.Phase = corev1.PodFailed
	require.NoError(t, c.Status().Update(t.Context(), pod))
	reconcileSync(t, c, request)
	busy, err = gate.Busy(t.Context(), repository, "another-writer")
	require.NoError(t, err)
	require.False(t, busy)
	require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(repository), repository))
	require.True(t, meta.IsStatusConditionFalse(repository.Status.Conditions, repositoriesv1alpha1.RepositoryConditionStorageReady))
	require.Equal(t, repositorySyncFailed, meta.FindStatusCondition(repository.Status.Conditions, repositoriesv1alpha1.RepositoryConditionStorageReady).Reason)
}

func TestDeletingSyncCleansUpAfterRepositoryDeletion(t *testing.T) {
	t.Parallel()
	c, repository, request := syncFixture(t)
	reconcileSync(t, c, request)
	require.NoError(t, c.Delete(t.Context(), repository))
	require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(request), request))
	require.NoError(t, c.Delete(t.Context(), request))
	reconcileSync(t, c, request)
	reconcileSync(t, c, request)
	err := c.Get(t.Context(), client.ObjectKeyFromObject(request), new(repositoriesv1alpha1.RepositorySync))
	require.True(t, apierrors.IsNotFound(err), "a missing parent must not strand the request finalizer")
}

func TestSyncMountsRecordedRepositoryClaim(t *testing.T) {
	t.Parallel()
	kube, repository, request := syncFixture(t)
	repository.Status.VolumeClaimName = "recorded-parent-volume"
	require.NoError(t, kube.Status().Update(t.Context(), repository))
	reconcileSync(t, kube, request)

	job := new(batchv1.Job)
	require.NoError(t, kube.Get(t.Context(), client.ObjectKeyFromObject(request), job))
	require.Equal(t, repository.Status.VolumeClaimName, job.Spec.Template.Spec.Volumes[0].PersistentVolumeClaim.ClaimName)
}

// ROOT CAUSE:
//
// Existing bootstrap failures can still contain raw output after an
// upgrade. A new sync request must not copy that text into its status.
func TestSyncFailsFastWhenRepositoryFailed(t *testing.T) {
	t.Parallel()
	c, repository, request := syncFixture(t)
	repository.Status.Conditions = []metav1.Condition{{
		Type:               repositoriesv1alpha1.RepositoryConditionStorageReady,
		Status:             metav1.ConditionFalse,
		ObservedGeneration: repository.Generation,
		Reason:             "BootstrapFailed",
		Message:            "fatal: early EOF private-marker",
	}}
	require.NoError(t, c.Status().Update(t.Context(), repository))
	reconcileSync(t, c, request)
	require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(request), request))
	succeeded := meta.FindStatusCondition(request.Status.Conditions, repositoriesv1alpha1.RepositorySyncConditionSucceeded)
	require.NotNil(t, succeeded)
	require.Equal(t, metav1.ConditionFalse, succeeded.Status, "a failed Repository cannot become ready by waiting")
	require.Equal(t, "RepositoryFailed", succeeded.Reason)
	require.Contains(t, succeeded.Message, "BootstrapFailed")
	require.Contains(t, succeeded.Message, "fatal: early EOF")
	require.NotContains(t, succeeded.Message, "private-marker")
	require.NotNil(t, request.Status.CompletedAt, "a terminal request starts its retention clock")

	jobs := new(batchv1.JobList)
	require.NoError(t, c.List(t.Context(), jobs))
	require.Empty(t, jobs.Items)
}

// ROOT CAUSE:
//
// Log fallback exported Git stderr to Pod status before the controller
// could filter it. The container must report only its explicit result.
func TestCheckoutJobRetriesTransientFailures(t *testing.T) {
	t.Parallel()
	_, repository, _ := syncFixture(t)
	job := repoobj.BuildCheckoutJob(repository, "checkout", syncTestRunnerImage, nil)
	require.Equal(t, new(repoobj.RepositoryCheckoutBackoffLimit), job.Spec.BackoffLimit)
	require.Positive(t, repoobj.RepositoryCheckoutBackoffLimit)
	require.NotNil(t, job.Spec.PodFailurePolicy, "configuration and submodule policy failures must not be retried")
	rule := job.Spec.PodFailurePolicy.Rules[0]
	require.Equal(t, batchv1.PodFailurePolicyActionFailJob, rule.Action)
	require.Equal(t, new(repoobj.RepositoryCheckoutContainer), rule.OnExitCodes.ContainerName)
	require.Equal(t, []int32{repoobj.RepositoryCheckoutExitUsage, repoobj.RepositoryCheckoutExitSubmodules}, rule.OnExitCodes.Values)

	container := job.Spec.Template.Spec.Containers[0]
	require.Equal(t, corev1.TerminationMessageReadFile, container.TerminationMessagePolicy)
	require.Contains(t, container.Args[1], "exit "+strconv.Itoa(int(repoobj.RepositoryCheckoutExitUsage)))
	require.Contains(t, container.Args[1], "exit "+strconv.Itoa(int(repoobj.RepositoryCheckoutExitSubmodules)))
}

func checkoutAttemptPod(t *testing.T, c client.Client, job *batchv1.Job, name string, finished time.Time, message string) {
	t.Helper()

	pod := &corev1.Pod{
		Name: name, Namespace: job.Namespace, Labels: map[string]string{batchv1.JobNameLabel: job.Name},
		Status: corev1.PodStatus{
			Phase: corev1.PodFailed,
			ContainerStatuses: []corev1.ContainerStatus{{
				Name: repoobj.RepositoryCheckoutContainer,
				State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{
					ExitCode:   128,
					FinishedAt: metav1.NewTime(finished),
					Message:    message,
				}},
			}},
		},
	}
	require.NoError(t, controllerutil.SetControllerReference(job, pod, c.Scheme()))
	require.NoError(t, c.Create(t.Context(), pod))
}

// ROOT CAUSE:
//
// The sync controller copied the last Pod log tail into both the request
// and parent conditions. Keep the diagnostic category without the raw output.
func TestSyncFailureDiagnostics(t *testing.T) {
	t.Parallel()
	c, repository, request := syncFixture(t)
	reconcileSync(t, c, request)

	job := new(batchv1.Job)
	require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(request), job))

	now := time.Now()
	checkoutAttemptPod(t, c, job, "attempt-2", now, "fatal: unable to access remote: Could not resolve host private-marker\n")
	checkoutAttemptPod(t, c, job, "attempt-1", now.Add(-time.Minute), "error: RPC failed; curl 56 recv error\nfatal: early EOF\n")
	job.Status.Failed = 2
	job.Status.Conditions = []batchv1.JobCondition{{Type: batchv1.JobFailed, Status: corev1.ConditionTrue, Reason: "BackoffLimitExceeded", Message: testBackoffLimitMessage}}
	require.NoError(t, c.Status().Update(t.Context(), job))
	reconcileSync(t, c, request)

	require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(request), request))
	succeeded := meta.FindStatusCondition(request.Status.Conditions, repositoriesv1alpha1.RepositorySyncConditionSucceeded)
	require.NotNil(t, succeeded)
	require.Equal(t, metav1.ConditionFalse, succeeded.Status)
	require.Contains(t, succeeded.Message, "2 attempt(s)")
	require.Contains(t, succeeded.Message, "Could not resolve host", "report the latest attempt")
	require.NotContains(t, succeeded.Message, "early EOF")
	require.NotContains(t, succeeded.Message, "private-marker")
	require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(repository), repository))
	ready := meta.FindStatusCondition(repository.Status.Conditions, repositoriesv1alpha1.RepositoryConditionStorageReady)
	require.Contains(t, ready.Message, "Could not resolve host")
	require.NotContains(t, ready.Message, "private-marker")
}

// ROOT CAUSE:
//
// Both legacy Git log tails and Job failure messages reached status. A log
// can even resemble a valid commit and submodule report. Ordinary failures
// have no structured result and may report only the attempt count or label.
func TestSyncUnstructuredFailure(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name    string
		message string
	}{
		{name: "no result file"},
		{name: "legacy log mimics a submodule report", message: strings.Repeat("a", 40) + "\nsubmodule-failed " + strings.Repeat("b", 40) + " private-marker"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			c, repository, request := syncFixture(t)
			reconcileSync(t, c, request)

			job := new(batchv1.Job)
			require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(request), job))
			checkoutAttemptPod(t, c, job, "attempt", time.Now(), tc.message)
			job.Status.Failed = 1
			job.Status.Conditions = []batchv1.JobCondition{{
				Type:    batchv1.JobFailed,
				Status:  corev1.ConditionTrue,
				Message: "private-marker",
			}}
			require.NoError(t, c.Status().Update(t.Context(), job))
			reconcileSync(t, c, request)

			require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(request), request))
			require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(repository), repository))

			succeeded := meta.FindStatusCondition(request.Status.Conditions, repositoriesv1alpha1.RepositorySyncConditionSucceeded)
			ready := meta.FindStatusCondition(repository.Status.Conditions, repositoriesv1alpha1.RepositoryConditionStorageReady)

			require.NotNil(t, succeeded)
			require.NotNil(t, ready)
			require.Equal(t, "Checkout failed after 1 attempt(s)", succeeded.Message)
			require.Equal(t, succeeded.Message, ready.Message)
		})
	}
}

func TestRepositorySyncRecovery(t *testing.T) {
	t.Parallel()
	t.Run("the writer stays reserved until the request records its result", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		kube, parent, request := syncFixture(t)
		reconcileSync(t, kube, request)
		key := client.ObjectKeyFromObject(request)
		job := new(batchv1.Job)
		require.NoError(t, kube.Get(ctx, key, job))
		job.Status.Conditions = []batchv1.JobCondition{{Type: batchv1.JobFailed, Status: corev1.ConditionTrue}}
		require.NoError(t, kube.Status().Update(ctx, job))
		interrupted := interceptor.NewClient(kube, interceptor.Funcs{
			SubResourcePatch: func(ctx context.Context, c client.Client, resource string, obj client.Object, patch client.Patch, opts ...client.SubResourcePatchOption) error {
				if _, ok := obj.(*repositoriesv1alpha1.RepositorySync); ok {
					return context.DeadlineExceeded
				}

				return c.SubResource(resource).Patch(ctx, obj, patch, opts...)
			},
		})
		r := RepositorySyncReconciler{Client: interrupted, APIReader: kube, Scheme: kube.Scheme(), RunnerImage: syncTestRunnerImage}
		_, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: key})
		require.ErrorIs(t, err, context.DeadlineExceeded)
		require.NoError(t, kube.Get(ctx, client.ObjectKeyFromObject(parent), parent))
		ready := meta.FindStatusCondition(parent.Status.Conditions, repositoriesv1alpha1.RepositoryConditionStorageReady)
		require.NotNil(t, ready)
		require.Equal(t, "SyncFailed", ready.Reason)
		require.NoError(t, kube.Get(ctx, key, request))
		require.Nil(t, request.Status.CompletedAt)
		require.Equal(t, job.Name, request.Status.JobName)

		gate := repositoryaccess.Gate{Client: kube, Reader: kube}
		busy, err := gate.Busy(ctx, parent, "another-writer")
		require.NoError(t, err)
		require.True(t, busy)
		reconcileSync(t, kube, request)
		require.NoError(t, kube.Get(ctx, key, request))
		require.NotNil(t, request.Status.CompletedAt)
		require.True(t, meta.IsStatusConditionFalse(request.Status.Conditions, repositoriesv1alpha1.RepositorySyncConditionSucceeded))
		reconcileSync(t, kube, request)

		busy, err = gate.Busy(ctx, parent, "another-writer")
		require.NoError(t, err)
		require.False(t, busy)
	})
}
