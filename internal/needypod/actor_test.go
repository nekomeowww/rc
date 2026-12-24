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

package needypod

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	needyv1 "github.com/nekomeowww/rc/apis/sdk/go/needy/v1"
	"github.com/nekomeowww/rc/pkg/needy"
)

func TestActorStopReason(t *testing.T) {
	t.Parallel()

	started := time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC)
	actor := func(idle time.Duration) *workspacesv1alpha1.Actor {
		a := &workspacesv1alpha1.Actor{
			Spec: workspacesv1alpha1.ActorSpec{
				MaxRunDuration: &metav1.Duration{Duration: time.Hour},
			},
			Status: workspacesv1alpha1.ActorStatus{
				StartedAt: &metav1.Time{Time: started},
			},
		}
		if idle > 0 {
			a.Spec.IdleTimeout = &metav1.Duration{Duration: idle}
		}

		return a
	}

	t.Run("stops at the maximum run duration", func(t *testing.T) {
		t.Parallel()

		assert.Equal(t, workspacesv1alpha1.ActorStopReasonMaxRunDuration, ActorStopReason(actor(0), needy.Run{}, started.Add(time.Hour)))
		assert.Empty(t, ActorStopReason(actor(0), needy.Run{}, started.Add(59*time.Minute)))
	})

	t.Run("stops when idle since the last activity", func(t *testing.T) {
		t.Parallel()

		run := needy.Run{LastActivity: started.Add(5 * time.Minute)}
		assert.Empty(t, ActorStopReason(actor(10*time.Minute), run, started.Add(14*time.Minute)))
		assert.Equal(t, workspacesv1alpha1.ActorStopReasonIdle, ActorStopReason(actor(10*time.Minute), run, started.Add(15*time.Minute)))
	})

	t.Run("counts idleness from the start without activity", func(t *testing.T) {
		t.Parallel()

		assert.Equal(t, workspacesv1alpha1.ActorStopReasonIdle, ActorStopReason(actor(10*time.Minute), needy.Run{}, started.Add(10*time.Minute)))
	})
}

func TestActorRunOutcome(t *testing.T) {
	t.Parallel()

	exit := int32(0)

	for _, tc := range []struct {
		name       string
		run        needy.Run
		stopReason string
		phase      workspacesv1alpha1.ActorPhase
		reason     string
	}{
		{
			name:   "a live run is Running",
			run:    needy.Run{State: needyv1.RunState_RUN_STATE_RUNNING},
			phase:  workspacesv1alpha1.ActorPhaseRunning,
			reason: workspacesv1alpha1.ActorReasonRunning,
		},
		{
			name:   "a failed run is Failed",
			run:    needy.Run{State: needyv1.RunState_RUN_STATE_FAILED, Failure: "boom"},
			phase:  workspacesv1alpha1.ActorPhaseFailed,
			reason: workspacesv1alpha1.ActorReasonRunFailed,
		},
		{
			name:   "a stopped run is Stopped",
			run:    needy.Run{State: needyv1.RunState_RUN_STATE_STOPPED},
			phase:  workspacesv1alpha1.ActorPhaseStopped,
			reason: workspacesv1alpha1.ActorReasonCompleted,
		},
		{
			name:       "a run that rc stopped is Stopped",
			run:        needy.Run{State: needyv1.RunState_RUN_STATE_FINISHED, ExitCode: &exit},
			stopReason: workspacesv1alpha1.ActorStopReasonIdle,
			phase:      workspacesv1alpha1.ActorPhaseStopped,
			reason:     workspacesv1alpha1.ActorReasonCompleted,
		},
		{
			name:   "a run whose program exited 0 is Succeeded",
			run:    needy.Run{State: needyv1.RunState_RUN_STATE_FINISHED, ExitCode: &exit},
			phase:  workspacesv1alpha1.ActorPhaseSucceeded,
			reason: workspacesv1alpha1.ActorReasonCompleted,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			outcome := NewActorRunOutcome(tc.run, tc.stopReason)
			assert.Equal(t, tc.phase, outcome.Phase)
			assert.Equal(t, tc.reason, outcome.Reason)
		})
	}
}

func TestActorNeedsCredentialRevocation(t *testing.T) {
	t.Parallel()

	t.Run("an Actor without a runner has nothing to revoke", func(t *testing.T) {
		t.Parallel()

		assert.False(t, ActorNeedsCredentialRevocation(&workspacesv1alpha1.Actor{}))
	})

	t.Run("a runner credential is revoked once", func(t *testing.T) {
		t.Parallel()

		actor := &workspacesv1alpha1.Actor{
			Status: workspacesv1alpha1.ActorStatus{
				RunnerName: "actor-1",
			},
		}
		assert.True(t, ActorNeedsCredentialRevocation(actor))

		actor.Annotations = map[string]string{
			AnnotationCredentialRevoked: "true",
		}
		assert.False(t, ActorNeedsCredentialRevocation(actor))
	})
}

func TestActorNeedsDaemon(t *testing.T) {
	t.Parallel()

	now := metav1.Now()

	assert.True(t, ActorNeedsDaemon(&workspacesv1alpha1.Actor{}), "a live Actor")
	assert.True(t, ActorNeedsDaemon(&workspacesv1alpha1.Actor{
		DeletionTimestamp: &now,
		Status: workspacesv1alpha1.ActorStatus{
			Phase: workspacesv1alpha1.ActorPhaseFailed,
		},
	}), "a deleting Actor stops its run")
	assert.False(t, ActorNeedsDaemon(&workspacesv1alpha1.Actor{
		Status: workspacesv1alpha1.ActorStatus{
			Phase: workspacesv1alpha1.ActorPhaseFailed,
		},
	}), "an ended Actor with nothing to revoke")
}

func TestActorLeaseUntil(t *testing.T) {
	t.Parallel()

	created := time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC)
	actor := &workspacesv1alpha1.Actor{
		CreationTimestamp: metav1.Time{Time: created},
		Spec: workspacesv1alpha1.ActorSpec{
			MaxRunDuration: &metav1.Duration{Duration: time.Hour},
		},
	}

	assert.Equal(t, created.Add(time.Hour+ActorStartGrace), ActorLeaseUntil(actor, created))

	started := created.Add(time.Minute)
	actor.Status.StartedAt = &metav1.Time{Time: started}
	assert.Equal(t, started.Add(time.Hour), ActorLeaseUntil(actor, created))
}
