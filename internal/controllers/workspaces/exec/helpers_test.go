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
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	clocktesting "k8s.io/utils/clock/testing"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	processruntime "github.com/nekomeowww/rc/internal/execution"
	"github.com/nekomeowww/rc/internal/models/workspaceexecs"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	"github.com/nekomeowww/rc/internal/testutil/k8stest"
	"github.com/nekomeowww/rc/internal/testutil/workspacetest"
)

// execFixture is a ready Workspace, its running Pod, and one WorkspaceExec
// that targets it, behind counting clients.
type execFixture struct {
	ctx        context.Context
	base       client.WithWatch
	cached     *k8stest.CallCounter
	live       *k8stest.CallCounter
	runtime    *countingProcessRuntime
	reconciler *WorkspaceExecReconciler
	workspace  *workspacesv1alpha1.Workspace
	pod        *corev1.Pod
	process    *workspacesv1alpha1.WorkspaceExec
	clock      *clocktesting.FakeClock
}

type countingProcessRuntime struct {
	recordingProcessRuntime

	starts   int
	inspects int
}

func (r *countingProcessRuntime) Start(ctx context.Context, target processruntime.Target, request processruntime.StartRequest) (processruntime.State, error) {
	r.starts++
	return r.recordingProcessRuntime.Start(ctx, target, request)
}

func (r *countingProcessRuntime) Inspect(ctx context.Context, target processruntime.Target, id string) (processruntime.State, error) {
	r.inspects++
	return r.recordingProcessRuntime.Inspect(ctx, target, id)
}

type execFixtureOption func(*execFixture)

func withInterceptor(funcs interceptor.Funcs) func(client.WithWatch) client.WithWatch {
	return func(base client.WithWatch) client.WithWatch {
		return interceptor.NewClient(base, funcs)
	}
}

func newExecFixture(t *testing.T, wrap func(client.WithWatch) client.WithWatch, opts ...execFixtureOption) *execFixture {
	t.Helper()

	scheme := workspacetest.NewScheme(t)
	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)

	f := &execFixture{
		ctx: t.Context(),
		workspace: &workspacesv1alpha1.Workspace{
			Name:      testWorkspaceName,
			Namespace: testNamespace,
			UID:       "workspace-uid",
			Status: workspacesv1alpha1.WorkspaceStatus{
				PodName: testWorkspaceName,
				Conditions: []metav1.Condition{
					{
						Type:   workspacesv1alpha1.WorkspaceConditionReady,
						Status: metav1.ConditionTrue,
						Reason: workspaceobj.ReasonWorkspaceReady,
					},
				},
			},
		},
		pod: &corev1.Pod{
			Name:      testWorkspaceName,
			Namespace: testNamespace,
			UID:       "runtime-pod-uid",
			Status: corev1.PodStatus{
				Phase: corev1.PodRunning,
			},
		},
		process: &workspacesv1alpha1.WorkspaceExec{
			Name:       "budget",
			Namespace:  testNamespace,
			UID:        "budget-uid",
			Generation: 1,
			Spec: workspacesv1alpha1.WorkspaceExecSpec{
				TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{
					Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspace,
					Name: testWorkspaceName,
				},
				Command: []string{
					"sleep",
					"60",
				},
			},
		},
		clock: clocktesting.NewFakeClock(now),
	}
	f.pod.OwnerReferences = controlledByWorkspace(f.workspace)

	for _, opt := range opts {
		opt(f)
	}

	f.base = fake.NewClientBuilder().
		WithScheme(scheme).
		WithIndex(&workspacesv1alpha1.WorkspaceExec{}, workspaceexecs.TargetIndex, workspaceexecs.ExtractTargetNames).
		WithIndex(&workspacesv1alpha1.WorkspaceExec{}, workspaceexecs.PodIndex, workspaceexecs.ExtractPodNames).
		WithStatusSubresource(f.workspace, f.pod, f.process).
		WithObjects(f.workspace, f.pod, f.process).
		Build()

	cachedBase := f.base
	if wrap != nil {
		cachedBase = wrap(f.base)
	}

	running := processruntime.State{
		ID:    f.process.Name,
		UID:   string(f.process.UID),
		Phase: testRuntimeRunningPhase,
		PID:   7,
	}
	f.runtime = new(countingProcessRuntime)
	f.runtime.startState = running
	f.runtime.inspectState = running
	f.cached = k8stest.NewCallCounter()
	f.live = k8stest.NewCallCounter()
	f.reconciler = &WorkspaceExecReconciler{
		Client:    f.cached.Wrap(cachedBase),
		APIReader: f.live.Wrap(f.base),
		Scheme:    scheme,
		Runtime:   f.runtime,
		Clock:     f.clock,
	}

	return f
}

func (f *execFixture) reconcile(t *testing.T) reconcile.Result {
	t.Helper()

	res, err := f.reconciler.Reconcile(f.ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(f.process)})
	require.NoError(t, err)

	return res
}

func (f *execFixture) get(t *testing.T) *workspacesv1alpha1.WorkspaceExec {
	t.Helper()

	got := new(workspacesv1alpha1.WorkspaceExec)
	require.NoError(t, f.base.Get(f.ctx, client.ObjectKeyFromObject(f.process), got))

	return got
}

func (f *execFixture) resetCounters() {
	f.cached.Reset()
	f.live.Reset()
}

func requireCondition(t *testing.T, process *workspacesv1alpha1.WorkspaceExec, conditionType string, status metav1.ConditionStatus, reason string) {
	t.Helper()

	cond := meta.FindStatusCondition(process.Status.Conditions, conditionType)
	require.NotNil(t, cond, "condition %s", conditionType)
	assert.Equal(t, status, cond.Status, "condition %s status: %s", conditionType, cond.Message)
	assert.Equal(t, reason, cond.Reason, "condition %s reason: %s", conditionType, cond.Message)
}

// errInjectedCrash stands in for the manager stopping right after a write.
var errInjectedCrash = errors.New("injected crash after write")

const (
	testNamespace           = "development"
	testWorkspaceName       = "coding"
	testStorageClass        = "clone-capable"
	testRuntimeRunningPhase = "Running"
	testTrueValue           = "true"
	testRuntimeImage        = "workspace:test"
	testProcessEnvSecret    = "process-env"
)

type recordingProcessRuntime struct {
	startedTarget  processruntime.Target
	startedRequest processruntime.StartRequest
	stoppedTarget  processruntime.Target
	stoppedID      string
	startState     processruntime.State
	inspectState   processruntime.State
	stopState      processruntime.State
}

func (processRuntime *recordingProcessRuntime) Start(
	_ context.Context,
	target processruntime.Target,
	request processruntime.StartRequest,
) (processruntime.State, error) {
	processRuntime.startedTarget = target
	processRuntime.startedRequest = request

	return processRuntime.startState, nil
}

func (processRuntime *recordingProcessRuntime) Inspect(
	context.Context,
	processruntime.Target,
	string,
) (processruntime.State, error) {
	return processRuntime.inspectState, nil
}

func (processRuntime *recordingProcessRuntime) Stop(
	_ context.Context,
	target processruntime.Target,
	id string,
) (processruntime.State, error) {
	processRuntime.stoppedTarget = target
	processRuntime.stoppedID = id

	return processRuntime.stopState, nil
}

// storeIdleClock sets status.lastExecutionCompletedAt of workspace as the
// Workspace controller records it, and returns the stored Workspace. A nil
// completedAt only reads it.
func storeIdleClock(t *testing.T, kubeClient client.Client, workspace *workspacesv1alpha1.Workspace, completedAt *metav1.Time) *workspacesv1alpha1.Workspace {
	t.Helper()

	current := new(workspacesv1alpha1.Workspace)
	require.NoError(t, kubeClient.Get(t.Context(), client.ObjectKeyFromObject(workspace), current))

	if completedAt != nil {
		current.Status.LastExecutionCompletedAt = completedAt.DeepCopy()
		require.NoError(t, kubeClient.Status().Update(t.Context(), current))
	}

	return current
}

// controlledByWorkspace marks a test runtime Pod as the Workspace's own, as
// the Workspace controller does.
func controlledByWorkspace(workspace *workspacesv1alpha1.Workspace) []metav1.OwnerReference {
	return []metav1.OwnerReference{
		*metav1.NewControllerRef(workspace, workspacesv1alpha1.GroupVersion.WithKind("Workspace")),
	}
}
