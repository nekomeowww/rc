package workspaces

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clocktesting "k8s.io/utils/clock/testing"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	processruntime "github.com/nekomeowww/rc/internal/execution"
	"github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1/executionretention"
)

func TestTerminalWorkspaceExecExpiresAfterResultWindow(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	scheme := runtime.NewScheme()
	require.NoError(t, workspacesv1alpha1.AddToScheme(scheme))
	require.NoError(t, corev1.AddToScheme(scheme))

	completed := time.Date(2026, 10, 20, 0, 0, 0, 0, time.UTC)
	workspace := &workspacesv1alpha1.Workspace{Name: "result-window", Namespace: testNamespace, UID: "result-window-uid"}
	process := &workspacesv1alpha1.WorkspaceExec{
		Name: "result-window-exec", Namespace: testNamespace, UID: "result-window-exec-uid", Finalizers: []string{executionFinalizer},
		Spec: workspacesv1alpha1.WorkspaceExecSpec{
			TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspace, Name: workspace.Name},
			Command:   []string{testTrueValue},
		},
		Status: workspacesv1alpha1.WorkspaceExecStatus{Phase: workspacesv1alpha1.WorkspaceExecPhaseSucceeded, CompletedAt: &metav1.Time{Time: completed}},
	}
	require.NoError(t, controllerutil.SetControllerReference(workspace, process, scheme))
	kube := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(workspace, process).WithObjects(workspace, process).
		WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).Build()
	fakeClock := clocktesting.NewFakeClock(completed.Add(4 * time.Minute))
	r := &WorkspaceExecReconciler{Client: kube, APIReader: kube, Scheme: scheme, Clock: fakeClock}
	key := client.ObjectKeyFromObject(process)

	result, err := r.Reconcile(ctx, reconcile.Request{NamespacedName: key})
	require.NoError(t, err)
	require.Equal(t, 6*time.Minute, result.RequeueAfter, "wait for the rest of the result window")
	require.NoError(t, kube.Get(ctx, key, process), "keep the record while its caller may read the result")

	fakeClock.SetTime(completed.Add(executionResultWindow))

	for range 2 {
		_, err = r.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		require.NoError(t, err)
	}

	require.True(t, apierrors.IsNotFound(kube.Get(ctx, key, new(workspacesv1alpha1.WorkspaceExec))), "delete the record once the window ends")
	require.NoError(t, kube.Get(ctx, client.ObjectKeyFromObject(workspace), workspace))
	require.NotNil(t, workspace.Status.LastExecutionCompletedAt, "the finalizer keeps the idle clock")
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

func TestHistoryRetentionPrunesRunningSupervisorHourly(t *testing.T) {
	t.Parallel()

	scheme := runtime.NewScheme()
	require.NoError(t, workspacesv1alpha1.AddToScheme(scheme))
	require.NoError(t, corev1.AddToScheme(scheme))

	running := &corev1.Pod{
		Name: "runtime", Namespace: testNamespace, UID: "history-runtime-uid",
		Status: corev1.PodStatus{Phase: corev1.PodRunning},
	}
	pending := &corev1.Pod{
		Name: "pending", Namespace: testNamespace,
		Status: corev1.PodStatus{Phase: corev1.PodPending},
	}
	ctx := t.Context()
	workspace := &workspacesv1alpha1.Workspace{Name: "ws", Namespace: testNamespace, UID: "ws-uid"}
	workspace.Status.RuntimePodName = running.Name
	kube := newRetentionTestClient(t, workspace, running, pending)
	fakeClock := clocktesting.NewFakeClock(time.Date(2026, 10, 20, 0, 0, 0, 0, time.UTC))
	pruner := &recordingHistoryPruner{}
	retention := &WorkspaceRetentionReconciler{Client: kube, APIReader: kube, History: pruner, Clock: fakeClock}
	req := reconcile.Request{NamespacedName: client.ObjectKeyFromObject(workspace)}
	result, err := retention.Reconcile(ctx, req)
	require.NoError(t, err)
	require.Equal(t, historyPruneInterval, result.RequeueAfter)
	require.Equal(t, 1, pruner.calls)
	require.Equal(t, executionretention.Policy(nil), pruner.policies[0], "retention is on by default")
	fakeClock.Step(20 * time.Minute)

	result, err = retention.Reconcile(ctx, req)
	require.NoError(t, err)
	require.Equal(t, 40*time.Minute, result.RequeueAfter)
	require.Equal(t, 1, pruner.calls, "prune at most once per interval")
	fakeClock.Step(time.Hour)
	require.NoError(t, kube.Get(ctx, req.NamespacedName, workspace))
	workspace.Spec.ExecutionRetention = &workspacesv1alpha1.ExecutionRetentionPolicy{MaxEntries: 10}
	require.NoError(t, kube.Update(ctx, workspace))
	_, err = retention.Reconcile(ctx, req)
	require.NoError(t, err)
	require.Equal(t, 2, pruner.calls)
	require.Equal(t, 10, pruner.policies[1].MaxEntries, "send the current spec")
	require.NoError(t, kube.Delete(ctx, running))
	running.UID = testReplacementUID
	running.ResourceVersion = ""
	require.NoError(t, kube.Create(ctx, running))
	_, err = retention.Reconcile(ctx, req)
	require.NoError(t, err)
	require.Equal(t, 3, pruner.calls, "prune a replacement runtime at once")

	for _, name := range []string{"", pending.Name} {
		require.NoError(t, kube.Get(ctx, req.NamespacedName, workspace))
		workspace.Status.RuntimePodName = name
		require.NoError(t, kube.Status().Update(ctx, workspace))
		result, err = retention.Reconcile(ctx, req)
		require.NoError(t, err)
		require.Zero(t, result.RequeueAfter, "a stopped runtime has nothing to prune")
		require.Equal(t, 3, pruner.calls)
	}
}

// Execution history is not the idle clock: removing the last CR must not
// disable idle suspension for a retained Workspace.
func TestDeletingLastExecutionPreservesWorkspaceIdleClock(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	scheme := runtime.NewScheme()
	require.NoError(t, workspacesv1alpha1.AddToScheme(scheme))
	require.NoError(t, corev1.AddToScheme(scheme))

	completed := metav1.NewTime(time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC))
	workspace := &workspacesv1alpha1.Workspace{Name: "idle-clock", Namespace: testNamespace, UID: "idle-clock-uid"}
	process := &workspacesv1alpha1.WorkspaceExec{Name: "last-result", Namespace: testNamespace, Finalizers: []string{executionFinalizer}, Spec: workspacesv1alpha1.WorkspaceExecSpec{TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspace, Name: workspace.Name}}, Status: workspacesv1alpha1.WorkspaceExecStatus{Phase: workspacesv1alpha1.WorkspaceExecPhaseSucceeded, CompletedAt: &completed}}
	require.NoError(t, controllerutil.SetControllerReference(workspace, process, scheme))
	kube := fake.NewClientBuilder().WithScheme(scheme).WithObjects(workspace, process).WithStatusSubresource(workspace, process).WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).Build()
	require.NoError(t, kube.Delete(ctx, process))
	_, err := (&WorkspaceExecReconciler{Client: kube, APIReader: kube, Scheme: scheme}).Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(process)})
	require.NoError(t, err)
	require.NoError(t, kube.Get(ctx, client.ObjectKeyFromObject(workspace), workspace))
	active, hadProcesses, last, err := workspaceProcessState(ctx, kube, workspace)
	require.NoError(t, err)
	require.False(t, active)
	require.True(t, hadProcesses, "history GC must not turn a previously active target into a never-used target")
	require.NotNil(t, last, "idle clock survives execution deletion")
	require.True(t, last.Equal(&completed))
}

// ROOT CAUSE:
//
// A terminal execution missing CompletedAt used wall time to begin the
// result window, while expiry used the controller clock. Use one clock
// so the full result window starts when completion is first observed.
func TestExecutionResultWindow(t *testing.T) {
	t.Parallel()
	t.Run("starts at first terminal observation when completion is missing", func(t *testing.T) {
		t.Parallel()
		require := require.New(t)
		now := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
		process := &workspacesv1alpha1.WorkspaceExec{
			Name:       "missing-completion",
			Namespace:  testNamespace,
			Finalizers: []string{executionFinalizer},
			Status:     workspacesv1alpha1.WorkspaceExecStatus{Phase: workspacesv1alpha1.WorkspaceExecPhaseSucceeded},
		}
		kube := newRetentionTestClient(t, process)
		r := &WorkspaceExecReconciler{Client: kube, APIReader: kube, Clock: clocktesting.NewFakeClock(now)}
		req := reconcile.Request{NamespacedName: client.ObjectKeyFromObject(process)}
		result, err := r.Reconcile(t.Context(), req)
		require.NoError(err)
		require.NoError(kube.Get(t.Context(), req.NamespacedName, process))
		require.NotNil(process.Status.CompletedAt)
		require.Equal(now, process.Status.CompletedAt.UTC())
		require.Equal(executionResultWindow, result.RequeueAfter)
	})
}

func TestTemporaryExecutionCleanup(t *testing.T) {
	t.Parallel()
	t.Run("retains the result through grace and retries interrupted Secret cleanup", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		require := require.New(t)
		now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
		clk := clocktesting.NewFakeClock(now)
		workspace, pod := runningWorkspace("temporary", now.Add(-time.Hour))
		workspace.UID = "target"
		workspace.Spec.RetentionPolicy = workspacesv1alpha1.WorkspaceRetentionPolicyDeleteAfterProcessesExit
		pod.UID = "runtime"
		process := &workspacesv1alpha1.WorkspaceExec{
			Name:       "short-command",
			Namespace:  workspace.Namespace,
			UID:        "execution",
			Finalizers: []string{executionFinalizer},
			Spec: workspacesv1alpha1.WorkspaceExecSpec{
				TargetRef:    workspacesv1alpha1.WorkspaceExecTargetReference{Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspace, Name: workspace.Name},
				Command:      []string{testTrueValue},
				EnvSecretRef: &workspacesv1alpha1.LocalReference{Name: testProcessEnvSecret},
			},
		}
		secret := &corev1.Secret{Name: testProcessEnvSecret, Namespace: workspace.Namespace, UID: "values"}
		scheme := runtime.NewScheme()
		require.NoError(corev1.AddToScheme(scheme))
		require.NoError(workspacesv1alpha1.AddToScheme(scheme))
		require.NoError(controllerutil.SetControllerReference(process, secret, scheme))
		store := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(process, workspace).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
			WithObjects(workspace, pod, process, secret).Build()
		interrupted := true
		kube := interceptor.NewClient(store, interceptor.Funcs{
			Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
				if _, ok := obj.(*corev1.Secret); ok && interrupted {
					interrupted = false
					return context.DeadlineExceeded
				}

				return c.Delete(ctx, obj, opts...)
			},
		})
		runtimeClient := &recordingProcessRuntime{startState: processruntime.State{Phase: "Exited", ExitCode: new(int32)}}
		exec := &WorkspaceExecReconciler{Client: kube, APIReader: kube, Scheme: scheme, Clock: clk, Runtime: runtimeClient}
		retention := &WorkspaceRetentionReconciler{Client: kube, APIReader: kube, Clock: clk}
		req := reconcile.Request{NamespacedName: client.ObjectKeyFromObject(process)}
		ownerReq := reconcile.Request{NamespacedName: client.ObjectKeyFromObject(workspace)}

		_, err := retention.Reconcile(ctx, ownerReq)
		require.NoError(err)
		_, err = exec.Reconcile(ctx, req)
		require.ErrorIs(err, context.DeadlineExceeded)
		require.NoError(kube.Get(ctx, req.NamespacedName, process))
		require.Equal(workspacesv1alpha1.WorkspaceExecPhaseSucceeded, process.Status.Phase)
		require.NotNil(process.Status.CompletedAt)
		clk.SetTime(process.Status.CompletedAt.Add(5*time.Minute - time.Second))

		result, err := retention.Reconcile(ctx, ownerReq)
		require.NoError(err)
		require.Equal(time.Second, result.RequeueAfter)
		require.NoError(kube.Get(ctx, ownerReq.NamespacedName, workspace))
		require.Nil(workspace.DeletionTimestamp)

		result, err = exec.Reconcile(ctx, req)
		require.NoError(err)
		require.Equal(5*time.Minute+time.Second, result.RequeueAfter)
		require.True(apierrors.IsNotFound(kube.Get(ctx, client.ObjectKeyFromObject(secret), new(corev1.Secret))))
		require.Equal(1, runtimeClient.starts)
		require.NoError(kube.Get(ctx, req.NamespacedName, process))
		require.Equal(new(int32), process.Status.ExitCode)
		clk.Step(time.Second)

		_, err = retention.Reconcile(ctx, ownerReq)
		require.NoError(err)
		require.NoError(kube.Get(ctx, ownerReq.NamespacedName, workspace))
		require.NotNil(workspace.DeletionTimestamp)
	})
}
