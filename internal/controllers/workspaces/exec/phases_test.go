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
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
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

func withWorkspaceNotReady() execFixtureOption {
	return func(f *execFixture) {
		f.workspace.Status.Conditions[0].Status = metav1.ConditionFalse
		f.workspace.Status.Conditions[0].Reason = "PodPending"
	}
}

func withProcessStatus(status workspacesv1alpha1.WorkspaceExecStatus) execFixtureOption {
	return func(f *execFixture) {
		f.process.Status = status
	}
}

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

func TestWorkspaceExecConditions(t *testing.T) {
	t.Parallel()

	t.Run("waits for a Workspace that is not ready without a requeue", func(t *testing.T) {
		t.Parallel()

		f := newExecFixture(t, nil, withWorkspaceNotReady())

		res := f.reconcile(t)
		assert.Zero(t, res.RequeueAfter, "a Workspace watch wakes the execution")

		got := f.get(t)
		assert.Equal(t, workspacesv1alpha1.WorkspaceExecPhasePending, got.Status.Phase)
		requireCondition(t, got, ConditionTargetReady, metav1.ConditionFalse, ReasonTargetNotReady)
		requireCondition(t, got, ConditionProcessRunning, metav1.ConditionFalse, ReasonTargetNotReady)
		requireCondition(t, got, workspacesv1alpha1.WorkspaceExecConditionReady, metav1.ConditionFalse, ReasonTargetNotReady)
		assert.Zero(t, f.runtime.starts)
	})

	t.Run("reports a missing target Workspace", func(t *testing.T) {
		t.Parallel()

		f := newExecFixture(t, nil)
		f.process.Spec.TargetRef.Name = "missing"
		require.NoError(t, f.base.Update(f.ctx, f.process))

		f.reconcile(t)

		got := f.get(t)
		requireCondition(t, got, ConditionTargetReady, metav1.ConditionFalse, reasonTargetNotFound)
		requireCondition(t, got, workspacesv1alpha1.WorkspaceExecConditionReady, metav1.ConditionFalse, reasonTargetNotFound)
	})

	t.Run("is Ready while rc-kube runs the command", func(t *testing.T) {
		t.Parallel()

		f := newExecFixture(t, nil)

		res := f.reconcile(t)
		assert.Equal(t, processInspectInterval, res.RequeueAfter, "rc-kube cannot be watched")

		got := f.get(t)
		assert.Equal(t, workspacesv1alpha1.WorkspaceExecPhaseRunning, got.Status.Phase)
		requireCondition(t, got, ConditionTargetReady, metav1.ConditionTrue, reasonTargetReady)
		requireCondition(t, got, ConditionProcessRunning, metav1.ConditionTrue, reasonProcessRunning)
		requireCondition(t, got, workspacesv1alpha1.WorkspaceExecConditionReady, metav1.ConditionTrue, reasonProcessRunning)
		assert.Equal(t, 1, f.runtime.starts)
		assert.Equal(t, got.Generation, got.Status.ObservedGeneration)
	})

	t.Run("copies the terminal phase into Ready", func(t *testing.T) {
		t.Parallel()

		f := newExecFixture(t, nil)
		exit := int32(0)
		f.runtime.inspectState = processruntime.State{
			Phase:    "Exited",
			ExitCode: &exit,
		}

		f.reconcile(t)
		f.reconcile(t)

		got := f.get(t)
		assert.Equal(t, workspacesv1alpha1.WorkspaceExecPhaseSucceeded, got.Status.Phase)
		requireCondition(t, got, ConditionProcessRunning, metav1.ConditionFalse, string(workspacesv1alpha1.WorkspaceExecPhaseSucceeded))
		requireCondition(t, got, workspacesv1alpha1.WorkspaceExecConditionReady, metav1.ConditionFalse, string(workspacesv1alpha1.WorkspaceExecPhaseSucceeded))
		assert.NotNil(t, got.Status.CompletedAt)
	})

	t.Run("reports a start request it cannot build and backs off", func(t *testing.T) {
		t.Parallel()

		f := newExecFixture(t, nil)
		f.process.Spec.CredentialRefs = []workspacesv1alpha1.LocalReference{
			{
				Name: "not-on-the-workspace",
			},
		}
		require.NoError(t, f.base.Update(f.ctx, f.process))

		_, err := f.reconciler.Reconcile(f.ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(f.process)})
		require.Error(t, err, "an error keeps the backoff")

		got := f.get(t)
		requireCondition(t, got, ConditionProcessRunning, metav1.ConditionFalse, reasonInvalidStartRequest)
		requireCondition(t, got, workspacesv1alpha1.WorkspaceExecConditionReady, metav1.ConditionFalse, reasonInvalidStartRequest)
		assert.Empty(t, got.Status.RuntimePodUID, "no claim before the request is valid")
		assert.Zero(t, f.runtime.starts)
	})

	t.Run("reports the replaced runtime of a claimed execution", func(t *testing.T) {
		t.Parallel()

		f := newExecFixture(t, nil, withProcessStatus(workspacesv1alpha1.WorkspaceExecStatus{
			Phase:          workspacesv1alpha1.WorkspaceExecPhaseRunning,
			RuntimePodName: testWorkspaceName,
			RuntimePodUID:  "an-older-pod",
		}))

		f.reconcile(t)

		got := f.get(t)
		assert.Equal(t, workspacesv1alpha1.WorkspaceExecPhaseLost, got.Status.Phase)
		assert.Equal(t, reasonRuntimeReplaced, got.Status.TerminationReason)
		requireCondition(t, got, ConditionTargetReady, metav1.ConditionFalse, reasonRuntimeReplaced)
		requireCondition(t, got, workspacesv1alpha1.WorkspaceExecConditionReady, metav1.ConditionFalse, string(workspacesv1alpha1.WorkspaceExecPhaseLost))
	})
}

func TestWorkspaceExecCallBudget(t *testing.T) {
	t.Parallel()

	t.Run("a running execution makes no writes and no uncached reads", func(t *testing.T) {
		t.Parallel()

		f := newExecFixture(t, nil)
		f.reconcile(t)
		f.resetCounters()

		res := f.reconcile(t)

		cached := f.cached.Snapshot()
		assert.Zero(t, cached.ObjectWrites(), "object writes")
		assert.Zero(t, cached.StatusWrites(), "status writes")
		assert.Zero(t, f.live.Snapshot().Reads(), "uncached reads")
		assert.Equal(t, processInspectInterval, res.RequeueAfter, "only the rc-kube inspection interval")
		assert.Equal(t, 1, f.runtime.starts, "start at most once")
		t.Logf("running steady state: cached gets=%d lists=%d", cached.Gets, cached.Lists)
	})

	t.Run("a pending execution makes no writes, no uncached reads, and no requeue", func(t *testing.T) {
		t.Parallel()

		f := newExecFixture(t, nil, withWorkspaceNotReady())
		f.reconcile(t)
		f.resetCounters()

		res := f.reconcile(t)

		cached := f.cached.Snapshot()
		assert.Zero(t, cached.ObjectWrites(), "object writes")
		assert.Zero(t, cached.StatusWrites(), "status writes")
		assert.Zero(t, f.live.Snapshot().Reads(), "uncached reads")
		assert.Zero(t, res.RequeueAfter)
		t.Logf("pending steady state: cached gets=%d lists=%d", cached.Gets, cached.Lists)
	})

	t.Run("a finished execution waits for its result window without writes", func(t *testing.T) {
		t.Parallel()

		f := newExecFixture(t, nil)
		exit := int32(0)
		f.runtime.inspectState = processruntime.State{
			Phase:    "Exited",
			ExitCode: &exit,
		}
		f.reconcile(t)
		f.reconcile(t)
		f.clock.Step(time.Minute)
		f.resetCounters()

		res := f.reconcile(t)

		cached := f.cached.Snapshot()
		assert.Zero(t, cached.ObjectWrites(), "object writes")
		assert.Zero(t, cached.StatusWrites(), "status writes")
		assert.Zero(t, f.live.Snapshot().Reads(), "uncached reads")
		assert.Equal(t, resultWindow-time.Minute, res.RequeueAfter, "only the result window deadline")
		t.Logf("finished steady state: cached gets=%d lists=%d", cached.Gets, cached.Lists)
	})
}

// errInjectedCrash stands in for the manager stopping right after a write.
var errInjectedCrash = errors.New("injected crash after write")

func TestWorkspaceExecRuntimeClaim(t *testing.T) {
	t.Parallel()

	crashAfterClaim := func(armed *bool) interceptor.Funcs {
		return interceptor.Funcs{
			SubResourcePatch: func(ctx context.Context, c client.Client, sub string, obj client.Object, patch client.Patch, opts ...client.SubResourcePatchOption) error {
				err := c.SubResource(sub).Patch(ctx, obj, patch, opts...)
				if err != nil {
					return err
				}

				process, ok := obj.(*workspacesv1alpha1.WorkspaceExec)
				if *armed && ok && process.Status.Phase == workspacesv1alpha1.WorkspaceExecPhaseStarting {
					*armed = false
					return errInjectedCrash
				}

				return nil
			},
		}
	}

	t.Run("persists the claim before rc-kube starts the command", func(t *testing.T) {
		t.Parallel()

		armed := true
		f := newExecFixture(t, withInterceptor(crashAfterClaim(&armed)))

		_, err := f.reconciler.Reconcile(f.ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(f.process)})
		require.ErrorIs(t, err, errInjectedCrash)
		assert.Zero(t, f.runtime.starts, "the claim is written before Start")

		got := f.get(t)
		assert.Equal(t, workspacesv1alpha1.WorkspaceExecPhaseStarting, got.Status.Phase)
		assert.Equal(t, string(f.pod.UID), got.Status.RuntimePodUID)

		f.reconcile(t)
		assert.Equal(t, 1, f.runtime.starts, "the retry starts the command once")
		assert.Equal(t, workspacesv1alpha1.WorkspaceExecPhaseRunning, f.get(t).Status.Phase)
	})

	// ROOT CAUSE:
	//
	// The runtime claim records which Pod incarnation may run the command.
	// Without it, a crash after the claim and a Pod replacement before the
	// retry would start the at-most-once command a second time, in the new
	// Pod.
	//
	// The claim is a named write-ahead record, so the retry sees the UID it
	// claimed and reports Lost instead of starting again.
	t.Run("does not start again in a replacement Pod after a crash", func(t *testing.T) {
		t.Parallel()

		armed := true
		f := newExecFixture(t, withInterceptor(crashAfterClaim(&armed)))

		_, err := f.reconciler.Reconcile(f.ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(f.process)})
		require.ErrorIs(t, err, errInjectedCrash)

		require.NoError(t, f.base.Delete(f.ctx, f.pod))
		replacement := &corev1.Pod{
			Name:      f.pod.Name,
			Namespace: f.pod.Namespace,
			UID:       types.UID("replacement-pod-uid"),
			Status: corev1.PodStatus{
				Phase: corev1.PodRunning,
			},
		}
		require.NoError(t, f.base.Create(f.ctx, replacement))

		f.reconcile(t)

		got := f.get(t)
		assert.Zero(t, f.runtime.starts, "never start in a replacement Pod")
		assert.Equal(t, workspacesv1alpha1.WorkspaceExecPhaseLost, got.Status.Phase)
		assert.Equal(t, reasonRuntimeReplaced, got.Status.TerminationReason)
	})
}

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

func TestWorkspaceExecEnvSecret(t *testing.T) {
	t.Parallel()

	// ROOT CAUSE:
	//
	// ReleaseEnvSecret ran in the same pass as the start, after
	// applyRuntimeState set the phase to Running in memory. It deleted the
	// environment Secret before the pass wrote that phase. When the final
	// status write failed (a conflict or a crash), the persisted execution
	// stayed Starting, and the retry could not rebuild the start request
	// because its Secret was gone.
	//
	// The Secret is now released only after a pass observes the Running or
	// terminal phase that an earlier pass persisted.
	t.Run("keeps the Secret until the started phase is persisted", func(t *testing.T) {
		t.Parallel()

		armed := true
		crashAfterStart := interceptor.Funcs{
			SubResourcePatch: func(ctx context.Context, c client.Client, sub string, obj client.Object, patch client.Patch, opts ...client.SubResourcePatchOption) error {
				process, ok := obj.(*workspacesv1alpha1.WorkspaceExec)
				if armed && ok && process.Status.Phase == workspacesv1alpha1.WorkspaceExecPhaseRunning {
					armed = false
					return errInjectedCrash
				}

				return c.SubResource(sub).Patch(ctx, obj, patch, opts...)
			},
		}
		f := newExecFixture(t, withInterceptor(crashAfterStart), func(f *execFixture) {
			f.process.Spec.EnvSecretRef = &workspacesv1alpha1.LocalReference{Name: testProcessEnvSecret}
			f.process.Spec.Env = []workspacesv1alpha1.ProcessEnvironmentVariable{
				{
					Name: "TOKEN",
				},
			}
		})
		secret := &corev1.Secret{
			Name:      testProcessEnvSecret,
			Namespace: testNamespace,
			Data:      map[string][]byte{"TOKEN": []byte("value")},
		}
		require.NoError(t, controllerutil.SetControllerReference(f.process, secret, f.base.Scheme()))
		require.NoError(t, f.base.Create(f.ctx, secret))

		_, err := f.reconciler.Reconcile(f.ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(f.process)})
		require.ErrorIs(t, err, errInjectedCrash)
		require.Equal(t, workspacesv1alpha1.WorkspaceExecPhaseStarting, f.get(t).Status.Phase)
		require.NoError(t, f.base.Get(f.ctx, client.ObjectKeyFromObject(secret), new(corev1.Secret)), "the Secret outlives a start whose outcome is not persisted")

		f.reconcile(t)
		assert.Equal(t, workspacesv1alpha1.WorkspaceExecPhaseRunning, f.get(t).Status.Phase, "the retry rebuilds the start request")

		f.reconcile(t)
		err = f.base.Get(f.ctx, client.ObjectKeyFromObject(secret), new(corev1.Secret))
		assert.True(t, apierrors.IsNotFound(err), "the persisted Running phase releases the Secret: %v", err)
	})
}

func TestWorkspaceExecTargetOwnership(t *testing.T) {
	t.Parallel()

	// ROOT CAUSE:
	//
	// observeWorkspaceTarget accepted any Pod named by the Workspace's
	// status.podName. When the runtime Pod was gone and an unrelated Pod with
	// the same name appeared before the Workspace status caught up, the
	// execution claimed that Pod's UID, and the live UID check before Start
	// confirmed the unrelated Pod itself. The command and its credentials
	// went to a Pod the Workspace does not own.
	//
	// The target Pod must now be controlled by the target Workspace, as the
	// Environment editor Pod already must be by its Environment.
	t.Run("does not start in a Pod the Workspace does not control", func(t *testing.T) {
		t.Parallel()

		f := newExecFixture(t, nil)
		require.NoError(t, f.base.Delete(f.ctx, f.pod))
		unrelated := &corev1.Pod{
			Name:      f.pod.Name,
			Namespace: f.pod.Namespace,
			UID:       "unrelated-pod-uid",
			Status: corev1.PodStatus{
				Phase: corev1.PodRunning,
			},
		}
		require.NoError(t, f.base.Create(f.ctx, unrelated))

		f.reconcile(t)

		got := f.get(t)
		assert.Zero(t, f.runtime.starts, "never start in a Pod the Workspace does not control")
		assert.Empty(t, got.Status.RuntimePodUID)
		requireCondition(t, got, ConditionTargetReady, metav1.ConditionFalse, ReasonTargetNotReady)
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
	// (finalize.go). Both target mappers woke such an execution only once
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
