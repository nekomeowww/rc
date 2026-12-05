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
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/pkg/metrics"
)

func collectControllerMetrics(t *testing.T, reader *sdkmetric.ManualReader) map[string]metricdata.Metrics {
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

func findCtrlInt64DP(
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

func findCtrlHistDP(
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

func TestRegisterWorkspaceMetricsObserver(t *testing.T) {
	t.Parallel()

	scheme := runtime.NewScheme()
	require.NoError(t, workspacesv1alpha1.AddToScheme(scheme))

	wsRunning := &workspacesv1alpha1.Workspace{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "ws-alpha",
			Namespace: "team-a",
		},
		Spec: workspacesv1alpha1.WorkspaceSpec{
			DesiredState: workspacesv1alpha1.WorkspaceDesiredStateRunning,
			Storage: &workspacesv1alpha1.PersistentStorageSpec{
				Size: resource.MustParse("20Gi"),
			},
			Resources: corev1.ResourceRequirements{
				Limits: corev1.ResourceList{
					corev1.ResourceCPU:    resource.MustParse("2"),
					corev1.ResourceMemory: resource.MustParse("4Gi"),
				},
				Requests: corev1.ResourceList{
					corev1.ResourceCPU:    resource.MustParse("500m"),
					corev1.ResourceMemory: resource.MustParse("1Gi"),
				},
			},
			Mounts: []workspacesv1alpha1.WorkspaceMount{
				{
					Name:        "project",
					Path:        "project",
					WorktreeRef: &workspacesv1alpha1.LocalReference{Name: "wt-1"},
					ReadOnly:    false,
				},
				{
					Name:          "docs",
					Path:          "docs",
					RepositoryRef: &workspacesv1alpha1.LocalReference{Name: "repo-1"},
					ReadOnly:      true,
				},
			},
			SecretRefs: []workspacesv1alpha1.LocalReference{
				{Name: "sec-1"},
			},
			CredentialRefs: []workspacesv1alpha1.LocalReference{
				{Name: "cred-1"},
				{Name: "cred-2"},
			},
			AgentCredentialRefs: []workspacesv1alpha1.LocalReference{
				{Name: "agent-1"},
			},
		},
		Status: workspacesv1alpha1.WorkspaceStatus{
			Lifecycle: &workspacesv1alpha1.WorkspaceLifecycleStatus{
				ActiveExecutions: 3,
			},
			Conditions: []metav1.Condition{
				{
					Type:   workspacesv1alpha1.WorkspaceConditionReady,
					Status: metav1.ConditionTrue,
					Reason: testWorkspaceReadyReason,
				},
			},
		},
	}

	wsSuspended := &workspacesv1alpha1.Workspace{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "ws-beta",
			Namespace: "team-b",
		},
		Spec: workspacesv1alpha1.WorkspaceSpec{
			DesiredState: workspacesv1alpha1.WorkspaceDesiredStateSuspended,
			Storage: &workspacesv1alpha1.PersistentStorageSpec{
				Size: resource.MustParse("10Gi"),
			},
		},
		Status: workspacesv1alpha1.WorkspaceStatus{
			Conditions: []metav1.Condition{
				{
					Type:   workspacesv1alpha1.WorkspaceConditionReady,
					Status: metav1.ConditionFalse,
					Reason: reasonSuspended,
				},
			},
		},
	}

	fakeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(wsRunning, wsSuspended).Build()

	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() {
		assert.NoError(t, mp.Shutdown(context.Background()))
	})

	wm, err := metrics.NewWorkspaceMetrics(mp.Meter(metrics.InstrumentationName))
	require.NoError(t, err)

	reg, err := RegisterWorkspaceMetricsObserver(fakeClient, wm)
	require.NoError(t, err)
	t.Cleanup(func() {
		assert.NoError(t, reg.Unregister())
	})

	collected := collectControllerMetrics(t, reader)

	countDP, found := findCtrlInt64DP(
		t,
		collected[metrics.MetricWorkspaceCount].Data.(metricdata.Gauge[int64]).DataPoints,
		metrics.AttrWorkspacePhase.String(metrics.WorkspacePhaseRunning),
		metrics.AttrWorkspaceMode.String(metrics.WorkspaceModeDedicated),
	)
	require.True(t, found)
	assert.Equal(t, int64(1), countDP.Value)

	suspDP, found := findCtrlInt64DP(
		t,
		collected[metrics.MetricWorkspaceCount].Data.(metricdata.Gauge[int64]).DataPoints,
		metrics.AttrWorkspacePhase.String(metrics.WorkspacePhaseSuspended),
		metrics.AttrWorkspaceMode.String(metrics.WorkspaceModeDedicated),
	)
	require.True(t, found)
	assert.Equal(t, int64(1), suspDP.Value)

	execDP, found := findCtrlInt64DP(
		t,
		collected[metrics.MetricWorkspaceExecutionAct].Data.(metricdata.Gauge[int64]).DataPoints,
		metrics.AttrWorkspaceMode.String(metrics.WorkspaceModeDedicated),
	)
	require.True(t, found)
	assert.Equal(t, int64(3), execDP.Value)

	// Verify no workspace name or namespace attribute leaks onto any metric.
	for name, m := range collected {
		if gauge, ok := m.Data.(metricdata.Gauge[int64]); ok {
			for _, dp := range gauge.DataPoints {
				for _, kv := range dp.Attributes.ToSlice() {
					assert.NotContains(t, string(kv.Key), "name", "metric %s leaked high-cardinality attribute %s", name, kv.Key)
					assert.NotContains(t, string(kv.Key), "namespace", "metric %s leaked high-cardinality attribute %s", name, kv.Key)
				}
			}
		}
	}
}

func TestWorkspaceTransitionMetrics_NoDuplicateRecording(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() {
		assert.NoError(t, mp.Shutdown(context.Background()))
	})

	wm, err := metrics.NewWorkspaceMetrics(mp.Meter(metrics.InstrumentationName))
	require.NoError(t, err)

	r := &WorkspaceReconciler{
		Metrics: wm,
	}

	ctx := context.Background()
	key := types.NamespacedName{
		Namespace: "team-a",
		Name:      "ws-1",
	}
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

	ws := &workspacesv1alpha1.Workspace{
		ObjectMeta: metav1.ObjectMeta{
			Name:              key.Name,
			Namespace:         key.Namespace,
			Generation:        1,
			CreationTimestamp: metav1.NewTime(t0),
		},
		Spec: workspacesv1alpha1.WorkspaceSpec{
			DesiredState: workspacesv1alpha1.WorkspaceDesiredStateRunning,
		},
	}

	// 1. Starting -> Unschedulable (recorded once, repeated reconcile ignored) -> Ready (cold start)
	before := captureWorkspaceStatusSnapshot(ws)
	r.recordWorkspaceTransition(ctx, key, before, ws, metav1.ConditionFalse, reasonStarting, 1, t0.Add(2*time.Second))
	ws.Status.ObservedGeneration = 1
	ws.Status.Conditions = []metav1.Condition{
		{
			Type:   workspacesv1alpha1.WorkspaceConditionReady,
			Status: metav1.ConditionFalse,
			Reason: reasonStarting,
		},
	}

	before = captureWorkspaceStatusSnapshot(ws)
	r.recordWorkspaceTransition(ctx, key, before, ws, metav1.ConditionFalse, workspacesv1alpha1.WorkspaceReasonUnschedulable, 1, t0.Add(5*time.Second))
	ws.Status.Conditions[0].Reason = workspacesv1alpha1.WorkspaceReasonUnschedulable

	// Repeated reconcile while still Unschedulable on same generation -> must NOT double-count.
	before = captureWorkspaceStatusSnapshot(ws)
	r.recordWorkspaceTransition(ctx, key, before, ws, metav1.ConditionFalse, workspacesv1alpha1.WorkspaceReasonUnschedulable, 1, t0.Add(8*time.Second))

	// Now transitions to Ready=True at t0+12s.
	before = captureWorkspaceStatusSnapshot(ws)
	r.recordWorkspaceTransition(ctx, key, before, ws, metav1.ConditionTrue, testWorkspaceReadyReason, 1, t0.Add(12*time.Second))
	runningSince := metav1.NewTime(t0.Add(12 * time.Second))
	ws.Status.RunningSince = &runningSince
	ws.Status.Conditions[0].Status = metav1.ConditionTrue
	ws.Status.Conditions[0].Reason = testWorkspaceReadyReason

	// Repeated Ready reconcile -> must NOT double-count start.
	before = captureWorkspaceStatusSnapshot(ws)
	r.recordWorkspaceTransition(ctx, key, before, ws, metav1.ConditionTrue, testWorkspaceReadyReason, 1, t0.Add(20*time.Second))

	// 2. Suspend initiated at t0+612s (active for 600s) with Idle reason -> completed at t0+615s (suspend took 3s).
	ws.Generation = 2
	ws.Spec.DesiredState = workspacesv1alpha1.WorkspaceDesiredStateSuspended
	ws.Status.Lifecycle = &workspacesv1alpha1.WorkspaceLifecycleStatus{
		LastAutomaticSuspendReason: workspacesv1alpha1.WorkspaceAutomaticSuspendIdle,
	}
	before = captureWorkspaceStatusSnapshot(ws)
	r.recordWorkspaceTransition(ctx, key, before, ws, metav1.ConditionFalse, "Stopping", 2, t0.Add(612*time.Second))

	before = captureWorkspaceStatusSnapshot(ws)
	suspendedAt := metav1.NewTime(t0.Add(615 * time.Second))
	ws.Status.SuspendedAt = &suspendedAt
	ws.Status.ObservedGeneration = 2
	ws.Status.Conditions[0].Status = metav1.ConditionFalse
	ws.Status.Conditions[0].Reason = reasonSuspended
	r.recordWorkspaceTransition(ctx, key, before, ws, metav1.ConditionFalse, reasonSuspended, 2, t0.Add(615*time.Second))

	// Repeated Suspended reconcile -> must NOT double-count suspend or active duration.
	before = captureWorkspaceStatusSnapshot(ws)
	r.recordWorkspaceTransition(ctx, key, before, ws, metav1.ConditionFalse, reasonSuspended, 2, t0.Add(630*time.Second))

	// ROOT CAUSE:
	// Editing a spec field (bumping metadata.generation) on an already-suspended
	// Workspace previously triggered recordWorkspaceSuspended because justSuspended
	// checked before.observedGeneration != after.Generation, double-counting
	// suspensions and recording the entire suspended time as suspend duration.
	ws.Generation = 3
	ws.Status.Conditions[0].LastTransitionTime = metav1.NewTime(t0.Add(615 * time.Second))
	before = captureWorkspaceStatusSnapshot(ws)
	ws.Status.ObservedGeneration = 3
	r.recordWorkspaceTransition(ctx, key, before, ws, metav1.ConditionFalse, reasonSuspended, 3, t0.Add(900*time.Second))

	// 3. Resume initiated at t0+1215s (suspended for 600s) -> Ready at t0+1220s (resume took 5s).
	ws.Generation = 4
	ws.Spec.DesiredState = workspacesv1alpha1.WorkspaceDesiredStateRunning
	before = captureWorkspaceStatusSnapshot(ws)
	ws.Status.SuspendedAt = nil
	ws.Status.ObservedGeneration = 4
	ws.Status.Conditions[0].Reason = reasonStarting
	r.recordWorkspaceTransition(ctx, key, before, ws, metav1.ConditionFalse, reasonStarting, 4, t0.Add(1215*time.Second))

	before = captureWorkspaceStatusSnapshot(ws)
	r.recordWorkspaceTransition(ctx, key, before, ws, metav1.ConditionTrue, testWorkspaceReadyReason, 4, t0.Add(1220*time.Second))

	collected := collectControllerMetrics(t, reader)

	// Starts: 1 cold success, 1 cold failure (unschedulable), 1 resume success
	startsDPs := collected[metrics.MetricWorkspaceStarts].Data.(metricdata.Sum[int64]).DataPoints
	coldOK, found := findCtrlInt64DP(
		t,
		startsDPs,
		metrics.AttrWorkspaceStartKind.String(metrics.WorkspaceStartKindCold),
		metrics.AttrWorkspaceOutcome.String(metrics.WorkspaceOutcomeSuccess),
	)
	require.True(t, found)
	assert.Equal(t, int64(1), coldOK.Value)

	coldFail, found := findCtrlInt64DP(
		t,
		startsDPs,
		metrics.AttrWorkspaceStartKind.String(metrics.WorkspaceStartKindCold),
		metrics.AttrWorkspaceOutcome.String(metrics.WorkspaceOutcomeFailure),
		metrics.AttrErrorType.String("unschedulable"),
	)
	require.True(t, found)
	assert.Equal(t, int64(1), coldFail.Value)

	resumeOK, found := findCtrlInt64DP(
		t,
		startsDPs,
		metrics.AttrWorkspaceStartKind.String(metrics.WorkspaceStartKindResume),
		metrics.AttrWorkspaceOutcome.String(metrics.WorkspaceOutcomeSuccess),
	)
	require.True(t, found)
	assert.Equal(t, int64(1), resumeOK.Value)

	// Start durations: cold=12s, resume=5s
	startDurDPs := collected[metrics.MetricWorkspaceStartDuration].Data.(metricdata.Histogram[float64]).DataPoints
	coldDur, found := findCtrlHistDP(
		t,
		startDurDPs,
		metrics.AttrWorkspaceStartKind.String(metrics.WorkspaceStartKindCold),
		metrics.AttrWorkspaceOutcome.String(metrics.WorkspaceOutcomeSuccess),
	)
	require.True(t, found)
	assert.InDelta(t, 12.0, coldDur.Sum, 1e-6)

	resumeDur, found := findCtrlHistDP(
		t,
		startDurDPs,
		metrics.AttrWorkspaceStartKind.String(metrics.WorkspaceStartKindResume),
		metrics.AttrWorkspaceOutcome.String(metrics.WorkspaceOutcomeSuccess),
	)
	require.True(t, found)
	assert.InDelta(t, 5.0, resumeDur.Sum, 1e-6)

	// Suspend duration: trigger=idle, 3s, count=1
	suspDur, found := findCtrlHistDP(
		t,
		collected[metrics.MetricWorkspaceSuspendDur].Data.(metricdata.Histogram[float64]).DataPoints,
		metrics.AttrWorkspaceSuspendTrigger.String(metrics.SuspendTriggerIdle),
	)
	require.True(t, found)
	assert.Equal(t, uint64(1), suspDur.Count)
	assert.InDelta(t, 3.0, suspDur.Sum, 1e-6)

	// State durations: active=603s (615-12), suspended=600s (1215-615), count=1 each
	stateDurDPs := collected[metrics.MetricWorkspaceStateDuration].Data.(metricdata.Histogram[float64]).DataPoints
	activeDur, found := findCtrlHistDP(
		t,
		stateDurDPs,
		metrics.AttrWorkspaceState.String(metrics.WorkspaceStateActive),
	)
	require.True(t, found)
	assert.Equal(t, uint64(1), activeDur.Count)
	assert.InDelta(t, 603.0, activeDur.Sum, 1e-6)

	suspendedDur, found := findCtrlHistDP(
		t,
		stateDurDPs,
		metrics.AttrWorkspaceState.String(metrics.WorkspaceStateSuspended),
	)
	require.True(t, found)
	assert.Equal(t, uint64(1), suspendedDur.Count)
	assert.InDelta(t, 600.0, suspendedDur.Sum, 1e-6)
}
