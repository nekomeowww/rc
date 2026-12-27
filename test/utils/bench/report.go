package bench

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/samber/lo"
)

// Report is the full result of one benchmark run.
type Report struct {
	Environment string          `json:"environment"`
	Revision    string          `json:"revision,omitempty"`
	StartedAt   time.Time       `json:"startedAt"`
	Config      Config          `json:"config"`
	Variants    []VariantResult `json:"variants"`
}

// VariantResult holds every measured phase of one variant and their sums by
// phase name.
type VariantResult struct {
	Name       string         `json:"name"`
	Workspaces int            `json:"workspaces"`
	Cycles     int            `json:"cycles"`
	Phases     []PhaseResult  `json:"phases"`
	Summary    []PhaseSummary `json:"summary"`
	// Violations lists every invariant the variant broke; see finishChecks.
	Violations []string `json:"violations"`
}

// PhaseResult is one measured window in which every Workspace of a variant
// went through the same phase.
type PhaseResult struct {
	Phase       string    `json:"phase"`
	Cycle       int       `json:"cycle"`
	Ops         int       `json:"ops"`
	WallSeconds float64   `json:"wallSeconds"`
	Latencies   []float64 `json:"latenciesSeconds,omitempty"`
	// Segments holds named parts of the latencies, in seconds.
	Segments map[string][]float64 `json:"segmentsSeconds,omitempty"`
	Metrics  WindowMetrics        `json:"metrics"`
}

// PhaseSummary sums the windows of one phase across cycles.
type PhaseSummary struct {
	AuditQPS *float64 `json:"auditQPS,omitempty"`
	Phase    string   `json:"phase"`
	Ops      int      `json:"ops"`
	Latency  Stats    `json:"latencySeconds"`
	// Segments summarizes PhaseResult.Segments by segment name.
	Segments map[string]Stats `json:"segmentsSeconds,omitempty"`
	Metrics  WindowMetrics    `json:"metrics"`
}

// Stats summarizes latencies in seconds.
type Stats struct {
	Count int     `json:"count"`
	P50   float64 `json:"p50"`
	P95   float64 `json:"p95"`
	Max   float64 `json:"max"`
	Mean  float64 `json:"mean"`
}

// ComputeStats returns nearest-rank percentiles of values.
func ComputeStats(values []float64) Stats {
	if len(values) == 0 {
		return Stats{}
	}

	sorted := slices.Clone(values)
	slices.Sort(sorted)

	return Stats{
		Count: len(sorted),
		P50:   nearestRank(sorted, 0.50),
		P95:   nearestRank(sorted, 0.95),
		Max:   sorted[len(sorted)-1],
		Mean:  sumFloats(sorted) / float64(len(sorted)),
	}
}

func nearestRank(sorted []float64, q float64) float64 {
	rank := max(int(math.Ceil(q*float64(len(sorted)))), 1)

	return sorted[rank-1]
}

func sumFloats(values []float64) float64 {
	total := 0.0
	for _, value := range values {
		total += value
	}

	return total
}

// Summarize fills Summary with one entry per phase name, in first-seen order,
// plus a "total" entry over every phase.
func (v *VariantResult) Summarize() {
	var order []string

	byPhase := make(map[string]*PhaseSummary)
	latencies := make(map[string][]float64)
	segments := make(map[string]map[string][]float64)
	total := PhaseSummary{Phase: "total"}

	for _, phase := range v.Phases {
		summary, ok := byPhase[phase.Phase]
		if !ok {
			summary = &PhaseSummary{Phase: phase.Phase}
			byPhase[phase.Phase] = summary
			order = append(order, phase.Phase)
		}

		summary.Ops += phase.Ops
		summary.Metrics = summary.Metrics.Add(phase.Metrics)
		latencies[phase.Phase] = append(latencies[phase.Phase], phase.Latencies...)

		if segments[phase.Phase] == nil {
			segments[phase.Phase] = make(map[string][]float64)
		}

		for name, values := range phase.Segments {
			segments[phase.Phase][name] = append(segments[phase.Phase][name], values...)
		}

		total.Ops += phase.Ops
		total.Metrics = total.Metrics.Add(phase.Metrics)
	}

	v.Summary = nil
	for _, name := range order {
		summary := byPhase[name]
		summary.Latency = ComputeStats(latencies[name])

		for segment, values := range segments[name] {
			if summary.Segments == nil {
				summary.Segments = make(map[string]Stats)
			}

			summary.Segments[segment] = ComputeStats(values)
		}

		v.Summary = append(v.Summary, *summary)
	}

	if len(order) > 1 {
		v.Summary = append(v.Summary, total)
	}

	for i := range v.Summary {
		summary := &v.Summary[i]
		if m := summary.Metrics; m.Audit != nil && m.Seconds > 0 {
			summary.AuditQPS = new(m.Audit.Total / m.Seconds)
		}
	}
}

// WriteFiles writes the report as results.json and results.md into dir and
// returns their paths.
func (r Report) WriteFiles(dir string) (string, string, error) {
	err := os.MkdirAll(dir, 0o755)
	if err != nil {
		return "", "", fmt.Errorf("create output directory: %w", err)
	}

	raw, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return "", "", fmt.Errorf("marshal report: %w", err)
	}

	jsonPath := filepath.Join(dir, "results.json")

	err = os.WriteFile(jsonPath, raw, 0o644)
	if err != nil {
		return "", "", fmt.Errorf("write %s: %w", jsonPath, err)
	}

	markdownPath := filepath.Join(dir, "results.md")

	err = os.WriteFile(markdownPath, []byte(r.Markdown()), 0o644)
	if err != nil {
		return "", "", fmt.Errorf("write %s: %w", markdownPath, err)
	}

	return jsonPath, markdownPath, nil
}

// Markdown renders the summaries as tables.
func (r Report) Markdown() string {
	var out strings.Builder

	fmt.Fprintf(&out, "# Lifecycle benchmark: %s\n\n", r.Environment)
	fmt.Fprintf(&out, "- started: %s\n", r.StartedAt.Format(time.RFC3339))

	if r.Revision != "" {
		fmt.Fprintf(&out, "- revision: %s\n", r.Revision)
	}

	fmt.Fprintf(&out, "- cycles: %d, concurrency: %d, steady state: %d Workspaces for %s\n\n",
		r.Config.Cycles, r.Config.Concurrency, r.Config.SteadyCount, r.Config.SteadyWindow)

	out.WriteString("Latency is from the API write to the observed state. Per-op columns divide the window counts by the number of Workspace operations. ")
	out.WriteString("REST counts the manager's client-go requests; audit counts the API server's audit events for the manager ServiceAccount (reads = get+list, writes = create/update/patch/delete). Audit QPS includes Lease requests and divides the request count by total measured seconds.\n\n")

	for _, variant := range r.Variants {
		fmt.Fprintf(&out, "## %s (%d Workspaces x %d cycles)\n\n", variant.Name, variant.Workspaces, variant.Cycles)
		out.WriteString("| phase | ops | p50 s | p95 s | max s | reconciles/op | errors | REST/op | audit/op | reads/op | writes/op | watches | leases | audit QPS |\n")
		out.WriteString("|---|---|---|---|---|---|---|---|---|---|---|---|---|---|\n")

		for _, summary := range variant.Summary {
			ops := float64(max(summary.Ops, 1))
			metrics := summary.Metrics

			qps := "-"
			if summary.AuditQPS != nil {
				qps = fmt.Sprintf("%.2f", *summary.AuditQPS)
			}

			audit := AuditCounts{}
			if metrics.Audit != nil {
				audit = *metrics.Audit
			}

			fmt.Fprintf(&out, "| %s | %d | %s | %s | %s | %.1f | %.0f | %.1f | %.1f | %.1f | %.1f | %.0f | %.0f | %s |\n",
				summary.Phase, summary.Ops,
				latencyCell(summary.Latency.P50, summary.Latency.Count),
				latencyCell(summary.Latency.P95, summary.Latency.Count),
				latencyCell(summary.Latency.Max, summary.Latency.Count),
				metrics.Reconciles()/ops, metrics.ReconcileErrors(),
				metrics.ManagerRESTTotal()/ops,
				audit.Total/ops, audit.Reads/ops, audit.Writes/ops, audit.Watches, audit.Leases, qps)
		}

		out.WriteString("\n")
		writeSegmentTable(&out, variant)
		writeControllerTable(&out, variant)
		writeRequestTable(&out, variant)
		writeViolations(&out, variant)
	}

	return out.String()
}

// writeSegmentTable lists the latency segments of each phase.
func writeSegmentTable(out *strings.Builder, variant VariantResult) {
	var rows []string

	for _, summary := range variant.Summary {
		names := make([]string, 0, len(summary.Segments))
		for name := range summary.Segments {
			names = append(names, name)
		}

		slices.Sort(names)

		for _, name := range names {
			stats := summary.Segments[name]
			rows = append(rows, fmt.Sprintf("| %s | %s | %d | %.3f | %.3f | %.3f |\n",
				summary.Phase, name, stats.Count, stats.P50, stats.P95, stats.Max))
		}
	}

	if len(rows) == 0 {
		return
	}

	out.WriteString("| phase | segment | count | p50 s | p95 s | max s |\n")
	out.WriteString("|---|---|---|---|---|---|\n")

	for _, row := range rows {
		out.WriteString(row)
	}

	out.WriteString("\n")
}

func writeViolations(out *strings.Builder, variant VariantResult) {
	if len(variant.Violations) == 0 {
		out.WriteString("Invariants: all held.\n\n")
		return
	}

	fmt.Fprintf(out, "Invariants: %d violations.\n\n", len(variant.Violations))

	for _, violation := range variant.Violations {
		fmt.Fprintf(out, "- %s\n", violation)
	}

	out.WriteString("\n")
}

func latencyCell(value float64, count int) string {
	if count == 0 {
		return "-"
	}

	return fmt.Sprintf("%.2f", value)
}

// writeControllerTable breaks the variant total down by controller.
func writeControllerTable(out *strings.Builder, variant VariantResult) {
	if len(variant.Summary) == 0 {
		return
	}

	total := variant.Summary[len(variant.Summary)-1]

	reconciles := make(map[string]float64, len(total.Metrics.Controllers))
	for name, metrics := range total.Metrics.Controllers {
		reconciles[name] = metrics.Reconciles
	}

	out.WriteString("| controller | reconciles | by result | errors | mean ms | p95 ms (bucket) | queue adds | retries | queue wait mean ms |\n")
	out.WriteString("|---|---|---|---|---|---|---|---|---|\n")

	for _, name := range sortedKeys(reconciles) {
		metrics := total.Metrics.Controllers[name]

		var results []string
		for _, result := range sortedKeys(metrics.ByResult) {
			results = append(results, fmt.Sprintf("%s=%.0f", result, metrics.ByResult[result]))
		}

		fmt.Fprintf(out, "| %s | %.0f | %s | %.0f | %.1f | %s | %.0f | %.0f | %.1f |\n",
			name, metrics.Reconciles, strings.Join(results, " "), metrics.Errors,
			metrics.ReconcileSec.Mean()*1000, quantileMillis(metrics.ReconcileSec, 0.95),
			metrics.QueueAdds, metrics.QueueRetries, metrics.QueueWaitSec.Mean()*1000)
	}

	out.WriteString("\n")
}

func quantileMillis(histogram Histogram, q float64) string {
	value := histogram.Quantile(q)
	if math.IsInf(value, 1) {
		return "+Inf"
	}

	return fmt.Sprintf("%.0f", value*1000)
}

// writeRequestTable lists the audited manager requests of the variant total.
func writeRequestTable(out *strings.Builder, variant VariantResult) {
	if len(variant.Summary) == 0 {
		return
	}

	total := variant.Summary[len(variant.Summary)-1]
	if total.Metrics.Audit == nil {
		fmt.Fprintf(out, "Manager REST requests: %s\n\n", formatCounts(total.Metrics.ManagerREST))
		return
	}

	fmt.Fprintf(out, "Audited manager requests (%s): %s\n\n", total.Phase, formatCounts(total.Metrics.Audit.ByRequest))
	fmt.Fprintf(out, "By user agent: %s\n\n", formatCounts(total.Metrics.Audit.ByUserAgent))
}

func formatCounts(values map[string]float64) string {
	parts := lo.Map(sortedKeys(values), func(key string, _ int) string { return fmt.Sprintf("`%s`=%.0f", key, values[key]) })

	if len(parts) == 0 {
		return "none"
	}

	return strings.Join(parts, ", ")
}

// DetectRevision returns the short Git revision of the checkout at dir, or
// an empty string when it cannot be read.
func DetectRevision(dir string) string {
	cmd := exec.Command("git", "rev-parse", "--short", "HEAD")
	cmd.Dir = dir

	output, err := cmd.Output()
	if err != nil {
		return ""
	}

	return strings.TrimSpace(string(output))
}
