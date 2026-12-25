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

package workspacectrl

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/nekomeowww/rc/internal/managerconfig"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	processwire "github.com/nekomeowww/rc/internal/common/process"
	"github.com/nekomeowww/rc/internal/k8s/podspec"
	"github.com/nekomeowww/rc/internal/models/workspaceexecs"
	workspacesmodel "github.com/nekomeowww/rc/internal/models/workspaces"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// runtimeActivityTimeout bounds the activity query at an idle deadline so an
// unresponsive runtime cannot hold the Workspace worker.
const runtimeActivityTimeout = 15 * time.Second

// ExecutorLeasesPhase is the ExecutorLeases housekeeping phase: it sweeps
// executor leases and wakes an idle-suspended Workspace a lease needs.
type ExecutorLeasesPhase struct{}

// NewExecutorLeasesPhaseParams are the dependencies of ExecutorLeasesPhase: it has none.
type NewExecutorLeasesPhaseParams struct{}

// NewExecutorLeasesPhase returns the constructor of ExecutorLeasesPhase.
func NewExecutorLeasesPhase() func(NewExecutorLeasesPhaseParams) (*ExecutorLeasesPhase, error) {
	return func(NewExecutorLeasesPhaseParams) (*ExecutorLeasesPhase, error) {
		return &ExecutorLeasesPhase{}, nil
	}
}

// Act sweeps expired executor leases and wakes a Workspace
// that an idle suspension stopped and an executor lease now needs. It runs
// before the Suspended phase, so a pass that wakes the Workspace does not
// first stop its runtime.
func (p *ExecutorLeasesPhase) Act(state *workspaceState) (reconcilex.Observation, error) {
	raw, now := state.raw(), state.Now()

	expired, leaseExpiry, err := workspacesmodel.FindExpiredExecutorLeases(state, state.Kube().Client(), raw, now)
	if err != nil {
		return reconcilex.Observation{}, err
	}

	state.leaseExpiry = leaseExpiry

	if len(expired) > 0 {
		err = state.PatchObject(func(ws *workspacesv1alpha1.Workspace) { workspacesmodel.RemoveExecutorLeases(ws, expired) })
		if err != nil {
			return reconcilex.Observation{}, fmt.Errorf("sweep executor leases: %w", err)
		}
	}

	if !leaseExpiry.IsZero() && workspacesmodel.CanWakeExecutor(raw) {
		// The lifecycle owner alone changes desiredState; the optimistic lock
		// serializes the wake against a concurrent suspension.
		err = state.PatchObject(func(ws *workspacesv1alpha1.Workspace) {
			ws.Spec.DesiredState = workspacesv1alpha1.WorkspaceDesiredStateRunning
			delete(ws.Annotations, workspacesmodel.IdleGenerationAnnotation)
		})
		if err != nil {
			return reconcilex.Observation{}, fmt.Errorf("wake executor Workspace: %w", err)
		}

		state.woken = true
	}

	return reconcilex.Observation{}, nil
}

// RetentionPhase is the Retention housekeeping phase: the activity clocks
// and the automatic suspension and deletion of the Workspace.
type RetentionPhase struct {
	activity workspaceobj.ActivityReader
}

// NewRetentionPhaseParams are the dependencies of RetentionPhase.
type NewRetentionPhaseParams struct {
	// Activity reads the work a running supervisor recorded. It is asked only
	// at an idle deadline. Nil disables the check.
	Activity workspaceobj.ActivityReader
}

// NewRetentionPhase returns the constructor of RetentionPhase.
func NewRetentionPhase() func(params NewRetentionPhaseParams) (*RetentionPhase, error) {
	return func(params NewRetentionPhaseParams) (*RetentionPhase, error) {
		return &RetentionPhase{
			activity: params.Activity,
		}, nil
	}
}

// Act applies the retention policy: it keeps the activity clocks
// in status and suspends or deletes the Workspace at its deadlines. It runs
// after every condition is observed, so it reads the Ready this pass
// derives.
func (p *RetentionPhase) Act(state *workspaceState) (reconcilex.Observation, error) {
	raw, now, leaseExpiry := state.raw(), state.Now(), state.leaseExpiry
	state.projectReady()

	if state.woken {
		return reconcilex.Observation{}, nil
	}

	processes := workspaceobj.WorkspaceProcesses{
		Active:         int32(state.processes.Active),
		Any:            state.processes.Any,
		LastCompletion: state.processes.LastCompletion,
	}
	deadlines := recordActivity(raw, processes, now, leaseExpiry, state.timeouts)

	// A fence left closed by an interrupted deletion reopens; deleteExpired
	// closes it again when the deadline still applies.
	raw.Status.ExecutionAdmissionClosed = false

	switch {
	case deadlines.MaxRunSuspendAt != nil && !now.Before(*deadlines.MaxRunSuspendAt):
		// The maximum run ignores activity: stop running executions so the
		// Suspended phase, which waits for them, can stop compute.
		err := state.stopExecutions()
		if err != nil {
			return reconcilex.Observation{}, err
		}

		return reconcilex.Observation{}, state.requestSuspension(workspacesv1alpha1.WorkspaceAutomaticSuspendMaxRunDuration)

	case deadlines.IdleSuspendAt != nil && !now.Before(*deadlines.IdleSuspendAt):
		postponedUntil, err := p.postponeForRuntimeActivity(state)
		if err != nil {
			return reconcilex.Observation{}, err
		}

		if !postponedUntil.IsZero() {
			state.RequeueAt(postponedUntil)
			return reconcilex.Observation{}, nil
		}

		return reconcilex.Observation{}, state.requestSuspension(workspacesv1alpha1.WorkspaceAutomaticSuspendIdle)

	case deadlines.DeleteAt != nil && !now.Before(*deadlines.DeleteAt):
		return reconcilex.Observation{}, state.deleteExpired()

	default:
		if wait := deadlines.RequeueAfter(now); wait > 0 {
			// NOTICE: retention deadlines are points in time that no watch
			// reports.
			state.RequeueAt(now.Add(wait))
		}
	}

	return reconcilex.Observation{}, nil
}

// projectReady sets, in memory, the Ready condition this pass derives, so
// retention and metrics read the same Ready the runner writes.
func (s *workspaceState) projectReady() {
	conds := &s.raw().Status.Conditions
	ready := workspaceConditions.DeriveReady(*conds, s.Generation(), true, nil)
	ready.LastTransitionTime = metav1.NewTime(s.Now())
	meta.SetStatusCondition(conds, ready)
}

// lifecycleTimeouts returns the lifecycle timeouts of the current manager
// config, or the defaults without one. The config is hot-reloaded, so a pass
// reads it once, in newState.
func lifecycleTimeouts(config *managerconfig.Store) workspaceobj.LifecycleTimeouts {
	timeouts := workspaceobj.DefaultLifecycleTimeouts()
	if config == nil {
		return timeouts
	}

	snap := config.Current()
	if snap == nil {
		return timeouts
	}

	lc := snap.Config.Lifecycle
	if lc.WorkspaceStartTimeout != nil && lc.WorkspaceStartTimeout.Duration > 0 {
		timeouts.StartTimeout = lc.WorkspaceStartTimeout.Duration
	}

	if lc.TemporaryWorkspaceStartTimeout != nil && lc.TemporaryWorkspaceStartTimeout.Duration > 0 {
		timeouts.TempStartTimeout = lc.TemporaryWorkspaceStartTimeout.Duration
	}

	if lc.TemporaryWorkspaceCleanupDelay != nil && lc.TemporaryWorkspaceCleanupDelay.Duration > 0 {
		timeouts.TempCleanupDelay = lc.TemporaryWorkspaceCleanupDelay.Duration
	}

	return timeouts
}

// recordActivity keeps the activity clocks in status, so a controller
// restart does not reset the idle or deletion window, and returns the
// deadlines they set.
func recordActivity(
	ws *workspacesv1alpha1.Workspace,
	processes workspaceobj.WorkspaceProcesses,
	now time.Time,
	leaseExpiry time.Time,
	timeouts workspaceobj.LifecycleTimeouts,
) workspaceobj.WorkspaceDeadlines {
	previousLifecycle := ws.Status.Lifecycle
	active := processes.Active > 0

	activity := ws.CreationTimestamp.Time
	if previous := ws.Status.LastActivityTime; previous != nil && previous.After(activity) {
		activity = previous.Time
	}

	ready := meta.FindStatusCondition(ws.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
	if ready != nil && ready.Status == metav1.ConditionTrue && ready.LastTransitionTime.After(activity) {
		activity = ready.LastTransitionTime.Time
	}

	if completion := processes.LastCompletion; completion != nil && completion.After(activity) {
		activity = completion.Time
	}

	workspaceobj.RecordRun(ws, ready)

	if ws.Status.SuspendedAt != nil && (ws.Spec.DesiredState != workspacesv1alpha1.WorkspaceDesiredStateSuspended || active ||
		(ready != nil && (ready.Status == metav1.ConditionTrue || ready.Reason == workspaceobj.ReasonStopping))) {
		ws.Status.SuspendedAt = nil
		activity = now
	}

	if activity.IsZero() {
		activity = now
	}

	if !ws.Status.LastActivityTime.Equal(&metav1.Time{Time: activity}) {
		stamp := metav1.NewTime(activity)
		ws.Status.LastActivityTime = &stamp
	}

	// Stamp SuspendedAt once suspension is confirmed at the current
	// generation, so a confirmed suspension keeps its own durable clock.
	if !active && !ws.Spec.IsTemporary() && ws.Status.SuspendedAt == nil && workspaceobj.IsSuspendedConfirmed(ws) {
		stamp := metav1.NewTime(now)
		ws.Status.SuspendedAt = &stamp
	}

	deadlines := workspaceobj.LifecycleDeadlinesWithTimeouts(ws, processes, timeouts)
	if !leaseExpiry.IsZero() && ws.Spec.DesiredState != workspacesv1alpha1.WorkspaceDesiredStateSuspended {
		deadlines.IdleSuspendAt = nil
		deadlines.Recheck = leaseExpiry.Sub(now)
	}

	ws.Status.Lifecycle = deadlines.Status(processes.Active, previousLifecycle)

	return deadlines
}

func recordPostponedIdle(ws *workspacesv1alpha1.Workspace, activityTime, deadline time.Time) {
	stamp := metav1.NewTime(activityTime)
	ws.Status.LastActivityTime = &stamp

	if ws.Status.Lifecycle != nil {
		ws.Status.Lifecycle.IdleSuspendAt = workspaceobj.CeilSecond(&deadline)
	}
}

// postponeForRuntimeActivity asks the running supervisor, at the idle
// deadline, for work it recorded since the last activity. It returns the new
// idle deadline, or zero to suspend now.
func (p *RetentionPhase) postponeForRuntimeActivity(state *workspaceState) (time.Time, error) {
	ws, pod, now := state.raw(), state.ws.Pod, state.Now()
	if p.activity == nil || ws.Spec.IdleTimeout == nil || !state.podOwned() ||
		pod.Status.Phase != corev1.PodRunning || !pod.DeletionTimestamp.IsZero() {
		return time.Time{}, nil
	}

	platform, err := podspec.FromPod(pod)
	if err != nil {
		return time.Time{}, fmt.Errorf("resolve runtime platform for activity: %w", err)
	}

	queryCtx, cancel := context.WithTimeout(state, runtimeActivityTimeout)
	defer cancel()

	activity, err := p.activity.LastActivity(queryCtx, platform.ProcessTarget(ws.Namespace, pod.Name, workspaceobj.RuntimeContainerName))
	if err != nil {
		if errors.Is(err, processwire.ErrActivityUnsupported) {
			return time.Time{}, nil
		}

		// NOTICE: an unreadable supervisor postpones the suspension by one
		// idle timeout, recorded in status, rather than suspending work it
		// cannot see. The deadline is a point in time no watch reports.
		deadline := now.Add(ws.Spec.IdleTimeout.Duration)
		recordPostponedIdle(ws, now, deadline)
		logf.FromContext(state).Info("Postponed idle Workspace suspension: runtime activity could not be read", "name", ws.Name, "idleSuspendAt", deadline, "error", err.Error())

		return deadline, nil
	}

	if activity.LastActivity == nil || ws.Status.LastActivityTime == nil || !activity.LastActivity.After(ws.Status.LastActivityTime.Time) {
		return time.Time{}, nil
	}

	deadline := activity.LastActivity.Add(ws.Spec.IdleTimeout.Duration)
	if !deadline.After(now) {
		return time.Time{}, nil
	}

	recordPostponedIdle(ws, *activity.LastActivity, deadline)
	logf.FromContext(state).V(1).Info("Postponed idle Workspace suspension for runtime activity", "name", ws.Name, "idleSuspendAt", deadline)

	return deadline, nil
}

// requestSuspension sets desiredState=Suspended with an optimistic lock. An
// idle suspension records, in the same write, the generation that may wake
// the Workspace again.
func (s *workspaceState) requestSuspension(reason string) error {
	err := s.PatchObject(func(ws *workspacesv1alpha1.Workspace) {
		if ws.Annotations == nil {
			ws.Annotations = make(map[string]string)
		}

		delete(ws.Annotations, workspacesmodel.IdleGenerationAnnotation)

		if reason == workspacesv1alpha1.WorkspaceAutomaticSuspendIdle {
			ws.Annotations[workspacesmodel.IdleGenerationAnnotation] = strconv.FormatInt(ws.Generation+1, 10)
		}

		ws.Spec.DesiredState = workspacesv1alpha1.WorkspaceDesiredStateSuspended
	})
	if err != nil {
		return fmt.Errorf("suspend Workspace: %w", err)
	}

	raw := s.raw()
	if raw.Status.Lifecycle == nil {
		raw.Status.Lifecycle = &workspacesv1alpha1.WorkspaceLifecycleStatus{}
	}

	raw.Status.Lifecycle.LastAutomaticSuspendReason = reason
	logf.FromContext(s).Info("Requested automatic Workspace suspension", "name", raw.Name, "reason", reason)

	return nil
}

func (s *workspaceState) stopExecutions() error {
	for index := range s.execs {
		process := s.execs[index].DeepCopy()
		if process.Status.Phase.Terminal() || process.Spec.DesiredState == workspacesv1alpha1.WorkspaceExecDesiredStateStopped {
			continue
		}

		before := process.DeepCopy()
		process.Spec.DesiredState = workspacesv1alpha1.WorkspaceExecDesiredStateStopped

		err := s.Kube().Client().Patch(s, process, client.MergeFrom(before))
		if err != nil && !apierrors.IsNotFound(err) {
			return fmt.Errorf("stop WorkspaceExec %s: %w", process.Name, err)
		}

		logf.FromContext(s).Info("Stopped WorkspaceExec at the Workspace maximum run duration", "name", process.Name, "workspace", s.raw().Name)
	}

	return nil
}

// deleteExpired deletes a Workspace whose retention expired. Execution
// admission closes first, so no WorkspaceExec can be admitted between the
// final scan and the delete.
func (s *workspaceState) deleteExpired() error {
	raw := s.raw()
	raw.Status.ExecutionAdmissionClosed = true

	// NOTICE: the admission fence must be persisted before the live scan of
	// active WorkspaceExecs, or an execution admitted between the scan and
	// the delete would run in a deleted Workspace. A crash after this write
	// leaves the fence closed; the next pass reopens it unless the deadline
	// still applies.
	err := s.WriteAhead("execution admission fence")
	if err != nil {
		return err
	}

	err = workspacesmodel.ConfirmAdmissionClosed(s, s.Kube().LiveReader(), raw)
	if err != nil {
		return err
	}

	// NOTICE: a live list, because deleting the Workspace cannot be undone and
	// the cache may not show a WorkspaceExec admitted just before the fence.
	summary, err := workspaceexecs.SummarizeLiveForWorkspace(s, s.Kube().LiveReader(), raw)
	if err != nil {
		return err
	}

	if summary.Active > 0 {
		raw.Status.ExecutionAdmissionClosed = false
		return nil
	}

	// Keep the closed fence's ResourceVersion and UID preconditions.
	uid, resourceVersion := raw.UID, raw.ResourceVersion

	err = s.Kube().Client().Delete(s, raw.DeepCopy(), client.Preconditions{UID: &uid, ResourceVersion: &resourceVersion})
	if err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("delete expired Workspace: %w", err)
	}

	logf.FromContext(s).Info("Requested expired Workspace deletion", "name", raw.Name)

	return nil
}

// HistoryPruningPhase is the HistoryPruning housekeeping phase: it applies
// the execution retention policy to each running supervisor's history.
type HistoryPruningPhase struct {
	history *workspaceobj.HistoryRetention
}

// NewHistoryPruningPhaseParams are the dependencies of HistoryPruningPhase.
type NewHistoryPruningPhaseParams struct {
	// History prunes the finished process records of a supervisor.
	History *workspaceobj.HistoryRetention
}

// NewHistoryPruningPhase returns the constructor of HistoryPruningPhase.
func NewHistoryPruningPhase() func(params NewHistoryPruningPhaseParams) (*HistoryPruningPhase, error) {
	return func(params NewHistoryPruningPhaseParams) (*HistoryPruningPhase, error) {
		if params.History == nil {
			return nil, errors.New("the HistoryPruning phase needs History")
		}

		return &HistoryPruningPhase{
			history: params.History,
		}, nil
	}
}

// Act applies the execution retention policy to the history the
// running supervisor keeps.
func (p *HistoryPruningPhase) Act(state *workspaceState) (reconcilex.Observation, error) {
	raw := state.raw()

	if wait := p.history.Sync(state, raw, raw.Status.PodName, raw.Spec.ExecutionRetention); wait > 0 {
		// NOTICE: history is pruned on a schedule; the supervisor reports no
		// event when a record ages out.
		state.RequeueAt(state.Now().Add(wait))
	}

	return reconcilex.Observation{}, nil
}
