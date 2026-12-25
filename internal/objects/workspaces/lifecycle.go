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
	"time"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
)

// IsSuspendedArchiveReason reports whether reason, a Ready reason, means the
// Workspace is suspended and its home volume is archiving or waits to retry.
func IsSuspendedArchiveReason(reason string) bool {
	switch workspacesv1alpha1.WorkspaceReason(reason) {
	case workspacesv1alpha1.WorkspaceReasonArchiving,
		workspacesv1alpha1.WorkspaceReasonArchiveFailed,
		workspacesv1alpha1.WorkspaceReasonArchiveConfigInvalid:
		return true
	default:
		return false
	}
}

const (
	TemporaryWorkspaceCleanupDelay = 5 * time.Minute
	TemporaryWorkspaceStartTimeout = 15 * time.Minute
	// WorkspaceStartTimeout is the least idle time a starting Workspace gets
	// before it is Ready, so a short idleTimeout does not cut a cold start
	// or a large archived-home restore.
	WorkspaceStartTimeout = time.Hour
)

// RecordRun starts the run clock at the first Ready of a run and clears it
// once suspension is confirmed. A runtime Pod restart within a run keeps it,
// so restarts cannot extend the maximum run.
func RecordRun(workspace *workspacesv1alpha1.Workspace, ready *metav1.Condition) {
	switch {
	case workspace.Spec.DesiredState == workspacesv1alpha1.WorkspaceDesiredStateSuspended:
		if ready != nil && ready.Status == metav1.ConditionFalse && ready.Reason == ReasonSuspended {
			workspace.Status.RunningSince = nil
		}
	case workspace.Status.RunningSince == nil && ready != nil && ready.Status == metav1.ConditionTrue:
		started := ready.LastTransitionTime
		workspace.Status.RunningSince = &started
	}
}

// WorkspaceDeadlines are the retention controller's next automatic actions.
// The same values drive RequeueAfter and status.lifecycle.
type WorkspaceDeadlines struct {
	IdleSuspendAt *time.Time
	DeleteAt      *time.Time
	// MaxRunSuspendAt is not blocked by active executions: it bounds work
	// that never goes idle.
	MaxRunSuspendAt *time.Time
	// Recheck bounds the wait when a deadline is not known yet.
	Recheck time.Duration
}

type LifecycleTimeouts struct {
	StartTimeout     time.Duration
	TempStartTimeout time.Duration
	TempCleanupDelay time.Duration
}

func DefaultLifecycleTimeouts() LifecycleTimeouts {
	return LifecycleTimeouts{
		StartTimeout:     WorkspaceStartTimeout,
		TempStartTimeout: TemporaryWorkspaceStartTimeout,
		TempCleanupDelay: TemporaryWorkspaceCleanupDelay,
	}
}

// LifecycleDeadlinesWithTimeouts is the single place that derives the automatic
// deadlines from persisted clocks. Active executions block every stage except
// the maximum run. Callers persist lastActivityTime, runningSince, and a legacy
// suspendedAt stamp first.
func LifecycleDeadlinesWithTimeouts(workspace *workspacesv1alpha1.Workspace, processes WorkspaceProcesses, timeouts LifecycleTimeouts) WorkspaceDeadlines {
	deadlines := idleAndDeleteDeadlines(workspace, processes, timeouts)
	deadlines.MaxRunSuspendAt = maxRunDeadline(workspace)

	return deadlines
}

// maxRunDeadline is when the current run reaches maxRunDuration.
func maxRunDeadline(workspace *workspacesv1alpha1.Workspace) *time.Time {
	if workspace.Spec.DesiredState == workspacesv1alpha1.WorkspaceDesiredStateSuspended ||
		workspace.Spec.MaxRunDuration == nil || workspace.Spec.MaxRunDuration.Duration <= 0 || workspace.Status.RunningSince == nil {
		return nil
	}

	deadline := workspace.Status.RunningSince.Add(workspace.Spec.MaxRunDuration.Duration)

	return &deadline
}

func idleAndDeleteDeadlines(workspace *workspacesv1alpha1.Workspace, processes WorkspaceProcesses, timeouts LifecycleTimeouts) WorkspaceDeadlines {
	if processes.Active > 0 {
		return WorkspaceDeadlines{}
	}

	switch {
	case workspace.Spec.IsTemporary():
		deadline := workspace.CreationTimestamp.Add(timeouts.TempStartTimeout)

		if processes.Any {
			// Fail closed until terminal status includes an authoritative completion
			// time; creation/Ready timestamps cannot measure the terminal grace period.
			if processes.LastCompletion == nil {
				return WorkspaceDeadlines{Recheck: timeouts.TempCleanupDelay}
			}

			deadline = processes.LastCompletion.Add(timeouts.TempCleanupDelay)
		}

		return WorkspaceDeadlines{DeleteAt: &deadline}
	case workspace.Spec.DesiredState == workspacesv1alpha1.WorkspaceDesiredStateSuspended:
		if !SuspendedDeletionEnabled(workspace) || workspace.Status.SuspendedAt == nil {
			return WorkspaceDeadlines{}
		}

		deadline := workspace.Status.SuspendedAt.Add(workspace.Spec.DeleteAfterSuspended.Duration)

		return WorkspaceDeadlines{DeleteAt: &deadline}
	case workspace.Spec.IdleTimeout == nil || workspace.Spec.IdleTimeout.Duration <= 0 || workspace.Status.LastActivityTime == nil:
		return WorkspaceDeadlines{}
	default:
		idle := workspace.Spec.IdleTimeout.Duration
		if workspaceStarting(workspace) {
			// A cold start (scheduling a node, pulling the image, attaching the
			// volume) is not idle time. Grant at least the start timeout so a
			// short idleTimeout cannot suspend a Workspace before it is ever
			// Ready; Ready=True restarts the idle clock.
			idle = max(idle, timeouts.StartTimeout)
		}

		deadline := workspace.Status.LastActivityTime.Add(idle)

		return WorkspaceDeadlines{IdleSuspendAt: &deadline}
	}
}

// workspaceStarting reports a Workspace that should run but is not Ready yet.
func workspaceStarting(workspace *workspacesv1alpha1.Workspace) bool {
	if workspace.Spec.DesiredState == workspacesv1alpha1.WorkspaceDesiredStateSuspended {
		return false
	}

	ready := meta.FindStatusCondition(workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)

	return ready == nil || ready.Status != metav1.ConditionTrue
}

// IsSuspendedConfirmed reports whether the runtime controller has confirmed
// suspension at the Workspace's current generation.
func IsSuspendedConfirmed(workspace *workspacesv1alpha1.Workspace) bool {
	if workspace.Spec.DesiredState != workspacesv1alpha1.WorkspaceDesiredStateSuspended {
		return false
	}

	ready := meta.FindStatusCondition(workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)

	return ready != nil &&
		ready.Status == metav1.ConditionFalse &&
		(ready.Reason == ReasonSuspended || IsSuspendedArchiveReason(ready.Reason)) &&
		ready.ObservedGeneration == workspace.Generation
}

// SuspendedDeletionEnabled requires the opt-in and a confirmed suspension at
// the current generation. Stopping and failures share Ready=False.
func SuspendedDeletionEnabled(workspace *workspacesv1alpha1.Workspace) bool {
	if workspace.Spec.DeleteAfterSuspended == nil || workspace.Spec.DeleteAfterSuspended.Duration <= 0 {
		return false
	}

	ready := meta.FindStatusCondition(workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)

	return ready != nil && ready.Status == metav1.ConditionFalse && ready.Reason == ReasonSuspended && ready.ObservedGeneration == workspace.Generation
}

// RequeueAfter returns the wait until the earliest pending deadline, or zero
// when no automatic action is scheduled. Due deadlines are acted on by the
// caller and are never requeued here.
func (d WorkspaceDeadlines) RequeueAfter(now time.Time) time.Duration {
	wait := d.Recheck

	for _, deadline := range []*time.Time{
		d.IdleSuspendAt,
		d.DeleteAt,
		d.MaxRunSuspendAt,
	} {
		if deadline == nil {
			continue
		}

		if remaining := deadline.Sub(now); remaining > 0 && (wait == 0 || remaining < wait) {
			wait = remaining
		}
	}

	return wait
}

// Status publishes the deadlines. API times have second precision, so round up:
// a published deadline never precedes the action, and an unchanged deadline
// compares equal after a round trip. The last automatic suspend reason is
// history, not a deadline, so it is carried over from previous.
func (d WorkspaceDeadlines) Status(active int32, previous *workspacesv1alpha1.WorkspaceLifecycleStatus) *workspacesv1alpha1.WorkspaceLifecycleStatus {
	status := &workspacesv1alpha1.WorkspaceLifecycleStatus{
		IdleSuspendAt:    CeilSecond(d.IdleSuspendAt),
		DeleteAt:         CeilSecond(d.DeleteAt),
		MaxRunSuspendAt:  CeilSecond(d.MaxRunSuspendAt),
		ActiveExecutions: active,
	}
	if previous != nil {
		status.LastAutomaticSuspendReason = previous.LastAutomaticSuspendReason
	}

	return status
}

func CeilSecond(t *time.Time) *metav1.Time {
	if t == nil {
		return nil
	}

	rounded := t.Truncate(time.Second)
	if rounded.Before(*t) {
		rounded = rounded.Add(time.Second)
	}

	stamp := metav1.NewTime(rounded.UTC())

	return &stamp
}
