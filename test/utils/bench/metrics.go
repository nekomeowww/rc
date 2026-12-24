// Package bench measures Workspace lifecycle latency and the controller
// manager's reconcile and API server cost against a deployed manager. The e2e
// suites under test/e2e drive it; it has no build tag so its parsing helpers
// are unit tested with the rest of the module.
package bench

import (
	"bytes"
	"context"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
	"time"

	dto "github.com/prometheus/client_model/go"
	"github.com/prometheus/common/expfmt"
	"github.com/prometheus/common/model"
	"golang.org/x/exp/collection/set"
	"k8s.io/client-go/rest"
)

// Metric names read from the manager. controller-runtime registers them.
// Reference: https://github.com/kubernetes-sigs/controller-runtime/blob/v0.25.3/pkg/internal/controller/metrics/metrics.go
// Reference: https://github.com/kubernetes-sigs/controller-runtime/blob/v0.25.3/pkg/internal/metrics/workqueue.go
// Reference: https://github.com/kubernetes-sigs/controller-runtime/blob/v0.25.3/pkg/metrics/client_go_adapter.go
// Reference: https://github.com/kubernetes-sigs/controller-runtime/blob/v0.25.3/pkg/metrics/leaderelection.go
const (
	metricReconcileTotal  = "controller_runtime_reconcile_total"
	metricReconcileErrors = "controller_runtime_reconcile_errors_total"
	metricReconcileTime   = "controller_runtime_reconcile_time_seconds"
	metricQueueAdds       = "workqueue_adds_total"
	metricQueueRetries    = "workqueue_retries_total"
	metricQueueDepth      = "workqueue_depth"
	metricQueueDuration   = "workqueue_queue_duration_seconds"
	metricRESTRequests    = "rest_client_requests_total"
	metricLeaderStatus    = "leader_election_master_status"
	// metricAPIServerRequests is the kube-apiserver request counter. It has no
	// user or user agent label, so it counts every client in the cluster.
	// Reference: https://kubernetes.io/docs/reference/instrumentation/metrics/
	metricAPIServerRequests = "apiserver_request_total"
)

// Families is one parsed Prometheus text exposition, keyed by metric name.
type Families map[string]*dto.MetricFamily

// Scrape reads a Prometheus text endpoint through the API server at path,
// such as "/metrics" or a Service proxy path.
func Scrape(ctx context.Context, client rest.Interface, path string) (Families, error) {
	raw, err := client.Get().AbsPath(path).DoRaw(ctx)
	if err != nil {
		return nil, fmt.Errorf("get %s: %w", path, err)
	}

	return ParseFamilies(raw)
}

// ParseFamilies parses a Prometheus text exposition.
func ParseFamilies(raw []byte) (Families, error) {
	parser := expfmt.NewTextParser(model.UTF8Validation)

	families, err := parser.TextToMetricFamilies(bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("parse metrics: %w", err)
	}

	return families, nil
}

// SumBy sums the counter or gauge samples of name grouped by the values of
// labels, joined with a space. A missing family yields an empty map.
func (f Families) SumBy(name string, labels ...string) map[string]float64 {
	sums := make(map[string]float64)

	family, ok := f[name]
	if !ok {
		return sums
	}

	for _, metric := range family.GetMetric() {
		key := labelKey(metric, labels)

		switch {
		case metric.GetCounter() != nil:
			sums[key] += metric.GetCounter().GetValue()
		case metric.GetGauge() != nil:
			sums[key] += metric.GetGauge().GetValue()
		case metric.GetUntyped() != nil:
			sums[key] += metric.GetUntyped().GetValue()
		}
	}

	return sums
}

// HistogramBy groups the histogram samples of name by the value of label.
func (f Families) HistogramBy(name, label string) map[string]Histogram {
	histograms := make(map[string]Histogram)

	family, ok := f[name]
	if !ok {
		return histograms
	}

	for _, metric := range family.GetMetric() {
		source := metric.GetHistogram()
		if source == nil {
			continue
		}

		key := labelKey(metric, []string{label})
		histogram := histograms[key]
		histogram.Count += float64(source.GetSampleCount())
		histogram.Sum += source.GetSampleSum()

		// The +Inf bucket equals Count, and JSON cannot encode its bound.
		finite := slices.DeleteFunc(slices.Clone(source.GetBucket()), func(bucket *dto.Bucket) bool {
			return math.IsInf(bucket.GetUpperBound(), 1)
		})

		for index, bucket := range finite {
			if index >= len(histogram.Buckets) {
				histogram.Buckets = append(histogram.Buckets, Bucket{UpperBound: bucket.GetUpperBound()})
			}

			histogram.Buckets[index].Count += float64(bucket.GetCumulativeCount())
		}

		histograms[key] = histogram
	}

	return histograms
}

func labelKey(metric *dto.Metric, labels []string) string {
	values := make([]string, 0, len(labels))

	for _, label := range labels {
		value := ""

		for _, pair := range metric.GetLabel() {
			if pair.GetName() == label {
				value = pair.GetValue()
				break
			}
		}

		values = append(values, value)
	}

	return strings.Join(values, " ")
}

// Histogram is a cumulative Prometheus histogram, or the difference of two.
type Histogram struct {
	Count   float64  `json:"count"`
	Sum     float64  `json:"sum"`
	Buckets []Bucket `json:"buckets,omitempty"`
}

// Bucket is one cumulative histogram bucket.
type Bucket struct {
	UpperBound float64 `json:"upperBound"`
	Count      float64 `json:"count"`
}

// Sub returns h minus earlier. Buckets are matched by position, which holds
// for two scrapes of the same process.
func (h Histogram) Sub(earlier Histogram) Histogram {
	out := Histogram{Count: h.Count - earlier.Count, Sum: h.Sum - earlier.Sum}

	for index, bucket := range h.Buckets {
		count := bucket.Count
		if index < len(earlier.Buckets) {
			count -= earlier.Buckets[index].Count
		}

		out.Buckets = append(out.Buckets, Bucket{UpperBound: bucket.UpperBound, Count: count})
	}

	return out
}

// Add returns h plus other, matching buckets by position.
func (h Histogram) Add(other Histogram) Histogram {
	if len(h.Buckets) == 0 {
		h.Buckets = make([]Bucket, len(other.Buckets))
		for index, bucket := range other.Buckets {
			h.Buckets[index].UpperBound = bucket.UpperBound
		}
	}

	out := Histogram{Count: h.Count + other.Count, Sum: h.Sum + other.Sum}

	for index, bucket := range h.Buckets {
		count := bucket.Count
		if index < len(other.Buckets) {
			count += other.Buckets[index].Count
		}

		out.Buckets = append(out.Buckets, Bucket{UpperBound: bucket.UpperBound, Count: count})
	}

	return out
}

// Quantile returns the upper bound of the first bucket that holds the q
// quantile, so it overestimates by at most one bucket width. It returns 0 for
// an empty histogram and +Inf when the quantile is above the largest bound.
func (h Histogram) Quantile(q float64) float64 {
	if h.Count <= 0 {
		return 0
	}

	rank := q * h.Count
	for _, bucket := range h.Buckets {
		if bucket.Count >= rank {
			return bucket.UpperBound
		}
	}

	return math.Inf(1)
}

// Mean returns the mean observation, or 0 for an empty histogram.
func (h Histogram) Mean() float64 {
	if h.Count <= 0 {
		return 0
	}

	return h.Sum / h.Count
}

// Snapshot is one scrape of the manager and the API server, plus the size of
// the audit log at that moment.
type Snapshot struct {
	At        time.Time
	Manager   Families
	APIServer Families
	AuditSize int64
}

// ControllerMetrics is the reconcile and work queue cost of one controller
// over a window.
type ControllerMetrics struct {
	Reconciles   float64            `json:"reconciles"`
	ByResult     map[string]float64 `json:"byResult"`
	Errors       float64            `json:"errors"`
	ReconcileSec Histogram          `json:"reconcileSeconds"`
	QueueAdds    float64            `json:"queueAdds"`
	QueueRetries float64            `json:"queueRetries"`
	QueueWaitSec Histogram          `json:"queueWaitSeconds"`
	// QueueDepthEnd is the work queue depth when the window ended.
	QueueDepthEnd float64 `json:"queueDepthEnd"`
}

// Add returns m plus other. QueueDepthEnd keeps the larger value.
func (m ControllerMetrics) Add(other ControllerMetrics) ControllerMetrics {
	out := ControllerMetrics{
		Reconciles:    m.Reconciles + other.Reconciles,
		ByResult:      addMaps(m.ByResult, other.ByResult),
		Errors:        m.Errors + other.Errors,
		ReconcileSec:  m.ReconcileSec.Add(other.ReconcileSec),
		QueueAdds:     m.QueueAdds + other.QueueAdds,
		QueueRetries:  m.QueueRetries + other.QueueRetries,
		QueueWaitSec:  m.QueueWaitSec.Add(other.QueueWaitSec),
		QueueDepthEnd: max(m.QueueDepthEnd, other.QueueDepthEnd),
	}

	return out
}

// WindowMetrics is everything the benchmark counts between two snapshots.
type WindowMetrics struct {
	Seconds     float64                      `json:"seconds"`
	Controllers map[string]ControllerMetrics `json:"controllers"`
	// ManagerREST counts the manager's client-go requests by "METHOD code".
	ManagerREST map[string]float64 `json:"managerRest"`
	// Audit counts the API server's audit events for the manager's
	// ServiceAccount. It is nil when the audit log is not available.
	Audit *AuditCounts `json:"audit,omitempty"`
	// APIServerAll counts every client's API server requests by "VERB resource".
	APIServerAll map[string]float64 `json:"apiServerAll"`
}

// Add returns w plus other.
func (w WindowMetrics) Add(other WindowMetrics) WindowMetrics {
	out := WindowMetrics{
		Seconds:      w.Seconds + other.Seconds,
		Controllers:  make(map[string]ControllerMetrics),
		ManagerREST:  addMaps(w.ManagerREST, other.ManagerREST),
		APIServerAll: addMaps(w.APIServerAll, other.APIServerAll),
	}

	maps.Copy(out.Controllers, w.Controllers)

	for name, metrics := range other.Controllers {
		out.Controllers[name] = out.Controllers[name].Add(metrics)
	}

	switch {
	case w.Audit != nil && other.Audit != nil:
		audit := w.Audit.Add(*other.Audit)
		out.Audit = &audit
	case w.Audit != nil:
		out.Audit = w.Audit
	case other.Audit != nil:
		out.Audit = other.Audit
	}

	return out
}

// Reconciles returns the reconciles of every controller.
func (w WindowMetrics) Reconciles() float64 {
	total := 0.0
	for _, metrics := range w.Controllers {
		total += metrics.Reconciles
	}

	return total
}

// ReconcileErrors returns the reconcile errors of every controller.
func (w WindowMetrics) ReconcileErrors() float64 {
	total := 0.0
	for _, metrics := range w.Controllers {
		total += metrics.Errors
	}

	return total
}

// ManagerRESTTotal returns the manager's client-go requests.
func (w WindowMetrics) ManagerRESTTotal() float64 {
	return sumValues(w.ManagerREST)
}

// DiffSnapshots computes the window metrics from start to end. Controllers
// with no reconciles and no queue activity in the window are left out.
func DiffSnapshots(start, end Snapshot) WindowMetrics {
	window := WindowMetrics{
		Seconds:      end.At.Sub(start.At).Seconds(),
		Controllers:  make(map[string]ControllerMetrics),
		ManagerREST:  subMaps(end.Manager.SumBy(metricRESTRequests, "method", "code"), start.Manager.SumBy(metricRESTRequests, "method", "code")),
		APIServerAll: subMaps(end.APIServer.SumBy(metricAPIServerRequests, "verb", "resource"), start.APIServer.SumBy(metricAPIServerRequests, "verb", "resource")),
	}

	results := subMaps(end.Manager.SumBy(metricReconcileTotal, "controller", "result"), start.Manager.SumBy(metricReconcileTotal, "controller", "result"))
	errors := subMaps(end.Manager.SumBy(metricReconcileErrors, "controller"), start.Manager.SumBy(metricReconcileErrors, "controller"))
	adds := subMaps(end.Manager.SumBy(metricQueueAdds, "name"), start.Manager.SumBy(metricQueueAdds, "name"))
	retries := subMaps(end.Manager.SumBy(metricQueueRetries, "name"), start.Manager.SumBy(metricQueueRetries, "name"))
	depth := end.Manager.SumBy(metricQueueDepth, "name")
	reconcileStart := start.Manager.HistogramBy(metricReconcileTime, "controller")
	waitStart := start.Manager.HistogramBy(metricQueueDuration, "name")
	reconcileEnd := end.Manager.HistogramBy(metricReconcileTime, "controller")
	waitEnd := end.Manager.HistogramBy(metricQueueDuration, "name")

	controllers := make(set.Set[string], len(results))
	for key := range results {
		controllers.Insert(strings.SplitN(key, " ", 2)[0])
	}

	for name := range adds {
		controllers.Insert(name)
	}

	for name := range controllers {
		metrics := ControllerMetrics{
			ByResult:      make(map[string]float64),
			Errors:        errors[name],
			ReconcileSec:  reconcileEnd[name].Sub(reconcileStart[name]),
			QueueAdds:     adds[name],
			QueueRetries:  retries[name],
			QueueWaitSec:  waitEnd[name].Sub(waitStart[name]),
			QueueDepthEnd: depth[name],
		}

		for key, value := range results {
			controller, result, _ := strings.Cut(key, " ")
			if controller == name && value != 0 {
				metrics.ByResult[result] = value
				metrics.Reconciles += value
			}
		}

		if metrics.Reconciles == 0 && metrics.QueueAdds == 0 && metrics.QueueDepthEnd == 0 {
			continue
		}

		window.Controllers[name] = metrics
	}

	return window
}

func subMaps(end, start map[string]float64) map[string]float64 {
	out := make(map[string]float64)

	for key, value := range end {
		if diff := value - start[key]; diff != 0 {
			out[key] = diff
		}
	}

	return out
}

func addMaps(left, right map[string]float64) map[string]float64 {
	out := make(map[string]float64, len(left))
	for key, value := range left {
		out[key] += value
	}

	for key, value := range right {
		out[key] += value
	}

	return out
}

func sumValues(values map[string]float64) float64 {
	total := 0.0
	for _, value := range values {
		total += value
	}

	return total
}

// sortedKeys returns the keys of values from the largest value down.
func sortedKeys(values map[string]float64) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}

	slices.SortFunc(keys, func(left, right string) int {
		if values[left] != values[right] {
			if values[left] > values[right] {
				return -1
			}

			return 1
		}

		return strings.Compare(left, right)
	})

	return keys
}
