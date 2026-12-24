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

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	needyv1 "github.com/nekomeowww/rc/apis/sdk/go/needy/v1"
	needyobj "github.com/nekomeowww/rc/internal/objects/workspaces/needy"
	"github.com/nekomeowww/rc/pkg/needy"
)

func TestActorDeletesALingeringRunnerPod(t *testing.T) {
	t.Parallel()

	harness := newActorHarness(t, executorWorkspace(), daemonClientSecret(), availableDaemon())
	harness.reconcile()
	harness.daemon.runs[testRunID] = needy.Run{
		ID:    testRunID,
		State: needyv1.RunState_RUN_STATE_FAILED,
	}
	harness.reconcile()
	assert.Equal(t, workspacesv1alpha1.ActorPhaseFailed, harness.actor().Status.Phase)

	harness.now = harness.now.Add(podLinger)
	harness.reconcile()

	var pod corev1.Pod

	err := harness.client.Get(context.Background(), types.NamespacedName{Namespace: testNamespace, Name: testActorName + "-runner"}, &pod)
	assert.True(t, apierrors.IsNotFound(err))
}

func TestDeletingALiveActorStopsItsRun(t *testing.T) {
	t.Parallel()

	harness := newActorHarness(t, executorWorkspace(), daemonClientSecret(), availableDaemon())
	harness.reconcile()

	require.NoError(t, harness.client.Delete(context.Background(), harness.actor()))
	harness.reconcile()
	assert.Equal(t, []string{testRunID}, harness.daemon.stopped)
	assert.Equal(t, []string{testActorRunner, testActorRunner}, harness.daemon.revoked)

	var actor workspacesv1alpha1.Actor

	err := harness.client.Get(context.Background(), types.NamespacedName{Namespace: testNamespace, Name: testActorName}, &actor)
	assert.True(t, apierrors.IsNotFound(err))
}

func TestActorFinalizeDeletesBridgePod(t *testing.T) {
	t.Parallel()

	harness := newActorHarness(t, daemonClientSecret(), availableDaemon())
	actor := harness.actor()
	actor.Spec.Profile.Inline = testBridgeProfile
	actor.Spec.Executors = []workspacesv1alpha1.ActorExecutor{
		{
			Name: testBridgeExec,
			Endpoint: &workspacesv1alpha1.ActorExecutorEndpoint{
				Image: testBridgeImage,
			},
		},
	}
	require.NoError(t, harness.client.Update(context.Background(), actor))

	harness.reconcile()

	bridgePodName := needyobj.ActorBridgePodName(testActor(), testBridgeExec)

	var bridgePod corev1.Pod
	require.NoError(t, harness.client.Get(context.Background(), types.NamespacedName{Namespace: testNamespace, Name: bridgePodName}, &bridgePod))

	bridgePod.Status.Phase = corev1.PodRunning
	bridgePod.Status.PodIP = testBridgePodIP
	bridgePod.Status.ContainerStatuses = []corev1.ContainerStatus{
		{
			Name:  needyobj.ActorBridgeContainer,
			State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}},
		},
	}
	require.NoError(t, harness.client.Status().Update(context.Background(), &bridgePod))

	harness.reconcile()
	assert.Equal(t, workspacesv1alpha1.ActorPhaseRunning, harness.actor().Status.Phase)

	require.NoError(t, harness.client.Delete(context.Background(), harness.actor()))

	harness.reconcile()

	assert.Equal(t, []string{testRunID}, harness.daemon.stopped)

	err := harness.client.Get(context.Background(), types.NamespacedName{Namespace: testNamespace, Name: bridgePodName}, &bridgePod)
	assert.True(t, apierrors.IsNotFound(err), "finalize should delete the bridge Pod")
}

// ROOT CAUSE:
//
// ActorReconciler.finalize previously ignored errNeedyDaemonNotReady during
// credential revocation without checking daemonProvider.IsGone, and IsGone
// checked Service/needy-daemon instead of Deployment/needy-daemon.
// A transient daemon restart (Deployment present with 0 available replicas)
// caused finalize to remove the finalizer and orphan the runner credential.
//
// Now finalize keeps the finalizer while the Deployment still exists, and the
// Deployment watch starts the pass that revokes the credential.
func TestActorFinalizeCredentialRevocation(t *testing.T) {
	t.Parallel()

	t.Run("waits to revoke the credential while the daemon Deployment is unavailable", func(t *testing.T) {
		t.Parallel()

		harness := newActorHarness(t, executorWorkspace(), daemonClientSecret(), availableDaemon())
		harness.reconcile()

		// Transition Actor to terminal with an unrevoked runner credential.
		actor := harness.actor()
		actor.Status.Phase = workspacesv1alpha1.ActorPhaseFailed
		require.NoError(t, harness.client.Status().Update(context.Background(), actor))

		// Simulate transient daemon unavailability: Deployment exists with 0 available replicas.
		var deployment appsv1.Deployment
		require.NoError(t, harness.client.Get(context.Background(), types.NamespacedName{Namespace: testNamespace, Name: needyobj.DaemonName}, &deployment))
		deployment.Status.AvailableReplicas = 0
		require.NoError(t, harness.client.Status().Update(context.Background(), &deployment))

		require.NoError(t, harness.client.Delete(context.Background(), harness.actor()))

		result := harness.reconcile()
		assert.Zero(t, result.RequeueAfter, "the daemon Deployment watch starts the next pass")
		assert.Contains(t, harness.actor().Finalizers, Finalizer, "finalizer must stay until daemon returns")

		// Bring daemon back and verify revocation completes and finalizer is removed.
		deployment.Status.AvailableReplicas = 1
		require.NoError(t, harness.client.Status().Update(context.Background(), &deployment))

		harness.reconcile()
		assert.Equal(t, []string{testActorRunner, testActorRunner}, harness.daemon.revoked)

		var gone workspacesv1alpha1.Actor

		err := harness.client.Get(context.Background(), types.NamespacedName{Namespace: testNamespace, Name: testActorName}, &gone)
		assert.True(t, apierrors.IsNotFound(err))
	})

	t.Run("completes finalization when daemon Deployment is gone", func(t *testing.T) {
		t.Parallel()

		harness := newActorHarness(t, executorWorkspace(), daemonClientSecret(), availableDaemon())
		harness.reconcile()

		var deployment appsv1.Deployment
		require.NoError(t, harness.client.Get(context.Background(), types.NamespacedName{Namespace: testNamespace, Name: needyobj.DaemonName}, &deployment))
		require.NoError(t, harness.client.Delete(context.Background(), &deployment))

		require.NoError(t, harness.client.Delete(context.Background(), harness.actor()))

		harness.reconcile()

		var gone workspacesv1alpha1.Actor

		err := harness.client.Get(context.Background(), types.NamespacedName{Namespace: testNamespace, Name: testActorName}, &gone)
		assert.True(t, apierrors.IsNotFound(err))
	})
}
