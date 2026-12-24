package bench

import (
	"math"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const metricsBefore = `# TYPE controller_runtime_reconcile_total counter
controller_runtime_reconcile_total{controller="workspace",result="success"} 10
controller_runtime_reconcile_total{controller="workspace",result="requeue_after"} 4
controller_runtime_reconcile_total{controller="idle",result="success"} 3
# TYPE controller_runtime_reconcile_errors_total counter
controller_runtime_reconcile_errors_total{controller="workspace"} 1
# TYPE controller_runtime_reconcile_time_seconds histogram
controller_runtime_reconcile_time_seconds_bucket{controller="workspace",le="0.01"} 8
controller_runtime_reconcile_time_seconds_bucket{controller="workspace",le="0.1"} 14
controller_runtime_reconcile_time_seconds_bucket{controller="workspace",le="+Inf"} 14
controller_runtime_reconcile_time_seconds_sum{controller="workspace"} 0.2
controller_runtime_reconcile_time_seconds_count{controller="workspace"} 14
# TYPE workqueue_adds_total counter
workqueue_adds_total{controller="workspace",name="workspace"} 20
# TYPE workqueue_depth gauge
workqueue_depth{controller="workspace",name="workspace"} 0
# TYPE rest_client_requests_total counter
rest_client_requests_total{code="200",host="10.96.0.1:443",method="GET"} 50
rest_client_requests_total{code="201",host="10.96.0.1:443",method="POST"} 5
`

const metricsAfter = `# TYPE controller_runtime_reconcile_total counter
controller_runtime_reconcile_total{controller="workspace",result="success"} 16
controller_runtime_reconcile_total{controller="workspace",result="requeue_after"} 6
controller_runtime_reconcile_total{controller="idle",result="success"} 3
# TYPE controller_runtime_reconcile_errors_total counter
controller_runtime_reconcile_errors_total{controller="workspace"} 1
# TYPE controller_runtime_reconcile_time_seconds histogram
controller_runtime_reconcile_time_seconds_bucket{controller="workspace",le="0.01"} 12
controller_runtime_reconcile_time_seconds_bucket{controller="workspace",le="0.1"} 22
controller_runtime_reconcile_time_seconds_bucket{controller="workspace",le="+Inf"} 22
controller_runtime_reconcile_time_seconds_sum{controller="workspace"} 0.6
controller_runtime_reconcile_time_seconds_count{controller="workspace"} 22
# TYPE workqueue_adds_total counter
workqueue_adds_total{controller="workspace",name="workspace"} 29
# TYPE workqueue_depth gauge
workqueue_depth{controller="workspace",name="workspace"} 2
# TYPE rest_client_requests_total counter
rest_client_requests_total{code="200",host="10.96.0.1:443",method="GET"} 57
rest_client_requests_total{code="201",host="10.96.0.1:443",method="POST"} 5
rest_client_requests_total{code="200",host="10.96.0.1:443",method="PATCH"} 3
`

func TestDiffSnapshots(t *testing.T) {
	t.Parallel()

	before, err := ParseFamilies([]byte(metricsBefore))
	require.NoError(t, err)

	after, err := ParseFamilies([]byte(metricsAfter))
	require.NoError(t, err)

	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	window := DiffSnapshots(
		Snapshot{At: start, Manager: before},
		Snapshot{At: start.Add(5 * time.Second), Manager: after},
	)

	t.Run("counts reconciles by controller and result", func(t *testing.T) {
		t.Parallel()

		require.Contains(t, window.Controllers, "workspace")
		assert.NotContains(t, window.Controllers, "idle", "a controller without activity is left out")

		workspace := window.Controllers["workspace"]
		assert.InDelta(t, 8, workspace.Reconciles, 0)
		assert.Equal(t, map[string]float64{"success": 6, "requeue_after": 2}, workspace.ByResult)
		assert.InDelta(t, 0, workspace.Errors, 0)
		assert.InDelta(t, 9, workspace.QueueAdds, 0)
		assert.InDelta(t, 2, workspace.QueueDepthEnd, 0)
	})

	t.Run("diffs the reconcile time histogram", func(t *testing.T) {
		t.Parallel()

		histogram := window.Controllers["workspace"].ReconcileSec
		assert.InDelta(t, 8, histogram.Count, 0)
		assert.InDelta(t, 0.05, histogram.Mean(), 1e-9)
		assert.InDelta(t, 0.01, histogram.Quantile(0.5), 0)
		assert.InDelta(t, 0.1, histogram.Quantile(0.95), 0)
	})

	t.Run("diffs the manager REST requests", func(t *testing.T) {
		t.Parallel()

		assert.Equal(t, map[string]float64{"GET 200": 7, "PATCH 200": 3}, window.ManagerREST)
		assert.InDelta(t, 10, window.ManagerRESTTotal(), 0)
		assert.InDelta(t, 5, window.Seconds, 0)
	})

	t.Run("adds windows", func(t *testing.T) {
		t.Parallel()

		sum := window.Add(window)
		assert.InDelta(t, 16, sum.Reconciles(), 0)
		assert.InDelta(t, 16, sum.Controllers["workspace"].ReconcileSec.Count, 0)
		assert.InDelta(t, 20, sum.ManagerRESTTotal(), 0)
	})
}

func TestHistogramQuantile(t *testing.T) {
	t.Parallel()

	t.Run("returns zero for an empty histogram", func(t *testing.T) {
		t.Parallel()

		assert.InDelta(t, 0, Histogram{}.Quantile(0.95), 0)
	})

	t.Run("returns +Inf above the largest finite bound", func(t *testing.T) {
		t.Parallel()

		histogram := Histogram{Count: 2, Buckets: []Bucket{{UpperBound: 1, Count: 1}}}
		assert.True(t, math.IsInf(histogram.Quantile(0.95), 1))
	})
}

func TestCountAuditEvents(t *testing.T) {
	t.Parallel()

	raw := []byte(`{"auditID":"a","stage":"ResponseComplete","verb":"get","userAgent":"manager/v0.0.0 (linux/arm64) kubernetes/$Format","objectRef":{"resource":"pods"},"responseStatus":{"code":200}}
{"auditID":"b","stage":"ResponseStarted","verb":"watch","userAgent":"manager/v0.0.0 (linux/arm64) kubernetes/$Format","objectRef":{"resource":"workspaces"},"responseStatus":{"code":200}}
{"auditID":"b","stage":"ResponseComplete","verb":"watch","userAgent":"manager/v0.0.0 (linux/arm64) kubernetes/$Format","objectRef":{"resource":"workspaces"},"responseStatus":{"code":200}}
{"auditID":"c","stage":"ResponseComplete","verb":"watch","userAgent":"manager/v0.0.0 (linux/arm64) kubernetes/$Format","objectRef":{"resource":"pods"},"responseStatus":{"code":410}}
{"auditID":"d","stage":"ResponseComplete","verb":"update","userAgent":"manager/v0.0.0 (linux/arm64) kubernetes/$Format/leader-election","objectRef":{"resource":"leases","apiGroup":"coordination.k8s.io"},"responseStatus":{"code":200}}
{"auditID":"e","stage":"ResponseComplete","verb":"patch","userAgent":"manager/v0.0.0 (linux/arm64) kubernetes/$Format","objectRef":{"resource":"workspaces","subresource":"status"},"responseStatus":{"code":200}}
{"auditID":"g","stage":"ResponseComplete","verb":"delete","userAgent":"manager/v0.0.0 (linux/arm64) kubernetes/$Format","objectRef":{"resource":"pods","namespace":"ns","name":"ws-a"},"responseStatus":{"code":200}}
{"auditID":"h","stage":"ResponseComplete","verb":"delete","userAgent":"manager/v0.0.0 (linux/arm64) kubernetes/$Format","objectRef":{"resource":"pods","namespace":"ns","name":"ws-a"},"responseStatus":{"code":200}}
{"auditID":"f","stage":"Response
`)

	counts := CountAuditEvents(ParseAuditEvents(raw))

	t.Run("counts each request once", func(t *testing.T) {
		t.Parallel()

		assert.InDelta(t, 7, counts.Total, 0)
		assert.InDelta(t, 1, counts.Reads, 0)
		assert.InDelta(t, 2, counts.Watches, 0, "a started watch and a failed watch")
		assert.InDelta(t, 4, counts.Writes, 0)
		assert.InDelta(t, 1, counts.Leases, 0)
	})

	t.Run("keys requests by verb and subresource", func(t *testing.T) {
		t.Parallel()

		assert.InDelta(t, 1, counts.ByRequest["patch workspaces/status"], 0)
		assert.InDelta(t, 1, counts.ByRequest["watch pods"], 0)
	})

	t.Run("keeps the client-go component of the user agent", func(t *testing.T) {
		t.Parallel()

		assert.Equal(t, map[string]float64{"manager": 6, "manager/leader-election": 1}, counts.ByUserAgent)
	})

	t.Run("counts deletes by object", func(t *testing.T) {
		t.Parallel()

		assert.Equal(t, map[string]float64{"pods/ws-a": 2}, counts.Deletes)
	})
}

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
