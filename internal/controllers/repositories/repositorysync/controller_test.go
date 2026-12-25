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

package repositorysyncctrl_test

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/go-openapi/testify/v2/assert"
	"github.com/stretchr/testify/require"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	repositoryctrl "github.com/nekomeowww/rc/internal/controllers/repositories/repository"
	repositoryexecctrl "github.com/nekomeowww/rc/internal/controllers/repositories/repositoryexec"
	repositorysyncctrl "github.com/nekomeowww/rc/internal/controllers/repositories/repositorysync"
	"github.com/nekomeowww/rc/internal/controllers/repositories/repotest"
	repoobj "github.com/nekomeowww/rc/internal/objects/repositories"
	"github.com/nekomeowww/rc/internal/objects/repositories/volumeaccess"
	"github.com/nekomeowww/rc/internal/testutil/k8stest"
	"github.com/nekomeowww/rc/pkg/k8s/holdset"
)

const (
	testBackoffLimitMessage = "Job has reached the specified backoff limit"
	syncTestRunnerImage     = "sync-runner:test"
	testSyncPodName         = "sync-pod"
	syncNamespace           = "default"
	sourceName              = "source"
)

// syncFixture returns a ready Repository, with its bound parent volume and
// completed bootstrap Job, and a new sync request for it.
func syncFixture(t *testing.T) (client.Client, *repositoriesv1alpha1.Repository, *repositoriesv1alpha1.RepositorySync) {
	t.Helper()

	completed := metav1.Now()
	repository := &repositoriesv1alpha1.Repository{Name: sourceName, Namespace: syncNamespace, UID: "repository", Generation: 1, Spec: repositoriesv1alpha1.RepositorySpec{
		Remote: repositoriesv1alpha1.RepositoryRemoteSpec{URL: "https://example.com/project.git"},
		Ref:    "refs/heads/main", Storage: repositoriesv1alpha1.RepositoryStorageSpec{StorageClassName: "csi", Size: resource.MustParse("1Gi")},
	}, Status: repositoriesv1alpha1.RepositoryStatus{ObservedGeneration: 1, VolumeClaimName: sourceName, LastUpdatedAt: &completed, Conditions: []metav1.Condition{
		{Type: repositoriesv1alpha1.RepositoryConditionStorageReady, Status: metav1.ConditionTrue, Reason: "RepositoryReady", ObservedGeneration: 1, LastTransitionTime: completed},
		{Type: repositoriesv1alpha1.RepositoryConditionReady, Status: metav1.ConditionTrue, Reason: "RepositoryReady", ObservedGeneration: 1, LastTransitionTime: completed},
	}}}
	request := &repositoriesv1alpha1.RepositorySync{Name: "source-sync", Namespace: syncNamespace, UID: "sync", Generation: 1, Spec: repositoriesv1alpha1.RepositorySyncSpec{RepositoryRef: repositoriesv1alpha1.RepositoryReference{Name: repository.Name}}}

	scheme := k8stest.NewScheme(t)
	claim := repoobj.ParentVolumeClaim(repository, repository.Status.VolumeClaimName)
	require.NoError(t, controllerutil.SetControllerReference(repository, claim, scheme))
	claim.Status.Phase = corev1.ClaimBound

	bootstrap := &batchv1.Job{Name: repoobj.RepositoryBootstrapJobName(repository), Namespace: repository.Namespace, Status: batchv1.JobStatus{
		CompletionTime: &completed,
		Conditions:     []batchv1.JobCondition{{Type: batchv1.JobComplete, Status: corev1.ConditionTrue}},
	}}
	require.NoError(t, controllerutil.SetControllerReference(repository, bootstrap, scheme))

	c := repotest.FakeBuilder(t, repository, request, claim, bootstrap).Build()
	require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(repository), repository))

	return c, repository, request
}

// mountsParent is the spec of a sync Job Pod, which mounts the parent volume.
func mountsParent() corev1.PodSpec {
	return corev1.PodSpec{Volumes: []corev1.Volume{{
		Name:                  "repository",
		PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: sourceName},
	}}}
}

// requestJobs lists the Jobs of sync and exec requests, without the
// Repository's bootstrap Job.
func requestJobs(t *testing.T, c client.Client) []batchv1.Job {
	t.Helper()

	jobs := new(batchv1.JobList)
	require.NoError(t, c.List(t.Context(), jobs))

	var out []batchv1.Job

	for _, job := range jobs.Items {
		if owner := metav1.GetControllerOf(&job); owner == nil || owner.Kind != "Repository" {
			out = append(out, job)
		}
	}

	return out
}

// reconcileSync runs a sync pass, then the Repository pass that the sync's
// change starts in a manager.
func reconcileSync(t *testing.T, c client.Client, request *repositoriesv1alpha1.RepositorySync) {
	t.Helper()

	r, err := repositorysyncctrl.New(repotest.Kube(c), syncTestRunnerImage)
	require.NoError(t, err)
	_, err = r.Reconcile(t.Context(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(request)})
	require.NoError(t, err)

	reconcileRepository(t, c, request.Spec.RepositoryRef.Name)
}

func reconcileRepository(t *testing.T, c client.Client, name string) {
	t.Helper()

	r, err := repositoryctrl.New(repotest.Kube(c), syncTestRunnerImage)
	require.NoError(t, err)
	_, err = r.Reconcile(t.Context(), ctrl.Request{Namespace: syncNamespace, Name: name})
	require.NoError(t, err)
}

// reconcileUntilGone runs the passes an expiry takes: the Repository records
// the result and releases the request, one sync pass deletes the request, and
// the next removes its finalizer. The events of each write drive the next
// pass in a manager.
func reconcileUntilGone(t *testing.T, c client.Client, request *repositoriesv1alpha1.RepositorySync) {
	t.Helper()

	for range 6 {
		err := c.Get(t.Context(), client.ObjectKeyFromObject(request), new(repositoriesv1alpha1.RepositorySync))
		if apierrors.IsNotFound(err) {
			return
		}

		require.NoError(t, err)
		reconcileSync(t, c, request)
	}
}

func TestSyncRetainsResultAndBlocksExecAndClones(t *testing.T) {
	t.Parallel()
	c, repository, request := syncFixture(t)
	reconcileSync(t, c, request)

	job := new(batchv1.Job)
	require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(request), job))
	require.Nil(t, job.Spec.TTLSecondsAfterFinished, "an unrecorded result must survive long controller outages")
	require.Contains(t, job.Spec.Template.Spec.Containers[0].Args, "refs/heads/main")

	gate := volumeaccess.Gate{Client: c, Reader: c}
	admitted, err := gate.Acquire(t.Context(), repository, holdset.Holder{Kind: volumeaccess.KindWorktree, Name: "new-clone", UID: "new-clone-uid", Mode: volumeaccess.Clone}, true)
	require.NoError(t, err)
	require.Equal(t, volumeaccess.NotReserved, admitted)

	exec := &repositoriesv1alpha1.RepositoryExec{Name: "other-command", Namespace: repository.Namespace, UID: "other-command", Spec: repositoriesv1alpha1.RepositoryExecSpec{RepositoryRef: repositoriesv1alpha1.RepositoryReference{Name: repository.Name}, Command: []string{"git", "status"}}}
	require.NoError(t, c.Create(t.Context(), exec))
	executor, err := repositoryexecctrl.New(repotest.Kube(c), syncTestRunnerImage)
	require.NoError(t, err)
	_, err = executor.Reconcile(t.Context(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(exec)})
	require.NoError(t, err)

	require.Len(t, requestJobs(t, c), 1)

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
	admitted, err = gate.Acquire(t.Context(), repository, holdset.Holder{Kind: volumeaccess.KindWorktree, Name: "new-clone", UID: "new-clone-uid", Mode: volumeaccess.Clone}, true)
	require.NoError(t, err)
	require.Equal(t, volumeaccess.Admitted, admitted)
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
	require.Equal(t, string(repositoriesv1alpha1.RepositoryStorageReasonSyncFailed), ready.Reason)
	require.Contains(t, ready.Message, "example-submodule at c545def", "replace the generic Job message")
	require.Contains(t, ready.Message, "failurePolicy to Continue")
	require.True(t, meta.IsStatusConditionFalse(repository.Status.Conditions, repositoriesv1alpha1.RepositoryConditionSubmodulesReady))
}

func TestSyncWaitsForAdmittedCloneAndRetryUsesNewRequest(t *testing.T) {
	t.Parallel()
	c, repository, request := syncFixture(t)
	gate := volumeaccess.Gate{Client: c, Reader: c}
	clone := holdset.Holder{Kind: volumeaccess.KindWorktree, Name: "pending-clone", UID: "pending-clone-uid", Mode: volumeaccess.Clone}
	acquired, err := gate.Acquire(t.Context(), repository, clone, true)
	require.NoError(t, err)
	require.Equal(t, volumeaccess.Admitted, acquired)
	reconcileSync(t, c, request)

	require.Empty(t, requestJobs(t, c))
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
	r, err := repositorysyncctrl.New(repotest.SplitKube(delayedJobCache{Client: c}, c), syncTestRunnerImage)
	require.NoError(t, err)
	_, err = r.Reconcile(t.Context(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(request)})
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
	pod := &corev1.Pod{Name: "running-sync", Namespace: request.Namespace, Labels: map[string]string{batchv1.JobNameLabel: job.Name}, Spec: mountsParent(), Status: corev1.PodStatus{Phase: corev1.PodRunning}}
	require.NoError(t, c.Create(t.Context(), pod))
	require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(request), request))
	require.NoError(t, c.Delete(t.Context(), request))
	reconcileSync(t, c, request)
	reconcileSync(t, c, request)
	require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(request), request))
	require.Contains(t, request.Finalizers, repositorysyncctrl.Finalizer)

	gate := volumeaccess.Gate{Client: c, Reader: c}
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
	require.Equal(t, string(repositoriesv1alpha1.RepositoryStorageReasonSyncFailed), meta.FindStatusCondition(repository.Status.Conditions, repositoriesv1alpha1.RepositoryConditionStorageReady).Reason)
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

	require.Empty(t, requestJobs(t, c))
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

func TestSyncExpiresSuccessfulAndFailedResults(t *testing.T) {
	t.Parallel()

	for _, status := range []metav1.ConditionStatus{metav1.ConditionTrue, metav1.ConditionFalse} {
		t.Run(string(status), func(t *testing.T) {
			t.Parallel()
			c, repository, request := syncFixture(t)
			completed := metav1.NewTime(time.Now().Add(-4 * 24 * time.Hour))
			request.Status.CompletedAt = &completed
			request.Status.Conditions = []metav1.Condition{{Type: repositoriesv1alpha1.RepositorySyncConditionSucceeded, Status: status, LastTransitionTime: completed}}
			require.NoError(t, c.Status().Update(t.Context(), request))
			reconcileUntilGone(t, c, request)
			require.True(t, apierrors.IsNotFound(c.Get(t.Context(), client.ObjectKeyFromObject(request), new(repositoriesv1alpha1.RepositorySync))))
			require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(repository), repository))
		})
	}
}

func TestSyncCustomRetentionSurvivesControllerRestart(t *testing.T) {
	t.Parallel()
	c, _, request := syncFixture(t)
	request.Spec.TTLSecondsAfterFinished = new(int32(7 * 24 * 60 * 60))
	require.NoError(t, c.Update(t.Context(), request))

	completed := metav1.NewTime(time.Now().Add(-4 * 24 * time.Hour))
	request.Status.CompletedAt = &completed
	request.Status.Conditions = []metav1.Condition{{Type: repositoriesv1alpha1.RepositorySyncConditionSucceeded, Status: metav1.ConditionTrue, LastTransitionTime: completed}}
	require.NoError(t, c.Status().Update(t.Context(), request))
	// A fresh reconciler must schedule the remaining time from persisted completion,
	// rather than delete at the default TTL or restart the full seven-day period.
	r, err := repositorysyncctrl.New(repotest.Kube(c), syncTestRunnerImage)
	require.NoError(t, err)
	result, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(request)})
	require.NoError(t, err)
	require.InDelta(t, (3 * 24 * time.Hour).Seconds(), result.RequeueAfter.Seconds(), 5)
	require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(request), request))
}

func TestSyncFailureWithoutJobGetsCompletionTime(t *testing.T) {
	t.Parallel()
	c, repository, request := syncFixture(t)
	require.NoError(t, c.Delete(t.Context(), repository))

	before := time.Now().Add(-time.Second)

	reconcileSync(t, c, request)
	require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(request), request))
	require.True(t, meta.IsStatusConditionFalse(request.Status.Conditions, repositoriesv1alpha1.RepositorySyncConditionSucceeded))
	require.Empty(t, request.Status.JobName)
	require.NotNil(t, request.Status.CompletedAt)
	require.True(t, request.Status.CompletedAt.After(before))

	r, err := repositorysyncctrl.New(repotest.Kube(c), syncTestRunnerImage)
	require.NoError(t, err)
	result, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(request)})
	require.NoError(t, err)
	require.InDelta(t, (3 * 24 * time.Hour).Seconds(), result.RequeueAfter.Seconds(), 5)
}

func TestSyncRetentionWaitsForRunningConsumer(t *testing.T) {
	t.Parallel()
	c, repository, request := syncFixture(t)
	request.Spec.TTLSecondsAfterFinished = new(int32(0))
	require.NoError(t, c.Update(t.Context(), request))
	reconcileSync(t, c, request)
	require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(request), request))
	require.True(t, request.DeletionTimestamp.IsZero(), "zero TTL does not delete an unfinished request")

	job := new(batchv1.Job)
	require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(request), job))
	job.Status.Conditions = []batchv1.JobCondition{{Type: batchv1.JobComplete, Status: corev1.ConditionTrue}}
	require.NoError(t, c.Status().Update(t.Context(), job))
	pod := &corev1.Pod{Name: "retention-consumer", Namespace: request.Namespace, Labels: map[string]string{batchv1.JobNameLabel: job.Name}, Spec: mountsParent(), Status: corev1.PodStatus{Phase: corev1.PodRunning}}
	require.NoError(t, c.Create(t.Context(), pod))

	completed := metav1.NewTime(time.Now().Add(-time.Hour))
	request.Status.CompletedAt = &completed
	request.Status.Conditions = []metav1.Condition{{Type: repositoriesv1alpha1.RepositorySyncConditionSucceeded, Status: metav1.ConditionTrue, LastTransitionTime: completed}}
	require.NoError(t, c.Status().Update(t.Context(), request))
	reconcileSync(t, c, request)
	require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(request), request))
	require.Contains(t, request.Finalizers, repositorysyncctrl.Finalizer)

	gate := volumeaccess.Gate{Client: c, Reader: c}
	busy, err := gate.Busy(t.Context(), repository, "next-writer")
	require.NoError(t, err)
	require.True(t, busy)

	pod.Status.Phase = corev1.PodSucceeded
	require.NoError(t, c.Status().Update(t.Context(), pod))
	reconcileUntilGone(t, c, request)
	require.True(t, apierrors.IsNotFound(c.Get(t.Context(), client.ObjectKeyFromObject(request), new(repositoriesv1alpha1.RepositorySync))))
	busy, err = gate.Busy(t.Context(), repository, "next-writer")
	require.NoError(t, err)
	require.False(t, busy)
}

func TestSyncRetentionUsesRecordedTransitionForEarlierFailures(t *testing.T) {
	t.Parallel()
	c, _, request := syncFixture(t)
	request.Status.Conditions = []metav1.Condition{{Type: repositoriesv1alpha1.RepositorySyncConditionSucceeded, Status: metav1.ConditionFalse, LastTransitionTime: metav1.NewTime(time.Now().Add(-4 * 24 * time.Hour))}}
	require.NoError(t, c.Status().Update(t.Context(), request))
	reconcileUntilGone(t, c, request)
	require.True(t, apierrors.IsNotFound(c.Get(t.Context(), client.ObjectKeyFromObject(request), new(repositoriesv1alpha1.RepositorySync))))
}

func TestCallBudget(t *testing.T) {
	t.Parallel()

	t.Run("a finished sync in retention costs zero writes and zero uncached reads", func(t *testing.T) {
		t.Parallel()

		c, repository, request := syncFixture(t)
		completed := metav1.NewTime(time.Now().Add(-time.Hour))
		request.Finalizers = []string{repositorysyncctrl.Finalizer}
		require.NoError(t, c.Update(t.Context(), request))

		request.Status = repositoriesv1alpha1.RepositorySyncStatus{
			JobName:              request.Name,
			RepositoryGeneration: repository.Generation,
			RepositoryUID:        string(repository.UID),
			Commit:               strings.Repeat("a", 40),
			CompletedAt:          &completed,
			Conditions: []metav1.Condition{
				{Type: repositoriesv1alpha1.RepositorySyncConditionSucceeded, Status: metav1.ConditionTrue, Reason: "SyncSucceeded", ObservedGeneration: 1, LastTransitionTime: completed},
				{Type: "Ready", Status: metav1.ConditionTrue, Reason: "Succeeded", ObservedGeneration: 1, LastTransitionTime: completed},
			},
		}
		require.NoError(t, c.Status().Update(t.Context(), request))

		base, ok := c.(client.WithWatch)
		require.True(t, ok)

		cached, live := k8stest.NewCallCounter(), k8stest.NewCallCounter()
		r, err := repositorysyncctrl.New(repotest.SplitKube(cached.Wrap(base), live.Wrap(base)), syncTestRunnerImage)
		require.NoError(t, err)

		result, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(request)})
		require.NoError(t, err)

		assert.InDelta(t, (71 * time.Hour).Seconds(), result.RequeueAfter.Seconds(), 5, "only the retention deadline wakes the sync")
		assert.Zero(t, cached.Snapshot().ObjectWrites())
		assert.Zero(t, cached.Snapshot().StatusWrites())
		assert.Zero(t, live.Snapshot().Reads(), "a finished sync reads only the cache")
	})
}

func TestWriteAhead(t *testing.T) {
	t.Parallel()

	t.Run("a crash before the Job exists ends the sync as lost and fails the parent", func(t *testing.T) {
		t.Parallel()

		_, repository, request := syncFixture(t)
		crashed := errors.New("manager stopped")
		c := repotest.FakeBuilder(t, repository, request).
			WithInterceptorFuncs(interceptor.Funcs{
				Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
					if _, ok := obj.(*batchv1.Job); ok {
						return crashed
					}

					return c.Create(ctx, obj, opts...)
				},
			}).
			Build()

		r, err := repositorysyncctrl.New(repotest.Kube(c), syncTestRunnerImage)
		require.NoError(t, err)

		_, err = r.Reconcile(t.Context(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(request)})
		require.ErrorIs(t, err, crashed)

		require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(request), request))
		assert.Equal(t, request.Name, request.Status.JobName, "the Job name is recorded before the Job is created")
		condition := meta.FindStatusCondition(request.Status.Conditions, repositoriesv1alpha1.RepositorySyncConditionSucceeded)
		require.NotNil(t, condition)
		assert.Equal(t, "JobScheduled", condition.Reason)

		reconcileRepository(t, c, repository.Name)
		require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(repository), repository))
		assert.Equal(t, "SyncRunning", meta.FindStatusCondition(repository.Status.Conditions, repositoriesv1alpha1.RepositoryConditionStorageReady).Reason)

		_, err = r.Reconcile(t.Context(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(request)})
		require.NoError(t, err)

		require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(request), request))
		condition = meta.FindStatusCondition(request.Status.Conditions, repositoriesv1alpha1.RepositorySyncConditionSucceeded)
		require.NotNil(t, condition)
		assert.Equal(t, metav1.ConditionFalse, condition.Status)
		assert.Equal(t, "JobLost", condition.Reason)

		reconcileRepository(t, c, repository.Name)
		require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(repository), repository))
		assert.Equal(t, string(repositoriesv1alpha1.RepositoryStorageReasonSyncFailed), meta.FindStatusCondition(repository.Status.Conditions, repositoriesv1alpha1.RepositoryConditionStorageReady).Reason)
	})
}

// completeSyncJob marks the sync's Job complete with a checkout Pod that
// reports commit.
func completeSyncJob(t *testing.T, c client.Client, request *repositoriesv1alpha1.RepositorySync, commit string) {
	t.Helper()

	job := new(batchv1.Job)
	require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(request), job))

	pod := &corev1.Pod{Name: testSyncPodName, Namespace: request.Namespace, Labels: map[string]string{batchv1.JobNameLabel: job.Name}, Status: corev1.PodStatus{Phase: corev1.PodSucceeded, ContainerStatuses: []corev1.ContainerStatus{{Name: repoobj.RepositoryCheckoutContainer, State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 0, Message: commit + "\n"}}}}}}
	require.NoError(t, controllerutil.SetControllerReference(job, pod, c.Scheme()))
	require.NoError(t, c.Create(t.Context(), pod))

	completed := metav1.Now()
	job.Status.Conditions = []batchv1.JobCondition{{Type: batchv1.JobComplete, Status: corev1.ConditionTrue}}
	job.Status.CompletionTime = &completed
	require.NoError(t, c.Status().Update(t.Context(), job))
}

func storageReady(t *testing.T, c client.Client, repository *repositoriesv1alpha1.Repository) *metav1.Condition {
	t.Helper()

	current := new(repositoriesv1alpha1.Repository)
	require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(repository), current))

	condition := meta.FindStatusCondition(current.Status.Conditions, repositoriesv1alpha1.RepositoryConditionStorageReady)
	require.NotNil(t, condition)

	return condition
}

// ROOT CAUSE:
//
// With ttlSecondsAfterFinished 0, the pass that recorded a successful result
// also retired the sync and deleted it. The deletion changed the
// resourceVersion, so the status write at the end of the pass conflicted and
// the result was lost. The next pass found a deleting sync with a Job name
// and no terminal result, and finalize marked the Repository SyncFailed.
//
// Retirement now waits for a terminal result that was read at the start of
// the pass, so it is persisted before the sync can be deleted.
func TestSyncZeroRetention(t *testing.T) {
	t.Parallel()

	t.Run("keeps a successful result when a zero retention deletes the sync", func(t *testing.T) {
		t.Parallel()

		c, repository, request := syncFixture(t)
		request.Spec.TTLSecondsAfterFinished = new(int32(0))
		require.NoError(t, c.Update(t.Context(), request))
		reconcileSync(t, c, request)
		completeSyncJob(t, c, request, strings.Repeat("a", 40))

		for range 6 {
			err := c.Get(t.Context(), client.ObjectKeyFromObject(request), new(repositoriesv1alpha1.RepositorySync))
			if apierrors.IsNotFound(err) {
				break
			}

			require.NoError(t, err)

			r, err := repositorysyncctrl.New(repotest.Kube(c), syncTestRunnerImage)
			require.NoError(t, err)
			_, _ = r.Reconcile(t.Context(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(request)})
			reconcileRepository(t, c, repository.Name)
		}

		require.True(t, apierrors.IsNotFound(c.Get(t.Context(), client.ObjectKeyFromObject(request), new(repositoriesv1alpha1.RepositorySync))))
		ready := storageReady(t, c, repository)
		assert.Equal(t, metav1.ConditionTrue, ready.Status, "a successful sync must not fail the Repository: %s %s", ready.Reason, ready.Message)
	})
}

// podlessCache is a cache that has not delivered any Pod yet.
type podlessCache struct{ client.Client }

func (c podlessCache) List(ctx context.Context, list client.ObjectList, opts ...client.ListOption) error {
	if _, ok := list.(*corev1.PodList); ok {
		return nil
	}

	return c.Client.List(ctx, list, opts...)
}

// ROOT CAUSE:
//
// complete read the checkout result from the cached Pods. When the Job
// informer delivered the completion before the Pod informer delivered the
// terminated checkout container, the sync recorded ResultUnavailable and
// failed for good, though the result existed.
//
// A missing result is now confirmed outside the cache before it fails the
// sync.
func TestSyncResultFromLaggingPodCache(t *testing.T) {
	t.Parallel()

	t.Run("reads the checkout result outside the cache before failing", func(t *testing.T) {
		t.Parallel()

		c, _, request := syncFixture(t)
		reconcileSync(t, c, request)

		commit := strings.Repeat("c", 40)
		completeSyncJob(t, c, request, commit)

		r, err := repositorysyncctrl.New(repotest.SplitKube(podlessCache{Client: c}, c), syncTestRunnerImage)
		require.NoError(t, err)
		_, err = r.Reconcile(t.Context(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(request)})
		require.NoError(t, err)

		require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(request), request))
		succeeded := meta.FindStatusCondition(request.Status.Conditions, repositoriesv1alpha1.RepositorySyncConditionSucceeded)
		require.NotNil(t, succeeded)
		assert.Equal(t, metav1.ConditionTrue, succeeded.Status, "%s: %s", succeeded.Reason, succeeded.Message)
		assert.Equal(t, commit, request.Status.Commit)
	})
}
