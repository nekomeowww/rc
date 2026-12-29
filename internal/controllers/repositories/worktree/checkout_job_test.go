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

package worktreectrl

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/nekomeowww/rc/apis/kubernetes/metadata"
	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	"github.com/nekomeowww/rc/internal/controllers/repositories/repotest"
	repoobj "github.com/nekomeowww/rc/internal/objects/repositories"
	worktreeobj "github.com/nekomeowww/rc/internal/objects/repositories/worktree"
	"github.com/nekomeowww/rc/pkg/k8s/volumeclaim"
)

func TestCheckoutReady(t *testing.T) {
	t.Parallel()

	t.Run("creates the bootstrap Job once the volume is ready", func(t *testing.T) {
		t.Parallel()

		repository, source := phaseRepository(t)
		worktree := phaseWorktreeObject()
		claim := childClaim(t, worktree)
		kube := repotest.FakeBuilder(t, repository, source, claim, worktree).Build()
		reconcileWorktree(t, newReconciler(t, kube, kube), worktree)

		current := currentWorktree(t, kube, worktree)
		checkout := conditionOf(t, current, repositoriesv1alpha1.WorktreeConditionCheckoutReady)
		assert.Equal(t, reasonInitializing, checkout.Reason)
		assert.Equal(t, repoobj.WorktreeBootstrapJobName(worktree), current.Status.JobName)
		require.NoError(t, kube.Get(t.Context(), client.ObjectKey{Namespace: phaseNamespace, Name: current.Status.JobName}, new(batchv1.Job)))
	})

	t.Run("reports a bootstrap Job of another owner as a conflict", func(t *testing.T) {
		t.Parallel()

		repository, source := phaseRepository(t)
		worktree := phaseWorktreeObject()
		claim := childClaim(t, worktree)
		foreign := &batchv1.Job{Name: repoobj.WorktreeBootstrapJobName(worktree), Namespace: phaseNamespace}
		kube := repotest.FakeBuilder(t, repository, source, claim, foreign, worktree).Build()
		reconcileWorktree(t, newReconciler(t, kube, kube), worktree)

		checkout := conditionOf(t, currentWorktree(t, kube, worktree), repositoriesv1alpha1.WorktreeConditionCheckoutReady)
		assert.Equal(t, string(repositoriesv1alpha1.WorktreeReasonBootstrapJobConflict), checkout.Reason)
	})

	t.Run("blocks while the volume is not ready", func(t *testing.T) {
		t.Parallel()

		worktree := phaseWorktreeObject()
		kube := repotest.FakeBuilder(t, worktree).Build()
		reconcileWorktree(t, newReconciler(t, kube, kube), worktree)

		current := currentWorktree(t, kube, worktree)
		assert.NotEqual(t, metav1.ConditionTrue, conditionOf(t, current, repositoriesv1alpha1.WorktreeConditionCheckoutReady).Status)

		jobs := new(batchv1.JobList)
		require.NoError(t, kube.List(t.Context(), jobs))
		assert.Empty(t, jobs.Items)
	})

	t.Run("stays ready after the bootstrap Job is deleted", func(t *testing.T) {
		t.Parallel()

		repository, source := phaseRepository(t)
		worktree, claim, _ := readyWorktree(t)
		kube := repotest.FakeBuilder(t, repository, source, claim, worktree).Build()
		reconcileWorktree(t, newReconciler(t, kube, kube), worktree)

		current := currentWorktree(t, kube, worktree)
		assert.True(t, meta.IsStatusConditionTrue(current.Status.Conditions, repositoriesv1alpha1.WorktreeConditionReady))

		jobs := new(batchv1.JobList)
		require.NoError(t, kube.List(t.Context(), jobs))
		assert.Empty(t, jobs.Items, "the checkout never runs twice")
	})

	t.Run("runs the bootstrap Job again when the checkout record is lost", func(t *testing.T) {
		t.Parallel()

		repository, source := phaseRepository(t)
		worktree, claim, _ := readyWorktree(t)
		meta.RemoveStatusCondition(&worktree.Status.Conditions, repositoriesv1alpha1.WorktreeConditionCheckoutReady)
		kube := repotest.FakeBuilder(t, repository, source, claim, worktree).Build()
		reconcileWorktree(t, newReconciler(t, kube, kube), worktree)

		// The Job skips a volume this Worktree already checked out, so running
		// it again is safe; Ready alone is not a checkout record.
		job := new(batchv1.Job)
		require.NoError(t, kube.Get(t.Context(), client.ObjectKey{Namespace: worktree.Namespace, Name: repoobj.WorktreeBootstrapJobName(worktree)}, job))
		assert.Contains(t, job.Spec.Template.Spec.Containers[0].Args, string(worktree.UID))
	})
}

// ROOT CAUSE:
//
// The Job TTL could erase the only checkout result before the Worktree status
// write succeeded. A restart then retried checkout -b on an existing branch.
// Returning a TTL write error also skipped publishing InUse on every retry.
// Record the result first, expire the Job only on a later pass, and keep
// publishing status while the TTL write fails.
// Reference: https://github.com/nekomeowww/rc/issues/35
//
// Act also treated a missing Job as a new checkout after TTL cleanup,
// replacing BootstrapFailed with Initializing. Both final Job outcomes
// must survive deletion.
// Reference: https://github.com/nekomeowww/rc/pull/633
func TestWorktreeBootstrapJobRetention(t *testing.T) {
	t.Parallel()

	const backoffLimitMessage = "Job has reached the specified backoff limit"

	for _, tt := range []struct {
		name                string
		outcome             batchv1.JobConditionType
		jobMessage          string
		wantStatus          metav1.ConditionStatus
		reason              string
		wantReadyMessage    string
		wantCheckoutReason  string
		wantCheckoutMessage string
	}{
		{
			name:                "preserves a successful checkout",
			outcome:             batchv1.JobComplete,
			wantStatus:          metav1.ConditionTrue,
			reason:              reasonWorktreeReady,
			wantReadyMessage:    "",
			wantCheckoutReason:  reasonCheckoutReady,
			wantCheckoutMessage: "Child volume and isolated Git checkout are ready",
		},
		{
			name:                "preserves a failed checkout",
			outcome:             batchv1.JobFailed,
			jobMessage:          backoffLimitMessage,
			wantStatus:          metav1.ConditionFalse,
			reason:              string(repositoriesv1alpha1.WorktreeReasonBootstrapFailed),
			wantReadyMessage:    backoffLimitMessage,
			wantCheckoutReason:  string(repositoriesv1alpha1.WorktreeReasonBootstrapFailed),
			wantCheckoutMessage: backoffLimitMessage,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ctx := t.Context()
			c, _, _, worktree := cloneStorageFixture(t)
			req := reconcile.Request{NamespacedName: client.ObjectKeyFromObject(worktree)}
			r := newReconciler(t, c, c)
			_, err := r.Reconcile(ctx, req)
			require.NoError(t, err)

			claim := new(corev1.PersistentVolumeClaim)
			claimKey := client.ObjectKey{Namespace: worktree.Namespace, Name: volumeclaim.Name(volumeclaim.Worktree, worktree.Name, 0)}
			require.NoError(t, c.Get(ctx, claimKey, claim))
			claim.Status.Phase = corev1.ClaimBound
			require.NoError(t, c.Status().Update(ctx, claim))
			_, err = r.Reconcile(ctx, req)
			require.NoError(t, err)

			jobKey := client.ObjectKey{Namespace: worktree.Namespace, Name: repoobj.WorktreeBootstrapJobName(worktree)}
			job := new(batchv1.Job)
			require.NoError(t, c.Get(ctx, jobKey, job))
			assert.Nil(t, job.Spec.TTLSecondsAfterFinished)
			job.Status.Conditions = []batchv1.JobCondition{{Type: tt.outcome, Status: corev1.ConditionTrue, Message: tt.jobMessage}}
			require.NoError(t, c.Status().Update(ctx, job))

			statusFailure := errors.New("interrupted status write")
			failingStatus := interceptor.NewClient(c, interceptor.Funcs{
				SubResourcePatch: func(ctx context.Context, cl client.Client, sub string, obj client.Object, patch client.Patch, opts ...client.SubResourcePatchOption) error {
					if wt, ok := obj.(*repositoriesv1alpha1.Worktree); ok {
						ready := meta.FindStatusCondition(wt.Status.Conditions, repositoriesv1alpha1.WorktreeConditionReady)
						if ready != nil && ready.Reason == tt.reason {
							return statusFailure
						}
					}

					return cl.SubResource(sub).Patch(ctx, obj, patch, opts...)
				},
			})
			_, err = newReconciler(t, failingStatus, c).Reconcile(ctx, req)
			require.ErrorIs(t, err, statusFailure)
			require.NoError(t, c.Get(ctx, jobKey, job))
			assert.Nil(t, job.Spec.TTLSecondsAfterFinished)

			pod := &corev1.Pod{
				Name:      "consumer",
				Namespace: worktree.Namespace,
				Spec:      *job.Spec.Template.Spec.DeepCopy(),
			}
			require.NoError(t, c.Create(ctx, pod))

			ttlFailure := errors.New("interrupted TTL write")
			failingTTL := newReconciler(t, interceptor.NewClient(c, interceptor.Funcs{
				Patch: func(ctx context.Context, cl client.WithWatch, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
					if _, ok := obj.(*batchv1.Job); ok {
						return ttlFailure
					}

					return cl.Patch(ctx, obj, patch, opts...)
				},
			}), c)

			// The result is recorded before the Job may expire.
			_, err = failingTTL.Reconcile(ctx, req)
			require.NoError(t, err)
			require.NoError(t, c.Get(ctx, req.NamespacedName, worktree))
			ready := meta.FindStatusCondition(worktree.Status.Conditions, repositoriesv1alpha1.WorktreeConditionReady)
			require.NotNil(t, ready)
			assert.Equal(t, tt.reason, ready.Reason)

			// A failed TTL write keeps the recorded result and InUse current.
			_, err = failingTTL.Reconcile(ctx, req)
			require.NoError(t, err)
			require.NoError(t, c.Get(ctx, jobKey, job))
			assert.Nil(t, job.Spec.TTLSecondsAfterFinished)
			require.NoError(t, c.Get(ctx, req.NamespacedName, worktree))
			ready = meta.FindStatusCondition(worktree.Status.Conditions, repositoriesv1alpha1.WorktreeConditionReady)
			require.NotNil(t, ready)
			assert.Equal(t, tt.wantStatus, ready.Status)
			assert.Equal(t, tt.reason, ready.Reason)
			assert.Equal(t, tt.wantReadyMessage, ready.Message)
			assert.True(t, meta.IsStatusConditionTrue(worktree.Status.Conditions, repositoriesv1alpha1.WorktreeConditionInUse))

			require.NoError(t, c.Delete(ctx, pod))
			_, err = failingTTL.Reconcile(ctx, req)
			require.NoError(t, err)
			require.NoError(t, c.Get(ctx, req.NamespacedName, worktree))
			assert.True(t, meta.IsStatusConditionFalse(worktree.Status.Conditions, repositoriesv1alpha1.WorktreeConditionInUse))

			_, err = newReconciler(t, c, c).Reconcile(ctx, req)
			require.NoError(t, err)
			require.NoError(t, c.Get(ctx, jobKey, job))
			require.NotNil(t, job.Spec.TTLSecondsAfterFinished)
			assert.Equal(t, int32(3*24*60*60), *job.Spec.TTLSecondsAfterFinished)

			// Kubernetes deletes the finished bootstrap Job once its TTL expires.
			// Both CheckoutReady=True and BootstrapFailed are durable outcomes and
			// must not trigger a replacement Job or overwrite the recorded status.
			require.NoError(t, c.Delete(ctx, job))
			_, err = newReconciler(t, c, c).Reconcile(ctx, req)
			require.NoError(t, err)
			assert.True(t, apierrors.IsNotFound(c.Get(ctx, jobKey, new(batchv1.Job))), "expired bootstrap Job must not be recreated")
			require.NoError(t, c.Get(ctx, req.NamespacedName, worktree))
			checkout := meta.FindStatusCondition(worktree.Status.Conditions, repositoriesv1alpha1.WorktreeConditionCheckoutReady)
			require.NotNil(t, checkout)
			assert.Equal(t, tt.wantStatus, checkout.Status)
			assert.Equal(t, tt.wantCheckoutReason, checkout.Reason)
			assert.Equal(t, tt.wantCheckoutMessage, checkout.Message)

			ready = meta.FindStatusCondition(worktree.Status.Conditions, repositoriesv1alpha1.WorktreeConditionReady)
			require.NotNil(t, ready)
			assert.Equal(t, tt.wantStatus, ready.Status)
			assert.Equal(t, tt.reason, ready.Reason)
			assert.Equal(t, tt.wantReadyMessage, ready.Message)
		})
	}
}

func TestDeferredCheckoutRetry(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	_, worktree, claim := ownershipStorage(t)
	worktree.Status.Conditions = nil
	require.True(t, worktreeobj.Deferred(worktree))
	containerName := worktreeobj.ContainerName(worktree.Namespace, worktree.Name, worktree.UID)
	pod := &corev1.Pod{
		Name:      ownershipWorkspaceName,
		Namespace: worktree.Namespace,
		Spec: corev1.PodSpec{
			InitContainers: []corev1.Container{{Name: containerName, Image: "busybox"}},
			Containers:     []corev1.Container{{Name: "runtime", Image: "busybox"}},
			Volumes: []corev1.Volume{{
				Name:                  "worktree",
				PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: claim.Name},
			}},
		},
		Status: corev1.PodStatus{
			InitContainerStatuses: []corev1.ContainerStatus{{
				Name:  containerName,
				State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 1}},
			}},
		},
	}
	c := indexedFake(ownershipScheme(t)).WithStatusSubresource(worktree, claim, pod).WithObjects(worktree, claim, pod).Build()
	r := newReconciler(t, c, c)
	jobKey := client.ObjectKey{Namespace: worktree.Namespace, Name: repoobj.WorktreeBootstrapJobName(worktree)}

	reconcileWorktree(t, r, worktree)
	current := currentWorktree(t, c, worktree)
	checkout := conditionOf(t, current, repositoriesv1alpha1.WorktreeConditionCheckoutReady)
	ready := conditionOf(t, current, repositoriesv1alpha1.WorktreeConditionReady)
	assert.Equal(t, metav1.ConditionFalse, checkout.Status)
	assert.Equal(t, string(repositoriesv1alpha1.WorktreeReasonBootstrapFailed), checkout.Reason)
	assert.Equal(t, metav1.ConditionFalse, ready.Status)
	assert.Equal(t, string(repositoriesv1alpha1.WorktreeReasonBootstrapFailed), ready.Reason)
	assert.True(t, apierrors.IsNotFound(c.Get(ctx, jobKey, new(batchv1.Job))))

	// The Workspace runtime can retry a failed init container.
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(pod), pod))
	pod.Status.InitContainerStatuses[0].State.Terminated.ExitCode = 0
	require.NoError(t, c.Status().Update(ctx, pod))

	reconcileWorktree(t, r, worktree)
	current = currentWorktree(t, c, worktree)
	checkout = conditionOf(t, current, repositoriesv1alpha1.WorktreeConditionCheckoutReady)
	ready = conditionOf(t, current, repositoriesv1alpha1.WorktreeConditionReady)
	assert.Equal(t, metav1.ConditionTrue, checkout.Status)
	assert.Equal(t, reasonCheckoutReady, checkout.Reason)
	assert.Equal(t, metav1.ConditionTrue, ready.Status)
	assert.Equal(t, reasonWorktreeReady, ready.Reason)
	assert.True(t, apierrors.IsNotFound(c.Get(ctx, jobKey, new(batchv1.Job))))
}

func TestWindowsDeferredBootstrapWaitsForRuntimeReadiness(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	_, worktree, claim := ownershipStorage(t)
	worktree.Status.Conditions = nil
	pod := &corev1.Pod{
		Name: ownershipWorkspaceName, Namespace: ownershipNamespace,
		Labels: map[string]string{metadata.LabelWorkspace: ownershipWorkspaceName},
		Spec: corev1.PodSpec{
			OS:      &corev1.PodOS{Name: corev1.Windows},
			Volumes: []corev1.Volume{{Name: "code", PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: claim.Name}}},
		},
		Status: corev1.PodStatus{Phase: corev1.PodRunning},
	}
	kubeClient := indexedFake(ownershipScheme(t)).WithStatusSubresource(worktree, claim, pod).WithObjects(worktree, claim, pod).Build()
	reconciler := newReconciler(t, kubeClient, kubeClient)
	req := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(worktree)}

	_, err := reconciler.Reconcile(ctx, req)
	require.NoError(t, err)
	require.NoError(t, kubeClient.Get(ctx, req.NamespacedName, worktree))
	require.False(t, meta.IsStatusConditionTrue(worktree.Status.Conditions, repositoriesv1alpha1.WorktreeConditionReady))
	require.True(t, meta.IsStatusConditionTrue(worktree.Status.Conditions, repositoriesv1alpha1.WorktreeConditionVolumeReady), "a deferred Worktree is mountable before its checkout")

	// Windows has no init-container termination records: readiness is published
	// only after lifecycle actions complete in the supervisor's writable layer.
	require.NoError(t, kubeClient.Get(ctx, client.ObjectKeyFromObject(pod), pod))
	pod.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}
	require.NoError(t, kubeClient.Status().Update(ctx, pod))
	_, err = reconciler.Reconcile(ctx, req)
	require.NoError(t, err)
	require.NoError(t, kubeClient.Get(ctx, req.NamespacedName, worktree))
	require.True(t, meta.IsStatusConditionTrue(worktree.Status.Conditions, repositoriesv1alpha1.WorktreeConditionCheckoutReady))
	require.True(t, meta.IsStatusConditionTrue(worktree.Status.Conditions, repositoriesv1alpha1.WorktreeConditionReady))
}

func TestCheckoutWaitsForBootstrapVolumeAttachmentDetach(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	c, _, _, worktree := cloneStorageFixture(t)
	r := newReconciler(t, c, c)
	req := reconcile.Request{NamespacedName: client.ObjectKeyFromObject(worktree)}

	_, err := r.Reconcile(ctx, req)
	require.NoError(t, err)

	claim := new(corev1.PersistentVolumeClaim)
	claimKey := client.ObjectKey{Namespace: worktree.Namespace, Name: volumeclaim.Name(volumeclaim.Worktree, worktree.Name, 0)}
	require.NoError(t, c.Get(ctx, claimKey, claim))

	pvName := "pv-child-bootstrap"
	claim.Spec.VolumeName = pvName
	require.NoError(t, c.Update(ctx, claim))
	claim.Status.Phase = corev1.ClaimBound
	require.NoError(t, c.Status().Update(ctx, claim))

	_, err = r.Reconcile(ctx, req)
	require.NoError(t, err)

	va := &storagev1.VolumeAttachment{
		Name: "csi-child-bootstrap",
		Spec: storagev1.VolumeAttachmentSpec{
			Attacher: "tns.csi.io",
			NodeName: "node-1",
			Source:   storagev1.VolumeAttachmentSource{PersistentVolumeName: &pvName},
		},
	}
	require.NoError(t, c.Create(ctx, va))

	jobKey := client.ObjectKey{Namespace: worktree.Namespace, Name: repoobj.WorktreeBootstrapJobName(worktree)}
	job := new(batchv1.Job)
	require.NoError(t, c.Get(ctx, jobKey, job))
	job.Status.Conditions = []batchv1.JobCondition{{Type: batchv1.JobComplete, Status: corev1.ConditionTrue}}
	require.NoError(t, c.Status().Update(ctx, job))

	_, err = r.Reconcile(ctx, req)
	require.NoError(t, err)
	require.NoError(t, c.Get(ctx, req.NamespacedName, worktree))
	checkout := meta.FindStatusCondition(worktree.Status.Conditions, repositoriesv1alpha1.WorktreeConditionCheckoutReady)
	require.NotNil(t, checkout)
	assert.Equal(t, metav1.ConditionFalse, checkout.Status)
	assert.Equal(t, reasonVolumeDetaching, checkout.Reason)
	assert.False(t, meta.IsStatusConditionTrue(worktree.Status.Conditions, repositoriesv1alpha1.WorktreeConditionReady))

	require.NoError(t, c.Delete(ctx, va))
	_, err = r.Reconcile(ctx, req)
	require.NoError(t, err)
	require.NoError(t, c.Get(ctx, req.NamespacedName, worktree))
	assert.True(t, meta.IsStatusConditionTrue(worktree.Status.Conditions, repositoriesv1alpha1.WorktreeConditionCheckoutReady))
	assert.True(t, meta.IsStatusConditionTrue(worktree.Status.Conditions, repositoriesv1alpha1.WorktreeConditionReady))
}
