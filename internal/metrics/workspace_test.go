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

package metrics_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/nekomeowww/rc/internal/metrics"
)

func collectMetrics(t *testing.T, reader *sdkmetric.ManualReader) map[string]metricdata.Metrics {
	t.Helper()

	var rm metricdata.ResourceMetrics

	require.NoError(t, reader.Collect(context.Background(), &rm))

	out := make(map[string]metricdata.Metrics)

	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			out[m.Name] = m
		}
	}

	return out
}

func findInt64DataPoint(
	t *testing.T,
	dps []metricdata.DataPoint[int64],
	want ...attribute.KeyValue,
) (metricdata.DataPoint[int64], bool) {
	t.Helper()

	wantSet := attribute.NewSet(want...)
	for _, dp := range dps {
		if dp.Attributes.Equals(&wantSet) {
			return dp, true
		}
	}

	return metricdata.DataPoint[int64]{}, false
}

func findFloat64DataPoint(
	t *testing.T,
	dps []metricdata.DataPoint[float64],
	want ...attribute.KeyValue,
) (metricdata.DataPoint[float64], bool) {
	t.Helper()

	wantSet := attribute.NewSet(want...)
	for _, dp := range dps {
		if dp.Attributes.Equals(&wantSet) {
			return dp, true
		}
	}

	return metricdata.DataPoint[float64]{}, false
}

func findHistogramDataPoint(
	t *testing.T,
	dps []metricdata.HistogramDataPoint[float64],
	want ...attribute.KeyValue,
) (metricdata.HistogramDataPoint[float64], bool) {
	t.Helper()

	wantSet := attribute.NewSet(want...)
	for _, dp := range dps {
		if dp.Attributes.Equals(&wantSet) {
			return dp, true
		}
	}

	return metricdata.HistogramDataPoint[float64]{}, false
}

func TestWorkspaceMetrics_ObserverAggregation(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))

	t.Cleanup(func() {
		assert.NoError(t, mp.Shutdown(context.Background()))
	})

	wm, err := metrics.NewWorkspaceMetrics(mp.Meter(metrics.InstrumentationName))
	require.NoError(t, err)

	reg, err := wm.RegisterWorkspaceObserver(func(_ context.Context) ([]metrics.WorkspaceSnapshot, error) {
		return []metrics.WorkspaceSnapshot{
			{
				Phase:              metrics.WorkspacePhaseRunning,
				Mode:               metrics.WorkspaceModeDedicated,
				CPULimitCores:      2.0,
				CPURequestCores:    0.5,
				MemoryLimitBytes:   4 * 1024 * 1024 * 1024,
				MemoryRequestBytes: 1 * 1024 * 1024 * 1024,
				StorageLimitBytes:  20 * 1024 * 1024 * 1024,
				ActiveExecutions:   2,
				Mounts: []metrics.MountSnapshot{
					{
						Type:     metrics.MountTypeWorktree,
						ReadOnly: false,
					},
					{
						Type:     metrics.MountTypeRepository,
						ReadOnly: true,
					},
				},
				SecretCount:          2,
				CredentialCount:      1,
				AgentCredentialCount: 1,
			},
			{
				Phase:              metrics.WorkspacePhaseRunning,
				Mode:               metrics.WorkspaceModeDedicated,
				CPULimitCores:      4.0,
				CPURequestCores:    1.5,
				MemoryLimitBytes:   8 * 1024 * 1024 * 1024,
				MemoryRequestBytes: 2 * 1024 * 1024 * 1024,
				StorageLimitBytes:  30 * 1024 * 1024 * 1024,
				ActiveExecutions:   1,
				Mounts: []metrics.MountSnapshot{
					{
						Type:     metrics.MountTypeWorktree,
						ReadOnly: false,
					},
				},
				SecretCount:     1,
				CredentialCount: 2,
			},
			{
				Phase:              metrics.WorkspacePhaseSuspended,
				Mode:               metrics.WorkspaceModeShared,
				CPULimitCores:      1.0,
				CPURequestCores:    0.25,
				MemoryLimitBytes:   2 * 1024 * 1024 * 1024,
				MemoryRequestBytes: 512 * 1024 * 1024,
				StorageLimitBytes:  10 * 1024 * 1024 * 1024,
				ActiveExecutions:   0,
			},
		}, nil
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		assert.NoError(t, reg.Unregister())
	})

	collected := collectMetrics(t, reader)

	// rc.workspace.count
	countM, ok := collected[metrics.MetricWorkspaceCount]
	require.True(t, ok, "missing %s", metrics.MetricWorkspaceCount)
	assert.Equal(t, "{workspace}", countM.Unit)
	countGauge := countM.Data.(metricdata.Gauge[int64])
	dp, found := findInt64DataPoint(
		t,
		countGauge.DataPoints,
		metrics.AttrWorkspacePhase.String(metrics.WorkspacePhaseRunning),
		metrics.AttrWorkspaceMode.String(metrics.WorkspaceModeDedicated),
	)
	require.True(t, found)
	assert.Equal(t, int64(2), dp.Value)

	dp, found = findInt64DataPoint(
		t,
		countGauge.DataPoints,
		metrics.AttrWorkspacePhase.String(metrics.WorkspacePhaseSuspended),
		metrics.AttrWorkspaceMode.String(metrics.WorkspaceModeShared),
	)
	require.True(t, found)
	assert.Equal(t, int64(1), dp.Value)

	// CPU limits & requests (unit must be "{core}", never "1")
	cpuLimM := collected[metrics.MetricWorkspaceCPULimit]
	assert.Equal(t, "{core}", cpuLimM.Unit)
	cpuLimDP, found := findFloat64DataPoint(
		t,
		cpuLimM.Data.(metricdata.Gauge[float64]).DataPoints,
		metrics.AttrWorkspacePhase.String(metrics.WorkspacePhaseRunning),
		metrics.AttrWorkspaceMode.String(metrics.WorkspaceModeDedicated),
	)
	require.True(t, found)
	assert.InDelta(t, 6.0, cpuLimDP.Value, 1e-9)

	cpuReqM := collected[metrics.MetricWorkspaceCPURequest]
	assert.Equal(t, "{core}", cpuReqM.Unit)
	cpuReqDP, found := findFloat64DataPoint(
		t,
		cpuReqM.Data.(metricdata.Gauge[float64]).DataPoints,
		metrics.AttrWorkspacePhase.String(metrics.WorkspacePhaseRunning),
		metrics.AttrWorkspaceMode.String(metrics.WorkspaceModeDedicated),
	)
	require.True(t, found)
	assert.InDelta(t, 2.0, cpuReqDP.Value, 1e-9)

	// Memory & storage
	memLimM := collected[metrics.MetricWorkspaceMemoryLimit]
	assert.Equal(t, "By", memLimM.Unit)
	memLimDP, found := findInt64DataPoint(
		t,
		memLimM.Data.(metricdata.Gauge[int64]).DataPoints,
		metrics.AttrWorkspacePhase.String(metrics.WorkspacePhaseRunning),
		metrics.AttrWorkspaceMode.String(metrics.WorkspaceModeDedicated),
	)
	require.True(t, found)
	assert.Equal(t, int64(12*1024*1024*1024), memLimDP.Value)

	memReqM := collected[metrics.MetricWorkspaceMemoryRequest]
	assert.Equal(t, "By", memReqM.Unit)
	memReqDP, found := findInt64DataPoint(
		t,
		memReqM.Data.(metricdata.Gauge[int64]).DataPoints,
		metrics.AttrWorkspacePhase.String(metrics.WorkspacePhaseRunning),
		metrics.AttrWorkspaceMode.String(metrics.WorkspaceModeDedicated),
	)
	require.True(t, found)
	assert.Equal(t, int64(3*1024*1024*1024), memReqDP.Value)

	storageLimM := collected[metrics.MetricWorkspaceStorageLimit]
	assert.Equal(t, "By", storageLimM.Unit)
	storageLimDP, found := findInt64DataPoint(
		t,
		storageLimM.Data.(metricdata.Gauge[int64]).DataPoints,
		metrics.AttrWorkspacePhase.String(metrics.WorkspacePhaseRunning),
		metrics.AttrWorkspaceMode.String(metrics.WorkspaceModeDedicated),
	)
	require.True(t, found)
	assert.Equal(t, int64(50*1024*1024*1024), storageLimDP.Value)

	// Active executions
	execM := collected[metrics.MetricWorkspaceExecutionAct]
	assert.Equal(t, "{execution}", execM.Unit)
	execDP, found := findInt64DataPoint(
		t,
		execM.Data.(metricdata.Gauge[int64]).DataPoints,
		metrics.AttrWorkspaceMode.String(metrics.WorkspaceModeDedicated),
	)
	require.True(t, found)
	assert.Equal(t, int64(3), execDP.Value)

	// Mounts
	mountM := collected[metrics.MetricWorkspaceMountCount]
	assert.Equal(t, "{mount}", mountM.Unit)
	wtDP, found := findInt64DataPoint(
		t,
		mountM.Data.(metricdata.Gauge[int64]).DataPoints,
		metrics.AttrWorkspaceMountType.String(metrics.MountTypeWorktree),
		metrics.AttrWorkspaceMountReadOnly.Bool(false),
	)
	require.True(t, found)
	assert.Equal(t, int64(2), wtDP.Value)

	repoDP, found := findInt64DataPoint(
		t,
		mountM.Data.(metricdata.Gauge[int64]).DataPoints,
		metrics.AttrWorkspaceMountType.String(metrics.MountTypeRepository),
		metrics.AttrWorkspaceMountReadOnly.Bool(true),
	)
	require.True(t, found)
	assert.Equal(t, int64(1), repoDP.Value)

	// Secrets
	secretM := collected[metrics.MetricWorkspaceSecretCount]
	assert.Equal(t, "{secret}", secretM.Unit)
	secDP, found := findInt64DataPoint(
		t,
		secretM.Data.(metricdata.Gauge[int64]).DataPoints,
		metrics.AttrWorkspaceSecretKind.String(metrics.SecretKindSecret),
	)
	require.True(t, found)
	assert.Equal(t, int64(3), secDP.Value)

	credDP, found := findInt64DataPoint(
		t,
		secretM.Data.(metricdata.Gauge[int64]).DataPoints,
		metrics.AttrWorkspaceSecretKind.String(metrics.SecretKindCredential),
	)
	require.True(t, found)
	assert.Equal(t, int64(3), credDP.Value)

	agentCredDP, found := findInt64DataPoint(
		t,
		secretM.Data.(metricdata.Gauge[int64]).DataPoints,
		metrics.AttrWorkspaceSecretKind.String(metrics.SecretKindAgentCredential),
	)
	require.True(t, found)
	assert.Equal(t, int64(1), agentCredDP.Value)
}

func TestWorkspaceMetrics_LifecycleRecorders(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))

	t.Cleanup(func() {
		assert.NoError(t, mp.Shutdown(context.Background()))
	})

	wm, err := metrics.NewWorkspaceMetrics(mp.Meter(metrics.InstrumentationName))
	require.NoError(t, err)

	ctx := context.Background()

	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			wm.RecordStart(ctx, metrics.WorkspaceStartKindCold, metrics.WorkspaceOutcomeSuccess, "", 3*time.Second)
			wm.RecordStart(
				ctx,
				metrics.WorkspaceStartKindResume,
				metrics.WorkspaceOutcomeFailure,
				"unschedulable",
				15*time.Second,
			)
			wm.RecordSuspend(ctx, metrics.SuspendTriggerIdle, 4*time.Second)
			wm.RecordStateDuration(ctx, metrics.WorkspaceStateActive, 10*time.Minute)
			wm.RecordStateDuration(ctx, metrics.WorkspaceStateSuspended, 2*time.Hour)
		})
	}

	wg.Wait()

	collected := collectMetrics(t, reader)

	startsM := collected[metrics.MetricWorkspaceStarts]
	assert.Equal(t, "{start}", startsM.Unit)
	coldDP, found := findInt64DataPoint(
		t,
		startsM.Data.(metricdata.Sum[int64]).DataPoints,
		metrics.AttrWorkspaceStartKind.String(metrics.WorkspaceStartKindCold),
		metrics.AttrWorkspaceOutcome.String(metrics.WorkspaceOutcomeSuccess),
	)
	require.True(t, found)
	assert.Equal(t, int64(4), coldDP.Value)

	failDP, found := findInt64DataPoint(
		t,
		startsM.Data.(metricdata.Sum[int64]).DataPoints,
		metrics.AttrWorkspaceStartKind.String(metrics.WorkspaceStartKindResume),
		metrics.AttrWorkspaceOutcome.String(metrics.WorkspaceOutcomeFailure),
		metrics.AttrErrorType.String("unschedulable"),
	)
	require.True(t, found)
	assert.Equal(t, int64(4), failDP.Value)

	startDurM := collected[metrics.MetricWorkspaceStartDuration]
	assert.Equal(t, "s", startDurM.Unit)
	startHistDP, found := findHistogramDataPoint(
		t,
		startDurM.Data.(metricdata.Histogram[float64]).DataPoints,
		metrics.AttrWorkspaceStartKind.String(metrics.WorkspaceStartKindCold),
		metrics.AttrWorkspaceOutcome.String(metrics.WorkspaceOutcomeSuccess),
	)
	require.True(t, found)
	assert.Equal(t, uint64(4), startHistDP.Count)
	assert.InDelta(t, 12.0, startHistDP.Sum, 1e-9)
	assert.Equal(t, []float64{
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
	}, startHistDP.Bounds)

	suspendDurM := collected[metrics.MetricWorkspaceSuspendDur]
	assert.Equal(t, "s", suspendDurM.Unit)
	suspendHistDP, found := findHistogramDataPoint(
		t,
		suspendDurM.Data.(metricdata.Histogram[float64]).DataPoints,
		metrics.AttrWorkspaceSuspendTrigger.String(metrics.SuspendTriggerIdle),
	)
	require.True(t, found)
	assert.Equal(t, uint64(4), suspendHistDP.Count)
	assert.InDelta(t, 16.0, suspendHistDP.Sum, 1e-9)
	assert.Equal(t, []float64{
		0.5,
		1,
		2,
		5,
		10,
		20,
		30,
		60,
		120,
	}, suspendHistDP.Bounds)

	stateDurM := collected[metrics.MetricWorkspaceStateDuration]
	assert.Equal(t, "s", stateDurM.Unit)
	activeHistDP, found := findHistogramDataPoint(
		t,
		stateDurM.Data.(metricdata.Histogram[float64]).DataPoints,
		metrics.AttrWorkspaceState.String(metrics.WorkspaceStateActive),
	)
	require.True(t, found)
	assert.Equal(t, uint64(4), activeHistDP.Count)
	assert.InDelta(t, 2400.0, activeHistDP.Sum, 1e-9)
	assert.Equal(t, []float64{
		60,
		300,
		900,
		1800,
		3600,
		14400,
		43200,
		86400,
	}, activeHistDP.Bounds)
}

func TestWorkspaceMetrics_ReasonAndArchiveTelemetry(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))

	t.Cleanup(func() {
		assert.NoError(t, mp.Shutdown(context.Background()))
	})

	wm, err := metrics.NewWorkspaceMetrics(mp.Meter(metrics.InstrumentationName))
	require.NoError(t, err)

	reg, err := wm.RegisterWorkspaceObserver(func(_ context.Context) ([]metrics.WorkspaceSnapshot, error) {
		return []metrics.WorkspaceSnapshot{
			{
				Phase:        metrics.WorkspacePhaseRunning,
				Mode:         metrics.WorkspaceModeDedicated,
				ArchiveState: metrics.WorkspaceArchiveStateActive,
			},
			{
				Phase:        metrics.WorkspacePhaseDegraded,
				Mode:         metrics.WorkspaceModeDedicated,
				Reason:       metrics.WorkspaceReasonUnschedulable,
				ArchiveState: metrics.WorkspaceArchiveStateActive,
			},
			{
				Phase:        metrics.WorkspacePhaseSuspended,
				Mode:         metrics.WorkspaceModeDedicated,
				Reason:       metrics.WorkspaceReasonArchiveFailed,
				ArchiveState: metrics.WorkspaceArchiveStateFailed,
			},
			{
				Phase:        metrics.WorkspacePhaseSuspended,
				Mode:         metrics.WorkspaceModeDedicated,
				ArchiveState: metrics.WorkspaceArchiveStateArchived,
			},
		}, nil
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		assert.NoError(t, reg.Unregister())
	})

	ctx := context.Background()
	wm.RecordDegradedTransition(ctx, metrics.WorkspaceReasonUnschedulable)
	wm.RecordDegradedTransition(ctx, "")
	wm.RecordArchive(ctx, metrics.WorkspaceArchiveOperationArchive, metrics.WorkspaceOutcomeSuccess, 45*time.Second)
	wm.RecordArchive(ctx, metrics.WorkspaceArchiveOperationRestore, metrics.WorkspaceOutcomeFailure, 12*time.Second)

	collected := collectMetrics(t, reader)

	reasonDPs := collected[metrics.MetricWorkspaceReasonCount].Data.(metricdata.Gauge[int64]).DataPoints
	require.Len(t, reasonDPs, 2)

	unschedDP, found := findInt64DataPoint(
		t,
		reasonDPs,
		metrics.AttrWorkspacePhase.String(metrics.WorkspacePhaseDegraded),
		metrics.AttrWorkspaceReason.String(metrics.WorkspaceReasonUnschedulable),
	)
	require.True(t, found)
	assert.Equal(t, int64(1), unschedDP.Value)

	archiveFailReasonDP, found := findInt64DataPoint(
		t,
		reasonDPs,
		metrics.AttrWorkspacePhase.String(metrics.WorkspacePhaseSuspended),
		metrics.AttrWorkspaceReason.String(metrics.WorkspaceReasonArchiveFailed),
	)
	require.True(t, found)
	assert.Equal(t, int64(1), archiveFailReasonDP.Value)

	archiveDPs := collected[metrics.MetricWorkspaceArchiveCount].Data.(metricdata.Gauge[int64]).DataPoints
	activeArchDP, found := findInt64DataPoint(
		t,
		archiveDPs,
		metrics.AttrWorkspaceArchiveState.String(metrics.WorkspaceArchiveStateActive),
	)
	require.True(t, found)
	assert.Equal(t, int64(2), activeArchDP.Value)

	failedArchDP, found := findInt64DataPoint(
		t,
		archiveDPs,
		metrics.AttrWorkspaceArchiveState.String(metrics.WorkspaceArchiveStateFailed),
	)
	require.True(t, found)
	assert.Equal(t, int64(1), failedArchDP.Value)

	archivedDP, found := findInt64DataPoint(
		t,
		archiveDPs,
		metrics.AttrWorkspaceArchiveState.String(metrics.WorkspaceArchiveStateArchived),
	)
	require.True(t, found)
	assert.Equal(t, int64(1), archivedDP.Value)

	degradedDPs := collected[metrics.MetricWorkspaceDegradedTransitions].Data.(metricdata.Sum[int64]).DataPoints
	degUnschedDP, found := findInt64DataPoint(
		t,
		degradedDPs,
		metrics.AttrWorkspaceReason.String(metrics.WorkspaceReasonUnschedulable),
	)
	require.True(t, found)
	assert.Equal(t, int64(1), degUnschedDP.Value)

	degOtherDP, found := findInt64DataPoint(
		t,
		degradedDPs,
		metrics.AttrWorkspaceReason.String(metrics.WorkspaceReasonOther),
	)
	require.True(t, found)
	assert.Equal(t, int64(1), degOtherDP.Value)

	archTransDPs := collected[metrics.MetricWorkspaceArchiveTransitions].Data.(metricdata.Sum[int64]).DataPoints
	archOKDP, found := findInt64DataPoint(
		t,
		archTransDPs,
		metrics.AttrWorkspaceArchiveOperation.String(metrics.WorkspaceArchiveOperationArchive),
		metrics.AttrWorkspaceOutcome.String(metrics.WorkspaceOutcomeSuccess),
	)
	require.True(t, found)
	assert.Equal(t, int64(1), archOKDP.Value)

	archDurDPs := collected[metrics.MetricWorkspaceArchiveDuration].Data.(metricdata.Histogram[float64]).DataPoints
	archDurDP, found := findHistogramDataPoint(
		t,
		archDurDPs,
		metrics.AttrWorkspaceArchiveOperation.String(metrics.WorkspaceArchiveOperationArchive),
		metrics.AttrWorkspaceOutcome.String(metrics.WorkspaceOutcomeSuccess),
	)
	require.True(t, found)
	assert.Equal(t, uint64(1), archDurDP.Count)
	assert.InDelta(t, 45.0, archDurDP.Sum, 1e-6)
}

func TestWorkspaceMetrics_NilSafe(t *testing.T) {
	t.Parallel()

	var wm *metrics.WorkspaceMetrics

	ctx := context.Background()
	wm.RecordStart(ctx, metrics.WorkspaceStartKindCold, metrics.WorkspaceOutcomeSuccess, "", time.Second)
	wm.RecordSuspend(ctx, metrics.SuspendTriggerManual, time.Second)
	wm.RecordStateDuration(ctx, metrics.WorkspaceStateActive, time.Minute)
	wm.RecordDegradedTransition(ctx, metrics.WorkspaceReasonUnschedulable)
	wm.RecordArchive(ctx, metrics.WorkspaceArchiveOperationArchive, metrics.WorkspaceOutcomeSuccess, time.Second)
	_, err := wm.RegisterWorkspaceObserver(func(_ context.Context) ([]metrics.WorkspaceSnapshot, error) {
		return nil, nil
	})
	require.Error(t, err)

	noopWM, err := metrics.NewWorkspaceMetrics(nil)
	require.NoError(t, err)
	noopWM.RecordStart(ctx, "", "", "", -time.Second)
	noopWM.RecordArchive(ctx, "", "", -time.Second)
}
