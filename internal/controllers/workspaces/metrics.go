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
	"context"
	"fmt"
	"sync"
	"time"

	"go.opentelemetry.io/otel/metric"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/metrics"
)

const reasonProvisioning = "Provisioning"

// RegisterWorkspaceMetricsObserver registers an OpenTelemetry observable gauge
// callback that lists Workspaces from the controller-runtime Informer cache
// (reader) and aggregates them into low-cardinality metrics.
func RegisterWorkspaceMetricsObserver(
	reader client.Reader,
	wm *metrics.WorkspaceMetrics,
) (metric.Registration, error) {
	return wm.RegisterWorkspaceObserver(func(ctx context.Context) ([]metrics.WorkspaceSnapshot, error) {
		list := new(workspacesv1alpha1.WorkspaceList)

		err := reader.List(ctx, list)
		if err != nil {
			return nil, fmt.Errorf("list: %w", err)
		}

		snapshots := make([]metrics.WorkspaceSnapshot, 0, len(list.Items))
		for i := range list.Items {
			snapshots = append(snapshots, workspaceSnapshot(&list.Items[i]))
		}

		return snapshots, nil
	})
}

func workspaceSnapshot(ws *workspacesv1alpha1.Workspace) metrics.WorkspaceSnapshot {
	// TODO: populate metrics.WorkspaceModeShared when shared/pooled Workspace
	// runtimes are added; today every Workspace runs in a dedicated runtime Pod.
	snap := metrics.WorkspaceSnapshot{
		Phase:                workspaceMetricPhase(ws),
		Mode:                 metrics.WorkspaceModeDedicated,
		SecretCount:          int64(len(ws.Spec.SecretRefs)),
		CredentialCount:      int64(len(ws.Spec.CredentialRefs)),
		AgentCredentialCount: int64(len(ws.Spec.AgentCredentialRefs)),
	}

	if ws.Spec.Resources.Limits != nil {
		if cpu := ws.Spec.Resources.Limits.Cpu(); cpu != nil && !cpu.IsZero() {
			snap.CPULimitCores = cpu.AsApproximateFloat64()
		}

		if mem := ws.Spec.Resources.Limits.Memory(); mem != nil && !mem.IsZero() {
			snap.MemoryLimitBytes = mem.Value()
		}
	}

	if ws.Spec.Resources.Requests != nil {
		if cpu := ws.Spec.Resources.Requests.Cpu(); cpu != nil && !cpu.IsZero() {
			snap.CPURequestCores = cpu.AsApproximateFloat64()
		}

		if mem := ws.Spec.Resources.Requests.Memory(); mem != nil && !mem.IsZero() {
			snap.MemoryRequestBytes = mem.Value()
		}
	}

	if ws.Spec.Storage != nil && !ws.Spec.Storage.Size.IsZero() {
		snap.StorageLimitBytes = ws.Spec.Storage.Size.Value()
	}

	if ws.Status.Lifecycle != nil {
		snap.ActiveExecutions = int64(ws.Status.Lifecycle.ActiveExecutions)
	}

	if len(ws.Spec.Mounts) > 0 {
		snap.Mounts = make([]metrics.MountSnapshot, 0, len(ws.Spec.Mounts))

		for _, mount := range ws.Spec.Mounts {
			switch {
			case mount.WorktreeRef != nil:
				snap.Mounts = append(snap.Mounts, metrics.MountSnapshot{
					Type:     metrics.MountTypeWorktree,
					ReadOnly: mount.ReadOnly,
				})
			case mount.RepositoryRef != nil:
				snap.Mounts = append(snap.Mounts, metrics.MountSnapshot{
					Type:     metrics.MountTypeRepository,
					ReadOnly: mount.ReadOnly,
				})
			}
		}
	}

	return snap
}

func workspaceMetricPhase(ws *workspacesv1alpha1.Workspace) string {
	if !ws.DeletionTimestamp.IsZero() {
		return metrics.WorkspacePhaseDeleting
	}

	ready := meta.FindStatusCondition(ws.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
	if ready != nil && ready.Status == metav1.ConditionTrue {
		return metrics.WorkspacePhaseRunning
	}

	if ready != nil && ready.Reason == reasonSuspended {
		return metrics.WorkspacePhaseSuspended
	}

	if ws.Spec.DesiredState == workspacesv1alpha1.WorkspaceDesiredStateSuspended {
		if ready != nil && (ready.Reason == "Stopping" || ready.Reason == reasonUnmounting || ready.Reason == "ActiveProcesses") {
			return metrics.WorkspacePhaseSuspending
		}

		return metrics.WorkspacePhaseSuspended
	}

	if meta.IsStatusConditionTrue(ws.Status.Conditions, workspacesv1alpha1.WorkspaceConditionDegraded) {
		return metrics.WorkspacePhaseDegraded
	}

	if ready == nil {
		return metrics.WorkspacePhasePending
	}

	switch ready.Reason {
	case reasonStarting, reasonProvisioning, "Replacing", reasonUnmounting:
		return metrics.WorkspacePhaseStarting
	case workspacesv1alpha1.WorkspaceReasonUnschedulable,
		workspacesv1alpha1.WorkspaceReasonAdmissionRejected,
		workspacesv1alpha1.WorkspaceReasonRuntimeTerminal,
		reasonInitializationFailed,
		reasonNotReady,
		"RuntimePodConflict",
		workspacesv1alpha1.ReasonVolumeClaimConflict,
		workspacesv1alpha1.ReasonVolumeClaimLost,
		workspacesv1alpha1.ReasonWaitForFirstConsumerUnsupported:
		return metrics.WorkspacePhaseDegraded
	default:
		return metrics.WorkspacePhasePending
	}
}

type startAttempt struct {
	kind             string
	startedAt        time.Time
	generation       int64
	recordedFailures map[string]struct{}
}

type suspendAttempt struct {
	startedAt  time.Time
	generation int64
}

// workspaceMetricsTracker keeps lightweight in-memory transition timestamps
// keyed by Workspace NamespacedName so start and suspend durations can be
// measured accurately across reconcile loops. Its zero value is ready to use.
type workspaceMetricsTracker struct {
	mu       sync.Mutex
	starts   map[types.NamespacedName]startAttempt
	suspends map[types.NamespacedName]suspendAttempt
}

func (t *workspaceMetricsTracker) markStart(key types.NamespacedName, kind string, startedAt time.Time, generation int64) {
	t.mu.Lock()
	defer t.mu.Unlock()

	if t.starts == nil {
		t.starts = make(map[types.NamespacedName]startAttempt)
	}

	if existing, ok := t.starts[key]; ok && existing.generation == generation && existing.kind == kind {
		return
	}

	t.starts[key] = startAttempt{
		kind:       kind,
		startedAt:  startedAt,
		generation: generation,
	}
}

func (t *workspaceMetricsTracker) peekStart(key types.NamespacedName) (startAttempt, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()

	a, ok := t.starts[key]

	return a, ok
}

// markStartFailure records errType on an active start attempt and returns
// (attempt, true) on the first occurrence for that error type, or (zero, false)
// if already recorded or no start attempt is tracked.
func (t *workspaceMetricsTracker) markStartFailure(key types.NamespacedName, errType string) (startAttempt, bool, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()

	a, ok := t.starts[key]
	if !ok {
		return startAttempt{}, false, false
	}

	if a.recordedFailures == nil {
		a.recordedFailures = make(map[string]struct{})
	}

	if _, seen := a.recordedFailures[errType]; seen {
		return a, true, false
	}

	a.recordedFailures[errType] = struct{}{}
	t.starts[key] = a

	return a, true, true
}

func (t *workspaceMetricsTracker) popStart(key types.NamespacedName) (startAttempt, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()

	a, ok := t.starts[key]
	if ok {
		delete(t.starts, key)
	}

	return a, ok
}

func (t *workspaceMetricsTracker) clearStart(key types.NamespacedName) {
	t.mu.Lock()
	defer t.mu.Unlock()

	delete(t.starts, key)
}

func (t *workspaceMetricsTracker) markSuspend(key types.NamespacedName, startedAt time.Time, generation int64) {
	t.mu.Lock()
	defer t.mu.Unlock()

	if t.suspends == nil {
		t.suspends = make(map[types.NamespacedName]suspendAttempt)
	}

	if existing, ok := t.suspends[key]; ok && existing.generation == generation {
		return
	}

	t.suspends[key] = suspendAttempt{
		startedAt:  startedAt,
		generation: generation,
	}
}

func (t *workspaceMetricsTracker) popSuspend(key types.NamespacedName) (suspendAttempt, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()

	a, ok := t.suspends[key]
	if ok {
		delete(t.suspends, key)
	}

	return a, ok
}

func (t *workspaceMetricsTracker) delete(key types.NamespacedName) {
	t.mu.Lock()
	defer t.mu.Unlock()

	delete(t.starts, key)
	delete(t.suspends, key)
}

type workspaceStatusSnapshot struct {
	ready              *metav1.Condition
	suspendedAt        *metav1.Time
	runningSince       *metav1.Time
	observedGeneration int64
}

func captureWorkspaceStatusSnapshot(ws *workspacesv1alpha1.Workspace) workspaceStatusSnapshot {
	snap := workspaceStatusSnapshot{
		observedGeneration: ws.Status.ObservedGeneration,
	}

	if cond := meta.FindStatusCondition(ws.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady); cond != nil {
		copied := *cond
		snap.ready = &copied
	}

	if ws.Status.SuspendedAt != nil {
		copied := *ws.Status.SuspendedAt
		snap.suspendedAt = &copied
	}

	if ws.Status.RunningSince != nil {
		copied := *ws.Status.RunningSince
		snap.runningSince = &copied
	}

	return snap
}

func (r *WorkspaceReconciler) recordWorkspaceTransition(
	ctx context.Context,
	key types.NamespacedName,
	before workspaceStatusSnapshot,
	after *workspacesv1alpha1.Workspace,
	readyStatus metav1.ConditionStatus,
	reason string,
	generation int64,
	now time.Time,
) {
	if r.Metrics == nil {
		return
	}

	desiredSuspended := after.Spec.DesiredState == workspacesv1alpha1.WorkspaceDesiredStateSuspended

	// Resuming from a confirmed suspension: record how long it stayed suspended
	// and mark the beginning of the resume start attempt.
	wasSuspended := before.suspendedAt != nil ||
		(before.ready != nil && (before.ready.Reason == reasonSuspended || isSuspendedArchiveReason(before.ready.Reason)))
	if wasSuspended && !desiredSuspended && reason != reasonSuspended {
		switch {
		case before.suspendedAt != nil:
			r.Metrics.RecordStateDuration(ctx, metrics.WorkspaceStateSuspended, now.Sub(before.suspendedAt.Time))
		case before.ready != nil && !before.ready.LastTransitionTime.IsZero():
			r.Metrics.RecordStateDuration(ctx, metrics.WorkspaceStateSuspended, now.Sub(before.ready.LastTransitionTime.Time))
		}

		r.metricsTracker.markStart(key, metrics.WorkspaceStartKindResume, now, after.Generation)
	}

	if !desiredSuspended {
		r.recordWorkspaceStartOnset(key, before, after, readyStatus, reason, now)
	}

	if readyStatus == metav1.ConditionTrue {
		r.recordWorkspaceStartSuccess(ctx, key, before, after, now)
		return
	}

	if !desiredSuspended && isStartFailureReason(reason) {
		r.recordWorkspaceStartFailure(ctx, key, before, after, reason, generation, now)
		return
	}

	if desiredSuspended && reason != reasonSuspended {
		if before.suspendedAt == nil && (before.ready == nil || !isSuspendedArchiveReason(before.ready.Reason)) {
			r.metricsTracker.markSuspend(key, now, after.Generation)
		}

		return
	}

	if reason == reasonSuspended {
		r.recordWorkspaceSuspended(ctx, key, before, after, now)
	}
}

func isSuspendedArchiveReason(reason string) bool {
	return reason == "Archiving" || reason == "ArchiveFailed" || reason == "ArchiveConfigInvalid"
}

func fallbackStartKind(after *workspacesv1alpha1.Workspace) string {
	if after != nil && after.Status.StorageArchive != nil &&
		after.Status.StorageArchive.State == workspacesv1alpha1.WorkspaceStorageArchiveStateRestoring {
		return metrics.WorkspaceStartKindResume
	}

	return metrics.WorkspaceStartKindCold
}

func (r *WorkspaceReconciler) recordWorkspaceStartOnset(
	key types.NamespacedName,
	before workspaceStatusSnapshot,
	after *workspacesv1alpha1.Workspace,
	readyStatus metav1.ConditionStatus,
	reason string,
	now time.Time,
) {
	if readyStatus != metav1.ConditionFalse || (reason != reasonStarting && reason != reasonProvisioning) {
		return
	}

	if before.ready != nil && before.ready.Status == metav1.ConditionTrue {
		return
	}

	if _, tracked := r.metricsTracker.peekStart(key); tracked {
		return
	}

	r.metricsTracker.markStart(key, metrics.WorkspaceStartKindCold, now, after.Generation)
}

func fallbackStartTransitionTime(before workspaceStatusSnapshot) (time.Time, bool) {
	if before.ready == nil || before.ready.Status != metav1.ConditionFalse || before.ready.LastTransitionTime.IsZero() {
		return time.Time{}, false
	}

	if before.ready.Reason != reasonStarting && before.ready.Reason != reasonProvisioning {
		return time.Time{}, false
	}

	return before.ready.LastTransitionTime.Time, true
}

func (r *WorkspaceReconciler) recordWorkspaceStartSuccess(
	ctx context.Context,
	key types.NamespacedName,
	before workspaceStatusSnapshot,
	after *workspacesv1alpha1.Workspace,
	now time.Time,
) {
	if before.ready != nil && before.ready.Status == metav1.ConditionTrue {
		return
	}

	kind := fallbackStartKind(after)

	var duration time.Duration

	if attempt, ok := r.metricsTracker.popStart(key); ok {
		kind = attempt.kind
		duration = now.Sub(attempt.startedAt)
	} else if startedAt, ok := fallbackStartTransitionTime(before); ok {
		duration = now.Sub(startedAt)
	} else {
		return
	}

	r.Metrics.RecordStart(ctx, kind, metrics.WorkspaceOutcomeSuccess, "", duration)
}

func (r *WorkspaceReconciler) recordWorkspaceStartFailure(
	ctx context.Context,
	key types.NamespacedName,
	before workspaceStatusSnapshot,
	after *workspacesv1alpha1.Workspace,
	reason string,
	generation int64,
	now time.Time,
) {
	if before.ready != nil && before.ready.Status == metav1.ConditionTrue {
		return
	}

	if before.ready != nil && before.ready.Reason == reason && before.observedGeneration == generation {
		return
	}

	errType := startFailureErrorType(reason)
	kind := fallbackStartKind(after)

	var duration time.Duration

	if attempt, tracked, firstForErr := r.metricsTracker.markStartFailure(key, errType); tracked {
		if !firstForErr {
			return
		}

		kind = attempt.kind
		duration = now.Sub(attempt.startedAt)
	} else if startedAt, ok := fallbackStartTransitionTime(before); ok {
		duration = now.Sub(startedAt)
	} else {
		return
	}

	r.Metrics.RecordStart(ctx, kind, metrics.WorkspaceOutcomeFailure, errType, duration)
}

func (r *WorkspaceReconciler) recordWorkspaceSuspended(
	ctx context.Context,
	key types.NamespacedName,
	before workspaceStatusSnapshot,
	after *workspacesv1alpha1.Workspace,
	now time.Time,
) {
	alreadyArchivedOrSuspended := before.suspendedAt != nil &&
		before.ready != nil &&
		(before.ready.Reason == reasonSuspended || isSuspendedArchiveReason(before.ready.Reason))
	if alreadyArchivedOrSuspended {
		return
	}

	justSuspended := before.suspendedAt == nil ||
		before.ready == nil ||
		(before.ready.Reason != reasonSuspended && !isSuspendedArchiveReason(before.ready.Reason))
	if !justSuspended {
		return
	}

	r.metricsTracker.clearStart(key)

	if suspendDuration, ok := r.resolveSuspendDuration(key, before, now); ok {
		r.Metrics.RecordSuspend(ctx, suspendTriggerFor(after), suspendDuration)
	}

	switch {
	case before.runningSince != nil:
		r.Metrics.RecordStateDuration(ctx, metrics.WorkspaceStateActive, now.Sub(before.runningSince.Time))
	case before.ready != nil && before.ready.Status == metav1.ConditionTrue && !before.ready.LastTransitionTime.IsZero():
		r.Metrics.RecordStateDuration(ctx, metrics.WorkspaceStateActive, now.Sub(before.ready.LastTransitionTime.Time))
	}
}

func (r *WorkspaceReconciler) resolveSuspendDuration(
	key types.NamespacedName,
	before workspaceStatusSnapshot,
	now time.Time,
) (time.Duration, bool) {
	if attempt, ok := r.metricsTracker.popSuspend(key); ok {
		return now.Sub(attempt.startedAt), true
	}

	if before.ready == nil {
		return 0, false
	}

	if before.ready.Status == metav1.ConditionTrue {
		return 0, true
	}

	// Only fall back to Ready=False LastTransitionTime when the Workspace was
	// genuinely running and transitioned Ready True->False after runningSince.
	// Otherwise LastTransitionTime can be days old from a prior
	// Suspended -> Starting -> Suspended cycle where Status stayed False.
	if before.ready.Status == metav1.ConditionFalse &&
		!before.ready.LastTransitionTime.IsZero() &&
		before.runningSince != nil &&
		before.ready.LastTransitionTime.Time.After(before.runningSince.Time) {
		return now.Sub(before.ready.LastTransitionTime.Time), true
	}

	return 0, false
}

func suspendTriggerFor(ws *workspacesv1alpha1.Workspace) string {
	if ws.Status.Lifecycle != nil {
		switch ws.Status.Lifecycle.LastAutomaticSuspendReason {
		case workspacesv1alpha1.WorkspaceAutomaticSuspendIdle:
			return metrics.SuspendTriggerIdle
		case workspacesv1alpha1.WorkspaceAutomaticSuspendMaxRunDuration:
			return metrics.SuspendTriggerMaxRunDuration
		}
	}

	return metrics.SuspendTriggerManual
}

func isStartFailureReason(reason string) bool {
	return startFailureErrorType(reason) != ""
}

func startFailureErrorType(reason string) string {
	switch reason {
	case workspacesv1alpha1.WorkspaceReasonAdmissionRejected:
		return "admission_rejected"
	// Transient Unschedulable is expected during scale-to-zero / Karpenter node
	// provisioning and is not a terminal start failure.
	case reasonInitializationFailed:
		return "initialization_failed"
	case workspacesv1alpha1.WorkspaceReasonRuntimeTerminal:
		return "runtime_terminal"
	case "RuntimePodConflict":
		return "runtime_pod_conflict"
	case workspacesv1alpha1.ReasonVolumeClaimConflict,
		workspacesv1alpha1.ReasonVolumeClaimLost,
		workspacesv1alpha1.ReasonWaitForFirstConsumerUnsupported,
		"StorageRequired":
		return "storage_error"
	default:
		return ""
	}
}
