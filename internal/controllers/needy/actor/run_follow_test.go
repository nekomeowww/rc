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
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	needyv1 "github.com/nekomeowww/rc/apis/sdk/go/needy/v1"
	needyobj "github.com/nekomeowww/rc/internal/objects/workspaces/needy"
	"github.com/nekomeowww/rc/pkg/needy"
)

func TestActorFollowsTheRunAndRevokesAfterThePodEnds(t *testing.T) {
	t.Parallel()

	harness := newActorHarness(t, executorWorkspace(), daemonClientSecret(), availableDaemon())
	harness.reconcile()

	exit := int32(0)
	harness.daemon.runs[testRunID] = needy.Run{
		ID:         testRunID,
		State:      needyv1.RunState_RUN_STATE_FINISHED,
		ActorState: needyv1.ActorState_ACTOR_STATE_EXITED,
		ExitCode:   &exit,
	}
	harness.reconcile()
	actor := harness.actor()
	assert.Equal(t, workspacesv1alpha1.ActorPhaseSucceeded, actor.Status.Phase)
	assert.Equal(t, "FINISHED", actor.Status.RunState)
	assert.Equal(t, "EXITED", actor.Status.ActorState)
	require.NotNil(t, actor.Status.CompletedAt)

	// While the runner Pod runs, its credential stays: a refused credential
	// makes the ephemeral runner exit with an error. The first revoke freed
	// the name before minting.
	harness.reconcile()
	assert.Equal(t, []string{testActorRunner}, harness.daemon.revoked)

	pod := harness.pod()
	pod.Status.Phase = corev1.PodSucceeded
	require.NoError(t, harness.client.Status().Update(context.Background(), pod))
	harness.reconcile()
	assert.Equal(t, []string{testActorRunner, testActorRunner}, harness.daemon.revoked)
	assert.Equal(t, testTrueValue, harness.actor().Annotations[needyobj.AnnotationCredentialRevoked])
}

func TestActorStopsAtMaxRunDuration(t *testing.T) {
	t.Parallel()

	harness := newActorHarness(t, executorWorkspace(), daemonClientSecret(), availableDaemon())
	harness.reconcile()

	harness.now = harness.now.Add(time.Hour)
	harness.reconcile()
	assert.Equal(t, []string{testRunID}, harness.daemon.stopped)
	assert.Equal(t, workspacesv1alpha1.ActorStopReasonMaxRunDuration, harness.actor().Status.StopReason)

	harness.daemon.runs[testRunID] = needy.Run{
		ID:    testRunID,
		State: needyv1.RunState_RUN_STATE_STOPPED,
	}
	harness.reconcile()
	assert.Equal(t, workspacesv1alpha1.ActorPhaseStopped, harness.actor().Status.Phase)
	assert.Len(t, harness.daemon.stopped, 1)
}

func TestActorStopsWhenIdle(t *testing.T) {
	t.Parallel()

	harness := newActorHarness(t, executorWorkspace(), daemonClientSecret(), availableDaemon())
	actor := harness.actor()
	actor.Spec.IdleTimeout = &metav1.Duration{Duration: 10 * time.Minute}
	require.NoError(t, harness.client.Update(context.Background(), actor))
	harness.reconcile()

	run := harness.daemon.runs[testRunID]
	run.LastActivity = harness.now.Add(5 * time.Minute)
	harness.daemon.runs[testRunID] = run
	harness.now = harness.now.Add(14 * time.Minute)
	harness.reconcile()
	assert.Empty(t, harness.daemon.stopped)

	harness.now = harness.now.Add(time.Minute)
	harness.reconcile()
	assert.Equal(t, []string{testRunID}, harness.daemon.stopped)
	assert.Equal(t, workspacesv1alpha1.ActorStopReasonIdle, harness.actor().Status.StopReason)
}
