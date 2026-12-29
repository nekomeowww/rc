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

// Package metrics defines OpenTelemetry Semantic Convention compliant metrics
// for Workspace lifecycle, resource accounting, and Data Plane Gateway traffic.
package metrics

import (
	"context"
	"errors"
	"fmt"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/metric/noop"
)

// InstrumentationName is the OpenTelemetry instrumentation scope name for rc metrics.
const InstrumentationName = "github.com/nekomeowww/rc/pkg/metrics"

// Metric names for Workspace telemetry.
const (
	MetricWorkspaceCount               = "rc.workspace.count"
	MetricWorkspaceReasonCount         = "rc.workspace.reason.count"
	MetricWorkspaceDegradedTransitions = "rc.workspace.degraded.transitions"
	MetricWorkspaceArchiveCount        = "rc.workspace.archive.count"
	MetricWorkspaceArchiveTransitions  = "rc.workspace.archive.transitions"
	MetricWorkspaceArchiveDuration     = "rc.workspace.archive.duration"
	MetricWorkspaceCPULimit            = "rc.workspace.resource.cpu.limit"
	MetricWorkspaceCPURequest          = "rc.workspace.resource.cpu.request"
	MetricWorkspaceMemoryLimit         = "rc.workspace.resource.memory.limit"
	MetricWorkspaceMemoryRequest       = "rc.workspace.resource.memory.request"
	MetricWorkspaceStorageLimit        = "rc.workspace.resource.storage.limit"
	MetricWorkspaceExecutionAct        = "rc.workspace.execution.active"
	MetricWorkspaceMountCount          = "rc.workspace.mount.count"
	MetricWorkspaceSecretCount         = "rc.workspace.secret.count"
	MetricWorkspaceStarts              = "rc.workspace.starts"
	MetricWorkspaceStartDuration       = "rc.workspace.start.duration"
	MetricWorkspaceSuspendDur          = "rc.workspace.suspend.duration"
	MetricWorkspaceStateDuration       = "rc.workspace.state.duration"
)

// Attribute keys for Workspace telemetry.
const (
	AttrWorkspacePhase            = attribute.Key("rc.workspace.phase")
	AttrWorkspaceMode             = attribute.Key("rc.workspace.mode")
	AttrWorkspaceReason           = attribute.Key("rc.workspace.reason")
	AttrWorkspaceArchiveState     = attribute.Key("rc.workspace.archive.state")
	AttrWorkspaceArchiveOperation = attribute.Key("rc.workspace.archive.operation")
	AttrWorkspaceMountType        = attribute.Key("rc.workspace.mount.type")
	AttrWorkspaceMountReadOnly    = attribute.Key("rc.workspace.mount.read_only")
	AttrWorkspaceSecretKind       = attribute.Key("rc.workspace.secret.kind")
	AttrWorkspaceStartKind        = attribute.Key("rc.workspace.start.kind")
	AttrWorkspaceOutcome          = attribute.Key("rc.workspace.outcome")
	AttrWorkspaceSuspendTrigger   = attribute.Key("rc.workspace.suspend.trigger")
	AttrWorkspaceState            = attribute.Key("rc.workspace.state")
	AttrErrorType                 = attribute.Key("error.type")
)

// Low-cardinality attribute values for Workspace telemetry.
const (
	WorkspaceModeDedicated = "dedicated"
	WorkspaceModeShared    = "shared"

	WorkspacePhasePending    = "pending"
	WorkspacePhaseStarting   = "starting"
	WorkspacePhaseRunning    = "running"
	WorkspacePhaseSuspending = "suspending"
	WorkspacePhaseSuspended  = "suspended"
	WorkspacePhaseDegraded   = "degraded"
	WorkspacePhaseDeleting   = "deleting"
	WorkspacePhaseUnknown    = "unknown"

	MountTypeWorktree   = "worktree"
	MountTypeRepository = "repository"

	SecretKindSecret          = "secret"
	SecretKindCredential      = "credential"
	SecretKindAgentCredential = "agent_credential"

	WorkspaceStartKindCold   = "cold"
	WorkspaceStartKindResume = "resume"

	WorkspaceOutcomeSuccess = "success"
	WorkspaceOutcomeFailure = "failure"

	SuspendTriggerManual         = "manual"
	SuspendTriggerIdle           = "idle"
	SuspendTriggerMaxRunDuration = "max_run_duration"

	WorkspaceStateActive    = "active"
	WorkspaceStateSuspended = "suspended"

	WorkspaceReasonUnschedulable            = "unschedulable"
	WorkspaceReasonAdmissionRejected        = "admission_rejected"
	WorkspaceReasonRuntimeTerminal          = "runtime_terminal"
	WorkspaceReasonInitializationFailed     = "initialization_failed"
	WorkspaceReasonNotReady                 = "not_ready"
	WorkspaceReasonRuntimePodConflict       = "runtime_pod_conflict"
	WorkspaceReasonVolumeClaimConflict      = "volume_claim_conflict"
	WorkspaceReasonVolumeClaimLost          = "volume_claim_lost"
	WorkspaceReasonWaitForFirstConsumer     = "wait_for_first_consumer"
	WorkspaceReasonStarting                 = "starting"
	WorkspaceReasonProvisioning             = "provisioning"
	WorkspaceReasonRestoring                = "restoring"
	WorkspaceReasonDockerVolumeProvisioning = "docker_volume_provisioning"
	WorkspaceReasonSnapshotUnavailable      = "snapshot_unavailable"
	WorkspaceReasonRestoreConflict          = "restore_conflict"
	WorkspaceReasonStopping                 = "stopping"
	WorkspaceReasonMounting                 = "mounting"
	WorkspaceReasonUnmounting               = "unmounting"
	WorkspaceReasonHotMountCleanup          = "hot_mount_cleanup"
	WorkspaceReasonHotMountFailed           = "hot_mount_failed"
	WorkspaceReasonActiveProcesses          = "active_processes"
	WorkspaceReasonArchiving                = "archiving"
	WorkspaceReasonArchiveFailed            = "archive_failed"
	WorkspaceReasonArchiveConfigInvalid     = "archive_config_invalid"
	WorkspaceReasonOther                    = "other"

	WorkspaceArchiveStateActive        = "active"
	WorkspaceArchiveStateWarmSuspended = "warm_suspended"
	WorkspaceArchiveStateArchiving     = "archiving"
	WorkspaceArchiveStateArchived      = "archived"
	WorkspaceArchiveStateRestoring     = "restoring"
	WorkspaceArchiveStateFailed        = "failed"

	WorkspaceArchiveOperationArchive = "archive"
	WorkspaceArchiveOperationRestore = "restore"
)

var (
	workspaceStartDurationBuckets = []float64{
		0.5,
		1,
		2,
		5,
		10,
		20,
		30,
		60,
		120,
		300,
	}
	workspaceSuspendDurationBuckets = []float64{
		0.5,
		1,
		2,
		5,
		10,
		20,
		30,
		60,
		120,
	}
	workspaceStateDurationBuckets = []float64{
		60,
		300,
		900,
		1800,
		3600,
		14400,
		43200,
		86400,
	}
	workspaceArchiveDurationBuckets = []float64{
		1,
		5,
		10,
		30,
		60,
		120,
		300,
		600,
		1800,
	}
)

// MountSnapshot describes a single Workspace mount for low-cardinality aggregation.
type MountSnapshot struct {
	Type     string
	ReadOnly bool
}

// WorkspaceSnapshot captures the low-cardinality state of one Workspace for
// observable gauge aggregation. Never include workspace names or namespaces.
type WorkspaceSnapshot struct {
	Phase                string
	Mode                 string
	Reason               string
	ArchiveState         string
	CPULimitCores        float64
	CPURequestCores      float64
	MemoryLimitBytes     int64
	MemoryRequestBytes   int64
	StorageLimitBytes    int64
	ActiveExecutions     int64
	Mounts               []MountSnapshot
	SecretCount          int64
	CredentialCount      int64
	AgentCredentialCount int64
}

// WorkspaceMetrics holds OpenTelemetry instruments for Workspace resources and
// lifecycle transitions. All recorder methods are nil-safe.
type WorkspaceMetrics struct {
	meter metric.Meter

	count           metric.Int64ObservableGauge
	reasonCount     metric.Int64ObservableGauge
	archiveCount    metric.Int64ObservableGauge
	cpuLimit        metric.Float64ObservableGauge
	cpuRequest      metric.Float64ObservableGauge
	memoryLimit     metric.Int64ObservableGauge
	memoryRequest   metric.Int64ObservableGauge
	storageLimit    metric.Int64ObservableGauge
	executionActive metric.Int64ObservableGauge
	mountCount      metric.Int64ObservableGauge
	secretCount     metric.Int64ObservableGauge

	starts              metric.Int64Counter
	degradedTransitions metric.Int64Counter
	archiveTransitions  metric.Int64Counter
	startDuration       metric.Float64Histogram
	suspendDuration     metric.Float64Histogram
	stateDuration       metric.Float64Histogram
	archiveDuration     metric.Float64Histogram
}

// NewWorkspaceMetrics creates all OpenTelemetry instruments for Workspace
// telemetry using meter. When meter is nil, a no-op meter is used.
func NewWorkspaceMetrics(meter metric.Meter) (*WorkspaceMetrics, error) {
	if meter == nil {
		meter = noop.NewMeterProvider().Meter(InstrumentationName)
	}

	item := &WorkspaceMetrics{
		meter: meter,
	}

	var err error

	item.count, err = meter.Int64ObservableGauge(
		MetricWorkspaceCount,
		metric.WithUnit("{workspace}"),
		metric.WithDescription("Current number of Workspaces by phase and mode."),
	)
	if err != nil {
		return nil, fmt.Errorf("create %s: %w", MetricWorkspaceCount, err)
	}

	item.reasonCount, err = meter.Int64ObservableGauge(
		MetricWorkspaceReasonCount,
		metric.WithUnit("{workspace}"),
		metric.WithDescription("Current number of non-running or abnormal Workspaces by phase and normalized reason."),
	)
	if err != nil {
		return nil, fmt.Errorf("create %s: %w", MetricWorkspaceReasonCount, err)
	}

	item.archiveCount, err = meter.Int64ObservableGauge(
		MetricWorkspaceArchiveCount,
		metric.WithUnit("{workspace}"),
		metric.WithDescription("Current number of Workspaces by storage archive state."),
	)
	if err != nil {
		return nil, fmt.Errorf("create %s: %w", MetricWorkspaceArchiveCount, err)
	}

	item.cpuLimit, err = meter.Float64ObservableGauge(
		MetricWorkspaceCPULimit,
		metric.WithUnit("{core}"),
		metric.WithDescription("Total configured CPU limit across Workspaces by phase and mode."),
	)
	if err != nil {
		return nil, fmt.Errorf("create %s: %w", MetricWorkspaceCPULimit, err)
	}

	item.cpuRequest, err = meter.Float64ObservableGauge(
		MetricWorkspaceCPURequest,
		metric.WithUnit("{core}"),
		metric.WithDescription("Total configured CPU request across Workspaces by phase and mode."),
	)
	if err != nil {
		return nil, fmt.Errorf("create %s: %w", MetricWorkspaceCPURequest, err)
	}

	item.memoryLimit, err = meter.Int64ObservableGauge(
		MetricWorkspaceMemoryLimit,
		metric.WithUnit("By"),
		metric.WithDescription("Total configured memory limit across Workspaces by phase and mode."),
	)
	if err != nil {
		return nil, fmt.Errorf("create %s: %w", MetricWorkspaceMemoryLimit, err)
	}

	item.memoryRequest, err = meter.Int64ObservableGauge(
		MetricWorkspaceMemoryRequest,
		metric.WithUnit("By"),
		metric.WithDescription("Total configured memory request across Workspaces by phase and mode."),
	)
	if err != nil {
		return nil, fmt.Errorf("create %s: %w", MetricWorkspaceMemoryRequest, err)
	}

	item.storageLimit, err = meter.Int64ObservableGauge(
		MetricWorkspaceStorageLimit,
		metric.WithUnit("By"),
		metric.WithDescription("Total configured storage capacity across Workspaces by phase and mode."),
	)
	if err != nil {
		return nil, fmt.Errorf("create %s: %w", MetricWorkspaceStorageLimit, err)
	}

	item.executionActive, err = meter.Int64ObservableGauge(
		MetricWorkspaceExecutionAct,
		metric.WithUnit("{execution}"),
		metric.WithDescription("Current number of active executions across Workspaces by mode."),
	)
	if err != nil {
		return nil, fmt.Errorf("create %s: %w", MetricWorkspaceExecutionAct, err)
	}

	item.mountCount, err = meter.Int64ObservableGauge(
		MetricWorkspaceMountCount,
		metric.WithUnit("{mount}"),
		metric.WithDescription("Current number of configured Workspace mounts by type and read-only mode."),
	)
	if err != nil {
		return nil, fmt.Errorf("create %s: %w", MetricWorkspaceMountCount, err)
	}

	item.secretCount, err = meter.Int64ObservableGauge(
		MetricWorkspaceSecretCount,
		metric.WithUnit("{secret}"),
		metric.WithDescription("Current number of projected Workspace secrets and credentials by kind."),
	)
	if err != nil {
		return nil, fmt.Errorf("create %s: %w", MetricWorkspaceSecretCount, err)
	}

	item.starts, err = meter.Int64Counter(
		MetricWorkspaceStarts,
		metric.WithUnit("{start}"),
		metric.WithDescription("Total number of Workspace start attempts by kind and outcome."),
	)
	if err != nil {
		return nil, fmt.Errorf("create %s: %w", MetricWorkspaceStarts, err)
	}

	item.startDuration, err = meter.Float64Histogram(
		MetricWorkspaceStartDuration,
		metric.WithUnit("s"),
		metric.WithDescription("Duration of Workspace start attempts in seconds."),
		metric.WithExplicitBucketBoundaries(workspaceStartDurationBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("create %s: %w", MetricWorkspaceStartDuration, err)
	}

	item.suspendDuration, err = meter.Float64Histogram(
		MetricWorkspaceSuspendDur,
		metric.WithUnit("s"),
		metric.WithDescription("Duration of Workspace suspension transitions in seconds."),
		metric.WithExplicitBucketBoundaries(workspaceSuspendDurationBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("create %s: %w", MetricWorkspaceSuspendDur, err)
	}

	item.stateDuration, err = meter.Float64Histogram(
		MetricWorkspaceStateDuration,
		metric.WithUnit("s"),
		metric.WithDescription("Time spent by a Workspace in active or suspended state in seconds."),
		metric.WithExplicitBucketBoundaries(workspaceStateDurationBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("create %s: %w", MetricWorkspaceStateDuration, err)
	}

	item.degradedTransitions, err = meter.Int64Counter(
		MetricWorkspaceDegradedTransitions,
		metric.WithUnit("{transition}"),
		metric.WithDescription("Total number of transitions into degraded Workspace phase by normalized reason."),
	)
	if err != nil {
		return nil, fmt.Errorf("create %s: %w", MetricWorkspaceDegradedTransitions, err)
	}

	item.archiveTransitions, err = meter.Int64Counter(
		MetricWorkspaceArchiveTransitions,
		metric.WithUnit("{transition}"),
		metric.WithDescription("Total number of Workspace storage archive and restore completions by operation and outcome."),
	)
	if err != nil {
		return nil, fmt.Errorf("create %s: %w", MetricWorkspaceArchiveTransitions, err)
	}

	item.archiveDuration, err = meter.Float64Histogram(
		MetricWorkspaceArchiveDuration,
		metric.WithUnit("s"),
		metric.WithDescription("Duration of Workspace storage archive and restore operations in seconds."),
		metric.WithExplicitBucketBoundaries(workspaceArchiveDurationBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("create %s: %w", MetricWorkspaceArchiveDuration, err)
	}

	return item, nil
}

type phaseReasonKey struct {
	phase  string
	reason string
}

type phaseModeKey struct {
	phase string
	mode  string
}

type phaseModeTotals struct {
	count         int64
	cpuLimit      float64
	cpuRequest    float64
	memoryLimit   int64
	memoryRequest int64
	storageLimit  int64
}

type mountKey struct {
	mountType string
	readOnly  bool
}

// RegisterWorkspaceObserver registers a callback that aggregates snapshots
// across all Workspaces into low-cardinality observable gauges.
func (m *WorkspaceMetrics) RegisterWorkspaceObserver(
	fn func(context.Context) ([]WorkspaceSnapshot, error),
) (metric.Registration, error) {
	if m == nil {
		return nil, errors.New("workspace metrics is nil")
	}

	if fn == nil {
		return nil, errors.New("workspace snapshot function is required")
	}

	return m.meter.RegisterCallback( //nolint:wrapcheck // direct delegation to OTel meter.RegisterCallback
		func(ctx context.Context, obs metric.Observer) error {
			snapshots, err := fn(ctx)
			if err != nil {
				return err
			}

			byPhaseMode := make(map[phaseModeKey]*phaseModeTotals)
			byPhaseReason := make(map[phaseReasonKey]int64)
			byArchiveState := make(map[string]int64)
			execByMode := make(map[string]int64)
			mounts := make(map[mountKey]int64)
			secrets := make(map[string]int64)

			for _, snap := range snapshots {
				phase := snap.Phase
				if phase == "" {
					phase = WorkspacePhaseUnknown
				}

				mode := snap.Mode
				if mode == "" {
					mode = WorkspaceModeDedicated
				}

				key := phaseModeKey{
					phase: phase,
					mode:  mode,
				}

				totals, ok := byPhaseMode[key]
				if !ok {
					totals = &phaseModeTotals{}
					byPhaseMode[key] = totals
				}

				totals.count++
				totals.cpuLimit += snap.CPULimitCores
				totals.cpuRequest += snap.CPURequestCores
				totals.memoryLimit += snap.MemoryLimitBytes
				totals.memoryRequest += snap.MemoryRequestBytes
				totals.storageLimit += snap.StorageLimitBytes

				if snap.Reason != "" {
					byPhaseReason[phaseReasonKey{
						phase:  phase,
						reason: snap.Reason,
					}]++
				}

				if snap.ArchiveState != "" {
					byArchiveState[snap.ArchiveState]++
				}

				execByMode[mode] += snap.ActiveExecutions

				for _, mount := range snap.Mounts {
					if mount.Type == "" {
						continue
					}

					mk := mountKey{
						mountType: mount.Type,
						readOnly:  mount.ReadOnly,
					}
					mounts[mk]++
				}

				if snap.SecretCount > 0 {
					secrets[SecretKindSecret] += snap.SecretCount
				}

				if snap.CredentialCount > 0 {
					secrets[SecretKindCredential] += snap.CredentialCount
				}

				if snap.AgentCredentialCount > 0 {
					secrets[SecretKindAgentCredential] += snap.AgentCredentialCount
				}
			}

			for key, totals := range byPhaseMode {
				opt := metric.WithAttributeSet(attribute.NewSet(
					AttrWorkspacePhase.String(key.phase),
					AttrWorkspaceMode.String(key.mode),
				))
				obs.ObserveInt64(m.count, totals.count, opt)
				obs.ObserveFloat64(m.cpuLimit, totals.cpuLimit, opt)
				obs.ObserveFloat64(m.cpuRequest, totals.cpuRequest, opt)
				obs.ObserveInt64(m.memoryLimit, totals.memoryLimit, opt)
				obs.ObserveInt64(m.memoryRequest, totals.memoryRequest, opt)
				obs.ObserveInt64(m.storageLimit, totals.storageLimit, opt)
			}

			for key, count := range byPhaseReason {
				obs.ObserveInt64(
					m.reasonCount,
					count,
					metric.WithAttributeSet(attribute.NewSet(
						AttrWorkspacePhase.String(key.phase),
						AttrWorkspaceReason.String(key.reason),
					)),
				)
			}

			for state, count := range byArchiveState {
				obs.ObserveInt64(
					m.archiveCount,
					count,
					metric.WithAttributeSet(attribute.NewSet(
						AttrWorkspaceArchiveState.String(state),
					)),
				)
			}

			for mode, active := range execByMode {
				obs.ObserveInt64(
					m.executionActive,
					active,
					metric.WithAttributeSet(attribute.NewSet(
						AttrWorkspaceMode.String(mode),
					)),
				)
			}

			for mk, count := range mounts {
				obs.ObserveInt64(
					m.mountCount,
					count,
					metric.WithAttributeSet(attribute.NewSet(
						AttrWorkspaceMountType.String(mk.mountType),
						AttrWorkspaceMountReadOnly.Bool(mk.readOnly),
					)),
				)
			}

			for kind, count := range secrets {
				obs.ObserveInt64(
					m.secretCount,
					count,
					metric.WithAttributeSet(attribute.NewSet(
						AttrWorkspaceSecretKind.String(kind),
					)),
				)
			}

			return nil
		},
		m.count,
		m.reasonCount,
		m.archiveCount,
		m.cpuLimit,
		m.cpuRequest,
		m.memoryLimit,
		m.memoryRequest,
		m.storageLimit,
		m.executionActive,
		m.mountCount,
		m.secretCount,
	)
}

// RecordStart records a Workspace start attempt count and duration.
func (m *WorkspaceMetrics) RecordStart(
	ctx context.Context,
	kind string,
	outcome string,
	errType string,
	duration time.Duration,
) {
	if m == nil {
		return
	}

	if kind == "" {
		kind = WorkspaceStartKindCold
	}

	if outcome == "" {
		outcome = WorkspaceOutcomeSuccess
	}

	if duration < 0 {
		duration = 0
	}

	attrs := []attribute.KeyValue{
		AttrWorkspaceStartKind.String(kind),
		AttrWorkspaceOutcome.String(outcome),
	}
	if errType != "" {
		attrs = append(attrs, AttrErrorType.String(errType))
	}

	opt := metric.WithAttributeSet(attribute.NewSet(attrs...))
	m.starts.Add(ctx, 1, opt)
	m.startDuration.Record(ctx, duration.Seconds(), opt)
}

// RecordSuspend records the duration of a Workspace suspension transition.
func (m *WorkspaceMetrics) RecordSuspend(
	ctx context.Context,
	trigger string,
	duration time.Duration,
) {
	if m == nil {
		return
	}

	if trigger == "" {
		trigger = SuspendTriggerManual
	}

	if duration < 0 {
		duration = 0
	}

	m.suspendDuration.Record(
		ctx,
		duration.Seconds(),
		metric.WithAttributeSet(attribute.NewSet(
			AttrWorkspaceSuspendTrigger.String(trigger),
		)),
	)
}

// RecordStateDuration records how long a Workspace remained in an active or
// suspended state before transitioning.
func (m *WorkspaceMetrics) RecordStateDuration(
	ctx context.Context,
	state string,
	duration time.Duration,
) {
	if m == nil {
		return
	}

	if state == "" {
		return
	}

	if duration < 0 {
		duration = 0
	}

	m.stateDuration.Record(
		ctx,
		duration.Seconds(),
		metric.WithAttributeSet(attribute.NewSet(
			AttrWorkspaceState.String(state),
		)),
	)
}

// RecordDegradedTransition increments the degraded transition counter for a
// normalized low-cardinality reason.
func (m *WorkspaceMetrics) RecordDegradedTransition(ctx context.Context, reason string) {
	if m == nil {
		return
	}

	if reason == "" {
		reason = WorkspaceReasonOther
	}

	m.degradedTransitions.Add(
		ctx,
		1,
		metric.WithAttributeSet(attribute.NewSet(
			AttrWorkspaceReason.String(reason),
		)),
	)
}

// RecordArchive records a completed Workspace storage archive or restore
// operation count and duration.
func (m *WorkspaceMetrics) RecordArchive(
	ctx context.Context,
	operation string,
	outcome string,
	duration time.Duration,
) {
	if m == nil {
		return
	}

	if operation == "" {
		operation = WorkspaceArchiveOperationArchive
	}

	if outcome == "" {
		outcome = WorkspaceOutcomeSuccess
	}

	if duration < 0 {
		duration = 0
	}

	opt := metric.WithAttributeSet(attribute.NewSet(
		AttrWorkspaceArchiveOperation.String(operation),
		AttrWorkspaceOutcome.String(outcome),
	))
	m.archiveTransitions.Add(ctx, 1, opt)
	m.archiveDuration.Record(ctx, duration.Seconds(), opt)
}
