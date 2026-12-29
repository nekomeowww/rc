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
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func TestRepositoryMetrics(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))

	t.Cleanup(func() {
		require.NoError(t, provider.Shutdown(context.Background()))
	})

	rm, err := NewRepositoryMetrics(provider.Meter(InstrumentationName))
	require.NoError(t, err)

	reg, err := rm.RegisterWorktreeObserver(func(context.Context) ([]WorktreeSnapshot, error) {
		return []WorktreeSnapshot{
			{Reason: WorktreeReasonReady},
			{Reason: WorktreeReasonReady},
			{Reason: WorktreeReasonWaitingForDetach},
			{Reason: WorktreeReasonBootstrapFailed},
		}, nil
	})
	require.NoError(t, err)

	t.Cleanup(func() {
		require.NoError(t, reg.Unregister())
	})

	rm.RecordWorktreeCloneDuration(t.Context(), WorktreeOutcomeSuccess, 4*time.Second)
	rm.RecordVolumeDetachDuration(t.Context(), VolumeKindWorktree, 1500*time.Millisecond)
	rm.RecordWorktreeBootstrapOutcome(t.Context(), WorktreeOutcomeSuccess)
	rm.RecordWorktreeBootstrapOutcome(t.Context(), WorktreeOutcomeFailure)

	var got metricdata.ResourceMetrics
	require.NoError(t, reader.Collect(t.Context(), &got))

	names := make(map[string]bool)

	for _, sm := range got.ScopeMetrics {
		for _, m := range sm.Metrics {
			names[m.Name] = true
		}
	}

	assert.True(t, names[MetricWorktreeCount])
	assert.True(t, names[MetricWorktreeCloneDuration])
	assert.True(t, names[MetricVolumeDetachDuration])
	assert.True(t, names[MetricWorktreeBootstrapOutcomes])

	// Nil receiver must be a no-op.
	var nilMetrics *RepositoryMetrics
	nilMetrics.RecordWorktreeCloneDuration(t.Context(), WorktreeOutcomeSuccess, time.Second)
	nilMetrics.RecordVolumeDetachDuration(t.Context(), VolumeKindRepository, time.Second)
	nilMetrics.RecordWorktreeBootstrapOutcome(t.Context(), WorktreeOutcomeFailure)
}
