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

package execctrl

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/models/workspaceexecs"
	"github.com/nekomeowww/rc/internal/testutil/workspacetest"
)

func TestWorkspaceExecWatches(t *testing.T) {
	t.Parallel()

	t.Run("a ready Workspace wakes its pending executions", func(t *testing.T) {
		t.Parallel()

		f := newExecFixture(t, nil)
		claimed := &workspacesv1alpha1.WorkspaceExec{
			Name:      "claimed",
			Namespace: testNamespace,
			Spec:      f.process.Spec,
			Status: workspacesv1alpha1.WorkspaceExecStatus{
				Phase:         workspacesv1alpha1.WorkspaceExecPhaseRunning,
				RuntimePodUID: "runtime-pod-uid",
			},
		}
		require.NoError(t, f.base.Create(f.ctx, claimed))

		requests := f.reconciler.executionsForWorkspace(f.ctx, f.workspace)
		assert.Equal(t, []reconcile.Request{
			{
				NamespacedName: client.ObjectKeyFromObject(f.process),
			},
		}, requests)

		notReady := f.workspace.DeepCopy()
		notReady.Status.Conditions[0].Status = metav1.ConditionFalse
		assert.Empty(t, f.reconciler.executionsForWorkspace(f.ctx, notReady), "a Workspace that is not ready wakes nothing")
	})
}

const (
	testEnvironmentName = "edit"
	testEditorPodName   = "edit-editor"
)

func TestWorkspaceExecTargetWakeups(t *testing.T) {
	t.Parallel()

	readyEnvironment := func() *workspacesv1alpha1.WorkspaceEnvironment {
		return &workspacesv1alpha1.WorkspaceEnvironment{
			Name:       testEnvironmentName,
			Namespace:  testNamespace,
			UID:        "environment-uid",
			Generation: 2,
			Status: workspacesv1alpha1.WorkspaceEnvironmentStatus{
				ObservedGeneration: 2,
				EditorPodName:      testEditorPodName,
				Conditions: []metav1.Condition{
					{
						Type:               workspacesv1alpha1.WorkspaceEnvironmentConditionDraftReady,
						Status:             metav1.ConditionTrue,
						ObservedGeneration: 2,
						Reason:             "DraftReady",
					},
				},
			},
		}
	}
	environmentExec := func(name string, status workspacesv1alpha1.WorkspaceExecStatus) *workspacesv1alpha1.WorkspaceExec {
		return &workspacesv1alpha1.WorkspaceExec{
			Name:      name,
			Namespace: testNamespace,
			Spec: workspacesv1alpha1.WorkspaceExecSpec{
				TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{
					Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspaceEnvironment,
					Name: testEnvironmentName,
				},
				Command: []string{"true"},
			},
			Status: status,
		}
	}
	newReconciler := func(t *testing.T, objects ...client.Object) *WorkspaceExecReconciler {
		t.Helper()

		kube := fake.NewClientBuilder().
			WithScheme(workspacetest.NewScheme(t)).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, workspaceexecs.TargetIndex, workspaceexecs.ExtractTargetNames).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, workspaceexecs.PodIndex, workspaceexecs.ExtractPodNames).
			WithObjects(objects...).
			Build()

		return &WorkspaceExecReconciler{
			Client:    kube,
			APIReader: kube,
		}
	}

	// ROOT CAUSE:
	//
	// A pending execution whose target reported ready, but whose runtime Pod
	// the cache showed as not ready or missing, waited without a requeue for
	// the Pod event. The Pod mapper found executions only through
	// status.runtimePodName, which stays empty until the claim, so the Pod
	// becoming ready woke nothing, and the target's status did not change.
	//
	// The Pod mapper now also wakes the executions that still have to start
	// on the target the Pod's labels name.
	t.Run("a target runtime Pod wakes the executions waiting to start on it", func(t *testing.T) {
		t.Parallel()

		pending := environmentExec("pending", workspacesv1alpha1.WorkspaceExecStatus{Phase: workspacesv1alpha1.WorkspaceExecPhasePending})
		finished := environmentExec("finished", workspacesv1alpha1.WorkspaceExecStatus{Phase: workspacesv1alpha1.WorkspaceExecPhaseSucceeded})
		reconciler := newReconciler(t, readyEnvironment(), pending, finished)
		editor := &corev1.Pod{
			Name:      testEditorPodName,
			Namespace: testNamespace,
			Labels:    map[string]string{workspacesv1alpha1.EnvironmentLabel: testEnvironmentName},
		}

		assert.Equal(t, []reconcile.Request{
			{
				NamespacedName: client.ObjectKeyFromObject(pending),
			},
		}, reconciler.executionsForRuntimePod(t.Context(), editor))
	})

	// ROOT CAUSE:
	//
	// The Environment mapper woke only executions without runtimePodUID. An
	// execution that had persisted its Starting claim and then waited for
	// current-generation readiness was skipped when the Environment became
	// ready again with the same editor Pod, which made no Pod event.
	//
	// The Environment mapper now wakes every execution that still has to
	// start, as the Workspace mapper does.
	t.Run("a ready Environment wakes a claimed execution that has not started", func(t *testing.T) {
		t.Parallel()

		starting := environmentExec("starting", workspacesv1alpha1.WorkspaceExecStatus{
			Phase:          workspacesv1alpha1.WorkspaceExecPhaseStarting,
			RuntimePodName: testEditorPodName,
			RuntimePodUID:  "editor-uid",
		})
		environment := readyEnvironment()
		reconciler := newReconciler(t, environment, starting)

		assert.Equal(t, []reconcile.Request{
			{
				NamespacedName: client.ObjectKeyFromObject(starting),
			},
		}, reconciler.executionsForEnvironment(t.Context(), environment))
	})

	// ROOT CAUSE:
	//
	// A deleting, finished execution waits for its target to record its
	// completion time; a target that is deleting releases it at once
	// (finalizer.go). Both target mappers woke such an execution only once
	// the completion time was recorded, so a target that began deletion
	// first never woke it, and its finalizer stayed.
	//
	// The target mappers now also wake the executions that wait on a
	// deleting target.
	t.Run("a deleting target wakes the deleting executions that wait for it", func(t *testing.T) {
		t.Parallel()

		deletedAt := metav1.NewTime(time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC))
		waiting := func() *workspacesv1alpha1.WorkspaceExec {
			process := environmentExec("waiting", workspacesv1alpha1.WorkspaceExecStatus{
				Phase:       workspacesv1alpha1.WorkspaceExecPhaseSucceeded,
				CompletedAt: &deletedAt,
			})
			process.DeletionTimestamp = &deletedAt
			process.Finalizers = []string{Finalizer}

			return process
		}

		environment := readyEnvironment()
		environment.DeletionTimestamp = &deletedAt
		environment.Finalizers = []string{"example.com/keep"}
		process := waiting()
		reconciler := newReconciler(t, process)
		assert.Equal(t, []reconcile.Request{
			{
				NamespacedName: client.ObjectKeyFromObject(process),
			},
		}, reconciler.executionsForEnvironment(t.Context(), environment), "WorkspaceEnvironment")

		workspace := &workspacesv1alpha1.Workspace{
			Name:              testEnvironmentName,
			Namespace:         testNamespace,
			DeletionTimestamp: &deletedAt,
			Finalizers:        []string{"example.com/keep"},
		}
		process = waiting()
		process.Spec.TargetRef.Kind = workspacesv1alpha1.WorkspaceExecTargetWorkspace
		reconciler = newReconciler(t, process)
		assert.Equal(t, []reconcile.Request{
			{
				NamespacedName: client.ObjectKeyFromObject(process),
			},
		}, reconciler.executionsForWorkspace(t.Context(), workspace), "Workspace")
	})
}
