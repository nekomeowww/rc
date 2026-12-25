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

package workspacectrl

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/models/warmpods"
	"github.com/nekomeowww/rc/internal/testutil/k8stest"
)

// podCacheLagClient simulates an informer that has not observed any Pod yet.
type podCacheLagClient struct{ client.Client }

func (cached *podCacheLagClient) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	if _, ok := obj.(*corev1.Pod); ok {
		return apierrors.NewNotFound(corev1.Resource("pods"), key.Name)
	}

	return cached.Client.Get(ctx, key, obj, opts...)
}

func (cached *podCacheLagClient) List(ctx context.Context, list client.ObjectList, opts ...client.ListOption) error {
	if pods, ok := list.(*corev1.PodList); ok {
		pods.Items = nil
		return nil
	}

	return cached.Client.List(ctx, list, opts...)
}

func TestFinalizeWorkspace(t *testing.T) {
	t.Parallel()

	// deleteWorkspace forgets status.podName, as when a Pod was created or
	// adopted in the pass just before the Workspace was deleted, and deletes
	// the Workspace.
	deleteWorkspace := func(t *testing.T, fixture *runtimeRecoveryFixture) {
		t.Helper()

		fixture.workspace.Status.PodName = ""
		require.NoError(t, fixture.client.Status().Update(fixture.ctx, fixture.workspace))
		require.NoError(t, fixture.client.Delete(fixture.ctx, fixture.workspace))
	}

	deletionBlocked := func(t *testing.T, fixture *runtimeRecoveryFixture) *metav1.Condition {
		t.Helper()

		current := new(workspacesv1alpha1.Workspace)
		require.NoError(t, fixture.client.Get(fixture.ctx, client.ObjectKeyFromObject(fixture.workspace), current))
		require.Contains(t, current.Finalizers, workspaceFinalizer, "the finalizer stays while a runtime Pod remains")

		blocked := meta.FindStatusCondition(current.Status.Conditions, workspacesv1alpha1.WorkspaceConditionDeletionBlocked)
		require.NotNil(t, blocked)

		return blocked
	}

	workspaceGone := func(t *testing.T, fixture *runtimeRecoveryFixture) bool {
		t.Helper()

		err := fixture.client.Get(fixture.ctx, client.ObjectKeyFromObject(fixture.workspace), new(workspacesv1alpha1.Workspace))

		return apierrors.IsNotFound(err)
	}

	t.Run("keeps the finalizer while a runtime Pod missing from the cache terminates", func(t *testing.T) {
		t.Parallel()

		fixture := newRuntimeRecoveryFixture(t)
		fixture.pod.Finalizers = []string{testHoldFinalizer}
		require.NoError(t, fixture.client.Update(fixture.ctx, fixture.pod))
		deleteWorkspace(t, fixture)
		fixture.restart()
		fixture.reconciler.Client = &podCacheLagClient{Client: fixture.client}

		for range 2 {
			_, err := fixture.reconciler.Reconcile(fixture.ctx, requestFor(fixture.workspace))
			require.NoError(t, err)

			blocked := deletionBlocked(t, fixture)
			assert.Equal(t, workspacesv1alpha1.WorkspaceReasonWaitingForPods, blocked.Reason)
		}

		pod := new(corev1.Pod)
		require.NoError(t, fixture.client.Get(fixture.ctx, client.ObjectKeyFromObject(fixture.pod), pod))
		assert.False(t, pod.DeletionTimestamp.IsZero(), "the runtime Pod is deleted")

		pod.Finalizers = nil
		require.NoError(t, fixture.client.Update(fixture.ctx, pod))

		_, err := fixture.reconciler.Reconcile(fixture.ctx, requestFor(fixture.workspace))
		require.NoError(t, err)
		assert.True(t, workspaceGone(t, fixture), "the finalizer is removed once the Pod is gone")
	})

	// ROOT CAUSE:
	//
	// finalizeWorkspace deleted the runtime Pod on every pass until it was
	// gone. Each status update of a terminating Pod starts a pass, so a real
	// Pod got several DELETE calls while it shut down.
	//
	// A terminating Pod is now only waited for.
	t.Run("deletes a terminating runtime Pod once", func(t *testing.T) {
		t.Parallel()

		fixture := newRuntimeRecoveryFixture(t)
		fixture.pod.Finalizers = []string{testHoldFinalizer}
		require.NoError(t, fixture.client.Update(fixture.ctx, fixture.pod))
		require.NoError(t, fixture.client.Delete(fixture.ctx, fixture.workspace))

		podDeletes := 0

		fixture.restart()
		fixture.reconciler.Client = interceptor.NewClient(fixture.client, interceptor.Funcs{
			Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
				if _, ok := obj.(*corev1.Pod); ok {
					podDeletes++
				}

				return c.Delete(ctx, obj, opts...)
			},
		})

		for range 3 {
			_, err := fixture.reconciler.Reconcile(fixture.ctx, requestFor(fixture.workspace))
			require.NoError(t, err)
			assert.Equal(t, workspacesv1alpha1.WorkspaceReasonWaitingForPods, deletionBlocked(t, fixture).Reason)
		}

		assert.Equal(t, 1, podDeletes, "a terminating Pod is not deleted again")
	})

	// ROOT CAUSE:
	//
	// findRuntimePodForDeletion found an adopted warm Pod that status.podName
	// did not name only through warmpods.FindOneClaimedLiveOf, which skips
	// terminating Pods. The pass that deleted the Pod was followed by one that
	// found nothing, released the mount reservations, and removed the
	// finalizer while the Pod still ran on the Home PVC.
	//
	// The finalizer now reads every claimed Pod, terminating ones included.
	t.Run("keeps the finalizer while an adopted warm Pod missing from status terminates", func(t *testing.T) {
		t.Parallel()

		fixture := newRuntimeRecoveryFixture(t)
		require.NoError(t, fixture.client.Delete(fixture.ctx, fixture.pod))

		warm := &corev1.Pod{
			Name:      "warm-adopted",
			Namespace: fixture.workspace.Namespace,
			Labels: map[string]string{
				workspacesv1alpha1.WorkspaceManagedByLabel: fixture.workspace.Name,
				warmpods.StateLabel:                        warmpods.StateClaimed,
			},
			Finalizers: []string{testHoldFinalizer},
			OwnerReferences: []metav1.OwnerReference{
				{
					APIVersion: workspacesv1alpha1.GroupVersion.String(),
					Kind:       testArchiveKind,
					Name:       fixture.workspace.Name,
					UID:        fixture.workspace.UID,
					Controller: new(true),
				},
			},
		}
		require.NoError(t, fixture.client.Create(fixture.ctx, warm))
		deleteWorkspace(t, fixture)
		fixture.restart()

		for range 3 {
			_, err := fixture.reconciler.Reconcile(fixture.ctx, requestFor(fixture.workspace))
			require.NoError(t, err)

			blocked := deletionBlocked(t, fixture)
			assert.Equal(t, workspacesv1alpha1.WorkspaceReasonWaitingForPods, blocked.Reason)
		}

		terminating := new(corev1.Pod)
		require.NoError(t, fixture.client.Get(fixture.ctx, client.ObjectKeyFromObject(warm), terminating))
		assert.False(t, terminating.DeletionTimestamp.IsZero(), "the adopted warm Pod is deleted")

		terminating.Finalizers = nil
		require.NoError(t, fixture.client.Update(fixture.ctx, terminating))

		_, err := fixture.reconciler.Reconcile(fixture.ctx, requestFor(fixture.workspace))
		require.NoError(t, err)
		assert.True(t, workspaceGone(t, fixture), "the finalizer is removed once the adopted Pod is gone")
	})
}

func TestStopExecutionsForDeletion(t *testing.T) {
	t.Parallel()

	// deleteWorkspaceWithFinishedExec creates a Succeeded WorkspaceExec in the
	// Workspace and deletes the Workspace.
	deleteWorkspaceWithFinishedExec := func(t *testing.T, fixture *runtimeRecoveryFixture) *workspacesv1alpha1.WorkspaceExec {
		t.Helper()

		observed := &workspacesv1alpha1.WorkspaceExec{
			Name:      "succeeded-exec",
			Namespace: fixture.workspace.Namespace,
			UID:       "observed-exec-uid",
			Spec: workspacesv1alpha1.WorkspaceExecSpec{
				TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{
					Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspace,
					Name: fixture.workspace.Name,
				},
				Command: []string{testTrueValue},
			},
		}
		require.NoError(t, fixture.client.Create(fixture.ctx, observed))

		observed.Status.Phase = workspacesv1alpha1.WorkspaceExecPhaseSucceeded
		require.NoError(t, fixture.client.Status().Update(fixture.ctx, observed))
		require.NoError(t, fixture.client.Delete(fixture.ctx, fixture.workspace))

		return observed
	}

	// ROOT CAUSE:
	//
	// stopExecutionsForDeletion deleted a terminal WorkspaceExec it read from
	// the cache by name only. When the cached one was already gone and a new
	// WorkspaceExec with the same name had been created, the finalizer deleted
	// the new one.
	//
	// The delete now carries the observed UID as a precondition, and the
	// conflict it gets for a replacement is left for the next pass to re-read.
	t.Run("leaves a same-name WorkspaceExec created after the cache read", func(t *testing.T) {
		t.Parallel()

		fixture := newRuntimeRecoveryFixture(t)
		observed := deleteWorkspaceWithFinishedExec(t, fixture)

		fixture.restart()
		fixture.reconciler.Client = interceptor.NewClient(fixture.client, interceptor.Funcs{
			Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
				if _, ok := obj.(*workspacesv1alpha1.WorkspaceExec); !ok {
					return c.Delete(ctx, obj, opts...)
				}

				// The cached WorkspaceExec was replaced after the cache read.
				replacement := observed.DeepCopy()
				replacement.ResourceVersion = ""
				replacement.UID = "replacement-exec-uid"
				replacement.Status = workspacesv1alpha1.WorkspaceExecStatus{}

				require.NoError(t, c.Delete(ctx, observed.DeepCopy()))
				require.NoError(t, c.Create(ctx, replacement))

				// NOTICE: the fake client checks only a resourceVersion
				// precondition, so the API server's UID check is applied here.
				deleteOptions := new(client.DeleteOptions).ApplyOptions(opts)
				if deleteOptions.Preconditions != nil && deleteOptions.Preconditions.UID != nil && *deleteOptions.Preconditions.UID != replacement.UID {
					return apierrors.NewConflict(workspacesv1alpha1.GroupVersion.WithResource("workspaceexecs").GroupResource(), obj.GetName(), errors.New("UID precondition failed"))
				}

				return c.Delete(ctx, obj, opts...)
			},
		})

		_, err := fixture.reconciler.Reconcile(fixture.ctx, requestFor(fixture.workspace))
		require.NoError(t, err, "a UID conflict is re-read next pass, not a failed pass")

		current := new(workspacesv1alpha1.WorkspaceExec)
		require.NoError(t, fixture.client.Get(fixture.ctx, client.ObjectKeyFromObject(observed), current), "the replacement WorkspaceExec survives")
		assert.Equal(t, "replacement-exec-uid", string(current.UID))
	})

	t.Run("deletes the observed terminal WorkspaceExec", func(t *testing.T) {
		t.Parallel()

		fixture := newRuntimeRecoveryFixture(t)
		observed := deleteWorkspaceWithFinishedExec(t, fixture)

		var preconditionUID types.UID

		fixture.restart()
		fixture.reconciler.Client = interceptor.NewClient(fixture.client, interceptor.Funcs{
			Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
				deleteOptions := new(client.DeleteOptions).ApplyOptions(opts)
				if _, ok := obj.(*workspacesv1alpha1.WorkspaceExec); ok && deleteOptions.Preconditions != nil && deleteOptions.Preconditions.UID != nil {
					preconditionUID = *deleteOptions.Preconditions.UID
				}

				return c.Delete(ctx, obj, opts...)
			},
		})

		_, err := fixture.reconciler.Reconcile(fixture.ctx, requestFor(fixture.workspace))
		require.NoError(t, err)

		err = fixture.client.Get(fixture.ctx, client.ObjectKeyFromObject(observed), new(workspacesv1alpha1.WorkspaceExec))
		assert.True(t, apierrors.IsNotFound(err), "the terminal WorkspaceExec is deleted")
		assert.Equal(t, observed.UID, preconditionUID, "the delete is guarded by the observed UID")
	})
}

func TestFinalizeCallBudget(t *testing.T) {
	t.Parallel()

	t.Run("reads nothing live while the runtime Pod terminates", func(t *testing.T) {
		t.Parallel()

		fixture := newRuntimeRecoveryFixture(t)
		fixture.pod.Finalizers = []string{testHoldFinalizer}
		require.NoError(t, fixture.client.Update(fixture.ctx, fixture.pod))
		require.NoError(t, fixture.client.Delete(fixture.ctx, fixture.workspace))

		// The first pass deletes the runtime Pod.
		_, err := fixture.reconciler.Reconcile(fixture.ctx, requestFor(fixture.workspace))
		require.NoError(t, err)

		live := k8stest.NewCallCounter()
		fixture.reconciler = withClients(fixture.reconciler, fixture.client, live.Wrap(fixture.client))

		// Each status update of the terminating Pod starts a pass like these.
		for range 2 {
			_, err = fixture.reconciler.Reconcile(fixture.ctx, requestFor(fixture.workspace))
			require.NoError(t, err)
		}

		current := new(workspacesv1alpha1.Workspace)
		require.NoError(t, fixture.client.Get(fixture.ctx, client.ObjectKeyFromObject(fixture.workspace), current))
		blocked := meta.FindStatusCondition(current.Status.Conditions, workspacesv1alpha1.WorkspaceConditionDeletionBlocked)
		require.NotNil(t, blocked)
		assert.Equal(t, workspacesv1alpha1.WorkspaceReasonWaitingForPods, blocked.Reason)
		assert.Zero(t, live.Snapshot().Reads(), "the cache shows the terminating Pod, so waiting for it reads nothing live")
	})

	t.Run("confirms the runtime Pod and hot mounts live once before it releases", func(t *testing.T) {
		t.Parallel()

		fixture := newRuntimeRecoveryFixture(t)
		require.NoError(t, fixture.client.Delete(fixture.ctx, fixture.pod))
		require.NoError(t, fixture.client.Delete(fixture.ctx, fixture.workspace))

		live := k8stest.NewCallCounter()
		fixture.reconciler = withClients(fixture.reconciler, fixture.client, live.Wrap(fixture.client))

		_, err := fixture.reconciler.Reconcile(fixture.ctx, requestFor(fixture.workspace))
		require.NoError(t, err)

		err = fixture.client.Get(fixture.ctx, client.ObjectKeyFromObject(fixture.workspace), new(workspacesv1alpha1.Workspace))
		require.True(t, apierrors.IsNotFound(err), "the finalizer is removed")

		snap := live.Snapshot()
		assert.Equal(t, int64(1), snap.Gets, "one live read of the runtime Pod")
		assert.Equal(t, int64(3), snap.Lists, "one live list each of claimed warm Pods, hot-mount helpers, and hot-mount cleanups; Repository holds come from the cache index")
	})
}
