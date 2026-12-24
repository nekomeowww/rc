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
	"testing"

	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
)

const testRepositoryMount = "repository-mount"

func TestWorkspaceConditions(t *testing.T) {
	t.Parallel()

	assertCondition := func(t *testing.T, ws *workspacesv1alpha1.Workspace, condType string, status metav1.ConditionStatus, reason string) {
		t.Helper()

		cond := meta.FindStatusCondition(ws.Status.Conditions, condType)
		require.NotNil(t, cond, condType)
		assert.Equal(t, status, cond.Status, "%s: %s", condType, cond.Message)
		if reason != "" {
			assert.Equal(t, reason, cond.Reason, "%s: %s", condType, cond.Message)
		}
	}

	t.Run("reports each condition of a running Workspace", func(t *testing.T) {
		t.Parallel()

		fixture := newRuntimeRecoveryFixture(t)
		ws := fixture.workspace
		assertCondition(t, ws, workspacesv1alpha1.WorkspaceConditionRuntimeReady, metav1.ConditionFalse, workspaceobj.ReasonStarting)
		assertCondition(t, ws, workspacesv1alpha1.WorkspaceConditionReady, metav1.ConditionFalse, "")

		fixture.setPodReady(t, "conditions-runtime")
		result := fixture.reconcile(t)
		assert.Zero(t, result.RequeueAfter)

		for _, condType := range []string{
			workspacesv1alpha1.WorkspaceConditionRuntimeResolved,
			workspacesv1alpha1.WorkspaceConditionDependenciesReady,
			workspacesv1alpha1.WorkspaceConditionStorageReady,
			workspacesv1alpha1.WorkspaceConditionRuntimeReady,
			workspacesv1alpha1.WorkspaceConditionMountsReady,
			workspacesv1alpha1.WorkspaceConditionReady,
		} {
			assertCondition(t, ws, condType, metav1.ConditionTrue, "")
		}

		for _, condType := range []string{
			workspacesv1alpha1.WorkspaceConditionSuspended,
			workspacesv1alpha1.WorkspaceConditionOutdated,
			workspacesv1alpha1.WorkspaceConditionResourcesResizing,
			workspacesv1alpha1.WorkspaceConditionStorageResizing,
		} {
			assertCondition(t, ws, condType, metav1.ConditionFalse, "")
		}

		assert.Nil(t, meta.FindStatusCondition(ws.Status.Conditions, workspacesv1alpha1.WorkspaceConditionDeletionBlocked),
			"DeletionBlocked is reported only while the Workspace is deleted")
		assert.Equal(t, ws.Generation, ws.Status.ObservedGeneration)
	})

	t.Run("reports DependenciesReady until a mounted Repository is ready", func(t *testing.T) {
		t.Parallel()

		fixture := newRuntimeRecoveryFixture(t)
		require.NoError(t, fixture.client.Delete(fixture.ctx, fixture.pod))
		fixture.workspace.Spec.Mounts = []workspacesv1alpha1.WorkspaceMount{
			{
				Name:          testRepositoryMount,
				Path:          testRepositoryMount,
				RepositoryRef: &workspacesv1alpha1.LocalReference{Name: testRepositoryMount},
			},
		}
		require.NoError(t, fixture.client.Update(fixture.ctx, fixture.workspace))

		noPod := func(t *testing.T) {
			t.Helper()

			err := fixture.client.Get(fixture.ctx, client.ObjectKeyFromObject(fixture.workspace), new(corev1.Pod))
			assert.True(t, apierrors.IsNotFound(err), "no runtime Pod starts without its dependencies")
		}

		result := fixture.reconcile(t)
		assert.Zero(t, result.RequeueAfter, "the Repository watch wakes the Workspace")
		assertCondition(t, fixture.workspace, workspacesv1alpha1.WorkspaceConditionDependenciesReady, metav1.ConditionFalse, workspaceobj.ReasonRepositoryNotFound)
		assertCondition(t, fixture.workspace, workspacesv1alpha1.WorkspaceConditionReady, metav1.ConditionFalse, "")
		noPod(t)

		repository := &repositoriesv1alpha1.Repository{Name: testRepositoryMount, Namespace: fixture.workspace.Namespace}
		require.NoError(t, fixture.client.Create(fixture.ctx, repository))

		result = fixture.reconcile(t)
		assert.Zero(t, result.RequeueAfter)
		assertCondition(t, fixture.workspace, workspacesv1alpha1.WorkspaceConditionDependenciesReady, metav1.ConditionFalse, workspaceobj.ReasonRepositoryNotReady)
		noPod(t)

		repository.Status.VolumeClaimName = "source-volume"
		meta.SetStatusCondition(&repository.Status.Conditions, metav1.Condition{
			Type:   repositoriesv1alpha1.RepositoryConditionStorageReady,
			Status: metav1.ConditionTrue,
			Reason: "Bound",
		})
		// The fixture registers no status subresource for Repositories.
		require.NoError(t, fixture.client.Update(fixture.ctx, repository))

		for range 2 {
			fixture.reconcile(t)
		}

		assertCondition(t, fixture.workspace, workspacesv1alpha1.WorkspaceConditionDependenciesReady, metav1.ConditionTrue, reasonDependenciesResolved)

		pod := new(corev1.Pod)
		require.NoError(t, fixture.client.Get(fixture.ctx, client.ObjectKeyFromObject(fixture.workspace), pod), "the runtime Pod starts once the Repository is ready")
		assert.True(t, lo.ContainsBy(pod.Spec.Volumes, func(volume corev1.Volume) bool {
			return volume.PersistentVolumeClaim != nil && volume.PersistentVolumeClaim.ClaimName == "source-volume"
		}), "the Pod mounts the Repository volume")
	})

	t.Run("reports Suspended through a suspend, a wake, and a deletion", func(t *testing.T) {
		t.Parallel()

		fixture := newRuntimeRecoveryFixture(t)
		fixture.setPodReady(t, "lifecycle-runtime")
		fixture.reconcile(t)
		key := client.ObjectKeyFromObject(fixture.workspace)

		fixture.workspace.Spec.DesiredState = workspacesv1alpha1.WorkspaceDesiredStateSuspended
		require.NoError(t, fixture.client.Update(fixture.ctx, fixture.workspace))

		for range 3 {
			result := fixture.reconcile(t)
			assert.Zero(t, result.RequeueAfter)
		}

		assertCondition(t, fixture.workspace, workspacesv1alpha1.WorkspaceConditionSuspended, metav1.ConditionTrue, "")
		assertCondition(t, fixture.workspace, workspacesv1alpha1.WorkspaceConditionReady, metav1.ConditionFalse, "")
		assert.True(t, apierrors.IsNotFound(fixture.client.Get(fixture.ctx, key, new(corev1.Pod))), "suspension deletes the runtime Pod")
		assert.Empty(t, fixture.workspace.Status.PodName)
		require.NoError(t, fixture.client.Get(fixture.ctx, key, new(corev1.PersistentVolumeClaim)), "suspension keeps the Home PVC")

		fixture.workspace.Spec.DesiredState = workspacesv1alpha1.WorkspaceDesiredStateRunning
		require.NoError(t, fixture.client.Update(fixture.ctx, fixture.workspace))

		for range 2 {
			fixture.reconcile(t)
		}

		assertCondition(t, fixture.workspace, workspacesv1alpha1.WorkspaceConditionSuspended, metav1.ConditionFalse, "")
		require.NoError(t, fixture.client.Get(fixture.ctx, key, new(corev1.Pod)), "a wake starts a runtime Pod")
		fixture.setPodReady(t, "woken-runtime")
		fixture.reconcile(t)
		assertCondition(t, fixture.workspace, workspacesv1alpha1.WorkspaceConditionReady, metav1.ConditionTrue, "")

		require.NoError(t, fixture.client.Delete(fixture.ctx, fixture.workspace))

		for range 3 {
			_, err := fixture.reconciler.Reconcile(fixture.ctx, requestFor(fixture.workspace))
			require.NoError(t, err)
		}

		assert.True(t, apierrors.IsNotFound(fixture.client.Get(fixture.ctx, key, new(workspacesv1alpha1.Workspace))), "the finalizer is removed")
		assert.True(t, apierrors.IsNotFound(fixture.client.Get(fixture.ctx, key, new(corev1.Pod))), "deletion removes the runtime Pod")
	})
}
