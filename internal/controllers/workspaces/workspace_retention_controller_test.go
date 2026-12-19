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

package workspaces

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clocktesting "k8s.io/utils/clock/testing"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	processruntime "github.com/nekomeowww/rc/internal/execution"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
)

func TestTemporaryWorkspaceDeletionDoesNotDependOnRuntimeTopology(t *testing.T) {
	t.Parallel()
	assertions := assert.New(t)
	requirements := require.New(t)
	ctx := context.Background()
	scheme := runtime.NewScheme()
	requirements.NoError(workspacesv1alpha1.AddToScheme(scheme), "register Workspace API types")
	requirements.NoError(corev1.AddToScheme(scheme))

	completedAt := metav1.NewTime(time.Now().Add(-workspaceobj.TemporaryWorkspaceCleanupDelay - time.Second))
	workspace := &workspacesv1alpha1.Workspace{
		Name: "temporary", Namespace: testNamespace, Finalizers: []string{workspaceFinalizer},
		Spec: workspacesv1alpha1.WorkspaceSpec{
			RetentionPolicy: workspacesv1alpha1.WorkspaceRetentionPolicyDeleteAfterProcessesExit,
			Environments: []workspacesv1alpha1.WorkspaceEnvironmentReference{{
				Name: "missing-environment",
			}},
		},
	}
	process := &workspacesv1alpha1.WorkspaceExec{
		Name: "finished", Namespace: workspace.Namespace,
		Spec: workspacesv1alpha1.WorkspaceExecSpec{
			TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspace, Name: workspace.Name},
			Command:   []string{testTrueValue},
		},
		Status: workspacesv1alpha1.WorkspaceExecStatus{Phase: workspacesv1alpha1.WorkspaceExecPhaseSucceeded, CompletedAt: &completedAt},
	}
	kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithStatusSubresource(workspace, process).WithObjects(workspace, process).Build()
	reconciler := &WorkspaceRetentionReconciler{Client: kubeClient, APIReader: kubeClient}

	_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(workspace)})
	requirements.NoError(err, "reconcile temporary Workspace with missing runtime dependency")

	persisted := new(workspacesv1alpha1.Workspace)
	requirements.NoError(kubeClient.Get(ctx, client.ObjectKeyFromObject(workspace), persisted), "get deleting temporary Workspace")
	assertions.False(persisted.DeletionTimestamp.IsZero(), "request deletion without resolving runtime topology")
}

func TestTemporaryWorkspaceWaitsDuringTerminalGracePeriod(t *testing.T) {
	t.Parallel()
	assertions := assert.New(t)
	requirements := require.New(t)
	ctx := context.Background()
	scheme := runtime.NewScheme()
	requirements.NoError(workspacesv1alpha1.AddToScheme(scheme), "register Workspace API types")
	requirements.NoError(corev1.AddToScheme(scheme))

	completedAt := metav1.Now()
	workspace := &workspacesv1alpha1.Workspace{
		Name: "observing", Namespace: testNamespace, Finalizers: []string{workspaceFinalizer},
		Spec: workspacesv1alpha1.WorkspaceSpec{
			RetentionPolicy: workspacesv1alpha1.WorkspaceRetentionPolicyDeleteAfterProcessesExit,
		},
	}
	process := &workspacesv1alpha1.WorkspaceExec{
		Name: "finished", Namespace: workspace.Namespace,
		Spec: workspacesv1alpha1.WorkspaceExecSpec{
			TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspace, Name: workspace.Name},
			Command:   []string{testTrueValue},
		},
		Status: workspacesv1alpha1.WorkspaceExecStatus{Phase: workspacesv1alpha1.WorkspaceExecPhaseSucceeded, CompletedAt: &completedAt},
	}
	kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithStatusSubresource(workspace, process).WithObjects(workspace, process).Build()
	reconciler := &WorkspaceRetentionReconciler{Client: kubeClient, APIReader: kubeClient}

	result, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(workspace)})
	requirements.NoError(err, "reconcile recently completed temporary Workspace")

	persisted := new(workspacesv1alpha1.Workspace)
	requirements.NoError(kubeClient.Get(ctx, client.ObjectKeyFromObject(workspace), persisted), "get retained temporary Workspace")
	assertions.True(persisted.DeletionTimestamp.IsZero(), "retain Workspace while clients observe the terminal result")
	assertions.Positive(result.RequeueAfter, "schedule cleanup after the terminal grace period")
}

func TestAbandonedTemporaryWorkspaceDeletesWithoutWorkspaceExec(t *testing.T) {
	t.Parallel()
	assertions := assert.New(t)
	requirements := require.New(t)
	ctx := context.Background()
	scheme := runtime.NewScheme()
	requirements.NoError(workspacesv1alpha1.AddToScheme(scheme), "register Workspace API types")
	requirements.NoError(corev1.AddToScheme(scheme))

	workspace := &workspacesv1alpha1.Workspace{
		Name: "abandoned", Namespace: testNamespace, Finalizers: []string{workspaceFinalizer},
		CreationTimestamp: metav1.NewTime(time.Now().Add(-time.Hour)),
		Spec: workspacesv1alpha1.WorkspaceSpec{
			RetentionPolicy: workspacesv1alpha1.WorkspaceRetentionPolicyDeleteAfterProcessesExit,
		},
	}
	kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(workspace).WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithObjects(workspace).Build()
	reconciler := &WorkspaceRetentionReconciler{Client: kubeClient, APIReader: kubeClient}

	_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(workspace)})
	requirements.NoError(err, "reconcile abandoned temporary Workspace")

	persisted := new(workspacesv1alpha1.Workspace)
	requirements.NoError(kubeClient.Get(ctx, client.ObjectKeyFromObject(workspace), persisted), "get deleting abandoned Workspace")
	assertions.False(persisted.DeletionTimestamp.IsZero(), "request deletion without an WorkspaceExec")
}

func TestNewTemporaryWorkspaceWaitsForWorkspaceExecCreation(t *testing.T) {
	t.Parallel()
	assertions := assert.New(t)
	requirements := require.New(t)
	ctx := context.Background()
	scheme := runtime.NewScheme()
	requirements.NoError(workspacesv1alpha1.AddToScheme(scheme), "register Workspace API types")
	requirements.NoError(corev1.AddToScheme(scheme))

	workspace := &workspacesv1alpha1.Workspace{
		Name: "starting", Namespace: testNamespace,
		CreationTimestamp: metav1.NewTime(time.Now().Add(-time.Minute)),
		Spec: workspacesv1alpha1.WorkspaceSpec{
			RetentionPolicy: workspacesv1alpha1.WorkspaceRetentionPolicyDeleteAfterProcessesExit,
		},
	}
	kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(workspace).WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithObjects(workspace).Build()
	reconciler := &WorkspaceRetentionReconciler{Client: kubeClient, APIReader: kubeClient}

	result, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(workspace)})
	requirements.NoError(err, "reconcile new temporary Workspace")

	persisted := new(workspacesv1alpha1.Workspace)
	requirements.NoError(kubeClient.Get(ctx, client.ObjectKeyFromObject(workspace), persisted), "get retained starting Workspace")
	assertions.True(persisted.DeletionTimestamp.IsZero(), "retain Workspace while its WorkspaceExec is being created")
	assertions.Positive(result.RequeueAfter, "schedule abandoned Workspace collection")
}

// ROOT CAUSE: Suspension stopped compute but had no storage-retention stage.
func TestSuspendedWorkspaceExpires(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	scheme := runtime.NewScheme()
	require.NoError(t, workspacesv1alpha1.AddToScheme(scheme))

	workspace := &workspacesv1alpha1.Workspace{}
	// Decode the proposed policy through the API boundary: before the change the
	// field is silently discarded and the retained Workspace is never collected.
	require.NoError(t, json.Unmarshal([]byte(`{"spec":{"desiredState":"Suspended","deleteAfterSuspended":"1h"}}`), workspace))
	workspace.ObjectMeta = metav1.ObjectMeta{Name: "suspended", Namespace: testNamespace, Finalizers: []string{workspaceFinalizer}}
	workspace.Status.SuspendedAt = &metav1.Time{Time: time.Now().Add(-2 * time.Hour)}
	workspace.Status.Conditions = []metav1.Condition{{Type: workspacesv1alpha1.WorkspaceConditionReady, Status: metav1.ConditionFalse, Reason: workspaceobj.ReasonSuspended, LastTransitionTime: metav1.NewTime(time.Now().Add(-2 * time.Hour))}}
	kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(workspace).WithObjects(workspace).WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).Build()
	_, err := (&WorkspaceRetentionReconciler{Client: kubeClient, APIReader: kubeClient}).Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(workspace)})
	require.NoError(t, err)

	persisted := new(workspacesv1alpha1.Workspace)
	require.NoError(t, kubeClient.Get(ctx, client.ObjectKeyFromObject(workspace), persisted))
	assert.False(t, persisted.DeletionTimestamp.IsZero(), "collect storage after the configured suspended interval")
}

type stubActivityReader struct {
	calls    int
	activity processruntime.Activity
	err      error
	// deadline records whether the query had a deadline, so a runtime that
	// never answers cannot hold the retention worker.
	deadline bool
}

func (reader *stubActivityReader) LastActivity(ctx context.Context, _ processruntime.Target) (processruntime.Activity, error) {
	reader.calls++
	_, reader.deadline = ctx.Deadline()

	return reader.activity, reader.err
}

// runningWorkspace is Ready since readySince, with a running runtime Pod.
func runningWorkspace(name string, readySince time.Time) (*workspacesv1alpha1.Workspace, *corev1.Pod) {
	workspace := &workspacesv1alpha1.Workspace{
		Name:              name,
		Namespace:         testNamespace,
		Finalizers:        []string{workspaceFinalizer},
		CreationTimestamp: metav1.NewTime(readySince.Add(-time.Minute)),
		Spec: workspacesv1alpha1.WorkspaceSpec{
			DesiredState: workspacesv1alpha1.WorkspaceDesiredStateRunning,
		},
		Status: workspacesv1alpha1.WorkspaceStatus{
			RuntimePodName: name,
			Conditions: []metav1.Condition{
				{
					Type:               workspacesv1alpha1.WorkspaceConditionReady,
					Status:             metav1.ConditionTrue,
					Reason:             "Ready",
					LastTransitionTime: metav1.NewTime(readySince),
				},
			},
		},
	}
	pod := &corev1.Pod{
		Name:      name,
		Namespace: testNamespace,
		Status:    corev1.PodStatus{Phase: corev1.PodRunning},
	}

	return workspace, pod
}

func newRetentionTestClient(t *testing.T, objects ...client.Object) client.Client {
	t.Helper()

	scheme := runtime.NewScheme()
	require.NoError(t, workspacesv1alpha1.AddToScheme(scheme), "register Workspace API types")
	require.NoError(t, corev1.AddToScheme(scheme), "register core API types")

	statusObjects := make([]client.Object, 0, len(objects))

	for _, object := range objects {
		if _, ok := object.(*corev1.Pod); !ok {
			statusObjects = append(statusObjects, object)
		}
	}

	return fake.NewClientBuilder().
		WithScheme(scheme).
		WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
		WithStatusSubresource(statusObjects...).
		WithObjects(objects...).
		Build()
}

func TestMaxRunSuspension(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	readySince := time.Now().Add(-3 * time.Hour)
	workspace, pod := runningWorkspace("runaway", readySince)
	workspace.Spec.MaxRunDuration = &metav1.Duration{Duration: 2 * time.Hour}
	process := &workspacesv1alpha1.WorkspaceExec{
		Name:      "busy",
		Namespace: testNamespace,
		Spec: workspacesv1alpha1.WorkspaceExecSpec{
			TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspace, Name: workspace.Name},
			Command:   []string{testTrueValue},
		},
		Status: workspacesv1alpha1.WorkspaceExecStatus{Phase: workspacesv1alpha1.WorkspaceExecPhaseRunning},
	}
	kubeClient := newRetentionTestClient(t, workspace, pod, process)
	reconciler := &WorkspaceRetentionReconciler{Client: kubeClient, APIReader: kubeClient}

	_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(workspace)})
	require.NoError(t, err)

	persisted := new(workspacesv1alpha1.Workspace)
	require.NoError(t, kubeClient.Get(ctx, client.ObjectKeyFromObject(workspace), persisted))
	assert.Equal(t, workspacesv1alpha1.WorkspaceDesiredStateSuspended, persisted.Spec.DesiredState, "suspend despite the running execution")
	require.NotNil(t, persisted.Status.Lifecycle)
	assert.Equal(t, workspacesv1alpha1.WorkspaceAutomaticSuspendMaxRunDuration, persisted.Status.Lifecycle.LastAutomaticSuspendReason)
	require.NotNil(t, persisted.Status.RunningSince, "the run clock starts at Ready")
	assert.WithinDuration(t, readySince, persisted.Status.RunningSince.Time, time.Second, "API times keep whole seconds")

	stopped := new(workspacesv1alpha1.WorkspaceExec)
	require.NoError(t, kubeClient.Get(ctx, client.ObjectKeyFromObject(process), stopped))
	assert.Equal(t, workspacesv1alpha1.WorkspaceExecDesiredStateStopped, stopped.Spec.DesiredState, "stop the execution so compute can stop")
}

func TestIdleSuspension(t *testing.T) {
	t.Parallel()

	t.Run("postpones suspension for recent runtime activity", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		workspace, pod := runningWorkspace("agent", time.Now().Add(-2*time.Hour))
		workspace.Spec.IdleTimeout = &metav1.Duration{Duration: time.Hour}
		kubeClient := newRetentionTestClient(t, workspace, pod)
		recent := time.Now().Add(-10 * time.Minute)
		activity := &stubActivityReader{activity: processruntime.Activity{LastActivity: &recent}}
		reconciler := &WorkspaceRetentionReconciler{Client: kubeClient, APIReader: kubeClient, Activity: activity}

		result, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(workspace)})
		require.NoError(t, err)

		persisted := new(workspacesv1alpha1.Workspace)
		require.NoError(t, kubeClient.Get(ctx, client.ObjectKeyFromObject(workspace), persisted))
		assert.Equal(t, 1, activity.calls, "ask the supervisor once, at the deadline")
		assert.Equal(t, workspacesv1alpha1.WorkspaceDesiredStateRunning, persisted.Spec.DesiredState, "recent tool calls keep the Workspace running")
		require.NotNil(t, persisted.Status.LastActivityTime)
		assert.WithinDuration(t, recent, persisted.Status.LastActivityTime.Time, time.Second, "runtime activity advances the idle clock")
		assert.InDelta(t, (50 * time.Minute).Seconds(), result.RequeueAfter.Seconds(), 5, "requeue at the new idle deadline")
	})

	t.Run("suspends without runtime activity", func(t *testing.T) {
		t.Parallel()

		for _, testCase := range []struct {
			name     string
			activity *stubActivityReader
		}{
			{
				name:     "NoRecordedActivity",
				activity: &stubActivityReader{},
			},
			{
				name:     "SupervisorTooOld",
				activity: &stubActivityReader{err: processruntime.ErrActivityUnsupported},
			},
		} {
			t.Run(testCase.name, func(t *testing.T) {
				t.Parallel()

				ctx := context.Background()
				workspace, pod := runningWorkspace("idle", time.Now().Add(-2*time.Hour))
				workspace.Spec.IdleTimeout = &metav1.Duration{Duration: time.Hour}
				kubeClient := newRetentionTestClient(t, workspace, pod)
				reconciler := &WorkspaceRetentionReconciler{Client: kubeClient, APIReader: kubeClient, Activity: testCase.activity}

				_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(workspace)})
				require.NoError(t, err)

				persisted := new(workspacesv1alpha1.Workspace)
				require.NoError(t, kubeClient.Get(ctx, client.ObjectKeyFromObject(workspace), persisted))
				assert.Equal(t, workspacesv1alpha1.WorkspaceDesiredStateSuspended, persisted.Spec.DesiredState)
				require.NotNil(t, persisted.Status.Lifecycle)
				assert.Equal(t, workspacesv1alpha1.WorkspaceAutomaticSuspendIdle, persisted.Status.Lifecycle.LastAutomaticSuspendReason)
			})
		}
	})

	t.Run("suspends idle workspaces with running services", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		workspace, pod := runningWorkspace("device", time.Now().Add(-2*time.Hour))
		workspace.Spec.IdleTimeout = &metav1.Duration{Duration: time.Hour}
		workspace.Spec.MaxRunDuration = &metav1.Duration{Duration: 8 * time.Hour}
		workspace.Spec.Services = serviceWorkspace().Spec.Services
		kubeClient := newRetentionTestClient(t, workspace, pod)
		// A running service that reported no work leaves the supervisor without
		// recorded activity: its start and restarts never touch.
		activity := &stubActivityReader{}
		reconciler := &WorkspaceRetentionReconciler{Client: kubeClient, APIReader: kubeClient, Activity: activity}

		_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(workspace)})
		require.NoError(t, err)

		persisted := new(workspacesv1alpha1.Workspace)
		require.NoError(t, kubeClient.Get(ctx, client.ObjectKeyFromObject(workspace), persisted))
		assert.Equal(t, workspacesv1alpha1.WorkspaceDesiredStateSuspended, persisted.Spec.DesiredState, "services do not keep an idle Workspace running")
		require.NotNil(t, persisted.Status.Lifecycle)
		assert.Equal(t, workspacesv1alpha1.WorkspaceAutomaticSuspendIdle, persisted.Status.Lifecycle.LastAutomaticSuspendReason)
		assert.Zero(t, persisted.Status.Lifecycle.ActiveExecutions, "services are not executions")
	})

	t.Run("keeps the workspace running if activity cannot be read", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		workspace, pod := runningWorkspace("unreachable", time.Now().Add(-2*time.Hour))
		workspace.Spec.IdleTimeout = &metav1.Duration{Duration: time.Hour}
		kubeClient := newRetentionTestClient(t, workspace, pod)
		reconciler := &WorkspaceRetentionReconciler{
			Client:    kubeClient,
			APIReader: kubeClient,
			Activity:  &stubActivityReader{err: errors.New("exec failed")},
		}

		result, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(workspace)})
		require.NoError(t, err)

		persisted := new(workspacesv1alpha1.Workspace)
		require.NoError(t, kubeClient.Get(ctx, client.ObjectKeyFromObject(workspace), persisted))
		assert.Equal(t, workspacesv1alpha1.WorkspaceDesiredStateRunning, persisted.Spec.DesiredState, "do not suspend work that may be in progress")
		require.NotNil(t, persisted.Status.LastActivityTime)
		assert.WithinDuration(t, time.Now(), persisted.Status.LastActivityTime.Time, 2*time.Second, "an unanswered query restarts the idle clock")
		assert.InDelta(t, time.Hour.Seconds(), result.RequeueAfter.Seconds(), 5, "ask again a full idle timeout later")
	})

	// ROOT CAUSE: one activity query timed out under load, the next one answered
	// with activity that was stale because the agent's own reports were timing
	// out too, and a device busy with agent runs was suspended as idle.
	t.Run("requires a full idle timeout of answered queries", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		now := time.Now()
		clk := clocktesting.NewFakePassiveClock(now)
		idle := 5 * time.Minute
		workspace, pod := runningWorkspace("busy", now.Add(-2*time.Hour))
		workspace.Spec.IdleTimeout = &metav1.Duration{Duration: idle}
		kubeClient := newRetentionTestClient(t, workspace, pod)
		stale := now.Add(-4 * time.Minute)
		activity := &stubActivityReader{err: context.DeadlineExceeded}
		reconciler := &WorkspaceRetentionReconciler{Client: kubeClient, APIReader: kubeClient, Activity: activity, Clock: clk}
		request := reconcile.Request{NamespacedName: client.ObjectKeyFromObject(workspace)}
		desiredState := func() workspacesv1alpha1.WorkspaceDesiredState {
			persisted := new(workspacesv1alpha1.Workspace)
			require.NoError(t, kubeClient.Get(ctx, client.ObjectKeyFromObject(workspace), persisted))

			return persisted.Spec.DesiredState
		}

		// The supervisor stays unreachable for 15 minutes: never suspended.
		for range 3 {
			_, err := reconciler.Reconcile(ctx, request)
			require.NoError(t, err)
			assert.Equal(t, workspacesv1alpha1.WorkspaceDesiredStateRunning, desiredState(), "unreachable is not idle")

			clk.SetTime(clk.Now().Add(idle))
		}

		// It answers again with activity older than the last unanswered query.
		activity.err = nil
		activity.activity = processruntime.Activity{LastActivity: &stale}

		_, err := reconciler.Reconcile(ctx, request)
		require.NoError(t, err)
		assert.Equal(t, workspacesv1alpha1.WorkspaceDesiredStateSuspended, desiredState(), "a full idle timeout of answered queries without activity suspends")
		assert.Equal(t, 4, activity.calls)
	})

	t.Run("suspends when stale activity follows an answer", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		workspace, pod := runningWorkspace("quiet", time.Now().Add(-2*time.Hour))
		workspace.Spec.IdleTimeout = &metav1.Duration{Duration: 5 * time.Minute}
		kubeClient := newRetentionTestClient(t, workspace, pod)
		stale := time.Now().Add(-10 * time.Minute)
		reconciler := &WorkspaceRetentionReconciler{
			Client:    kubeClient,
			APIReader: kubeClient,
			Activity:  &stubActivityReader{activity: processruntime.Activity{LastActivity: &stale}},
		}

		_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(workspace)})
		require.NoError(t, err)

		persisted := new(workspacesv1alpha1.Workspace)
		require.NoError(t, kubeClient.Get(ctx, client.ObjectKeyFromObject(workspace), persisted))
		assert.Equal(t, workspacesv1alpha1.WorkspaceDesiredStateSuspended, persisted.Spec.DesiredState, "a truly idle device still suspends on time")
	})

	t.Run("bounds the activity query", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		workspace, pod := runningWorkspace("silent", time.Now().Add(-2*time.Hour))
		workspace.Spec.IdleTimeout = &metav1.Duration{Duration: time.Hour}
		kubeClient := newRetentionTestClient(t, workspace, pod)
		activity := &stubActivityReader{}
		reconciler := &WorkspaceRetentionReconciler{Client: kubeClient, APIReader: kubeClient, Activity: activity}

		_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(workspace)})

		require.NoError(t, err)
		assert.True(t, activity.deadline, "the activity query always has a deadline")
	})
}

// ROOT CAUSE:
//
// The post-fence read checked only active processes. A terminal execution
// missing from the cache could lose its entire result window to an expired
// start deadline. Recompute deletion eligibility from the live summary.
func TestTemporaryWorkspaceRetention(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC().Truncate(time.Second)

	completed := metav1.NewTime(now)
	for _, tc := range []struct {
		name       string
		completion *metav1.Time
	}{
		{name: "recent completion is absent from the cache", completion: &completed},
		{name: "the terminal execution has no completion timestamp"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			check := require.New(t)
			ctx := t.Context()
			clk := clocktesting.NewFakePassiveClock(now)
			workspace := &workspacesv1alpha1.Workspace{
				Name:              "grace",
				Namespace:         testNamespace,
				UID:               "grace-owner",
				CreationTimestamp: metav1.NewTime(now.Add(-workspaceobj.TemporaryWorkspaceStartTimeout - time.Minute)),
				Finalizers:        []string{workspaceFinalizer},
				Spec:              workspacesv1alpha1.WorkspaceSpec{RetentionPolicy: workspacesv1alpha1.WorkspaceRetentionPolicyDeleteAfterProcessesExit},
			}
			process := &workspacesv1alpha1.WorkspaceExec{
				Name:      "recent",
				Namespace: testNamespace,
				Spec: workspacesv1alpha1.WorkspaceExecSpec{
					TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspace, Name: workspace.Name},
				},
				Status: workspacesv1alpha1.WorkspaceExecStatus{
					Phase:       workspacesv1alpha1.WorkspaceExecPhaseSucceeded,
					CompletedAt: tc.completion,
				},
			}
			live := fake.NewClientBuilder().WithScheme(newArchiveTestScheme(t)).
				WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
				WithStatusSubresource(workspace, process).
				WithObjects(workspace, process).Build()
			cached := interceptor.NewClient(live, interceptor.Funcs{
				List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
					if _, ok := list.(*workspacesv1alpha1.WorkspaceExecList); ok {
						return nil
					}

					return c.List(ctx, list, opts...)
				},
			})
			r := &WorkspaceRetentionReconciler{Client: cached, APIReader: live, Clock: clk}
			req := reconcile.Request{NamespacedName: client.ObjectKeyFromObject(workspace)}
			result, err := r.Reconcile(ctx, req)
			check.NoError(err)
			check.NoError(live.Get(ctx, req.NamespacedName, workspace))
			check.True(workspace.DeletionTimestamp.IsZero(), "retain the result through the full grace period")
			check.False(workspace.Status.ExecutionAdmissionClosed)
			check.Equal(workspaceobj.TemporaryWorkspaceCleanupDelay, result.RequeueAfter)
			if tc.completion != nil {
				clk.SetTime(now.Add(workspaceobj.TemporaryWorkspaceCleanupDelay))

				_, err = r.Reconcile(ctx, req)
				check.NoError(err)
				check.NoError(live.Get(ctx, req.NamespacedName, workspace))
				check.NotNil(workspace.DeletionTimestamp)
			}
		})
	}
}
