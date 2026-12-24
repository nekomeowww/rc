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

	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	clocktesting "k8s.io/utils/clock/testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/models/workspaceexecs"
	"github.com/nekomeowww/rc/internal/testutil/k8stest"
	"github.com/nekomeowww/rc/internal/testutil/workspacetest"
)

// budgetDraftName is the draft PVC of the budget Environment.
const budgetDraftName = "environment-budget-draft-2"

// budgetFixture is a converged Environment behind a fake cluster, with
// separate counters on the cached client and the live reader.
type budgetFixture struct {
	kube       client.WithWatch
	env        *workspacesv1alpha1.WorkspaceEnvironment
	reconciler *WorkspaceEnvironmentReconciler
	cached     *k8stest.CallCounter
	live       *k8stest.CallCounter
}

func newBudgetFixture(t *testing.T, mutate func(*workspacesv1alpha1.WorkspaceEnvironment), objs ...func(*workspacesv1alpha1.WorkspaceEnvironment) client.Object) *budgetFixture {
	t.Helper()

	scheme := workspacetest.NewScheme(t)
	env := &workspacesv1alpha1.WorkspaceEnvironment{
		Name:       "budget",
		Namespace:  testNamespace,
		UID:        types.UID("budget-uid"),
		Generation: 1,
		Spec: workspacesv1alpha1.WorkspaceEnvironmentSpec{
			Image:   testRuntimeImage,
			Storage: workspacesv1alpha1.PersistentStorageSpec{Size: resource.MustParse("1Gi")},
		},
	}
	if mutate != nil {
		mutate(env)
	}

	current := environmentVolumeClaim(env, "environment-budget-current-1", "")
	require.NoError(t, controllerutil.SetControllerReference(env, current, scheme))
	current.Status.Phase = corev1.ClaimBound
	current.Status.Capacity = corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("1Gi")}

	initial := make([]client.Object, 0, 2+len(objs))
	initial = append(initial, env, current)

	for _, build := range objs {
		obj := build(env)
		require.NoError(t, controllerutil.SetControllerReference(env, obj, scheme))
		initial = append(initial, obj)
	}

	kube := fake.NewClientBuilder().
		WithScheme(scheme).
		WithIndex(&workspacesv1alpha1.WorkspaceExec{}, workspaceexecs.TargetIndex, workspaceexecs.ExtractTargetNames).
		WithIndex(&workspacesv1alpha1.Workspace{}, ReferenceIndexField, extractWorkspaceRefs).
		WithIndex(&workspacesv1alpha1.WorkspaceEnvironment{}, envSpecSourceIndexField, func(obj client.Object) []string {
			return extractEnvSpecSources(obj.(*workspacesv1alpha1.WorkspaceEnvironment))
		}).
		WithStatusSubresource(&workspacesv1alpha1.WorkspaceEnvironment{}, &corev1.PersistentVolumeClaim{}, &corev1.Pod{}).
		WithObjects(initial...).
		Build()

	fixture := &budgetFixture{
		kube:   kube,
		env:    env,
		cached: k8stest.NewCallCounter(),
		live:   k8stest.NewCallCounter(),
	}
	fixture.reconciler = &WorkspaceEnvironmentReconciler{
		Client:    fixture.cached.Wrap(kube),
		APIReader: fixture.live.Wrap(kube),
		Scheme:    scheme,
		Config:    workspacetest.NewManagerConfigStore(t),
	}

	return fixture
}

func (f *budgetFixture) reconcile(t *testing.T) reconcile.Result {
	t.Helper()

	res, err := f.reconciler.Reconcile(t.Context(), reconcile.Request{NamespacedName: client.ObjectKeyFromObject(f.env)})
	require.NoError(t, err)

	return res
}

// converge runs passes until one makes no writes, then resets the counters.
func (f *budgetFixture) converge(t *testing.T) {
	t.Helper()

	for range 10 {
		f.cached.Reset()
		f.live.Reset()
		f.reconcile(t)

		if f.cached.Snapshot().ObjectWrites()+f.cached.Snapshot().StatusWrites()+f.live.Snapshot().StatusWrites() == 0 {
			f.cached.Reset()
			f.live.Reset()

			return
		}
	}

	t.Fatal("Environment did not converge in 10 passes")
}

func (f *budgetFixture) get(t *testing.T) *workspacesv1alpha1.WorkspaceEnvironment {
	t.Helper()

	env := new(workspacesv1alpha1.WorkspaceEnvironment)
	require.NoError(t, f.kube.Get(t.Context(), client.ObjectKeyFromObject(f.env), env))

	return env
}

func readyEditor(env *workspacesv1alpha1.WorkspaceEnvironment) client.Object {
	pod, err := environmentEditorPod(env, budgetDraftName)
	if err != nil {
		panic(err)
	}

	pod.Status.Phase = corev1.PodRunning
	pod.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}

	return pod
}

func boundDraft(env *workspacesv1alpha1.WorkspaceEnvironment) client.Object {
	claim := environmentVolumeClaim(env, budgetDraftName, "environment-budget-current-1")
	claim.Status.Phase = corev1.ClaimBound

	return claim
}

// TestEnvironmentCallBudget pins what a converged Environment costs the API
// server on one more pass: no writes, no uncached reads, and no requeue
// other than a declared deadline.
func TestEnvironmentCallBudget(t *testing.T) {
	t.Parallel()

	t.Run("a Ready Environment without an EnvSpec makes no writes and no uncached reads", func(t *testing.T) {
		t.Parallel()

		fixture := newBudgetFixture(t, nil)
		fixture.converge(t)

		res := fixture.reconcile(t)
		assert.Zero(t, res.RequeueAfter)

		cached, live := fixture.cached.Snapshot(), fixture.live.Snapshot()
		t.Logf("cached: %+v live: %+v", cached, live)
		assert.Zero(t, cached.ObjectWrites())
		assert.Zero(t, cached.StatusWrites())
		assert.Zero(t, live.Reads(), "a steady pass reads only from the cache")

		ready := meta.FindStatusCondition(fixture.get(t).Status.Conditions, workspacesv1alpha1.WorkspaceEnvironmentConditionReady)
		require.NotNil(t, ready)
		assert.Equal(t, metav1.ConditionTrue, ready.Status)
	})

	t.Run("an Environment with a running editor for an active process makes no writes and no uncached reads", func(t *testing.T) {
		t.Parallel()

		process := func(env *workspacesv1alpha1.WorkspaceEnvironment) client.Object {
			return &workspacesv1alpha1.WorkspaceExec{
				Name:      "edit",
				Namespace: env.Namespace,
				Spec: workspacesv1alpha1.WorkspaceExecSpec{
					TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{
						Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspaceEnvironment,
						Name: env.Name,
					},
				},
			}
		}
		fixture := newBudgetFixture(t, func(env *workspacesv1alpha1.WorkspaceEnvironment) {
			env.Status.DraftVolumeClaimName = budgetDraftName
		}, boundDraft, readyEditor, process)
		fixture.converge(t)

		res := fixture.reconcile(t)
		assert.Zero(t, res.RequeueAfter)

		cached, live := fixture.cached.Snapshot(), fixture.live.Snapshot()
		t.Logf("cached: %+v live: %+v", cached, live)
		assert.Zero(t, cached.ObjectWrites())
		assert.Zero(t, cached.StatusWrites())
		assert.Zero(t, live.Reads(), "a steady pass reads only from the cache")

		draftReady := meta.FindStatusCondition(fixture.get(t).Status.Conditions, workspacesv1alpha1.WorkspaceEnvironmentConditionDraftReady)
		require.NotNil(t, draftReady)
		assert.Equal(t, metav1.ConditionTrue, draftReady.Status)
	})

	t.Run("an idle editor requeues only at its idle deadline", func(t *testing.T) {
		t.Parallel()

		completed := metav1.NewTime(time.Now().Add(-time.Minute).Truncate(time.Second))
		fixture := newBudgetFixture(t, func(env *workspacesv1alpha1.WorkspaceEnvironment) {
			env.Spec.EditorIdleTimeout = &metav1.Duration{Duration: time.Hour}
			env.Status.DraftVolumeClaimName = budgetDraftName
			env.Status.EditorPodName = env.Name + "-editor"
			env.Status.LastExecutionCompletedAt = &completed
		}, boundDraft, readyEditor)
		fixture.converge(t)

		res := fixture.reconcile(t)
		assert.InDelta(t, (59 * time.Minute).Seconds(), res.RequeueAfter.Seconds(), 5, "the only requeue is the idle deadline")

		cached, live := fixture.cached.Snapshot(), fixture.live.Snapshot()
		t.Logf("cached: %+v live: %+v", cached, live)
		assert.Zero(t, cached.ObjectWrites())
		assert.Zero(t, cached.StatusWrites())
		assert.Zero(t, live.Reads(), "a steady pass reads only from the cache")
	})
	t.Run("a running editor requeues only at its next history prune", func(t *testing.T) {
		t.Parallel()

		fixture := newBudgetFixture(t, func(env *workspacesv1alpha1.WorkspaceEnvironment) {
			env.Status.DraftVolumeClaimName = budgetDraftName
			env.Status.EditorPodName = env.Name + "-editor"
		}, boundDraft, readyEditor)

		now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
		pruner := &fakeHistoryPruner{}
		fixture.reconciler.History = pruner
		fixture.reconciler.Clock = clocktesting.NewFakeClock(now)
		fixture.converge(t)

		res := fixture.reconcile(t)
		assert.Equal(t, workspaceobj.HistoryPruneInterval, res.RequeueAfter, "the only requeue is the next prune")
		assert.Equal(t, 1, pruner.calls, "the steady pass does not prune again inside the interval")

		cached, live := fixture.cached.Snapshot(), fixture.live.Snapshot()
		t.Logf("cached: %+v live: %+v", cached, live)
		assert.Zero(t, cached.ObjectWrites())
		assert.Zero(t, cached.StatusWrites())
		assert.Zero(t, live.Reads(), "a steady pass reads only from the cache")
	})
}
