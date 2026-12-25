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

package environmentctrl

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/types"
	clocktesting "k8s.io/utils/clock/testing"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/models/workspaceexecs"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	"github.com/nekomeowww/rc/internal/testutil/k8stest"
	"github.com/nekomeowww/rc/internal/testutil/workspacetest"
)

// TestEnvironmentPruneHistory covers the PruneHistory phase, which replaced
// the separate retention controller.
func TestEnvironmentPruneHistory(t *testing.T) {
	t.Parallel()

	t.Run("prunes a running editor once per interval", func(t *testing.T) {
		t.Parallel()

		env := &workspacesv1alpha1.WorkspaceEnvironment{
			Name:      "ret-env",
			Namespace: testNamespace,
			UID:       types.UID("ret-env-uid"),
			Spec: workspacesv1alpha1.WorkspaceEnvironmentSpec{
				Image: testRuntimeImage,
				Storage: workspacesv1alpha1.PersistentStorageSpec{
					Size: resource.MustParse("10Gi"),
				},
			},
			Status: workspacesv1alpha1.WorkspaceEnvironmentStatus{
				EditorPodName: "ret-env-editor",
			},
		}
		editorPod, err := environmentEditorPod(env, "ret-env-draft-2")
		require.NoError(t, err)
		require.NoError(t, controllerutil.SetControllerReference(env, editorPod, workspacetest.NewScheme(t)))

		editorPod.UID = types.UID("ret-env-editor-uid")
		editorPod.Status.Phase = corev1.PodRunning

		kubeClient := k8stest.NewFakeClientBuilder(t, env, editorPod).
			WithStatusSubresource(env, editorPod).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, workspaceexecs.TargetIndex, workspaceexecs.ExtractTargetNames).
			WithIndex(&workspacesv1alpha1.Workspace{}, ReferenceIndexField, extractWorkspaceRefs).
			Build()

		now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
		pruner := &fakeHistoryPruner{}
		reconciler := &WorkspaceEnvironmentReconciler{
			Client:    kubeClient,
			APIReader: kubeClient,
			Scheme:    kubeClient.Scheme(),
			History:   pruner,
			Clock:     clocktesting.NewFakeClock(now),
			Config:    workspacetest.NewManagerConfigStore(t),
		}
		req := reconcile.Request{NamespacedName: client.ObjectKeyFromObject(env)}

		res, err := reconciler.Reconcile(t.Context(), req)
		require.NoError(t, err)
		assert.Equal(t, 1, pruner.calls)
		assert.Positive(t, res.RequeueAfter)
		assert.LessOrEqual(t, res.RequeueAfter, workspaceobj.HistoryPruneInterval)

		_, err = reconciler.Reconcile(t.Context(), req)
		require.NoError(t, err)
		assert.Equal(t, 1, pruner.calls, "a second pass inside the interval must not prune again")

		// ROOT CAUSE:
		//
		// The prune clock lived in the reconciler's memory, so a manager
		// restart pruned every running editor once more.
		//
		// The clock is now status.lastHistoryPruneTime, which a new
		// reconciler reads back.
		restarted := &WorkspaceEnvironmentReconciler{
			Client:    kubeClient,
			APIReader: kubeClient,
			Scheme:    kubeClient.Scheme(),
			History:   pruner,
			Clock:     clocktesting.NewFakeClock(now.Add(time.Minute)),
			Config:    workspacetest.NewManagerConfigStore(t),
		}
		res, err = restarted.Reconcile(t.Context(), req)
		require.NoError(t, err)
		assert.Equal(t, 1, pruner.calls, "a restarted manager must not prune inside the interval")
		assert.Positive(t, res.RequeueAfter)
	})

	// ROOT CAUSE:
	//
	// The PruneHistory phase kept its own copy of the shared history
	// pruning. A later fix taught only the shared copy to skip a Pod
	// without the rc-kube container, so the phase still called the
	// Supervisor of an editor that an older manager created, and logged an
	// error on every interval.
	//
	// The phase now calls the shared workspaceobj.PruneSupervisorHistory.
	t.Run("skips an editor Pod without the rc-kube container", func(t *testing.T) {
		t.Parallel()

		env := &workspacesv1alpha1.WorkspaceEnvironment{
			Name:      "old-env",
			Namespace: testNamespace,
			UID:       types.UID("old-env-uid"),
			Spec: workspacesv1alpha1.WorkspaceEnvironmentSpec{
				Image: testRuntimeImage,
				Storage: workspacesv1alpha1.PersistentStorageSpec{
					Size: resource.MustParse("10Gi"),
				},
			},
			Status: workspacesv1alpha1.WorkspaceEnvironmentStatus{
				EditorPodName: "old-env-editor",
			},
		}
		editorPod, err := environmentEditorPod(env, "old-env-draft-2")
		require.NoError(t, err)
		require.NoError(t, controllerutil.SetControllerReference(env, editorPod, workspacetest.NewScheme(t)))

		editorPod.UID = types.UID("old-env-editor-uid")
		editorPod.Status.Phase = corev1.PodRunning
		// An older manager named the runtime container differently.
		for i := range editorPod.Spec.Containers {
			if editorPod.Spec.Containers[i].Name == workspaceobj.RuntimeContainerName {
				editorPod.Spec.Containers[i].Name = "runtime"
			}
		}

		kubeClient := k8stest.NewFakeClientBuilder(t, env, editorPod).
			WithStatusSubresource(env, editorPod).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, workspaceexecs.TargetIndex, workspaceexecs.ExtractTargetNames).
			WithIndex(&workspacesv1alpha1.Workspace{}, ReferenceIndexField, extractWorkspaceRefs).
			Build()

		pruner := &fakeHistoryPruner{}
		reconciler := &WorkspaceEnvironmentReconciler{
			Client:    kubeClient,
			APIReader: kubeClient,
			Scheme:    kubeClient.Scheme(),
			History:   pruner,
			Clock:     clocktesting.NewFakeClock(time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)),
			Config:    workspacetest.NewManagerConfigStore(t),
		}

		_, err = reconciler.Reconcile(t.Context(), reconcile.Request{NamespacedName: client.ObjectKeyFromObject(env)})
		require.NoError(t, err)
		assert.Zero(t, pruner.calls, "an editor without the Supervisor container has nothing to prune")
	})
}
