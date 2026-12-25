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
	"fmt"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/metric/noop"
	semconv "go.opentelemetry.io/otel/semconv/v1.37.0"
	"go.opentelemetry.io/otel/trace"

	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// Metric names for reconcilex phase steps.
//
// NOTICE: there is no pass count or pass duration. controller-runtime
// already exports controller_runtime_reconcile_total and
// controller_runtime_reconcile_time_seconds per controller, and a pass is
// one Reconcile call.
const (
	MetricReconcilePhaseDuration = "rc.reconcile.phase.duration"
	MetricReconcilePhaseSteps    = "rc.reconcile.phase.steps"
)

// Attribute keys for reconcilex passes and phase steps. Metrics use only
// controller, phase, step, and outcome; never an object name.
const (
	AttrReconcileController    = attribute.Key("rc.reconcile.controller")
	AttrReconcilePhase         = attribute.Key("rc.reconcile.phase")
	AttrReconcileStep          = attribute.Key("rc.reconcile.step")
	AttrReconcileOutcome       = attribute.Key("rc.reconcile.outcome")
	AttrReconcileStatusWritten = attribute.Key("rc.reconcile.status_written")
	AttrReconcileConflict      = attribute.Key("rc.reconcile.conflict")
	AttrReconcileRequeueAfter  = attribute.Key("rc.reconcile.requeue_after")
	AttrReconcileAPICalls      = attribute.Key("rc.reconcile.api_calls")
	AttrReconcileObjectName    = attribute.Key("rc.reconcile.object.name")
)

// reconcileStepDurationBuckets cover a cache read (well under a millisecond)
// up to a slow API write.
var reconcileStepDurationBuckets = []float64{
	0.0005,
	0.001,
	0.005,
	0.01,
	0.05,
	0.1,
	0.5,
	1,
	5,
}

// ReconcileMetrics meters the phase steps of every reconcilex controller.
type ReconcileMetrics struct {
	duration metric.Float64Histogram
	steps    metric.Int64Counter
	hook     *reconcilex.Hook
}

// NewReconcileMetrics creates the phase step instruments using meter. When
// meter is nil, a no-op meter is used.
func NewReconcileMetrics(meter metric.Meter) (*ReconcileMetrics, error) {
	if meter == nil {
		meter = noop.NewMeterProvider().Meter(InstrumentationName)
	}

	duration, err := meter.Float64Histogram(
		MetricReconcilePhaseDuration,
		metric.WithUnit("s"),
		metric.WithDescription("Duration of the reconcilex phase steps that ran, by controller, phase, and step."),
		metric.WithExplicitBucketBoundaries(reconcileStepDurationBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("create %s: %w", MetricReconcilePhaseDuration, err)
	}

	steps, err := meter.Int64Counter(
		MetricReconcilePhaseSteps,
		metric.WithUnit("{step}"),
		metric.WithDescription("Number of reconcilex phase steps by controller, phase, step, and outcome."),
	)
	if err != nil {
		return nil, fmt.Errorf("create %s: %w", MetricReconcilePhaseSteps, err)
	}

	m := &ReconcileMetrics{
		duration: duration,
		steps:    steps,
	}
	m.hook = &reconcilex.Hook{PhaseEnd: m.recordStep}

	return m, nil
}

// Hook returns the reconcilex Hook that records every phase step.
func (m *ReconcileMetrics) Hook() *reconcilex.Hook {
	return m.hook
}

func (m *ReconcileMetrics) recordStep(ctx context.Context, phase reconcilex.PhaseInfo, res reconcilex.PhaseResult) {
	controller := AttrReconcileController.String(phase.Controller)
	name := AttrReconcilePhase.String(phase.Phase)
	step := AttrReconcileStep.String(phase.Step.String())

	m.steps.Add(ctx, 1, metric.WithAttributeSet(attribute.NewSet(controller, name, step, AttrReconcileOutcome.String(res.Outcome.String()))))

	// A blocked or skipped step did not run; its zero duration would only
	// pull the histogram down. The duration has no outcome attribute so the
	// bucketed series stay one per controller, phase, and step.
	if res.Outcome != reconcilex.OutcomeBlocked && res.Outcome != reconcilex.OutcomeSkipped {
		m.duration.Record(ctx, res.Duration.Seconds(), metric.WithAttributeSet(attribute.NewSet(controller, name, step)))
	}
}

// NewReconcileTraceHook returns a reconcilex Hook that opens a span for each
// pass and a child span for each phase step, from tracers of provider. The
// API calls a step makes run in its span's context. When provider is nil,
// the hook traces nothing.
func NewReconcileTraceHook(provider trace.TracerProvider) *reconcilex.Hook {
	if provider == nil {
		return nil
	}

	tracer := provider.Tracer(InstrumentationName)

	return &reconcilex.Hook{
		PassStart: func(ctx context.Context, pass reconcilex.PassInfo) context.Context {
			// PassEnd ends the span, from the context returned here.
			ctx, _ = tracer.Start(ctx, "Reconcile "+pass.Controller, //nolint:spancheck // ended in PassEnd
				trace.WithSpanKind(trace.SpanKindInternal),
				trace.WithAttributes(
					AttrReconcileController.String(pass.Controller),
					semconv.K8SNamespaceName(pass.Key.Namespace),
					AttrReconcileObjectName.String(pass.Key.Name),
				),
			)

			return ctx
		},
		PassEnd: func(ctx context.Context, _ reconcilex.PassInfo, res reconcilex.PassResult) {
			span := trace.SpanFromContext(ctx)
			span.SetAttributes(
				AttrReconcileOutcome.String(res.Outcome.String()),
				AttrReconcileStatusWritten.Bool(res.StatusWritten),
				AttrReconcileConflict.Bool(res.Conflict),
				AttrReconcileRequeueAfter.String(res.RequeueAfter.String()),
			)
			endSpan(span, res.Err)
		},
		PhaseStart: func(ctx context.Context, phase reconcilex.PhaseInfo) context.Context {
			ctx, _ = tracer.Start(ctx, phase.Phase+" "+phase.Step.String(), //nolint:spancheck // ended in PhaseEnd
				trace.WithSpanKind(trace.SpanKindInternal),
				trace.WithAttributes(
					AttrReconcileController.String(phase.Controller),
					AttrReconcilePhase.String(phase.Phase),
					AttrReconcileStep.String(phase.Step.String()),
				),
			)

			return ctx
		},
		PhaseEnd: func(ctx context.Context, _ reconcilex.PhaseInfo, res reconcilex.PhaseResult) {
			span := trace.SpanFromContext(ctx)
			span.SetAttributes(
				AttrReconcileOutcome.String(res.Outcome.String()),
				AttrReconcileAPICalls.Int(res.APICalls),
			)
			endSpan(span, res.Err)
		},
	}
}

func endSpan(span trace.Span, err error) {
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
	}

	span.End()
}
