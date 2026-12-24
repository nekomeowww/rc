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

// Package needy holds the needy Actor domain rules: the daemon, bridge, and
// runner Pod, Service, PVC, and NetworkPolicy specs, the daemon demand of a
// namespace, and the needy configuration resolved from the manager
// configuration. It is imported with the canonical alias needyobj, because
// pkg/needy already uses the name needy.
package needy

import (
	"time"

	"github.com/nekomeowww/rc/apis/kubernetes/metadata"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/pkg/needy"
)

// AnnotationCredentialRevoked records on an Actor that its runner's
// credential was revoked after its runner Pod ended.
const AnnotationCredentialRevoked = metadata.AnnotationNeedyCredentialRevoked

// ActorNeedsCredentialRevocation reports whether the Actor minted a runner
// credential that is not revoked yet.
func ActorNeedsCredentialRevocation(actor *workspacesv1alpha1.Actor) bool {
	return actor.Status.RunnerName != "" && actor.Annotations[AnnotationCredentialRevoked] == ""
}

// ActorNeedsDaemon reports whether the Actor needs its namespace's daemon
// now: a live Actor runs on it, a deleting one stops its run through it, and
// an ended one revokes its runner's credential through it.
func ActorNeedsDaemon(actor *workspacesv1alpha1.Actor) bool {
	return !actor.Status.Phase.IsTerminal() || actor.DeletionTimestamp != nil || ActorNeedsCredentialRevocation(actor)
}

// ActorLeaseUntil is the fixed deadline of the Actor's executor leases: the
// end of its maximum run once it started, or of its start grace before.
func ActorLeaseUntil(actor *workspacesv1alpha1.Actor, now time.Time) time.Time {
	maxRun := ActorMaxRunDuration(actor)
	if actor.Status.StartedAt != nil {
		return actor.Status.StartedAt.Add(maxRun)
	}

	created := actor.CreationTimestamp.Time
	if created.IsZero() {
		created = now
	}

	return created.Add(maxRun + ActorStartGrace)
}

// ActorStopReason says why rc must stop the Actor's live run at now, or is
// empty when the run may go on.
func ActorStopReason(actor *workspacesv1alpha1.Actor, run needy.Run, now time.Time) string {
	if actor.Status.StartedAt != nil && now.Sub(actor.Status.StartedAt.Time) >= ActorMaxRunDuration(actor) {
		return workspacesv1alpha1.ActorStopReasonMaxRunDuration
	}

	idle := actor.Spec.IdleTimeout
	if idle == nil || idle.Duration <= 0 {
		return ""
	}

	last := run.LastActivity
	if last.IsZero() && actor.Status.StartedAt != nil {
		last = actor.Status.StartedAt.Time
	}

	if !last.IsZero() && now.Sub(last) >= idle.Duration {
		return workspacesv1alpha1.ActorStopReasonIdle
	}

	return ""
}

// ActorRunOutcome is what a needy run record means for its Actor.
type ActorRunOutcome struct {
	Phase   workspacesv1alpha1.ActorPhase
	Reason  string
	Message string
}

// NewActorRunOutcome maps a run record, and the reason rc stopped it if it
// did, to the Actor's phase and the reason and message of its run.
func NewActorRunOutcome(run needy.Run, stopReason string) ActorRunOutcome {
	switch {
	case !run.IsTerminal():
		return ActorRunOutcome{
			Phase:   workspacesv1alpha1.ActorPhaseRunning,
			Reason:  workspacesv1alpha1.ActorReasonRunning,
			Message: "The needy run is live",
		}
	case run.IsFailed():
		return ActorRunOutcome{
			Phase:   workspacesv1alpha1.ActorPhaseFailed,
			Reason:  workspacesv1alpha1.ActorReasonRunFailed,
			Message: run.Failure,
		}
	case run.IsStopped() || stopReason != "":
		return ActorRunOutcome{
			Phase:   workspacesv1alpha1.ActorPhaseStopped,
			Reason:  workspacesv1alpha1.ActorReasonCompleted,
			Message: "The needy run was stopped",
		}
	case run.IsSucceeded():
		return ActorRunOutcome{
			Phase:   workspacesv1alpha1.ActorPhaseSucceeded,
			Reason:  workspacesv1alpha1.ActorReasonCompleted,
			Message: "The driving program exited",
		}
	default:
		return ActorRunOutcome{
			Phase:   workspacesv1alpha1.ActorPhaseFailed,
			Reason:  workspacesv1alpha1.ActorReasonRunFailed,
			Message: "The driving program exited with an error",
		}
	}
}
