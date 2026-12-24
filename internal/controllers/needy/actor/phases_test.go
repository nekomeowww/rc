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

package actorctrl

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/nekomeowww/rc/apis/kubernetes/metadata"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	needyv1 "github.com/nekomeowww/rc/apis/sdk/go/needy/v1"
	"github.com/nekomeowww/rc/internal/needypod"
	"github.com/nekomeowww/rc/internal/testutil/k8stest"
	"github.com/nekomeowww/rc/pkg/needy"
)

func condition(t *testing.T, actor *workspacesv1alpha1.Actor, condType string) metav1.Condition {
	t.Helper()

	c := meta.FindStatusCondition(actor.Status.Conditions, condType)
	require.NotNil(t, c, "condition %s", condType)

	return *c
}

func TestActorPhaseTable(t *testing.T) {
	t.Parallel()

	r := NewReconciler(fake.NewClientBuilder().WithScheme(needyTestScheme(t)).Build(), needyTestScheme(t), needyTestConfig())
	_, err := r.build()
	require.NoError(t, err, "the phase table validates")
}

func TestActorConditions(t *testing.T) {
	t.Parallel()

	t.Run("DaemonReady reports a manager without needy and rereads its configuration", func(t *testing.T) {
		t.Parallel()

		harness := newActorHarness(t, executorWorkspace(), daemonClientSecret(), availableDaemon())
		harness.reconciler.Config = needypod.Config{}
		result := harness.reconcile()

		actor := harness.actor()
		assert.Equal(t, metav1.ConditionFalse, condition(t, actor, workspacesv1alpha1.ActorConditionDaemonReady).Status)
		assert.Equal(t, workspacesv1alpha1.ActorReasonNeedyNotConfigured, readyReason(actor))
		assert.Equal(t, configPoll, result.RequeueAfter)
		assert.Empty(t, harness.daemon.minted)
	})

	t.Run("ExecutorsReady waits for a Workspace that is not Ready", func(t *testing.T) {
		t.Parallel()

		workspace := executorWorkspace()
		workspace.Status.Conditions[0].Status = metav1.ConditionFalse
		harness := newActorHarness(t, workspace, daemonClientSecret(), availableDaemon())
		result := harness.reconcile()

		actor := harness.actor()
		executors := condition(t, actor, workspacesv1alpha1.ActorConditionExecutorsReady)
		assert.Equal(t, workspacesv1alpha1.ActorReasonWaitingForExecutor, executors.Reason)
		assert.Equal(t, workspacesv1alpha1.ActorReasonWaitingForExecutor, condition(t, actor, workspacesv1alpha1.ActorConditionRunnerReady).Reason, "RunnerReady names the cause it waits for")
		assert.Equal(t, workspacesv1alpha1.ActorReasonWaitingForExecutor, readyReason(actor))
		assert.Equal(t, workspacesv1alpha1.ActorPhasePending, actor.Status.Phase)
		assert.Zero(t, result.RequeueAfter, "the Workspace watch starts the next pass")
		assert.Empty(t, harness.daemon.minted)
	})

	t.Run("a live run makes every condition and Ready True", func(t *testing.T) {
		t.Parallel()

		harness := newActorHarness(t, executorWorkspace(), daemonClientSecret(), availableDaemon())
		harness.reconcile()

		actor := harness.actor()
		for _, condType := range []string{
			workspacesv1alpha1.ActorConditionDaemonReady,
			workspacesv1alpha1.ActorConditionExecutorsReady,
			workspacesv1alpha1.ActorConditionRunnerReady,
			workspacesv1alpha1.ActorConditionRunCreated,
			workspacesv1alpha1.ActorConditionRunning,
			workspacesv1alpha1.ActorConditionReady,
		} {
			assert.Equal(t, metav1.ConditionTrue, condition(t, actor, condType).Status, condType)
		}

		assert.Equal(t, workspacesv1alpha1.ActorReasonRunning, readyReason(actor))
		assert.Equal(t, actor.Generation, actor.Status.ObservedGeneration)
	})

	t.Run("an ended Actor keeps its outcome in Running and Ready", func(t *testing.T) {
		t.Parallel()

		harness := newActorHarness(t, executorWorkspace(), daemonClientSecret(), availableDaemon())
		harness.reconcile()
		harness.daemon.runs[testRunID] = needy.Run{
			ID:      testRunID,
			State:   needyv1.RunState_RUN_STATE_FAILED,
			Failure: "the actor crashed",
		}
		harness.reconcile()
		harness.reconcile()

		actor := harness.actor()
		running := condition(t, actor, workspacesv1alpha1.ActorConditionRunning)
		assert.Equal(t, metav1.ConditionFalse, running.Status)
		assert.Equal(t, workspacesv1alpha1.ActorReasonRunFailed, running.Reason)
		assert.Equal(t, "the actor crashed", running.Message)
		assert.Equal(t, workspacesv1alpha1.ActorReasonRunFailed, readyReason(actor))
		assert.Equal(t, metav1.ConditionTrue, condition(t, actor, workspacesv1alpha1.ActorConditionRunCreated).Status, "the recorded start stays")
	})

	t.Run("the runner credential Secret carries the Secret cache label", func(t *testing.T) {
		t.Parallel()

		harness := newActorHarness(t, executorWorkspace(), daemonClientSecret(), availableDaemon())
		harness.reconcile()

		var credential corev1.Secret

		require.NoError(t, harness.client.Get(context.Background(), types.NamespacedName{Namespace: testNamespace, Name: needypod.ActorCredentialSecretName(testActor())}, &credential))
		assert.Equal(t, "needy", credential.Labels[metadata.LabelSecretConsumer])
		assert.Equal(t, needypod.ComponentActor.String(), credential.Labels[workspacesv1alpha1.NeedyComponentLabel])
	})
}

// countingActorHarness builds an Actor harness whose cached client and live
// reader count their calls.
func countingActorHarness(t *testing.T, objects ...client.Object) (*actorHarness, *k8stest.CallCounter, *k8stest.CallCounter) {
	t.Helper()

	scheme := needyTestScheme(t)
	kube := fake.NewClientBuilder().WithScheme(scheme).
		WithStatusSubresource(&workspacesv1alpha1.Actor{}, &corev1.Pod{}, &appsv1.Deployment{}).
		WithObjects(append(objects, testActor())...).Build()
	cached := k8stest.NewCallCounter()
	live := k8stest.NewCallCounter()
	harness := &actorHarness{
		t:      t,
		client: kube,
		daemon: newFakeDaemon(),
		now:    time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC),
	}
	harness.reconciler = NewReconciler(
		cached.Wrap(kube),
		scheme,
		needyTestConfig(),
		WithAPIReader(live.Wrap(kube)),
		WithDialer(harness.daemon),
		WithClock(func() time.Time { return harness.now }),
	)

	return harness, cached, live
}

func TestActorCallBudget(t *testing.T) {
	t.Parallel()

	t.Run("a running Actor makes no writes and no uncached reads, and polls only the daemon", func(t *testing.T) {
		t.Parallel()

		harness, cached, live := countingActorHarness(t, executorWorkspace(), daemonClientSecret(), availableDaemon())
		harness.reconcile()
		harness.now = harness.now.Add(time.Second)
		harness.reconcile()
		require.Equal(t, workspacesv1alpha1.ActorPhaseRunning, harness.actor().Status.Phase)

		cached.Reset()
		live.Reset()

		harness.now = harness.now.Add(time.Second)
		result := harness.reconcile()

		snap := cached.Snapshot()
		assert.Zero(t, snap.ObjectWrites(), "no object writes")
		assert.Zero(t, snap.StatusWrites(), "no status writes")
		assert.Zero(t, live.Snapshot().Reads(), "no uncached reads while the lease is fresh")
		assert.Equal(t, runPoll, result.RequeueAfter, "only the daemon run record poll")
	})

	t.Run("an ended Actor with nothing left to clean makes no calls and does not requeue", func(t *testing.T) {
		t.Parallel()

		harness, cached, live := countingActorHarness(t, executorWorkspace(), daemonClientSecret(), availableDaemon())
		harness.reconcile()
		harness.daemon.runs[testRunID] = needy.Run{
			ID:       testRunID,
			State:    needyv1.RunState_RUN_STATE_FINISHED,
			ExitCode: new(int32(0)),
		}
		harness.reconcile()

		pod := harness.pod()
		pod.Status.Phase = corev1.PodSucceeded
		require.NoError(t, harness.client.Status().Update(context.Background(), pod))
		harness.reconcile()
		require.Equal(t, "true", harness.actor().Annotations[needypod.AnnotationCredentialRevoked])
		harness.reconcile()

		cached.Reset()
		live.Reset()

		result := harness.reconcile()

		snap := cached.Snapshot()
		assert.Zero(t, snap.ObjectWrites())
		assert.Zero(t, snap.StatusWrites())
		assert.Zero(t, live.Snapshot().Reads())
		assert.Zero(t, result.RequeueAfter)
	})
}

func TestActorWatchMappers(t *testing.T) {
	t.Parallel()

	scheme := needyTestScheme(t)
	uses := testActor()
	other := testActor()
	other.Name = "other"
	other.UID = "other-uid"
	other.Spec.Executors[0].WorkspaceRef.Name = "elsewhere"
	ended := testActor()
	ended.Name = "ended"
	ended.UID = "ended-uid"
	ended.Status.Phase = workspacesv1alpha1.ActorPhaseSucceeded

	kube := fake.NewClientBuilder().WithScheme(scheme).
		WithObjects(uses, other, ended).
		WithIndex(&workspacesv1alpha1.Actor{}, executorWorkspaceIndex, func(obj client.Object) []string {
			return executorWorkspaces.Extract(obj.(*workspacesv1alpha1.Actor))
		}).
		WithIndex(&workspacesv1alpha1.Actor{}, daemonDemandIndex, func(obj client.Object) []string {
			return daemonDemand.Extract(obj.(*workspacesv1alpha1.Actor))
		}).
		Build()
	newList := func() client.ObjectList { return new(workspacesv1alpha1.ActorList) }

	t.Run("a Workspace event wakes only the Actors that use it", func(t *testing.T) {
		t.Parallel()

		requests := executorWorkspaces.EnqueueMapper(kube, newList, nil)(context.Background(), executorWorkspace())
		assert.ElementsMatch(t, []reconcile.Request{
			{Namespace: testNamespace, Name: testActorName},
			{Namespace: testNamespace, Name: "ended"},
		}, requests)
	})

	t.Run("a daemon Deployment event wakes only the Actors that need the daemon", func(t *testing.T) {
		t.Parallel()

		requests := daemonDemand.EnqueueMapper(kube, newList, func(client.Object) string { return needsDaemonValue })(context.Background(), availableDaemon())
		assert.ElementsMatch(t, []reconcile.Request{
			{Namespace: testNamespace, Name: testActorName},
			{Namespace: testNamespace, Name: "other"},
		}, requests)
	})
}
