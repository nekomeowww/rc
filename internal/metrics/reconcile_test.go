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

package metrics

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// runPass calls hook as the runner does for one pass with one Observe and
// one Act step.
func runPass(hook *reconcilex.Hook, observe, act reconcilex.PhaseResult, pass reconcilex.PassResult) {
	info := reconcilex.PassInfo{
		Controller: "widget",
		Key:        client.ObjectKey{Namespace: "default", Name: "demo"},
	}

	ctx := context.Background()
	if hook.PassStart != nil {
		ctx = hook.PassStart(ctx, info)
	}

	for _, step := range []struct {
		step reconcilex.Step
		res  reconcilex.PhaseResult
	}{
		{reconcilex.StepObserve, observe},
		{reconcilex.StepAct, act},
	} {
		phase := reconcilex.PhaseInfo{
			Controller: "widget",
			Phase:      "PodReady",
			Step:       step.step,
		}

		stepCtx := ctx
		if hook.PhaseStart != nil {
			stepCtx = hook.PhaseStart(ctx, phase)
		}

		if hook.PhaseEnd != nil {
			hook.PhaseEnd(stepCtx, phase, step.res)
		}
	}

	if hook.PassEnd != nil {
		hook.PassEnd(ctx, info, pass)
	}
}

func TestReconcileMetrics(t *testing.T) {
	t.Parallel()

	t.Run("counts each step by outcome and records the duration of steps that ran", func(t *testing.T) {
		t.Parallel()

		reader := sdkmetric.NewManualReader()
		provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
		m, err := NewReconcileMetrics(provider.Meter(InstrumentationName))
		require.NoError(t, err)

		ran := reconcilex.PhaseResult{Outcome: reconcilex.OutcomeUnhealthy, Duration: 2 * time.Millisecond}
		blocked := reconcilex.PhaseResult{Outcome: reconcilex.OutcomeBlocked}

		runPass(m.Hook(), ran, blocked, reconcilex.PassResult{Outcome: reconcilex.OutcomeUnhealthy})
		runPass(m.Hook(), ran, blocked, reconcilex.PassResult{Outcome: reconcilex.OutcomeUnhealthy})

		var rm metricdata.ResourceMetrics
		require.NoError(t, reader.Collect(context.Background(), &rm))
		require.Len(t, rm.ScopeMetrics, 1)

		byName := map[string]metricdata.Metrics{}
		for _, metric := range rm.ScopeMetrics[0].Metrics {
			byName[metric.Name] = metric
		}

		steps, ok := byName[MetricReconcilePhaseSteps].Data.(metricdata.Sum[int64])
		require.True(t, ok)

		counts := map[string]int64{}
		for _, dp := range steps.DataPoints {
			step, _ := dp.Attributes.Value(AttrReconcileStep)
			outcome, _ := dp.Attributes.Value(AttrReconcileOutcome)
			counts[step.AsString()+" "+outcome.AsString()] = dp.Value
			assert.Equal(t, 4, dp.Attributes.Len(), "only controller, phase, step, and outcome")
		}

		assert.Equal(t, map[string]int64{
			"Observe unhealthy": 2,
			"Act blocked":       2,
		}, counts)

		duration, ok := byName[MetricReconcilePhaseDuration].Data.(metricdata.Histogram[float64])
		require.True(t, ok)
		require.Len(t, duration.DataPoints, 1, "a blocked step records no duration")

		dp := duration.DataPoints[0]
		assert.Equal(t, uint64(2), dp.Count)
		assert.InDelta(t, 0.004, dp.Sum, 1e-9)
		assert.Equal(t, attribute.NewSet(
			AttrReconcileController.String("widget"),
			AttrReconcilePhase.String("PodReady"),
			AttrReconcileStep.String("Observe"),
		), dp.Attributes)
	})

	t.Run("records no pass metric", func(t *testing.T) {
		t.Parallel()

		m, err := NewReconcileMetrics(nil)
		require.NoError(t, err)
		assert.Nil(t, m.Hook().PassStart)
		assert.Nil(t, m.Hook().PassEnd, "controller-runtime already counts and times every Reconcile")
	})
}

func TestReconcileTraceHook(t *testing.T) {
	t.Parallel()

	t.Run("opens a span per pass with a child span per step", func(t *testing.T) {
		t.Parallel()

		recorder := tracetest.NewSpanRecorder()
		provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
		failed := errors.New("quota exceeded")

		runPass(NewReconcileTraceHook(provider),
			reconcilex.PhaseResult{Outcome: reconcilex.OutcomeUnhealthy},
			reconcilex.PhaseResult{Outcome: reconcilex.OutcomeError, APICalls: 1, Err: failed},
			reconcilex.PassResult{Outcome: reconcilex.OutcomeError, StatusWritten: true, Err: failed},
		)

		spans := recorder.Ended()
		require.Len(t, spans, 3)

		observe, act, pass := spans[0], spans[1], spans[2]
		assert.Equal(t, "PodReady Observe", observe.Name())
		assert.Equal(t, "PodReady Act", act.Name())
		assert.Equal(t, "Reconcile widget", pass.Name())

		assert.Equal(t, pass.SpanContext().SpanID(), observe.Parent().SpanID())
		assert.Equal(t, pass.SpanContext().SpanID(), act.Parent().SpanID())

		assert.Equal(t, codes.Error, act.Status().Code)
		assert.Equal(t, codes.Unset, observe.Status().Code)
		assert.Contains(t, act.Attributes(), AttrReconcileAPICalls.Int(1))
		assert.Contains(t, pass.Attributes(), AttrReconcileStatusWritten.Bool(true))
		assert.Contains(t, pass.Attributes(), AttrReconcileObjectName.String("demo"))
	})

	t.Run("traces nothing without a provider", func(t *testing.T) {
		t.Parallel()

		assert.Nil(t, NewReconcileTraceHook(nil))
	})
}
