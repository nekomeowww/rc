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
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	sdkmetricdata "go.opentelemetry.io/otel/sdk/metric/metricdata"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	clocktesting "k8s.io/utils/clock/testing"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/metrics"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
)

func collectControllerMetrics(t *testing.T, reader *sdkmetric.ManualReader) map[string]sdkmetricdata.Metrics {
	t.Helper()

	var rm sdkmetricdata.ResourceMetrics

	require.NoError(t, reader.Collect(context.Background(), &rm))

	out := make(map[string]sdkmetricdata.Metrics)

	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			out[m.Name] = m
		}
	}

	return out
}

func findCtrlInt64DP(
	t *testing.T,
	dps []sdkmetricdata.DataPoint[int64],
	want ...attribute.KeyValue,
) (sdkmetricdata.DataPoint[int64], bool) {
	t.Helper()

	wantSet := attribute.NewSet(want...)
	for _, dp := range dps {
		if dp.Attributes.Equals(&wantSet) {
			return dp, true
		}
	}

	return sdkmetricdata.DataPoint[int64]{}, false
}

func findCtrlHistDP(
	t *testing.T,
	dps []sdkmetricdata.HistogramDataPoint[float64],
	want ...attribute.KeyValue,
) (sdkmetricdata.HistogramDataPoint[float64], bool) {
	t.Helper()

	wantSet := attribute.NewSet(want...)
	for _, dp := range dps {
		if dp.Attributes.Equals(&wantSet) {
			return dp, true
		}
	}

	return sdkmetricdata.HistogramDataPoint[float64]{}, false
}

func TestRegisterWorkspaceMetricsObserver(t *testing.T) {
	t.Parallel()

	scheme := newTestScheme(t)

	wsRunning := &workspacesv1alpha1.Workspace{
		Name:      "ws-alpha",
		Namespace: "team-a",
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
		Name:      "ws-beta",
		Namespace: "team-b",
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
					Reason: workspaceobj.ReasonSuspended,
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
		collected[metrics.MetricWorkspaceCount].Data.(sdkmetricdata.Gauge[int64]).DataPoints,
		metrics.AttrWorkspacePhase.String(metrics.WorkspacePhaseRunning),
		metrics.AttrWorkspaceMode.String(metrics.WorkspaceModeDedicated),
	)
	require.True(t, found)
	assert.Equal(t, int64(1), countDP.Value)

	suspDP, found := findCtrlInt64DP(
		t,
		collected[metrics.MetricWorkspaceCount].Data.(sdkmetricdata.Gauge[int64]).DataPoints,
		metrics.AttrWorkspacePhase.String(metrics.WorkspacePhaseSuspended),
		metrics.AttrWorkspaceMode.String(metrics.WorkspaceModeDedicated),
	)
	require.True(t, found)
	assert.Equal(t, int64(1), suspDP.Value)

	execDP, found := findCtrlInt64DP(
		t,
		collected[metrics.MetricWorkspaceExecutionAct].Data.(sdkmetricdata.Gauge[int64]).DataPoints,
		metrics.AttrWorkspaceMode.String(metrics.WorkspaceModeDedicated),
	)
	require.True(t, found)
	assert.Equal(t, int64(3), execDP.Value)

	// Verify no workspace name or namespace attribute leaks onto any metric.
	for name, m := range collected {
		if gauge, ok := m.Data.(sdkmetricdata.Gauge[int64]); ok {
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
		Name:              key.Name,
		Namespace:         key.Namespace,
		Generation:        1,
		CreationTimestamp: metav1.NewTime(t0),
		Spec: workspacesv1alpha1.WorkspaceSpec{
			DesiredState: workspacesv1alpha1.WorkspaceDesiredStateRunning,
		},
	}

	// 1. Starting -> Unschedulable (transient scale-up wait, must NOT record failure)
	//    -> AdmissionRejected (recorded once, repeated reconcile ignored) -> Ready (cold start)
	before := captureWorkspaceStatusSnapshot(ws)
	r.recordWorkspaceTransition(ctx, key, before, ws, metav1.ConditionFalse, workspaceobj.ReasonStarting, 1, t0.Add(2*time.Second))
	ws.Status.ObservedGeneration = 1
	ws.Status.Conditions = []metav1.Condition{
		{
			Type:   workspacesv1alpha1.WorkspaceConditionReady,
			Status: metav1.ConditionFalse,
			Reason: workspaceobj.ReasonStarting,
		},
	}

	before = captureWorkspaceStatusSnapshot(ws)
	r.recordWorkspaceTransition(ctx, key, before, ws, metav1.ConditionFalse, workspacesv1alpha1.WorkspaceReasonUnschedulable, 1, t0.Add(4*time.Second))
	ws.Status.Conditions[0].Reason = workspacesv1alpha1.WorkspaceReasonUnschedulable

	before = captureWorkspaceStatusSnapshot(ws)
	r.recordWorkspaceTransition(ctx, key, before, ws, metav1.ConditionFalse, workspacesv1alpha1.WorkspaceReasonAdmissionRejected, 1, t0.Add(5*time.Second))
	ws.Status.Conditions[0].Reason = workspacesv1alpha1.WorkspaceReasonAdmissionRejected

	// Repeated reconcile while still AdmissionRejected on same generation -> must NOT double-count.
	before = captureWorkspaceStatusSnapshot(ws)
	r.recordWorkspaceTransition(ctx, key, before, ws, metav1.ConditionFalse, workspacesv1alpha1.WorkspaceReasonAdmissionRejected, 1, t0.Add(8*time.Second))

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
	ws.Status.Conditions[0].Reason = workspaceobj.ReasonSuspended
	r.recordWorkspaceTransition(ctx, key, before, ws, metav1.ConditionFalse, workspaceobj.ReasonSuspended, 2, t0.Add(615*time.Second))

	// Repeated Suspended reconcile -> must NOT double-count suspend or active duration.
	before = captureWorkspaceStatusSnapshot(ws)
	r.recordWorkspaceTransition(ctx, key, before, ws, metav1.ConditionFalse, workspaceobj.ReasonSuspended, 2, t0.Add(630*time.Second))

	// ROOT CAUSE:
	// Editing a spec field (bumping metadata.generation) on an already-suspended
	// Workspace previously triggered recordWorkspaceSuspended because justSuspended
	// checked before.observedGeneration != after.Generation, double-counting
	// suspensions and recording the entire suspended time as suspend duration.
	ws.Generation = 3
	ws.Status.Conditions[0].LastTransitionTime = metav1.NewTime(t0.Add(615 * time.Second))
	before = captureWorkspaceStatusSnapshot(ws)
	ws.Status.ObservedGeneration = 3
	r.recordWorkspaceTransition(ctx, key, before, ws, metav1.ConditionFalse, workspaceobj.ReasonSuspended, 3, t0.Add(900*time.Second))

	// 3. Resume initiated at t0+1215s (suspended for 600s) -> Ready at t0+1220s (resume took 5s).
	ws.Generation = 4
	ws.Spec.DesiredState = workspacesv1alpha1.WorkspaceDesiredStateRunning
	before = captureWorkspaceStatusSnapshot(ws)
	ws.Status.SuspendedAt = nil
	ws.Status.ObservedGeneration = 4
	ws.Status.Conditions[0].Reason = workspaceobj.ReasonStarting
	r.recordWorkspaceTransition(ctx, key, before, ws, metav1.ConditionFalse, workspaceobj.ReasonStarting, 4, t0.Add(1215*time.Second))

	before = captureWorkspaceStatusSnapshot(ws)
	r.recordWorkspaceTransition(ctx, key, before, ws, metav1.ConditionTrue, testWorkspaceReadyReason, 4, t0.Add(1220*time.Second))

	collected := collectControllerMetrics(t, reader)

	// Starts: 1 cold success, 1 cold failure (admission_rejected), 1 resume success (0 unschedulable failures)
	startsDPs := collected[metrics.MetricWorkspaceStarts].Data.(sdkmetricdata.Sum[int64]).DataPoints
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
		metrics.AttrErrorType.String("admission_rejected"),
	)
	require.True(t, found)
	assert.Equal(t, int64(1), coldFail.Value)

	_, unschedulableFound := findCtrlInt64DP(
		t,
		startsDPs,
		metrics.AttrWorkspaceStartKind.String(metrics.WorkspaceStartKindCold),
		metrics.AttrWorkspaceOutcome.String(metrics.WorkspaceOutcomeFailure),
		metrics.AttrErrorType.String("unschedulable"),
	)
	assert.False(t, unschedulableFound, "transient Unschedulable must not be counted as start failure")

	resumeOK, found := findCtrlInt64DP(
		t,
		startsDPs,
		metrics.AttrWorkspaceStartKind.String(metrics.WorkspaceStartKindResume),
		metrics.AttrWorkspaceOutcome.String(metrics.WorkspaceOutcomeSuccess),
	)
	require.True(t, found)
	assert.Equal(t, int64(1), resumeOK.Value)

	// Start durations: cold=10s (12-2), resume=5s
	startDurDPs := collected[metrics.MetricWorkspaceStartDuration].Data.(sdkmetricdata.Histogram[float64]).DataPoints
	coldDur, found := findCtrlHistDP(
		t,
		startDurDPs,
		metrics.AttrWorkspaceStartKind.String(metrics.WorkspaceStartKindCold),
		metrics.AttrWorkspaceOutcome.String(metrics.WorkspaceOutcomeSuccess),
	)
	require.True(t, found)
	assert.InDelta(t, 10.0, coldDur.Sum, 1e-6)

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
		collected[metrics.MetricWorkspaceSuspendDur].Data.(sdkmetricdata.Histogram[float64]).DataPoints,
		metrics.AttrWorkspaceSuspendTrigger.String(metrics.SuspendTriggerIdle),
	)
	require.True(t, found)
	assert.Equal(t, uint64(1), suspDur.Count)
	assert.InDelta(t, 3.0, suspDur.Sum, 1e-6)

	// State durations: active=603s (615-12), suspended=600s (1215-615), count=1 each
	stateDurDPs := collected[metrics.MetricWorkspaceStateDuration].Data.(sdkmetricdata.Histogram[float64]).DataPoints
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

func newTestWorkspaceMetricsReconciler(t *testing.T) (*WorkspaceReconciler, *sdkmetric.ManualReader) {
	t.Helper()

	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))

	t.Cleanup(func() {
		assert.NoError(t, mp.Shutdown(context.Background()))
	})

	wm, err := metrics.NewWorkspaceMetrics(mp.Meter(metrics.InstrumentationName))
	require.NoError(t, err)

	return &WorkspaceReconciler{
		Metrics: wm,
	}, reader
}

// ROOT CAUSE:
//
// Resuming or rescheduling a weeks-old Workspace recorded multi-week values for
// rc_workspace_start_duration_seconds under kind="cold" because:
//  1. Resume detection only checked before.suspendedAt != nil, missing older
//     suspended Workspaces whose Ready condition had Reason="Suspended" without
//     status.suspendedAt populated.
//  2. recordWorkspaceStartOnset, recordWorkspaceStartSuccess, and
//     recordWorkspaceStartFailure fell back to after.CreationTimestamp.Time
//     when metricsTracker had no in-memory entry, measuring the CR's age instead
//     of the start operation duration.
//
// The fix detects resume from either status.suspendedAt or Ready.Reason==Suspended,
// anchors onset at now, and only falls back to before.ready.LastTransitionTime
// when Ready=False with Reason Starting or Provisioning (skipping untracked starts
// instead of emitting CreationTimestamp age).
func TestWorkspaceStartDuration(t *testing.T) {
	t.Parallel()

	const twoWeeks = 14 * 24 * time.Hour

	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	key := types.NamespacedName{
		Namespace: testTenantA,
		Name:      "ws-old",
	}

	t.Run("resuming two-week-old suspended workspace with SuspendedAt records resume seconds", func(t *testing.T) {
		t.Parallel()

		r, reader := newTestWorkspaceMetricsReconciler(t)
		ctx := context.Background()
		suspendedAt := metav1.NewTime(t0.Add(time.Hour))
		resumeAt := t0.Add(twoWeeks)

		ws := &workspacesv1alpha1.Workspace{
			Name:              key.Name,
			Namespace:         key.Namespace,
			Generation:        2,
			CreationTimestamp: metav1.NewTime(t0),
			Spec: workspacesv1alpha1.WorkspaceSpec{
				DesiredState: workspacesv1alpha1.WorkspaceDesiredStateRunning,
			},
			Status: workspacesv1alpha1.WorkspaceStatus{
				SuspendedAt: &suspendedAt,
				Conditions: []metav1.Condition{
					{
						Type:               workspacesv1alpha1.WorkspaceConditionReady,
						Status:             metav1.ConditionFalse,
						Reason:             workspaceobj.ReasonSuspended,
						LastTransitionTime: suspendedAt,
					},
				},
			},
		}

		before := captureWorkspaceStatusSnapshot(ws)
		ws.Status.SuspendedAt = nil
		ws.Status.Conditions[0].Reason = workspaceobj.ReasonStarting
		ws.Status.Conditions[0].LastTransitionTime = metav1.NewTime(resumeAt)
		r.recordWorkspaceTransition(ctx, key, before, ws, metav1.ConditionFalse, workspaceobj.ReasonStarting, 2, resumeAt)

		before = captureWorkspaceStatusSnapshot(ws)
		r.recordWorkspaceTransition(ctx, key, before, ws, metav1.ConditionTrue, testWorkspaceReadyReason, 2, resumeAt.Add(5*time.Second))

		collected := collectControllerMetrics(t, reader)
		startDurDPs := collected[metrics.MetricWorkspaceStartDuration].Data.(sdkmetricdata.Histogram[float64]).DataPoints
		resumeDur, found := findCtrlHistDP(
			t,
			startDurDPs,
			metrics.AttrWorkspaceStartKind.String(metrics.WorkspaceStartKindResume),
			metrics.AttrWorkspaceOutcome.String(metrics.WorkspaceOutcomeSuccess),
		)
		require.True(t, found)
		assert.Equal(t, uint64(1), resumeDur.Count)
		assert.InDelta(t, 5.0, resumeDur.Sum, 1e-6)
	})

	t.Run("resuming two-week-old suspended workspace without SuspendedAt records resume seconds", func(t *testing.T) {
		t.Parallel()

		r, reader := newTestWorkspaceMetricsReconciler(t)
		ctx := context.Background()
		suspendedAt := metav1.NewTime(t0.Add(time.Hour))
		resumeAt := t0.Add(twoWeeks)

		ws := &workspacesv1alpha1.Workspace{
			Name:              key.Name,
			Namespace:         key.Namespace,
			Generation:        2,
			CreationTimestamp: metav1.NewTime(t0),
			Spec: workspacesv1alpha1.WorkspaceSpec{
				DesiredState: workspacesv1alpha1.WorkspaceDesiredStateRunning,
			},
			Status: workspacesv1alpha1.WorkspaceStatus{
				Conditions: []metav1.Condition{
					{
						Type:               workspacesv1alpha1.WorkspaceConditionReady,
						Status:             metav1.ConditionFalse,
						Reason:             workspaceobj.ReasonSuspended,
						LastTransitionTime: suspendedAt,
					},
				},
			},
		}

		before := captureWorkspaceStatusSnapshot(ws)
		ws.Status.Conditions[0].Reason = workspaceobj.ReasonStarting
		ws.Status.Conditions[0].LastTransitionTime = metav1.NewTime(resumeAt)
		r.recordWorkspaceTransition(ctx, key, before, ws, metav1.ConditionFalse, workspaceobj.ReasonStarting, 2, resumeAt)

		before = captureWorkspaceStatusSnapshot(ws)
		r.recordWorkspaceTransition(ctx, key, before, ws, metav1.ConditionTrue, testWorkspaceReadyReason, 2, resumeAt.Add(6*time.Second))

		collected := collectControllerMetrics(t, reader)
		startDurDPs := collected[metrics.MetricWorkspaceStartDuration].Data.(sdkmetricdata.Histogram[float64]).DataPoints
		resumeDur, found := findCtrlHistDP(
			t,
			startDurDPs,
			metrics.AttrWorkspaceStartKind.String(metrics.WorkspaceStartKindResume),
			metrics.AttrWorkspaceOutcome.String(metrics.WorkspaceOutcomeSuccess),
		)
		require.True(t, found)
		assert.Equal(t, uint64(1), resumeDur.Count)
		assert.InDelta(t, 6.0, resumeDur.Sum, 1e-6)

		_, coldFound := findCtrlHistDP(
			t,
			startDurDPs,
			metrics.AttrWorkspaceStartKind.String(metrics.WorkspaceStartKindCold),
			metrics.AttrWorkspaceOutcome.String(metrics.WorkspaceOutcomeSuccess),
		)
		assert.False(t, coldFound)
	})

	t.Run("resuming two-week-old workspace after controller restart uses Starting LastTransitionTime", func(t *testing.T) {
		t.Parallel()

		r, reader := newTestWorkspaceMetricsReconciler(t)
		ctx := context.Background()
		resumeAt := t0.Add(twoWeeks)

		// Controller restarted mid-resume: metricsTracker is empty, Ready=False/Starting.
		ws := &workspacesv1alpha1.Workspace{
			Name:              key.Name,
			Namespace:         key.Namespace,
			Generation:        2,
			CreationTimestamp: metav1.NewTime(t0),
			Spec: workspacesv1alpha1.WorkspaceSpec{
				DesiredState: workspacesv1alpha1.WorkspaceDesiredStateRunning,
			},
			Status: workspacesv1alpha1.WorkspaceStatus{
				Conditions: []metav1.Condition{
					{
						Type:               workspacesv1alpha1.WorkspaceConditionReady,
						Status:             metav1.ConditionFalse,
						Reason:             workspaceobj.ReasonStarting,
						LastTransitionTime: metav1.NewTime(resumeAt),
					},
				},
			},
		}

		before := captureWorkspaceStatusSnapshot(ws)
		r.recordWorkspaceTransition(ctx, key, before, ws, metav1.ConditionTrue, testWorkspaceReadyReason, 2, resumeAt.Add(7*time.Second))

		collected := collectControllerMetrics(t, reader)
		startDurDPs := collected[metrics.MetricWorkspaceStartDuration].Data.(sdkmetricdata.Histogram[float64]).DataPoints
		require.Len(t, startDurDPs, 1)
		assert.Equal(t, uint64(1), startDurDPs[0].Count)
		assert.InDelta(t, 7.0, startDurDPs[0].Sum, 1e-6)
	})

	t.Run("two-week-old workspace failing start without tracked attempt skips bogus creation age", func(t *testing.T) {
		t.Parallel()

		r, reader := newTestWorkspaceMetricsReconciler(t)
		ctx := context.Background()
		now := t0.Add(twoWeeks)

		ws := &workspacesv1alpha1.Workspace{
			Name:              key.Name,
			Namespace:         key.Namespace,
			Generation:        2,
			CreationTimestamp: metav1.NewTime(t0),
			Spec: workspacesv1alpha1.WorkspaceSpec{
				DesiredState: workspacesv1alpha1.WorkspaceDesiredStateRunning,
			},
			Status: workspacesv1alpha1.WorkspaceStatus{
				ObservedGeneration: 1,
				Conditions: []metav1.Condition{
					{
						Type:               workspacesv1alpha1.WorkspaceConditionReady,
						Status:             metav1.ConditionFalse,
						Reason:             workspacesv1alpha1.WorkspaceReasonRuntimeTerminal,
						LastTransitionTime: metav1.NewTime(t0.Add(24 * time.Hour)),
					},
				},
			},
		}

		before := captureWorkspaceStatusSnapshot(ws)
		r.recordWorkspaceTransition(ctx, key, before, ws, metav1.ConditionFalse, workspacesv1alpha1.WorkspaceReasonAdmissionRejected, 2, now)

		collected := collectControllerMetrics(t, reader)
		_, hasStartDur := collected[metrics.MetricWorkspaceStartDuration]
		assert.False(t, hasStartDur)
	})

	t.Run("two-week-old workspace failing start after controller restart uses Provisioning LastTransitionTime", func(t *testing.T) {
		t.Parallel()

		r, reader := newTestWorkspaceMetricsReconciler(t)
		ctx := context.Background()
		startedAt := t0.Add(twoWeeks)

		ws := &workspacesv1alpha1.Workspace{
			Name:              key.Name,
			Namespace:         key.Namespace,
			Generation:        2,
			CreationTimestamp: metav1.NewTime(t0),
			Spec: workspacesv1alpha1.WorkspaceSpec{
				DesiredState: workspacesv1alpha1.WorkspaceDesiredStateRunning,
			},
			Status: workspacesv1alpha1.WorkspaceStatus{
				Conditions: []metav1.Condition{
					{
						Type:               workspacesv1alpha1.WorkspaceConditionReady,
						Status:             metav1.ConditionFalse,
						Reason:             reasonProvisioning,
						LastTransitionTime: metav1.NewTime(startedAt),
					},
				},
			},
		}

		before := captureWorkspaceStatusSnapshot(ws)
		r.recordWorkspaceTransition(ctx, key, before, ws, metav1.ConditionFalse, workspacesv1alpha1.WorkspaceReasonAdmissionRejected, 2, startedAt.Add(8*time.Second))

		collected := collectControllerMetrics(t, reader)
		startDurDPs := collected[metrics.MetricWorkspaceStartDuration].Data.(sdkmetricdata.Histogram[float64]).DataPoints
		failDur, found := findCtrlHistDP(
			t,
			startDurDPs,
			metrics.AttrWorkspaceStartKind.String(metrics.WorkspaceStartKindCold),
			metrics.AttrWorkspaceOutcome.String(metrics.WorkspaceOutcomeFailure),
			metrics.AttrErrorType.String("admission_rejected"),
		)
		require.True(t, found)
		assert.Equal(t, uint64(1), failDur.Count)
		assert.InDelta(t, 8.0, failDur.Sum, 1e-6)
	})

	t.Run("two-week-old workspace recovering without tracked start or Starting condition skips bogus duration", func(t *testing.T) {
		t.Parallel()

		r, reader := newTestWorkspaceMetricsReconciler(t)
		ctx := context.Background()
		now := t0.Add(twoWeeks)

		ws := &workspacesv1alpha1.Workspace{
			Name:              key.Name,
			Namespace:         key.Namespace,
			Generation:        2,
			CreationTimestamp: metav1.NewTime(t0),
			Spec: workspacesv1alpha1.WorkspaceSpec{
				DesiredState: workspacesv1alpha1.WorkspaceDesiredStateRunning,
			},
			Status: workspacesv1alpha1.WorkspaceStatus{
				Conditions: []metav1.Condition{
					{
						Type:               workspacesv1alpha1.WorkspaceConditionReady,
						Status:             metav1.ConditionFalse,
						Reason:             workspacesv1alpha1.WorkspaceReasonUnschedulable,
						LastTransitionTime: metav1.NewTime(t0.Add(24 * time.Hour)),
					},
				},
			},
		}

		before := captureWorkspaceStatusSnapshot(ws)
		r.recordWorkspaceTransition(ctx, key, before, ws, metav1.ConditionTrue, testWorkspaceReadyReason, 2, now)

		collected := collectControllerMetrics(t, reader)
		_, hasStartDur := collected[metrics.MetricWorkspaceStartDuration]
		assert.False(t, hasStartDur)
	})

	t.Run("brand-new cold start uses onset time and falls back to Starting LastTransitionTime on restart", func(t *testing.T) {
		t.Parallel()

		r, reader := newTestWorkspaceMetricsReconciler(t)
		ctx := context.Background()

		ws := &workspacesv1alpha1.Workspace{
			Name:              key.Name,
			Namespace:         key.Namespace,
			Generation:        1,
			CreationTimestamp: metav1.NewTime(t0),
			Spec: workspacesv1alpha1.WorkspaceSpec{
				DesiredState: workspacesv1alpha1.WorkspaceDesiredStateRunning,
			},
		}

		// Normal cold start: onset at t0+3s, ready at t0+11s -> 8s (not 11s from CreationTimestamp).
		before := captureWorkspaceStatusSnapshot(ws)
		r.recordWorkspaceTransition(ctx, key, before, ws, metav1.ConditionFalse, workspaceobj.ReasonStarting, 1, t0.Add(3*time.Second))
		ws.Status.Conditions = []metav1.Condition{
			{
				Type:               workspacesv1alpha1.WorkspaceConditionReady,
				Status:             metav1.ConditionFalse,
				Reason:             workspaceobj.ReasonStarting,
				LastTransitionTime: metav1.NewTime(t0.Add(3 * time.Second)),
			},
		}

		before = captureWorkspaceStatusSnapshot(ws)
		r.recordWorkspaceTransition(ctx, key, before, ws, metav1.ConditionTrue, testWorkspaceReadyReason, 1, t0.Add(11*time.Second))

		// Cold start with controller restart mid-start on another Workspace.
		rRestarted, readerRestarted := newTestWorkspaceMetricsReconciler(t)
		ws2 := &workspacesv1alpha1.Workspace{
			Name:              "ws-new-2",
			Namespace:         key.Namespace,
			Generation:        1,
			CreationTimestamp: metav1.NewTime(t0),
			Spec: workspacesv1alpha1.WorkspaceSpec{
				DesiredState: workspacesv1alpha1.WorkspaceDesiredStateRunning,
			},
			Status: workspacesv1alpha1.WorkspaceStatus{
				Conditions: []metav1.Condition{
					{
						Type:               workspacesv1alpha1.WorkspaceConditionReady,
						Status:             metav1.ConditionFalse,
						Reason:             workspaceobj.ReasonStarting,
						LastTransitionTime: metav1.NewTime(t0.Add(4 * time.Second)),
					},
				},
			},
		}
		before2 := captureWorkspaceStatusSnapshot(ws2)
		rRestarted.recordWorkspaceTransition(
			ctx,
			types.NamespacedName{
				Namespace: ws2.Namespace,
				Name:      ws2.Name,
			},
			before2,
			ws2,
			metav1.ConditionTrue,
			testWorkspaceReadyReason,
			1,
			t0.Add(13*time.Second),
		)

		collected := collectControllerMetrics(t, reader)
		coldDur, found := findCtrlHistDP(
			t,
			collected[metrics.MetricWorkspaceStartDuration].Data.(sdkmetricdata.Histogram[float64]).DataPoints,
			metrics.AttrWorkspaceStartKind.String(metrics.WorkspaceStartKindCold),
			metrics.AttrWorkspaceOutcome.String(metrics.WorkspaceOutcomeSuccess),
		)
		require.True(t, found)
		assert.Equal(t, uint64(1), coldDur.Count)
		assert.InDelta(t, 8.0, coldDur.Sum, 1e-6)

		collectedRestarted := collectControllerMetrics(t, readerRestarted)
		coldDurRestarted, found := findCtrlHistDP(
			t,
			collectedRestarted[metrics.MetricWorkspaceStartDuration].Data.(sdkmetricdata.Histogram[float64]).DataPoints,
			metrics.AttrWorkspaceStartKind.String(metrics.WorkspaceStartKindCold),
			metrics.AttrWorkspaceOutcome.String(metrics.WorkspaceOutcomeSuccess),
		)
		require.True(t, found)
		assert.Equal(t, uint64(1), coldDurRestarted.Count)
		assert.InDelta(t, 9.0, coldDurRestarted.Sum, 1e-6)
	})

	// ROOT CAUSE:
	//
	// When a running Pod's readiness probe flaps (Ready=True -> False -> True),
	// workspace_controller set Reason="Starting", causing recordWorkspaceStartOnset
	// and fallbackStartTransitionTime to record fake cold starts in Prometheus.
	// Also, initContainer CrashLoopBackOff (InitializationFailed -> Starting ->
	// InitializationFailed) recorded duplicate initialization_failed metrics, and
	// Suspended -> Archiving -> Suspended double-counted RecordSuspend.
	t.Run("does not record duplicate initialization_failed across CrashLoopBackOff cycles", func(t *testing.T) {
		t.Parallel()

		r, reader := newTestWorkspaceMetricsReconciler(t)
		ctx := context.Background()

		suspendedAt := metav1.NewTime(t0.Add(-10 * time.Minute))
		ws := &workspacesv1alpha1.Workspace{
			Name:       key.Name,
			Namespace:  key.Namespace,
			Generation: 2,
			Spec: workspacesv1alpha1.WorkspaceSpec{
				DesiredState: workspacesv1alpha1.WorkspaceDesiredStateRunning,
			},
			Status: workspacesv1alpha1.WorkspaceStatus{
				SuspendedAt: &suspendedAt,
				Conditions: []metav1.Condition{
					{
						Type:               workspacesv1alpha1.WorkspaceConditionReady,
						Status:             metav1.ConditionFalse,
						Reason:             workspaceobj.ReasonSuspended,
						LastTransitionTime: suspendedAt,
					},
				},
			},
		}

		// Resume onset
		before := captureWorkspaceStatusSnapshot(ws)
		r.recordWorkspaceTransition(ctx, key, before, ws, metav1.ConditionFalse, workspaceobj.ReasonStarting, 2, t0)
		ws.Status.SuspendedAt = nil
		ws.Status.Conditions[0].Reason = workspaceobj.ReasonStarting
		ws.Status.Conditions[0].LastTransitionTime = metav1.NewTime(t0)

		// Init failure #1
		before = captureWorkspaceStatusSnapshot(ws)
		r.recordWorkspaceTransition(ctx, key, before, ws, metav1.ConditionFalse, workspaceobj.ReasonInitializationFailed, 2, t0.Add(30*time.Second))
		ws.Status.Conditions[0].Reason = workspaceobj.ReasonInitializationFailed
		ws.Status.ObservedGeneration = 2

		// Kubelet restarts initContainer -> flips back to Starting
		before = captureWorkspaceStatusSnapshot(ws)
		r.recordWorkspaceTransition(ctx, key, before, ws, metav1.ConditionFalse, workspaceobj.ReasonStarting, 2, t0.Add(40*time.Second))
		ws.Status.Conditions[0].Reason = workspaceobj.ReasonStarting

		// Init failure #2 on the same start attempt
		before = captureWorkspaceStatusSnapshot(ws)
		r.recordWorkspaceTransition(ctx, key, before, ws, metav1.ConditionFalse, workspaceobj.ReasonInitializationFailed, 2, t0.Add(90*time.Second))

		collected := collectControllerMetrics(t, reader)
		failDP, found := findCtrlInt64DP(
			t,
			collected[metrics.MetricWorkspaceStarts].Data.(sdkmetricdata.Sum[int64]).DataPoints,
			metrics.AttrWorkspaceStartKind.String(metrics.WorkspaceStartKindResume),
			metrics.AttrWorkspaceOutcome.String(metrics.WorkspaceOutcomeFailure),
			metrics.AttrErrorType.String("initialization_failed"),
		)
		require.True(t, found)
		assert.Equal(t, int64(1), failDP.Value, "must record initialization_failed once per start attempt")
	})

	t.Run("does not double-count suspend duration when Archiving completes", func(t *testing.T) {
		t.Parallel()

		r, reader := newTestWorkspaceMetricsReconciler(t)
		ctx := context.Background()

		suspendedAt := metav1.NewTime(t0)
		ws := &workspacesv1alpha1.Workspace{
			Name:       key.Name,
			Namespace:  key.Namespace,
			Generation: 3,
			Spec: workspacesv1alpha1.WorkspaceSpec{
				DesiredState: workspacesv1alpha1.WorkspaceDesiredStateSuspended,
			},
			Status: workspacesv1alpha1.WorkspaceStatus{
				SuspendedAt: &suspendedAt,
				Conditions: []metav1.Condition{
					{
						Type:               workspacesv1alpha1.WorkspaceConditionReady,
						Status:             metav1.ConditionFalse,
						Reason:             workspaceobj.ReasonSuspended,
						LastTransitionTime: suspendedAt,
					},
				},
			},
		}

		// Transition already-suspended Workspace into Archiving, then back to Suspended.
		before := captureWorkspaceStatusSnapshot(ws)
		r.recordWorkspaceTransition(ctx, key, before, ws, metav1.ConditionFalse, "Archiving", 3, t0.Add(time.Hour))
		ws.Status.Conditions[0].Reason = "Archiving"

		before = captureWorkspaceStatusSnapshot(ws)
		r.recordWorkspaceTransition(ctx, key, before, ws, metav1.ConditionFalse, workspaceobj.ReasonSuspended, 3, t0.Add(time.Hour+15*time.Second))

		collected := collectControllerMetrics(t, reader)
		_, hasSuspendDur := collected[metrics.MetricWorkspaceSuspendDur]
		assert.False(t, hasSuspendDur, "completing S3 archive on an already-suspended Workspace must not record a second suspend")
	})

	t.Run("does not record fake cold start when running Pod readiness probe flaps", func(t *testing.T) {
		t.Parallel()

		r, reader := newTestWorkspaceMetricsReconciler(t)
		ctx := context.Background()

		// Workspace is already Ready=True (running).
		ws := &workspacesv1alpha1.Workspace{
			Name:       key.Name,
			Namespace:  key.Namespace,
			Generation: 4,
			Spec: workspacesv1alpha1.WorkspaceSpec{
				DesiredState: workspacesv1alpha1.WorkspaceDesiredStateRunning,
			},
			Status: workspacesv1alpha1.WorkspaceStatus{
				Conditions: []metav1.Condition{
					{
						Type:               workspacesv1alpha1.WorkspaceConditionReady,
						Status:             metav1.ConditionTrue,
						Reason:             testWorkspaceReadyReason,
						LastTransitionTime: metav1.NewTime(t0),
					},
				},
			},
		}

		// Reconcile 1: readiness probe fails while Pod is running (controller emits Reason=NotReady).
		before := captureWorkspaceStatusSnapshot(ws)
		r.recordWorkspaceTransition(ctx, key, before, ws, metav1.ConditionFalse, reasonNotReady, 4, t0.Add(10*time.Minute))
		ws.Status.Conditions[0].Status = metav1.ConditionFalse
		ws.Status.Conditions[0].Reason = reasonNotReady
		ws.Status.Conditions[0].LastTransitionTime = metav1.NewTime(t0.Add(10 * time.Minute))

		// Reconcile 2: another reconcile while still NotReady must not mark a cold start.
		before = captureWorkspaceStatusSnapshot(ws)
		r.recordWorkspaceTransition(ctx, key, before, ws, metav1.ConditionFalse, reasonNotReady, 4, t0.Add(10*time.Minute+5*time.Second))

		// Reconcile 3: readiness probe recovers 25s later.
		before = captureWorkspaceStatusSnapshot(ws)
		r.recordWorkspaceTransition(ctx, key, before, ws, metav1.ConditionTrue, testWorkspaceReadyReason, 4, t0.Add(10*time.Minute+25*time.Second))

		collected := collectControllerMetrics(t, reader)
		_, hasStarts := collected[metrics.MetricWorkspaceStarts]
		assert.False(t, hasStarts, "readiness probe flap on an already-running Pod must not record a fake cold start")
	})

	t.Run("does not record stale multi-day Ready=False LastTransitionTime as suspend duration", func(t *testing.T) {
		t.Parallel()

		r, reader := newTestWorkspaceMetricsReconciler(t)
		ctx := context.Background()

		// Workspace originally suspended 6 days ago, tried to wake (Ready stayed False
		// so LastTransitionTime stayed 6 days old), then timed out and returned to
		// Suspended after a controller restart (no in-memory suspend tracker entry).
		staleFalseAt := metav1.NewTime(t0)
		timedOutAt := t0.Add(6 * 24 * time.Hour)
		ws := &workspacesv1alpha1.Workspace{
			Name:       key.Name,
			Namespace:  key.Namespace,
			Generation: 5,
			Spec: workspacesv1alpha1.WorkspaceSpec{
				DesiredState: workspacesv1alpha1.WorkspaceDesiredStateSuspended,
			},
			Status: workspacesv1alpha1.WorkspaceStatus{
				Lifecycle: &workspacesv1alpha1.WorkspaceLifecycleStatus{
					LastAutomaticSuspendReason: workspacesv1alpha1.WorkspaceAutomaticSuspendIdle,
				},
				Conditions: []metav1.Condition{
					{
						Type:               workspacesv1alpha1.WorkspaceConditionReady,
						Status:             metav1.ConditionFalse,
						Reason:             workspaceobj.ReasonStarting,
						LastTransitionTime: staleFalseAt,
					},
				},
			},
		}

		before := captureWorkspaceStatusSnapshot(ws)
		r.recordWorkspaceTransition(ctx, key, before, ws, metav1.ConditionFalse, workspaceobj.ReasonSuspended, 5, timedOutAt)

		collected := collectControllerMetrics(t, reader)
		_, hasSuspendDur := collected[metrics.MetricWorkspaceSuspendDur]
		assert.False(t, hasSuspendDur, "must not subtract stale 6-day Ready=False LastTransitionTime as suspend duration")
	})

	t.Run("falls back to Ready=False LastTransitionTime when controller restarts mid-suspend from Running", func(t *testing.T) {
		t.Parallel()

		r, reader := newTestWorkspaceMetricsReconciler(t)
		ctx := context.Background()

		runningSince := metav1.NewTime(t0)
		suspendingAt := metav1.NewTime(t0.Add(10 * time.Minute))
		suspendedAt := t0.Add(10*time.Minute + 3*time.Second)
		ws := &workspacesv1alpha1.Workspace{
			Name:       key.Name,
			Namespace:  key.Namespace,
			Generation: 6,
			Spec: workspacesv1alpha1.WorkspaceSpec{
				DesiredState: workspacesv1alpha1.WorkspaceDesiredStateSuspended,
			},
			Status: workspacesv1alpha1.WorkspaceStatus{
				RunningSince: &runningSince,
				Lifecycle: &workspacesv1alpha1.WorkspaceLifecycleStatus{
					LastAutomaticSuspendReason: workspacesv1alpha1.WorkspaceAutomaticSuspendIdle,
				},
				Conditions: []metav1.Condition{
					{
						Type:               workspacesv1alpha1.WorkspaceConditionReady,
						Status:             metav1.ConditionFalse,
						Reason:             reasonNotReady,
						LastTransitionTime: suspendingAt,
					},
				},
			},
		}

		before := captureWorkspaceStatusSnapshot(ws)
		r.recordWorkspaceTransition(ctx, key, before, ws, metav1.ConditionFalse, workspaceobj.ReasonSuspended, 6, suspendedAt)

		collected := collectControllerMetrics(t, reader)
		suspDur, found := findCtrlHistDP(
			t,
			collected[metrics.MetricWorkspaceSuspendDur].Data.(sdkmetricdata.Histogram[float64]).DataPoints,
			metrics.AttrWorkspaceSuspendTrigger.String(metrics.SuspendTriggerIdle),
		)
		require.True(t, found)
		assert.Equal(t, uint64(1), suspDur.Count)
		assert.InDelta(t, 3.0, suspDur.Sum, 1e-6)
	})

	t.Run("does not double-count suspend or resume while retention updates SuspendedAt asynchronously", func(t *testing.T) {
		t.Parallel()

		r, reader := newTestWorkspaceMetricsReconciler(t)
		ctx := context.Background()

		runningSince := metav1.NewTime(t0)
		ws := &workspacesv1alpha1.Workspace{
			Name:       key.Name,
			Namespace:  key.Namespace,
			Generation: 2,
			Spec: workspacesv1alpha1.WorkspaceSpec{
				DesiredState: workspacesv1alpha1.WorkspaceDesiredStateSuspended,
			},
			Status: workspacesv1alpha1.WorkspaceStatus{
				RunningSince: &runningSince,
				Conditions: []metav1.Condition{
					{
						Type:               workspacesv1alpha1.WorkspaceConditionReady,
						Status:             metav1.ConditionTrue,
						Reason:             testWorkspaceReadyReason,
						LastTransitionTime: runningSince,
					},
				},
			},
		}

		// Suspend pass 1 confirms suspension without setting SuspendedAt.
		before := captureWorkspaceStatusSnapshot(ws)
		ws.Status.Conditions[0].Status = metav1.ConditionFalse
		ws.Status.Conditions[0].Reason = workspaceobj.ReasonSuspended
		ws.Status.Conditions[0].LastTransitionTime = metav1.NewTime(t0.Add(10 * time.Minute))
		r.recordWorkspaceTransition(ctx, key, before, ws, metav1.ConditionFalse, workspaceobj.ReasonSuspended, 2, t0.Add(10*time.Minute))

		// Suspend pass 2 runs before retention stamps SuspendedAt -> must not double-count.
		before = captureWorkspaceStatusSnapshot(ws)
		r.recordWorkspaceTransition(ctx, key, before, ws, metav1.ConditionFalse, workspaceobj.ReasonSuspended, 2, t0.Add(11*time.Minute))

		// Retention stamps SuspendedAt, then Workspace resumes through Starting -> Ready
		// before retention clears SuspendedAt -> must record suspended duration once and preserve resume latency.
		suspendedAt := metav1.NewTime(t0.Add(10 * time.Minute))
		ws.Status.SuspendedAt = &suspendedAt
		ws.Generation = 3
		ws.Spec.DesiredState = workspacesv1alpha1.WorkspaceDesiredStateRunning

		before = captureWorkspaceStatusSnapshot(ws)
		ws.Status.Conditions[0].Reason = workspaceobj.ReasonStarting
		r.recordWorkspaceTransition(ctx, key, before, ws, metav1.ConditionFalse, workspaceobj.ReasonStarting, 3, t0.Add(20*time.Minute))

		before = captureWorkspaceStatusSnapshot(ws)
		ws.Status.Conditions[0].Status = metav1.ConditionTrue
		ws.Status.Conditions[0].Reason = testWorkspaceReadyReason
		r.recordWorkspaceTransition(ctx, key, before, ws, metav1.ConditionTrue, testWorkspaceReadyReason, 3, t0.Add(20*time.Minute+5*time.Second))

		collected := collectControllerMetrics(t, reader)
		suspDur, found := findCtrlHistDP(
			t,
			collected[metrics.MetricWorkspaceSuspendDur].Data.(sdkmetricdata.Histogram[float64]).DataPoints,
			metrics.AttrWorkspaceSuspendTrigger.String(metrics.SuspendTriggerManual),
		)
		require.True(t, found)
		assert.Equal(t, uint64(1), suspDur.Count)

		stateDPs := collected[metrics.MetricWorkspaceStateDuration].Data.(sdkmetricdata.Histogram[float64]).DataPoints
		suspState, found := findCtrlHistDP(t, stateDPs, metrics.AttrWorkspaceState.String(metrics.WorkspaceStateSuspended))
		require.True(t, found)
		assert.Equal(t, uint64(1), suspState.Count)
		assert.InDelta(t, 600.0, suspState.Sum, 1e-6)

		startDurDPs := collected[metrics.MetricWorkspaceStartDuration].Data.(sdkmetricdata.Histogram[float64]).DataPoints
		resumeDur, found := findCtrlHistDP(
			t,
			startDurDPs,
			metrics.AttrWorkspaceStartKind.String(metrics.WorkspaceStartKindResume),
			metrics.AttrWorkspaceOutcome.String(metrics.WorkspaceOutcomeSuccess),
		)
		require.True(t, found)
		assert.Equal(t, uint64(1), resumeDur.Count)
		assert.InDelta(t, 5.0, resumeDur.Sum, 1e-6)
	})
}

// ROOT CAUSE:
//
// RecordMetrics ran as the last row of the phase table, before the runner
// wrote status. A pass whose status write conflicted had already recorded the
// transition it computed, and the next pass recorded the same transition
// again, so resuming a suspended Workspace recorded its suspended duration
// twice.
//
// Transitions are now recorded with reconcilex.WithStatusWritten, only after
// the status write succeeds.
func TestTransitionMetricsAfterStatusWrite(t *testing.T) {
	t.Parallel()

	t.Run("records a resume once when the first status write conflicts", func(t *testing.T) {
		t.Parallel()

		r, reader := newTestWorkspaceMetricsReconciler(t)

		now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
		suspendedAt := metav1.NewTime(now.Add(-10 * time.Minute))
		ws := lifecycleWorkspace(now)
		ws.Generation = 1
		ws.Status = workspacesv1alpha1.WorkspaceStatus{
			ObservedGeneration: 1,
			SuspendedAt:        &suspendedAt,
			Conditions: []metav1.Condition{
				{
					Type:               workspacesv1alpha1.WorkspaceConditionReady,
					Status:             metav1.ConditionFalse,
					Reason:             workspaceobj.ReasonSuspended,
					LastTransitionTime: suspendedAt,
				},
			},
		}

		base := newRetentionTestClient(t, ws)
		conflicts := 1
		cached := interceptor.NewClient(base.(client.WithWatch), interceptor.Funcs{
			SubResourcePatch: func(ctx context.Context, c client.Client, sub string, obj client.Object, patch client.Patch, opts ...client.SubResourcePatchOption) error {
				if conflicts > 0 {
					conflicts--
					return apierrors.NewConflict(workspacesv1alpha1.GroupVersion.WithResource("workspaces").GroupResource(), obj.GetName(), errors.New("the object has been modified"))
				}

				return c.SubResource(sub).Patch(ctx, obj, patch, opts...)
			},
		})

		r.Client = cached
		r.APIReader = cached
		r.Clock = clocktesting.NewFakePassiveClock(now)
		r = withRetentionDefaults(t, r)

		_, err := r.Reconcile(context.Background(), requestFor(ws))
		require.NoError(t, err)
		require.Zero(t, conflicts, "the first pass must reach the status write")

		_, err = r.Reconcile(context.Background(), requestFor(ws))
		require.NoError(t, err)

		var written workspacesv1alpha1.Workspace
		require.NoError(t, base.Get(context.Background(), client.ObjectKeyFromObject(ws), &written))
		ready := meta.FindStatusCondition(written.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
		require.NotNil(t, ready)
		require.NotEqual(t, workspaceobj.ReasonSuspended, ready.Reason, "the second pass must record the resume")

		collected := collectControllerMetrics(t, reader)
		stateDPs := collected[metrics.MetricWorkspaceStateDuration].Data.(sdkmetricdata.Histogram[float64]).DataPoints
		suspended, found := findCtrlHistDP(t, stateDPs, metrics.AttrWorkspaceState.String(metrics.WorkspaceStateSuspended))
		require.True(t, found)
		assert.Equal(t, uint64(1), suspended.Count, "a conflicting status write must not record the transition")
		assert.InDelta(t, 600.0, suspended.Sum, 1e-6)
	})

	t.Run("classifies SidecarFailed as degraded phase and sidecar_failed start failure", func(t *testing.T) {
		t.Parallel()

		ws := &workspacesv1alpha1.Workspace{
			Spec: workspacesv1alpha1.WorkspaceSpec{
				DesiredState: workspacesv1alpha1.WorkspaceDesiredStateRunning,
			},
			Status: workspacesv1alpha1.WorkspaceStatus{
				Conditions: []metav1.Condition{
					{
						Type:   workspacesv1alpha1.WorkspaceConditionReady,
						Status: metav1.ConditionFalse,
						Reason: workspaceobj.ReasonSidecarFailed,
					},
				},
			},
		}

		assert.Equal(t, metrics.WorkspacePhaseDegraded, workspaceMetricPhase(ws))
		assert.Equal(t, "sidecar_failed", startFailureErrorType(workspaceobj.ReasonSidecarFailed))
	})
}

func TestWorkspaceReasonDegradedAndArchiveMetrics(t *testing.T) {
	t.Parallel()

	t.Run("snapshot reports normalized non-running reasons and archive states", func(t *testing.T) {
		t.Parallel()

		wsRunning := &workspacesv1alpha1.Workspace{
			Spec: workspacesv1alpha1.WorkspaceSpec{DesiredState: workspacesv1alpha1.WorkspaceDesiredStateRunning},
			Status: workspacesv1alpha1.WorkspaceStatus{
				StorageArchive: &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
					State: workspacesv1alpha1.WorkspaceStorageArchiveStateActive,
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
		runningSnap := workspaceSnapshot(wsRunning)
		assert.Equal(t, metrics.WorkspacePhaseRunning, runningSnap.Phase)
		assert.Empty(t, runningSnap.Reason)
		assert.Equal(t, metrics.WorkspaceArchiveStateActive, runningSnap.ArchiveState)

		wsDegraded := &workspacesv1alpha1.Workspace{
			Spec: workspacesv1alpha1.WorkspaceSpec{DesiredState: workspacesv1alpha1.WorkspaceDesiredStateRunning},
			Status: workspacesv1alpha1.WorkspaceStatus{
				Conditions: []metav1.Condition{
					{
						Type:   workspacesv1alpha1.WorkspaceConditionReady,
						Status: metav1.ConditionFalse,
						Reason: workspacesv1alpha1.WorkspaceReasonUnschedulable,
					},
				},
			},
		}
		degradedSnap := workspaceSnapshot(wsDegraded)
		assert.Equal(t, metrics.WorkspacePhaseDegraded, degradedSnap.Phase)
		assert.Equal(t, metrics.WorkspaceReasonUnschedulable, degradedSnap.Reason)

		wsArchiveFailed := &workspacesv1alpha1.Workspace{
			Spec: workspacesv1alpha1.WorkspaceSpec{DesiredState: workspacesv1alpha1.WorkspaceDesiredStateSuspended},
			Status: workspacesv1alpha1.WorkspaceStatus{
				StorageArchive: &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
					State:     workspacesv1alpha1.WorkspaceStorageArchiveStateWarmSuspended,
					LastError: "s3 timeout",
				},
				Conditions: []metav1.Condition{
					{
						Type:   workspacesv1alpha1.WorkspaceConditionReady,
						Status: metav1.ConditionFalse,
						Reason: string(workspacesv1alpha1.WorkspaceReasonArchiveFailed),
					},
				},
			},
		}
		failedSnap := workspaceSnapshot(wsArchiveFailed)
		assert.Equal(t, metrics.WorkspacePhaseSuspended, failedSnap.Phase)
		assert.Equal(t, metrics.WorkspaceReasonArchiveFailed, failedSnap.Reason)
		assert.Equal(t, metrics.WorkspaceArchiveStateFailed, failedSnap.ArchiveState)
	})

	t.Run("records degraded transitions without duplicating same-reason reconciles", func(t *testing.T) {
		t.Parallel()

		r, reader := newTestWorkspaceMetricsReconciler(t)
		key := types.NamespacedName{Namespace: testTenantA, Name: "ws-deg"}
		now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

		running := &workspacesv1alpha1.Workspace{
			Spec: workspacesv1alpha1.WorkspaceSpec{DesiredState: workspacesv1alpha1.WorkspaceDesiredStateRunning},
			Status: workspacesv1alpha1.WorkspaceStatus{
				Conditions: []metav1.Condition{
					{
						Type:   workspacesv1alpha1.WorkspaceConditionReady,
						Status: metav1.ConditionTrue,
						Reason: testWorkspaceReadyReason,
					},
				},
			},
		}
		unsched := &workspacesv1alpha1.Workspace{
			Spec: workspacesv1alpha1.WorkspaceSpec{DesiredState: workspacesv1alpha1.WorkspaceDesiredStateRunning},
			Status: workspacesv1alpha1.WorkspaceStatus{
				Conditions: []metav1.Condition{
					{
						Type:   workspacesv1alpha1.WorkspaceConditionReady,
						Status: metav1.ConditionFalse,
						Reason: workspacesv1alpha1.WorkspaceReasonUnschedulable,
					},
				},
			},
		}
		terminal := &workspacesv1alpha1.Workspace{
			Spec: workspacesv1alpha1.WorkspaceSpec{DesiredState: workspacesv1alpha1.WorkspaceDesiredStateRunning},
			Status: workspacesv1alpha1.WorkspaceStatus{
				Conditions: []metav1.Condition{
					{
						Type:   workspacesv1alpha1.WorkspaceConditionReady,
						Status: metav1.ConditionFalse,
						Reason: workspacesv1alpha1.WorkspaceReasonRuntimeTerminal,
					},
				},
			},
		}

		ctx := context.Background()
		r.recordWorkspaceTransition(ctx, key, captureWorkspaceStatusSnapshot(running), unsched, metav1.ConditionFalse, workspacesv1alpha1.WorkspaceReasonUnschedulable, 1, now)
		// Repeat with same degraded reason must not double count.
		r.recordWorkspaceTransition(ctx, key, captureWorkspaceStatusSnapshot(unsched), unsched, metav1.ConditionFalse, workspacesv1alpha1.WorkspaceReasonUnschedulable, 1, now.Add(time.Minute))
		// Transition to a different degraded reason counts once for the new reason.
		r.recordWorkspaceTransition(ctx, key, captureWorkspaceStatusSnapshot(unsched), terminal, metav1.ConditionFalse, workspacesv1alpha1.WorkspaceReasonRuntimeTerminal, 1, now.Add(2*time.Minute))

		collected := collectControllerMetrics(t, reader)
		dps := collected[metrics.MetricWorkspaceDegradedTransitions].Data.(sdkmetricdata.Sum[int64]).DataPoints

		unschedDP, found := findCtrlInt64DP(t, dps, metrics.AttrWorkspaceReason.String(metrics.WorkspaceReasonUnschedulable))
		require.True(t, found)
		assert.Equal(t, int64(1), unschedDP.Value)

		termDP, found := findCtrlInt64DP(t, dps, metrics.AttrWorkspaceReason.String(metrics.WorkspaceReasonRuntimeTerminal))
		require.True(t, found)
		assert.Equal(t, int64(1), termDP.Value)
	})

	t.Run("records archive and restore completions with duration", func(t *testing.T) {
		t.Parallel()

		r, reader := newTestWorkspaceMetricsReconciler(t)
		key := types.NamespacedName{Namespace: testTenantA, Name: "ws-arch"}
		t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

		warm := &workspacesv1alpha1.Workspace{
			Spec: workspacesv1alpha1.WorkspaceSpec{DesiredState: workspacesv1alpha1.WorkspaceDesiredStateSuspended},
			Status: workspacesv1alpha1.WorkspaceStatus{
				StorageArchive: &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
					State: workspacesv1alpha1.WorkspaceStorageArchiveStateWarmSuspended,
				},
				Conditions: []metav1.Condition{
					{
						Type:   workspacesv1alpha1.WorkspaceConditionReady,
						Status: metav1.ConditionFalse,
						Reason: workspaceobj.ReasonSuspended,
					},
				},
			},
		}
		archiving := &workspacesv1alpha1.Workspace{
			Spec: workspacesv1alpha1.WorkspaceSpec{DesiredState: workspacesv1alpha1.WorkspaceDesiredStateSuspended},
			Status: workspacesv1alpha1.WorkspaceStatus{
				StorageArchive: &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
					State: workspacesv1alpha1.WorkspaceStorageArchiveStateArchiving,
				},
				Conditions: []metav1.Condition{
					{
						Type:   workspacesv1alpha1.WorkspaceConditionReady,
						Status: metav1.ConditionFalse,
						Reason: string(workspacesv1alpha1.WorkspaceReasonArchiving),
					},
				},
			},
		}
		archived := &workspacesv1alpha1.Workspace{
			Spec: workspacesv1alpha1.WorkspaceSpec{DesiredState: workspacesv1alpha1.WorkspaceDesiredStateSuspended},
			Status: workspacesv1alpha1.WorkspaceStatus{
				StorageArchive: &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
					State: workspacesv1alpha1.WorkspaceStorageArchiveStateArchived,
				},
				Conditions: []metav1.Condition{
					{
						Type:   workspacesv1alpha1.WorkspaceConditionReady,
						Status: metav1.ConditionFalse,
						Reason: workspaceobj.ReasonSuspended,
					},
				},
			},
		}
		restoring := &workspacesv1alpha1.Workspace{
			Spec: workspacesv1alpha1.WorkspaceSpec{DesiredState: workspacesv1alpha1.WorkspaceDesiredStateRunning},
			Status: workspacesv1alpha1.WorkspaceStatus{
				StorageArchive: &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
					State: workspacesv1alpha1.WorkspaceStorageArchiveStateRestoring,
				},
				Conditions: []metav1.Condition{
					{
						Type:   workspacesv1alpha1.WorkspaceConditionReady,
						Status: metav1.ConditionFalse,
						Reason: string(workspacesv1alpha1.WorkspaceReasonRestoring),
					},
				},
			},
		}
		active := &workspacesv1alpha1.Workspace{
			Spec: workspacesv1alpha1.WorkspaceSpec{DesiredState: workspacesv1alpha1.WorkspaceDesiredStateRunning},
			Status: workspacesv1alpha1.WorkspaceStatus{
				StorageArchive: &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
					State: workspacesv1alpha1.WorkspaceStorageArchiveStateActive,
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

		ctx := context.Background()
		r.recordWorkspaceTransition(ctx, key, captureWorkspaceStatusSnapshot(warm), archiving, metav1.ConditionFalse, string(workspacesv1alpha1.WorkspaceReasonArchiving), 1, t0)
		r.recordWorkspaceTransition(ctx, key, captureWorkspaceStatusSnapshot(archiving), archived, metav1.ConditionFalse, workspaceobj.ReasonSuspended, 1, t0.Add(35*time.Second))
		r.recordWorkspaceTransition(ctx, key, captureWorkspaceStatusSnapshot(archived), restoring, metav1.ConditionFalse, string(workspacesv1alpha1.WorkspaceReasonRestoring), 2, t0.Add(2*time.Minute))
		r.recordWorkspaceTransition(ctx, key, captureWorkspaceStatusSnapshot(restoring), active, metav1.ConditionTrue, testWorkspaceReadyReason, 2, t0.Add(2*time.Minute+18*time.Second))

		collected := collectControllerMetrics(t, reader)
		transDPs := collected[metrics.MetricWorkspaceArchiveTransitions].Data.(sdkmetricdata.Sum[int64]).DataPoints
		durDPs := collected[metrics.MetricWorkspaceArchiveDuration].Data.(sdkmetricdata.Histogram[float64]).DataPoints

		archOK, found := findCtrlInt64DP(
			t,
			transDPs,
			metrics.AttrWorkspaceArchiveOperation.String(metrics.WorkspaceArchiveOperationArchive),
			metrics.AttrWorkspaceOutcome.String(metrics.WorkspaceOutcomeSuccess),
		)
		require.True(t, found)
		assert.Equal(t, int64(1), archOK.Value)

		archDur, found := findCtrlHistDP(
			t,
			durDPs,
			metrics.AttrWorkspaceArchiveOperation.String(metrics.WorkspaceArchiveOperationArchive),
			metrics.AttrWorkspaceOutcome.String(metrics.WorkspaceOutcomeSuccess),
		)
		require.True(t, found)
		assert.InDelta(t, 35.0, archDur.Sum, 1e-6)

		restoreDur, found := findCtrlHistDP(
			t,
			durDPs,
			metrics.AttrWorkspaceArchiveOperation.String(metrics.WorkspaceArchiveOperationRestore),
			metrics.AttrWorkspaceOutcome.String(metrics.WorkspaceOutcomeSuccess),
		)
		require.True(t, found)
		assert.InDelta(t, 18.0, restoreDur.Sum, 1e-6)
	})
}
