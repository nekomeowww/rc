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
	"fmt"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/metric/noop"
)

// Metric names for Repository and Worktree storage telemetry.
const (
	MetricWorktreeCount             = "rc.worktree.count"
	MetricWorktreeCloneDuration     = "rc.worktree.clone.duration"
	MetricVolumeDetachDuration      = "rc.volume.detach.duration"
	MetricWorktreeBootstrapOutcomes = "rc.worktree.bootstrap.outcomes"
)

// Attribute keys for Repository and Worktree storage telemetry.
const (
	AttrWorktreeReason  = attribute.Key("rc.worktree.reason")
	AttrWorktreeOutcome = attribute.Key("rc.worktree.outcome")
	AttrVolumeKind      = attribute.Key("rc.volume.kind")
)

// Low-cardinality attribute values for Repository and Worktree telemetry.
const (
	WorktreeReasonReady               = "ready"
	WorktreeReasonCloning             = "cloning"
	WorktreeReasonWaitingForDetach    = "waiting_for_detach"
	WorktreeReasonBootstrapping       = "bootstrapping"
	WorktreeReasonBootstrapFailed     = "bootstrap_failed"
	WorktreeReasonVolumeClaimLost     = "volume_claim_lost"
	WorktreeReasonVolumeClaimConflict = "volume_claim_conflict"
	WorktreeReasonRepositoryNotFound  = "repository_not_found"
	WorktreeReasonCloneSourceNotReady = "clone_source_not_ready"
	WorktreeReasonWaitingForWorkspace = "waiting_for_workspace"
	WorktreeReasonOther               = "other"

	WorktreeOutcomeSuccess = "success"
	WorktreeOutcomeFailure = "failure"

	VolumeKindRepository = "repository"
	VolumeKindWorktree   = "worktree"
)

var (
	worktreeCloneDurationBuckets = []float64{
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
		600,
	}
	volumeDetachDurationBuckets = []float64{
		0.1,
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
)

// WorktreeSnapshot captures the low-cardinality state of one Worktree for
// observable gauge aggregation. Never include worktree names or namespaces.
type WorktreeSnapshot struct {
	Reason string
}

// RepositoryMetrics holds OpenTelemetry instruments for Repository and Worktree
// storage operations. All recorder methods are nil-safe.
type RepositoryMetrics struct {
	meter metric.Meter

	worktreeCount     metric.Int64ObservableGauge
	cloneDuration     metric.Float64Histogram
	detachDuration    metric.Float64Histogram
	bootstrapOutcomes metric.Int64Counter
}

// NewRepositoryMetrics creates all OpenTelemetry instruments for Repository and
// Worktree telemetry using meter. When meter is nil, a no-op meter is used.
func NewRepositoryMetrics(meter metric.Meter) (*RepositoryMetrics, error) {
	if meter == nil {
		meter = noop.NewMeterProvider().Meter(InstrumentationName)
	}

	item := &RepositoryMetrics{
		meter: meter,
	}

	var err error

	item.worktreeCount, err = meter.Int64ObservableGauge(
		MetricWorktreeCount,
		metric.WithUnit("{worktree}"),
		metric.WithDescription("Current number of Worktrees by normalized status reason."),
	)
	if err != nil {
		return nil, fmt.Errorf("create %s: %w", MetricWorktreeCount, err)
	}

	item.cloneDuration, err = meter.Float64Histogram(
		MetricWorktreeCloneDuration,
		metric.WithUnit("s"),
		metric.WithDescription("Duration from child PVC creation until the cloned Worktree volume becomes Bound."),
		metric.WithExplicitBucketBoundaries(worktreeCloneDurationBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("create %s: %w", MetricWorktreeCloneDuration, err)
	}

	item.detachDuration, err = meter.Float64Histogram(
		MetricVolumeDetachDuration,
		metric.WithUnit("s"),
		metric.WithDescription("Duration waiting for CSI VolumeAttachment detachment after Job completion."),
		metric.WithExplicitBucketBoundaries(volumeDetachDurationBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("create %s: %w", MetricVolumeDetachDuration, err)
	}

	item.bootstrapOutcomes, err = meter.Int64Counter(
		MetricWorktreeBootstrapOutcomes,
		metric.WithUnit("{bootstrap}"),
		metric.WithDescription("Count of Worktree bootstrap outcomes."),
	)
	if err != nil {
		return nil, fmt.Errorf("create %s: %w", MetricWorktreeBootstrapOutcomes, err)
	}

	return item, nil
}

// RegisterWorktreeObserver registers an observable gauge callback aggregating
// current Worktree states from the controller cache.
func (m *RepositoryMetrics) RegisterWorktreeObserver(
	collect func(context.Context) ([]WorktreeSnapshot, error),
) (metric.Registration, error) {
	if m == nil {
		return nil, errors.New("repository metrics must not be nil")
	}

	if collect == nil {
		return nil, errors.New("worktree metrics collector must not be nil")
	}

	reg, err := m.meter.RegisterCallback(
		func(ctx context.Context, o metric.Observer) error {
			snapshots, err := collect(ctx)
			if err != nil {
				return err
			}

			byReason := make(map[string]int64)

			for _, snap := range snapshots {
				reason := snap.Reason
				if reason == "" {
					reason = WorktreeReasonOther
				}

				byReason[reason]++
			}

			for reason, count := range byReason {
				o.ObserveInt64(
					m.worktreeCount,
					count,
					metric.WithAttributeSet(attribute.NewSet(AttrWorktreeReason.String(reason))),
				)
			}

			return nil
		},
		m.worktreeCount,
	)
	if err != nil {
		return nil, fmt.Errorf("register worktree metrics observer: %w", err)
	}

	return reg, nil
}

// RecordWorktreeCloneDuration records how long a cloned child PVC took to bind.
func (m *RepositoryMetrics) RecordWorktreeCloneDuration(ctx context.Context, outcome string, duration time.Duration) {
	if m == nil {
		return
	}

	if outcome == "" {
		outcome = WorktreeOutcomeSuccess
	}

	if duration < 0 {
		duration = 0
	}

	m.cloneDuration.Record(
		ctx,
		duration.Seconds(),
		metric.WithAttributeSet(attribute.NewSet(AttrWorktreeOutcome.String(outcome))),
	)
}

// RecordVolumeDetachDuration records how long CSI VolumeAttachment detachment
// took after a volume consumer Job finished.
func (m *RepositoryMetrics) RecordVolumeDetachDuration(ctx context.Context, volumeKind string, duration time.Duration) {
	if m == nil {
		return
	}

	if volumeKind == "" {
		volumeKind = VolumeKindWorktree
	}

	if duration < 0 {
		duration = 0
	}

	m.detachDuration.Record(
		ctx,
		duration.Seconds(),
		metric.WithAttributeSet(attribute.NewSet(AttrVolumeKind.String(volumeKind))),
	)
}

// RecordWorktreeBootstrapOutcome records a terminal Worktree bootstrap outcome.
func (m *RepositoryMetrics) RecordWorktreeBootstrapOutcome(ctx context.Context, outcome string) {
	if m == nil {
		return
	}

	if outcome == "" {
		outcome = WorktreeOutcomeSuccess
	}

	m.bootstrapOutcomes.Add(
		ctx,
		1,
		metric.WithAttributeSet(attribute.NewSet(AttrWorktreeOutcome.String(outcome))),
	)
}
