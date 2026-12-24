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
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	clocktesting "k8s.io/utils/clock/testing"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/models/workspaceexecs"
	"github.com/nekomeowww/rc/internal/testutil/k8stest"
	"github.com/nekomeowww/rc/internal/testutil/workspacetest"
)

func TestEnvironmentExecutionClock(t *testing.T) {
	t.Parallel()

	// ROOT CAUSE:
	//
	// The WorkspaceExec finalizer wrote status.lastExecutionCompletedAt on
	// the WorkspaceEnvironment, a second writer of its status.
	//
	// This controller now records the idle clock from the executions it
	// observes, including deleting ones; the finalizer waits for that record.
	t.Run("records the completion of a deleting execution as the idle clock", func(t *testing.T) {
		t.Parallel()

		completed := metav1.NewTime(time.Date(2026, 6, 1, 11, 0, 0, 0, time.UTC))
		env := &workspacesv1alpha1.WorkspaceEnvironment{
			Name:      "clock-env",
			Namespace: testNamespace,
			UID:       types.UID("clock-env-uid"),
			Spec: workspacesv1alpha1.WorkspaceEnvironmentSpec{
				Image: testRuntimeImage,
				Storage: workspacesv1alpha1.PersistentStorageSpec{
					Size: resource.MustParse("10Gi"),
				},
			},
		}
		process := &workspacesv1alpha1.WorkspaceExec{
			Name:       "clock-exec",
			Namespace:  testNamespace,
			Finalizers: []string{"workspaces.rc.ayaka.io/workspace-exec"},
			Spec: workspacesv1alpha1.WorkspaceExecSpec{
				TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{
					Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspaceEnvironment,
					Name: env.Name,
				},
				Command: []string{"true"},
			},
			Status: workspacesv1alpha1.WorkspaceExecStatus{
				Phase:       workspacesv1alpha1.WorkspaceExecPhaseSucceeded,
				CompletedAt: &completed,
			},
		}

		kubeClient := k8stest.NewFakeClientBuilder(t, env, process).
			WithStatusSubresource(env, process).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, workspaceexecs.TargetIndex, workspaceexecs.ExtractTargetNames).
			WithIndex(&workspacesv1alpha1.Workspace{}, ReferenceIndexField, extractWorkspaceRefs).
			Build()
		require.NoError(t, kubeClient.Delete(t.Context(), process))

		reconciler := &WorkspaceEnvironmentReconciler{
			Client:    kubeClient,
			APIReader: kubeClient,
			Scheme:    kubeClient.Scheme(),
			Clock:     clocktesting.NewFakeClock(completed.Add(time.Hour)),
			Config:    workspacetest.NewManagerConfigStore(t),
		}

		_, err := reconciler.Reconcile(t.Context(), reconcile.Request{NamespacedName: client.ObjectKeyFromObject(env)})
		require.NoError(t, err)

		persisted := new(workspacesv1alpha1.WorkspaceEnvironment)
		require.NoError(t, kubeClient.Get(t.Context(), client.ObjectKeyFromObject(env), persisted))
		require.NotNil(t, persisted.Status.LastExecutionCompletedAt)
		assert.True(t, persisted.Status.LastExecutionCompletedAt.Equal(&completed))
	})
}
