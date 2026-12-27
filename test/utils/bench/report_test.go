package bench

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestComputeStats(t *testing.T) {
	t.Parallel()

	t.Run("uses nearest-rank percentiles", func(t *testing.T) {
		t.Parallel()

		stats := ComputeStats([]float64{5, 1, 4, 2, 3})
		assert.Equal(t, 5, stats.Count)
		assert.InDelta(t, 3, stats.P50, 0)
		assert.InDelta(t, 5, stats.P95, 0)
		assert.InDelta(t, 5, stats.Max, 0)
		assert.InDelta(t, 3, stats.Mean, 0)
	})

	t.Run("returns zero values without samples", func(t *testing.T) {
		t.Parallel()

		assert.Equal(t, Stats{}, ComputeStats(nil))
	})
}

func TestVariantResultSummarize(t *testing.T) {
	t.Parallel()

	variant := VariantResult{Phases: []PhaseResult{
		{Phase: "wake", Metrics: WindowMetrics{Seconds: 1, Audit: &AuditCounts{Total: 6}}},
		{Phase: "wake", Metrics: WindowMetrics{Seconds: 3, Audit: &AuditCounts{Total: 2}}},
		{Phase: "suspend", Metrics: WindowMetrics{Seconds: 2, Audit: &AuditCounts{Total: 1}}},
	}}
	variant.Summarize()
	assert.Equal(t, new(2.0), variant.Summary[0].AuditQPS)
	assert.Equal(t, new(1.5), variant.Summary[2].AuditQPS)

	for _, m := range []WindowMetrics{{Seconds: 2}, {Audit: &AuditCounts{}}} {
		variant.Phases = []PhaseResult{{Metrics: m}}
		variant.Summarize()
		assert.Nil(t, variant.Summary[0].AuditQPS)
	}
}
