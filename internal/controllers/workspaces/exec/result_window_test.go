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
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	clocktesting "k8s.io/utils/clock/testing"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	processruntime "github.com/nekomeowww/rc/internal/execution"
	"github.com/nekomeowww/rc/internal/models/workspaceexecs"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	"github.com/nekomeowww/rc/internal/objects/workspaces/executionretention"
	"github.com/nekomeowww/rc/internal/testutil/workspacetest"
)

func TestWorkspaceExecRetention(t *testing.T) {
	t.Parallel()

	t.Run("expires a terminal execution after the result window", func(t *testing.T) {
		t.Parallel()

		ctx := t.Context()
		scheme := workspacetest.NewScheme(t)

		completed := time.Date(2026, 10, 20, 0, 0, 0, 0, time.UTC)
		workspace := &workspacesv1alpha1.Workspace{
			Name:      "result-window",
			Namespace: testNamespace,
			UID:       "result-window-uid",
		}
		process := &workspacesv1alpha1.WorkspaceExec{
			Name:       "result-window-exec",
			Namespace:  testNamespace,
			UID:        "result-window-exec-uid",
			Finalizers: []string{Finalizer},
			Spec: workspacesv1alpha1.WorkspaceExecSpec{
				TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{
					Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspace,
					Name: workspace.Name,
				},
				Command: []string{"true"},
			},
			Status: workspacesv1alpha1.WorkspaceExecStatus{
				Phase:       workspacesv1alpha1.WorkspaceExecPhaseSucceeded,
				CompletedAt: &metav1.Time{Time: completed},
			},
		}
		require.NoError(t, controllerutil.SetControllerReference(workspace, process, scheme))

		kubeClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(workspace, process).
			WithObjects(workspace, process).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, workspaceexecs.TargetIndex, workspaceexecs.ExtractTargetNames).
			Build()
		fakeClock := clocktesting.NewFakeClock(completed.Add(4 * time.Minute))
		reconciler := &WorkspaceExecReconciler{
			Client:    kubeClient,
			APIReader: kubeClient,
			Scheme:    scheme,
			Clock:     fakeClock,
		}
		key := client.ObjectKeyFromObject(process)

		result, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		require.NoError(t, err)
		require.Equal(t, 6*time.Minute, result.RequeueAfter, "wait for the rest of the result window")
		require.NoError(t, kubeClient.Get(ctx, key, process), "keep the record while its caller may read the result")

		fakeClock.SetTime(completed.Add(resultWindow))

		for range 2 {
			_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			require.NoError(t, err)
		}

		require.NoError(t, kubeClient.Get(ctx, key, process), "the finalizer waits for the Workspace idle clock")
		require.False(t, process.DeletionTimestamp.IsZero(), "delete the record once the window ends")
		storeIdleClock(t, kubeClient, workspace, process.Status.CompletedAt)

		_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		require.NoError(t, err)
		require.True(t, apierrors.IsNotFound(kubeClient.Get(ctx, key, new(workspacesv1alpha1.WorkspaceExec))))
	})

	t.Run("prunes a running supervisor hourly", func(t *testing.T) {
		t.Parallel()

		supervisorPodSpec := corev1.PodSpec{Containers: []corev1.Container{{Name: workspaceobj.RuntimeContainerName}}}

		scheme := workspacetest.NewScheme(t)

		running := &corev1.Pod{
			Name:      "runtime",
			Namespace: testNamespace,
			UID:       "history-runtime-uid",
			Spec:      supervisorPodSpec,
			Status: corev1.PodStatus{
				Phase: corev1.PodRunning,
			},
		}
		pending := &corev1.Pod{
			Name:      "pending",
			Namespace: testNamespace,
			Status: corev1.PodStatus{
				Phase: corev1.PodPending,
			},
		}
		kubeClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithObjects(running, pending).
			Build()
		fakeClock := clocktesting.NewFakeClock(time.Date(2026, 10, 20, 0, 0, 0, 0, time.UTC))
		pruner := &recordingHistoryPruner{}
		retention := workspaceobj.NewHistoryRetention(kubeClient, pruner, fakeClock)
		workspace := &workspacesv1alpha1.Workspace{
			Name:      "ws",
			Namespace: testNamespace,
			UID:       "ws-uid",
		}

		require.Equal(t, workspaceobj.HistoryPruneInterval, retention.Sync(t.Context(), workspace, running.Name, nil))
		require.Equal(t, 1, pruner.calls)
		require.Equal(t, executionretention.Policy(nil), pruner.policies[0], "retention is on by default")

		fakeClock.Step(20 * time.Minute)
		require.Equal(t, 40*time.Minute, retention.Sync(t.Context(), workspace, running.Name, nil))
		require.Equal(t, 1, pruner.calls, "prune at most once per interval")

		fakeClock.Step(time.Hour)

		maxEntries := int32(10)
		retention.Sync(t.Context(), workspace, running.Name, &workspacesv1alpha1.ExecutionRetentionPolicy{
			MaxEntries: maxEntries,
		})
		require.Equal(t, 2, pruner.calls)
		require.Equal(t, 10, pruner.policies[1].MaxEntries, "send the current spec")

		replacement := &corev1.Pod{
			Name:      "replacement",
			Namespace: testNamespace,
			UID:       "replacement-uid",
			Spec:      supervisorPodSpec,
			Status: corev1.PodStatus{
				Phase: corev1.PodRunning,
			},
		}
		require.NoError(t, kubeClient.Create(t.Context(), replacement))
		retention.Sync(t.Context(), workspace, replacement.Name, nil)
		require.Equal(t, 3, pruner.calls, "prune a replaced runtime at once")

		stopped := &workspacesv1alpha1.Workspace{
			Name:      "stopped",
			Namespace: testNamespace,
			UID:       "stopped-uid",
		}
		require.Zero(t, retention.Sync(t.Context(), stopped, "", nil), "a stopped machine has nothing to prune")
		require.Zero(t, retention.Sync(t.Context(), stopped, pending.Name, nil))
		require.Equal(t, 3, pruner.calls)
	})

	// ROOT CAUSE:
	//
	// The WorkspaceExec finalizer wrote status.lastExecutionCompletedAt on the
	// Workspace with an optimistic lock. The Workspace controller writes that
	// status too, so the patch lost the lock again and again and logged
	// "update target idle clock: ... the object has been modified".
	//
	// The Workspace controller now records the idle clock from the
	// executions it observes, including deleting ones. The finalizer only
	// waits until the target records this execution's completion, and its
	// status event wakes the finalizer again. Execution history is still
	// not the idle clock: removing the last WorkspaceExec keeps it.
	t.Run("waits for the Workspace to record its idle clock before releasing a deleted execution", func(t *testing.T) {
		t.Parallel()

		ctx := t.Context()
		scheme := workspacetest.NewScheme(t)

		completed := metav1.NewTime(time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC))
		workspace := &workspacesv1alpha1.Workspace{
			Name:      "idle-clock",
			Namespace: testNamespace,
			UID:       "idle-clock-uid",
		}
		process := &workspacesv1alpha1.WorkspaceExec{
			Name:       "last-result",
			Namespace:  testNamespace,
			Finalizers: []string{Finalizer},
			Spec: workspacesv1alpha1.WorkspaceExecSpec{
				TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{
					Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspace,
					Name: workspace.Name,
				},
			},
			Status: workspacesv1alpha1.WorkspaceExecStatus{
				Phase:       workspacesv1alpha1.WorkspaceExecPhaseSucceeded,
				CompletedAt: &completed,
			},
		}
		require.NoError(t, controllerutil.SetControllerReference(workspace, process, scheme))

		workspaceWrites := 0
		countWorkspaceWrite := func(object client.Object) {
			if _, ok := object.(*workspacesv1alpha1.Workspace); ok {
				workspaceWrites++
			}
		}
		kubeClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithObjects(workspace, process).
			WithStatusSubresource(workspace, process).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, workspaceexecs.TargetIndex, workspaceexecs.ExtractTargetNames).
			WithInterceptorFuncs(interceptor.Funcs{
				Update: func(ctx context.Context, c client.WithWatch, object client.Object, opts ...client.UpdateOption) error {
					countWorkspaceWrite(object)
					return c.Update(ctx, object, opts...)
				},
				Patch: func(ctx context.Context, c client.WithWatch, object client.Object, patch client.Patch, opts ...client.PatchOption) error {
					countWorkspaceWrite(object)
					return c.Patch(ctx, object, patch, opts...)
				},
				SubResourceUpdate: func(ctx context.Context, c client.Client, sub string, object client.Object, opts ...client.SubResourceUpdateOption) error {
					countWorkspaceWrite(object)
					return c.SubResource(sub).Update(ctx, object, opts...)
				},
				SubResourcePatch: func(ctx context.Context, c client.Client, sub string, object client.Object, patch client.Patch, opts ...client.SubResourcePatchOption) error {
					countWorkspaceWrite(object)
					return c.SubResource(sub).Patch(ctx, object, patch, opts...)
				},
			}).
			Build()
		require.NoError(t, kubeClient.Delete(ctx, process))

		reconciler := &WorkspaceExecReconciler{
			Client:    kubeClient,
			APIReader: kubeClient,
			Scheme:    scheme,
		}
		request := reconcile.Request{NamespacedName: client.ObjectKeyFromObject(process)}

		_, err := reconciler.Reconcile(ctx, request)
		require.NoError(t, err)
		require.NoError(t, kubeClient.Get(ctx, request.NamespacedName, new(workspacesv1alpha1.WorkspaceExec)), "the finalizer waits for the idle clock")
		assert.Empty(t, reconciler.executionsForWorkspace(ctx, storeIdleClock(t, kubeClient, workspace, nil)), "a Workspace without the clock wakes nothing")

		// The Workspace controller records the completion it observes.
		recorded := storeIdleClock(t, kubeClient, workspace, &completed)
		assert.Equal(t, []reconcile.Request{request}, reconciler.executionsForWorkspace(ctx, recorded), "the recorded clock wakes the deleting execution")

		_, err = reconciler.Reconcile(ctx, request)
		require.NoError(t, err)
		assert.True(t, apierrors.IsNotFound(kubeClient.Get(ctx, request.NamespacedName, new(workspacesv1alpha1.WorkspaceExec))))
		assert.Equal(t, 1, workspaceWrites, "only the write that stands in for the Workspace controller")

		summary, err := workspaceexecs.SummarizeForWorkspace(ctx, kubeClient, recorded)
		require.NoError(t, err)
		require.Zero(t, summary.Active)
		require.True(t, summary.Any, "history GC must not turn a previously active target into a never-used target")
		require.NotNil(t, summary.LastCompletion, "idle clock survives execution deletion")
		require.True(t, summary.LastCompletion.Equal(&completed))
	})

	t.Run("reads WorkspaceEnvironment editor Pod read-only and starts once DraftReady is True", func(t *testing.T) {
		t.Parallel()

		ctx := t.Context()
		scheme := workspacetest.NewScheme(t)

		environment := &workspacesv1alpha1.WorkspaceEnvironment{
			Name:       "edit-handoff",
			Namespace:  testNamespace,
			UID:        "env-handoff-uid",
			Generation: 1,
			Spec: workspacesv1alpha1.WorkspaceEnvironmentSpec{
				Image: testRuntimeImage,
				Storage: workspacesv1alpha1.PersistentStorageSpec{
					StorageClassName: testStorageClass,
					Size:             resource.MustParse("10Gi"),
				},
			},
			Status: workspacesv1alpha1.WorkspaceEnvironmentStatus{
				ObservedGeneration:     1,
				CurrentRevision:        1,
				CurrentImage:           testRuntimeImage,
				CurrentVolumeClaimName: "environment-edit-handoff-current-1",
				Conditions: []metav1.Condition{
					{
						Type:               workspacesv1alpha1.WorkspaceEnvironmentConditionReady,
						Status:             metav1.ConditionTrue,
						ObservedGeneration: 1,
						Reason:             "EnvironmentReady",
					},
				},
			},
		}
		process := &workspacesv1alpha1.WorkspaceExec{
			Name:      "env-edit-cmd",
			Namespace: testNamespace,
			UID:       "exec-handoff-uid",
			Spec: workspacesv1alpha1.WorkspaceExecSpec{
				TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{
					Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspaceEnvironment,
					Name: environment.Name,
				},
				Command: []string{
					"echo",
					"hi",
				},
				DesiredState: workspacesv1alpha1.WorkspaceExecDesiredStateRunning,
			},
		}

		baseClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, workspaceexecs.TargetIndex, workspaceexecs.ExtractTargetNames).
			WithStatusSubresource(environment, process, &corev1.Pod{}).
			WithObjects(environment, process).
			Build()

		// Guard that WorkspaceExecReconciler never mutates PVCs, Pods, RBAC, or WorkspaceEnvironment.Status.
		execClient := interceptor.NewClient(baseClient, interceptor.Funcs{
			Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
				t.Errorf("WorkspaceExecReconciler unexpectedly created %T/%s", obj, obj.GetName())
				return c.Create(ctx, obj, opts...)
			},
			SubResourceUpdate: func(ctx context.Context, c client.Client, sub string, obj client.Object, opts ...client.SubResourceUpdateOption) error {
				if _, isEnv := obj.(*workspacesv1alpha1.WorkspaceEnvironment); isEnv {
					t.Errorf("WorkspaceExecReconciler unexpectedly updated WorkspaceEnvironment/%s status", obj.GetName())
				}

				return c.SubResource(sub).Update(ctx, obj, opts...)
			},
			SubResourcePatch: func(ctx context.Context, c client.Client, sub string, obj client.Object, patch client.Patch, opts ...client.SubResourcePatchOption) error {
				if _, isEnv := obj.(*workspacesv1alpha1.WorkspaceEnvironment); isEnv {
					t.Errorf("WorkspaceExecReconciler unexpectedly patched WorkspaceEnvironment/%s status", obj.GetName())
				}

				return c.SubResource(sub).Patch(ctx, obj, patch, opts...)
			},
		})

		runningState := processruntime.State{
			ID:    process.Name,
			UID:   string(process.UID),
			Phase: testRuntimeRunningPhase,
			PID:   99,
		}
		runtimeClient := &recordingProcessRuntime{
			startState:   runningState,
			inspectState: runningState,
		}
		execReconciler := &WorkspaceExecReconciler{
			Client:    execClient,
			APIReader: baseClient,
			Scheme:    scheme,
			Runtime:   runtimeClient,
			Config:    workspacetest.NewManagerConfigStore(t),
		}
		execKey := client.ObjectKeyFromObject(process)

		// Install finalizer and reconcile before DraftReady: must remain Pending/TargetNotReady without creating resources.
		_, err := execReconciler.Reconcile(ctx, reconcile.Request{NamespacedName: execKey})
		require.NoError(t, err)
		res, err := execReconciler.Reconcile(ctx, reconcile.Request{NamespacedName: execKey})
		require.NoError(t, err)
		assert.Zero(t, res.RequeueAfter, "the WorkspaceEnvironment watch wakes the execution")

		require.NoError(t, baseClient.Get(ctx, execKey, process))
		assert.Equal(t, workspacesv1alpha1.WorkspaceExecPhasePending, process.Status.Phase)
		readyCond := meta.FindStatusCondition(process.Status.Conditions, workspacesv1alpha1.WorkspaceExecConditionReady)
		require.NotNil(t, readyCond)
		assert.Equal(t, ReasonTargetNotReady, readyCond.Reason)
		assert.Empty(t, runtimeClient.startedRequest.ID)

		// Simulate the WorkspaceEnvironment controller provisioning a non-ready editor Pod.
		editor := &corev1.Pod{
			Name:      "environment-edit-handoff-editor",
			Namespace: testNamespace,
			UID:       "editor-pod-uid",
			Status: corev1.PodStatus{
				Phase: corev1.PodPending,
			},
		}
		require.NoError(t, controllerutil.SetControllerReference(environment, editor, scheme))
		require.NoError(t, baseClient.Create(ctx, editor))

		environment.Status.EditorPodName = editor.Name
		require.NoError(t, baseClient.Status().Update(ctx, environment))

		// Before DraftReady is True, executionsForEnvironment does not enqueue.
		assert.Empty(t, execReconciler.executionsForEnvironment(ctx, environment))

		// Mark editor Pod Ready and publish DraftReady=True on the Environment.
		editor.Status.Phase = corev1.PodRunning
		editor.Status.Conditions = []corev1.PodCondition{
			{
				Type:   corev1.PodReady,
				Status: corev1.ConditionTrue,
			},
		}
		require.NoError(t, baseClient.Status().Update(ctx, editor))

		meta.SetStatusCondition(&environment.Status.Conditions, metav1.Condition{
			Type:               workspacesv1alpha1.WorkspaceEnvironmentConditionDraftReady,
			Status:             metav1.ConditionTrue,
			ObservedGeneration: environment.Generation,
			Reason:             "DraftReady",
		})
		require.NoError(t, baseClient.Status().Update(ctx, environment))

		// Once DraftReady is True, executionsForEnvironment wakes the pending exec.
		enqueued := execReconciler.executionsForEnvironment(ctx, environment)
		require.Equal(t, []reconcile.Request{{NamespacedName: execKey}}, enqueued)

		// Now WorkspaceExecReconciler starts the process on the ready editor Pod.
		_, err = execReconciler.Reconcile(ctx, reconcile.Request{NamespacedName: execKey})
		require.NoError(t, err)
		assert.Equal(t, process.Name, runtimeClient.startedRequest.ID)
		assert.Equal(t, editor.Name, runtimeClient.startedTarget.Pod)

		require.NoError(t, baseClient.Get(ctx, execKey, process))
		assert.Equal(t, workspacesv1alpha1.WorkspaceExecPhaseRunning, process.Status.Phase)
		assert.Equal(t, editor.Name, process.Status.RuntimePodName)
		assert.Equal(t, string(editor.UID), process.Status.RuntimePodUID)
	})
}

type recordingHistoryPruner struct {
	calls    int
	policies []processruntime.HistoryPolicy
}

func (pruner *recordingHistoryPruner) PruneHistory(_ context.Context, _ processruntime.Target, policy processruntime.HistoryPolicy) error {
	pruner.calls++
	pruner.policies = append(pruner.policies, policy)

	return nil
}
