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
	"fmt"
	"sync"
	"time"

	"go.opentelemetry.io/otel/metric"
	"golang.org/x/exp/collection/set"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/metrics"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// RegisterWorkspaceMetricsObserver registers an OpenTelemetry observable gauge
// callback that lists Workspaces from the controller-runtime Informer cache
// (reader) and aggregates them into low-cardinality metrics.
func RegisterWorkspaceMetricsObserver(reader client.Reader, wm *metrics.WorkspaceMetrics) (metric.Registration, error) {
	return wm.RegisterWorkspaceObserver(func(ctx context.Context) ([]metrics.WorkspaceSnapshot, error) {
		list := new(workspacesv1alpha1.WorkspaceList)

		err := reader.List(ctx, list)
		if err != nil {
			return nil, fmt.Errorf("list: %w", err)
		}

		snapshots := make([]metrics.WorkspaceSnapshot, len(list.Items))
		for i := range list.Items {
			snapshots[i] = workspaceSnapshot(&list.Items[i])
		}

		return snapshots, nil
	})
}

func workspaceSnapshot(ws *workspacesv1alpha1.Workspace) metrics.WorkspaceSnapshot {
	// TODO: populate metrics.WorkspaceModeShared when shared/pooled Workspace
	// runtimes are added; today every Workspace runs in a dedicated runtime Pod.
	phase := workspaceMetricPhase(ws)
	snap := metrics.WorkspaceSnapshot{
		Phase:                phase,
		Mode:                 metrics.WorkspaceModeDedicated,
		Reason:               workspaceMetricReason(ws, phase),
		ArchiveState:         workspaceMetricArchiveState(ws),
		SecretCount:          int64(len(ws.Spec.SecretRefs)),
		CredentialCount:      int64(len(ws.Spec.CredentialRefs)),
		AgentCredentialCount: int64(len(ws.Spec.AgentCredentialRefs)),
	}

	if lim := ws.Spec.Resources.Limits; lim != nil {
		if cpu := lim.Cpu(); cpu != nil && !cpu.IsZero() {
			snap.CPULimitCores = cpu.AsApproximateFloat64()
		}
		if mem := lim.Memory(); mem != nil && !mem.IsZero() {
			snap.MemoryLimitBytes = mem.Value()
		}
	}
	if req := ws.Spec.Resources.Requests; req != nil {
		if cpu := req.Cpu(); cpu != nil && !cpu.IsZero() {
			snap.CPURequestCores = cpu.AsApproximateFloat64()
		}
		if mem := req.Memory(); mem != nil && !mem.IsZero() {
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
				snap.Mounts = append(snap.Mounts, metrics.MountSnapshot{Type: metrics.MountTypeWorktree, ReadOnly: mount.ReadOnly})
			case mount.RepositoryRef != nil:
				snap.Mounts = append(snap.Mounts, metrics.MountSnapshot{Type: metrics.MountTypeRepository, ReadOnly: mount.ReadOnly})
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
	if ready != nil && ready.Reason == workspaceobj.ReasonSuspended {
		return metrics.WorkspacePhaseSuspended
	}

	if ws.Spec.DesiredState == workspacesv1alpha1.WorkspaceDesiredStateSuspended {
		if ready != nil && (ready.Reason == workspaceobj.ReasonStopping || ready.Reason == workspaceobj.ReasonUnmounting || ready.Reason == string(workspacesv1alpha1.WorkspaceReasonActiveProcesses)) {
			return metrics.WorkspacePhaseSuspending
		}

		return metrics.WorkspacePhaseSuspended
	}
	if ready == nil {
		return metrics.WorkspacePhasePending
	}

	switch ready.Reason {
	case workspaceobj.ReasonStarting, workspaceobj.ReasonProvisioning, workspaceobj.ReasonReplacing, workspaceobj.ReasonUnmounting:
		return metrics.WorkspacePhaseStarting
	case workspacesv1alpha1.WorkspaceReasonUnschedulable,
		workspacesv1alpha1.WorkspaceReasonAdmissionRejected,
		workspacesv1alpha1.WorkspaceReasonRuntimeTerminal,
		workspaceobj.ReasonInitializationFailed,
		workspaceobj.ReasonSidecarFailed,
		workspaceobj.ReasonNotReady,
		workspaceobj.ReasonRuntimePodConflict,
		workspacesv1alpha1.ReasonVolumeClaimConflict,
		workspacesv1alpha1.ReasonVolumeClaimLost,
		workspacesv1alpha1.ReasonWaitForFirstConsumerUnsupported:
		return metrics.WorkspacePhaseDegraded
	default:
		return metrics.WorkspacePhasePending
	}
}

func workspaceMetricReason(ws *workspacesv1alpha1.Workspace, phase string) string {
	if phase == metrics.WorkspacePhaseRunning {
		return ""
	}

	ready := meta.FindStatusCondition(ws.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
	if ready == nil {
		if phase == metrics.WorkspacePhaseSuspended {
			return ""
		}

		return metrics.WorkspaceReasonOther
	}

	if phase == metrics.WorkspacePhaseSuspended && ready.Reason == workspaceobj.ReasonSuspended {
		return ""
	}

	return normalizeWorkspaceReason(ready.Reason)
}

func workspaceMetricArchiveState(ws *workspacesv1alpha1.Workspace) string {
	if ws.Status.StorageArchive == nil {
		return ""
	}

	ready := meta.FindStatusCondition(ws.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
	if ready != nil && (ready.Reason == string(workspacesv1alpha1.WorkspaceReasonArchiveFailed) || ready.Reason == string(workspacesv1alpha1.WorkspaceReasonArchiveConfigInvalid)) {
		return metrics.WorkspaceArchiveStateFailed
	}

	switch ws.Status.StorageArchive.State {
	case workspacesv1alpha1.WorkspaceStorageArchiveStateActive:
		return metrics.WorkspaceArchiveStateActive
	case workspacesv1alpha1.WorkspaceStorageArchiveStateWarmSuspended:
		if ws.Status.StorageArchive.LastError != "" {
			return metrics.WorkspaceArchiveStateFailed
		}

		return metrics.WorkspaceArchiveStateWarmSuspended
	case workspacesv1alpha1.WorkspaceStorageArchiveStateArchiving:
		return metrics.WorkspaceArchiveStateArchiving
	case workspacesv1alpha1.WorkspaceStorageArchiveStateArchived:
		return metrics.WorkspaceArchiveStateArchived
	case workspacesv1alpha1.WorkspaceStorageArchiveStateRestoring:
		return metrics.WorkspaceArchiveStateRestoring
	default:
		return ""
	}
}

func normalizeWorkspaceReason(reason string) string {
	switch reason {
	case workspacesv1alpha1.WorkspaceReasonUnschedulable:
		return metrics.WorkspaceReasonUnschedulable
	case workspacesv1alpha1.WorkspaceReasonAdmissionRejected:
		return metrics.WorkspaceReasonAdmissionRejected
	case workspacesv1alpha1.WorkspaceReasonRuntimeTerminal:
		return metrics.WorkspaceReasonRuntimeTerminal
	case workspaceobj.ReasonInitializationFailed:
		return metrics.WorkspaceReasonInitializationFailed
	case workspaceobj.ReasonNotReady:
		return metrics.WorkspaceReasonNotReady
	case workspaceobj.ReasonRuntimePodConflict:
		return metrics.WorkspaceReasonRuntimePodConflict
	case workspacesv1alpha1.ReasonVolumeClaimConflict:
		return metrics.WorkspaceReasonVolumeClaimConflict
	case workspacesv1alpha1.ReasonVolumeClaimLost:
		return metrics.WorkspaceReasonVolumeClaimLost
	case workspacesv1alpha1.ReasonWaitForFirstConsumerUnsupported:
		return metrics.WorkspaceReasonWaitForFirstConsumer
	case workspaceobj.ReasonStarting:
		return metrics.WorkspaceReasonStarting
	case workspaceobj.ReasonProvisioning:
		return metrics.WorkspaceReasonProvisioning
	case string(workspacesv1alpha1.WorkspaceReasonRestoring):
		return metrics.WorkspaceReasonRestoring
	case string(workspacesv1alpha1.WorkspaceReasonDockerVolumeProvisioning):
		return metrics.WorkspaceReasonDockerVolumeProvisioning
	case string(workspacesv1alpha1.WorkspaceReasonSnapshotUnavailable):
		return metrics.WorkspaceReasonSnapshotUnavailable
	case string(workspacesv1alpha1.WorkspaceReasonRestoreConflict):
		return metrics.WorkspaceReasonRestoreConflict
	case workspaceobj.ReasonStopping:
		return metrics.WorkspaceReasonStopping
	case workspaceobj.ReasonMounting:
		return metrics.WorkspaceReasonMounting
	case workspaceobj.ReasonUnmounting:
		return metrics.WorkspaceReasonUnmounting
	case workspaceobj.ReasonHotMountCleanup:
		return metrics.WorkspaceReasonHotMountCleanup
	case workspaceobj.ReasonHotMountFailed:
		return metrics.WorkspaceReasonHotMountFailed
	case string(workspacesv1alpha1.WorkspaceReasonActiveProcesses):
		return metrics.WorkspaceReasonActiveProcesses
	case string(workspacesv1alpha1.WorkspaceReasonArchiving):
		return metrics.WorkspaceReasonArchiving
	case string(workspacesv1alpha1.WorkspaceReasonArchiveFailed):
		return metrics.WorkspaceReasonArchiveFailed
	case string(workspacesv1alpha1.WorkspaceReasonArchiveConfigInvalid):
		return metrics.WorkspaceReasonArchiveConfigInvalid
	default:
		return metrics.WorkspaceReasonOther
	}
}

type archiveAttempt struct {
	operation string
	startedAt time.Time
}

type startAttempt struct {
	kind             string
	startedAt        time.Time
	recordedFailures set.Set[string]
}

type suspendAttempt struct {
	startedAt  time.Time
	generation int64
}

// workspaceMetricsTracker keeps lightweight in-memory transition timestamps
// keyed by Workspace NamespacedName. Its zero value is ready to use.
type workspaceMetricsTracker struct {
	mu       sync.Mutex
	starts   map[types.NamespacedName]startAttempt
	suspends map[types.NamespacedName]suspendAttempt
	archives map[types.NamespacedName]archiveAttempt
}

// markStart begins a resume. Transitions are recorded only from written
// status, so each resume is seen once and replaces any start the tracker
// holds.
func (t *workspaceMetricsTracker) markStart(key types.NamespacedName, kind string, startedAt time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()

	if t.starts == nil {
		t.starts = make(map[types.NamespacedName]startAttempt)
	}

	t.starts[key] = startAttempt{kind: kind, startedAt: startedAt}
}

// markStartIfUntracked keeps the start a pass already tracks: a resume
// marked in the same transition, or the first Starting of a start that
// cycles through a failure (InitializationFailed -> Starting) before Ready.
func (t *workspaceMetricsTracker) markStartIfUntracked(key types.NamespacedName, kind string, startedAt time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()

	if _, tracked := t.starts[key]; tracked {
		return
	}
	if t.starts == nil {
		t.starts = make(map[types.NamespacedName]startAttempt)
	}

	t.starts[key] = startAttempt{kind: kind, startedAt: startedAt}
}

// markStartFailure counts each failure reason once per start, so a start
// that cycles InitializationFailed -> Starting -> InitializationFailed
// counts one failure.
func (t *workspaceMetricsTracker) markStartFailure(key types.NamespacedName, errType string) (startAttempt, bool, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()

	attempt, ok := t.starts[key]
	if !ok {
		return startAttempt{}, false, false
	}
	if attempt.recordedFailures == nil {
		attempt.recordedFailures = make(set.Set[string])
	}
	if attempt.recordedFailures.Contains(errType) {
		return attempt, true, false
	}

	attempt.recordedFailures.Insert(errType)
	t.starts[key] = attempt

	return attempt, true, true
}

func (t *workspaceMetricsTracker) popStart(key types.NamespacedName) (startAttempt, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()

	attempt, ok := t.starts[key]
	delete(t.starts, key)

	return attempt, ok
}

// markSuspend keeps the time a suspension began while it passes through
// several suspending reasons, such as Stopping and Unmounting, in one
// generation.
func (t *workspaceMetricsTracker) markSuspend(key types.NamespacedName, startedAt time.Time, generation int64) {
	t.mu.Lock()
	defer t.mu.Unlock()

	if t.suspends == nil {
		t.suspends = make(map[types.NamespacedName]suspendAttempt)
	}
	if existing, ok := t.suspends[key]; ok && existing.generation == generation {
		return
	}

	t.suspends[key] = suspendAttempt{startedAt: startedAt, generation: generation}
}

func (t *workspaceMetricsTracker) popSuspend(key types.NamespacedName) (suspendAttempt, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()

	attempt, ok := t.suspends[key]
	delete(t.suspends, key)

	return attempt, ok
}

func (t *workspaceMetricsTracker) markArchive(key types.NamespacedName, operation string, startedAt time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()

	if t.archives == nil {
		t.archives = make(map[types.NamespacedName]archiveAttempt)
	}
	if existing, ok := t.archives[key]; ok && existing.operation == operation {
		return
	}

	t.archives[key] = archiveAttempt{operation: operation, startedAt: startedAt}
}

func (t *workspaceMetricsTracker) popArchive(key types.NamespacedName, operation string) (archiveAttempt, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()

	attempt, ok := t.archives[key]
	if !ok || attempt.operation != operation {
		return archiveAttempt{}, false
	}

	delete(t.archives, key)

	return attempt, true
}

func (t *workspaceMetricsTracker) delete(key types.NamespacedName) {
	t.mu.Lock()
	defer t.mu.Unlock()

	delete(t.starts, key)
	delete(t.suspends, key)
	delete(t.archives, key)
}

type workspaceStatusSnapshot struct {
	phase              string
	ready              *metav1.Condition
	suspendedAt        *metav1.Time
	runningSince       *metav1.Time
	archiveState       workspacesv1alpha1.WorkspaceStorageArchiveState
	archiveLastError   string
	observedGeneration int64
}

func (s workspaceStatusSnapshot) isSuspended() bool {
	return s.ready != nil && (s.ready.Reason == workspaceobj.ReasonSuspended || workspaceobj.IsSuspendedArchiveReason(s.ready.Reason))
}

func captureWorkspaceStatusSnapshot(ws *workspacesv1alpha1.Workspace) workspaceStatusSnapshot {
	snap := workspaceStatusSnapshot{
		phase:              workspaceMetricPhase(ws),
		observedGeneration: ws.Status.ObservedGeneration,
		suspendedAt:        ws.Status.SuspendedAt.DeepCopy(),
		runningSince:       ws.Status.RunningSince.DeepCopy(),
	}
	if cond := meta.FindStatusCondition(ws.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady); cond != nil {
		copied := *cond
		snap.ready = &copied
	}

	if ws.Status.StorageArchive != nil {
		snap.archiveState = ws.Status.StorageArchive.State
		snap.archiveLastError = ws.Status.StorageArchive.LastError
	}

	return snap
}

// recordTransition records the lifecycle transition that a pass wrote to
// status. before is the Workspace as the pass read it and after is the
// Workspace as it was written.
func (r *WorkspaceReconciler) recordTransition(pass *reconcilex.Pass[*workspacesv1alpha1.Workspace], before, after *workspacesv1alpha1.Workspace) {
	if r.Metrics == nil {
		return
	}

	recorded := captureWorkspaceStatusSnapshot(before)
	written := captureWorkspaceStatusSnapshot(after)

	if written.ready == nil || recorded.equal(written) {
		return
	}

	r.recordWorkspaceTransition(pass, pass.Key(), recorded, after, written.ready.Status, written.ready.Reason, pass.Generation(), pass.Now())
}

func (s workspaceStatusSnapshot) equal(other workspaceStatusSnapshot) bool {
	sameReady := (s.ready == nil) == (other.ready == nil) &&
		(s.ready == nil || (s.ready.Status == other.ready.Status && s.ready.Reason == other.ready.Reason))

	return sameReady && s.observedGeneration == other.observedGeneration &&
		s.suspendedAt.Equal(other.suspendedAt) && s.runningSince.Equal(other.runningSince) &&
		s.archiveState == other.archiveState && s.archiveLastError == other.archiveLastError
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

	r.recordDegradedTransition(ctx, before, after, reason)
	r.recordArchiveTransition(ctx, key, before, after, readyStatus, reason, now)

	// Resuming from a confirmed suspension: record suspended duration and begin
	// tracking the resume start attempt.
	if before.isSuspended() && !desiredSuspended && reason != workspaceobj.ReasonSuspended {
		switch {
		case before.suspendedAt != nil:
			r.Metrics.RecordStateDuration(ctx, metrics.WorkspaceStateSuspended, now.Sub(before.suspendedAt.Time))
		case !before.ready.LastTransitionTime.IsZero():
			r.Metrics.RecordStateDuration(ctx, metrics.WorkspaceStateSuspended, now.Sub(before.ready.LastTransitionTime.Time))
		}

		r.metricsTracker.markStart(key, metrics.WorkspaceStartKindResume, now)
	}

	if !desiredSuspended && readyStatus == metav1.ConditionFalse &&
		(reason == workspaceobj.ReasonStarting || reason == workspaceobj.ReasonProvisioning) &&
		(before.ready == nil || before.ready.Status != metav1.ConditionTrue) {
		r.metricsTracker.markStartIfUntracked(key, metrics.WorkspaceStartKindCold, now)
	}

	switch {
	case readyStatus == metav1.ConditionTrue:
		r.recordWorkspaceStartSuccess(ctx, key, before, after, now)
	case reason == workspaceobj.ReasonSuspended:
		r.recordWorkspaceSuspended(ctx, key, before, after, now)
	case !desiredSuspended:
		r.recordWorkspaceStartFailure(ctx, key, before, after, reason, generation, now)
	case before.suspendedAt == nil && !before.isSuspended():
		r.metricsTracker.markSuspend(key, now, after.Generation)
	}
}

func fallbackStartKind(after *workspacesv1alpha1.Workspace) string {
	if after != nil && after.Status.StorageArchive != nil && after.Status.StorageArchive.State == workspacesv1alpha1.WorkspaceStorageArchiveStateRestoring {
		return metrics.WorkspaceStartKindResume
	}

	return metrics.WorkspaceStartKindCold
}

func fallbackStartTransitionTime(before workspaceStatusSnapshot) (time.Time, bool) {
	if before.ready == nil || before.ready.Status != metav1.ConditionFalse || before.ready.LastTransitionTime.IsZero() {
		return time.Time{}, false
	}
	if before.ready.Reason != workspaceobj.ReasonStarting && before.ready.Reason != workspaceobj.ReasonProvisioning {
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
		kind, duration = attempt.kind, now.Sub(attempt.startedAt)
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
	if before.ready != nil && (before.ready.Status == metav1.ConditionTrue || (before.ready.Reason == reason && before.observedGeneration == generation)) {
		return
	}

	errType := startFailureErrorType(reason)
	if errType == "" {
		return
	}

	kind := fallbackStartKind(after)

	var duration time.Duration

	if attempt, tracked, firstForErr := r.metricsTracker.markStartFailure(key, errType); tracked {
		if !firstForErr {
			return
		}

		kind, duration = attempt.kind, now.Sub(attempt.startedAt)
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
	if before.isSuspended() {
		return
	}

	r.metricsTracker.popStart(key)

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

func (r *WorkspaceReconciler) resolveSuspendDuration(key types.NamespacedName, before workspaceStatusSnapshot, now time.Time) (time.Duration, bool) {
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
	if before.ready.Status == metav1.ConditionFalse && !before.ready.LastTransitionTime.IsZero() &&
		before.runningSince != nil && before.ready.LastTransitionTime.After(before.runningSince.Time) {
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

func (r *WorkspaceReconciler) recordDegradedTransition(
	ctx context.Context,
	before workspaceStatusSnapshot,
	after *workspacesv1alpha1.Workspace,
	reason string,
) {
	if workspaceMetricPhase(after) != metrics.WorkspacePhaseDegraded {
		return
	}

	afterReason := normalizeWorkspaceReason(reason)
	if before.phase == metrics.WorkspacePhaseDegraded && before.ready != nil && normalizeWorkspaceReason(before.ready.Reason) == afterReason {
		return
	}

	r.Metrics.RecordDegradedTransition(ctx, afterReason)
}

func (r *WorkspaceReconciler) recordArchiveTransition(
	ctx context.Context,
	key types.NamespacedName,
	before workspaceStatusSnapshot,
	after *workspacesv1alpha1.Workspace,
	readyStatus metav1.ConditionStatus,
	reason string,
	now time.Time,
) {
	var (
		afterState     workspacesv1alpha1.WorkspaceStorageArchiveState
		afterLastError string
	)
	if after.Status.StorageArchive != nil {
		afterState = after.Status.StorageArchive.State
		afterLastError = after.Status.StorageArchive.LastError
	}

	if afterState == workspacesv1alpha1.WorkspaceStorageArchiveStateArchiving && before.archiveState != workspacesv1alpha1.WorkspaceStorageArchiveStateArchiving {
		r.metricsTracker.markArchive(key, metrics.WorkspaceArchiveOperationArchive, now)
	}

	if afterState == workspacesv1alpha1.WorkspaceStorageArchiveStateRestoring && before.archiveState != workspacesv1alpha1.WorkspaceStorageArchiveStateRestoring {
		r.metricsTracker.markArchive(key, metrics.WorkspaceArchiveOperationRestore, now)
	}

	if before.archiveState == workspacesv1alpha1.WorkspaceStorageArchiveStateArchiving && afterState != workspacesv1alpha1.WorkspaceStorageArchiveStateArchiving {
		dur := r.resolveArchiveDuration(key, metrics.WorkspaceArchiveOperationArchive, before, now)

		switch {
		case afterState == workspacesv1alpha1.WorkspaceStorageArchiveStateArchived:
			r.Metrics.RecordArchive(ctx, metrics.WorkspaceArchiveOperationArchive, metrics.WorkspaceOutcomeSuccess, dur)
		case reason == string(workspacesv1alpha1.WorkspaceReasonArchiveFailed) ||
			reason == string(workspacesv1alpha1.WorkspaceReasonArchiveConfigInvalid) ||
			(afterLastError != "" && afterLastError != before.archiveLastError):
			r.Metrics.RecordArchive(ctx, metrics.WorkspaceArchiveOperationArchive, metrics.WorkspaceOutcomeFailure, dur)
		}
	}

	if before.archiveState == workspacesv1alpha1.WorkspaceStorageArchiveStateRestoring && afterState != workspacesv1alpha1.WorkspaceStorageArchiveStateRestoring {
		dur := r.resolveArchiveDuration(key, metrics.WorkspaceArchiveOperationRestore, before, now)

		switch {
		case afterState == workspacesv1alpha1.WorkspaceStorageArchiveStateActive || readyStatus == metav1.ConditionTrue:
			r.Metrics.RecordArchive(ctx, metrics.WorkspaceArchiveOperationRestore, metrics.WorkspaceOutcomeSuccess, dur)
		case reason == string(workspacesv1alpha1.WorkspaceReasonRestoreConflict) ||
			reason == string(workspacesv1alpha1.WorkspaceReasonSnapshotUnavailable) ||
			(afterLastError != "" && afterLastError != before.archiveLastError):
			r.Metrics.RecordArchive(ctx, metrics.WorkspaceArchiveOperationRestore, metrics.WorkspaceOutcomeFailure, dur)
		}
	}
}

func (r *WorkspaceReconciler) resolveArchiveDuration(
	key types.NamespacedName,
	operation string,
	before workspaceStatusSnapshot,
	now time.Time,
) time.Duration {
	if attempt, ok := r.metricsTracker.popArchive(key, operation); ok {
		return now.Sub(attempt.startedAt)
	}

	if before.ready != nil && !before.ready.LastTransitionTime.IsZero() {
		return now.Sub(before.ready.LastTransitionTime.Time)
	}

	return 0
}

func startFailureErrorType(reason string) string {
	switch reason {
	case workspacesv1alpha1.WorkspaceReasonAdmissionRejected:
		return "admission_rejected"
	// Transient Unschedulable is expected during scale-to-zero / Karpenter node
	// provisioning and is not a terminal start failure.
	case workspaceobj.ReasonInitializationFailed:
		return "initialization_failed"
	case workspaceobj.ReasonSidecarFailed:
		return "sidecar_failed"
	case workspacesv1alpha1.WorkspaceReasonRuntimeTerminal:
		return "runtime_terminal"
	case workspaceobj.ReasonRuntimePodConflict:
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
