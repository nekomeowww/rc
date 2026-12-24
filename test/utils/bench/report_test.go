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
