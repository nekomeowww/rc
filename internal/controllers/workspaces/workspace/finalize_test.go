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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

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

func requestFor(ws *workspacesv1alpha1.Workspace) reconcile.Request {
	return reconcile.Request{NamespacedName: client.ObjectKeyFromObject(ws)}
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
