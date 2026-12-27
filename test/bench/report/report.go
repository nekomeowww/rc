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
// Command report renders the benchmark job summary and PR comment.
package main

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/jedib0t/go-pretty/v6/table"
	"gonum.org/v1/gonum/stat"
)

const benchmarkColumn = "Benchmark"
const missing = "—"

func median(values []float64) float64 {
	if len(values) == 0 {
		return math.NaN()
	}

	slices.Sort(values)
	mid := len(values) / 2

	return (values[mid] + values[(len(values)-1)/2]) / 2
}

func variability(values []float64) (float64, float64) {
	if len(values) < 2 {
		return math.NaN(), math.NaN()
	}

	mean, variance := stat.MeanVariance(values, nil)
	if mean == 0 {
		return 0, variance
	}

	return 100 * math.Sqrt(variance) / mean, variance
}

func delta(old, now float64) float64 {
	if old == 0 {
		return math.NaN()
	}

	return 100 * (now/old - 1)
}

func number(format string, v float64) string {
	if math.IsNaN(v) {
		return missing
	}

	return fmt.Sprintf(format, v)
}

func duration(ns float64) string {
	switch {
	case ns >= 1e6:
		return fmt.Sprintf("%.3g ms", ns/1e6)
	case ns >= 1e3:
		return fmt.Sprintf("%.3g µs", ns/1e3)
	default:
		return number("%.3g ns", ns)
	}
}

func classify(change, noise float64, significant bool, n int) string {
	switch {
	case math.IsNaN(change):
		return "New"
	case n < 6:
		return "Low n"
	case noise > 10:
		return "Noisy"
	case !significant || math.Abs(change) < 5:
		return missing
	case change > 0:
		return "Slower"
	default:
		return "Faster"
	}
}

var (
	procs    = regexp.MustCompile(`-\d+$`)
	protocol = regexp.MustCompile(`^datad/(envd|execd|ssh)server/(Envd|Execd|SSH)/`)
)

func label(name string) string {
	short := strings.TrimPrefix(strings.TrimPrefix(procs.ReplaceAllString(name, ""), "internal/"), "pkg/k8s/")
	return "`" + strings.ReplaceAll(protocol.ReplaceAllString(short, "$1/"), "`", "") + "`"
}

type row struct {
	signal                        string
	change                        float64
	timing, detail, memory, trend table.Row
}

func summarize(name string, head, base *samples, test comparison, past history, standalone bool) row {
	if base == nil {
		base = &samples{}
	}

	prev, now := median(base.times), median(head.times)
	diff := delta(prev, now)
	before, _ := variability(base.times)
	after, variance := variability(head.times)
	signal := classify(diff, math.Max(before, after), test.significant, min(len(base.times), len(head.times)))
	if standalone {
		signal = "Baseline"
	}

	id := label(name)
	trend := table.Row{id}

	var recent []float64
	for _, day := range past.days {
		if v, ok := past.daily[day][name]; ok {
			recent = append(recent, v)
			trend = append(trend, duration(v))
		} else {
			trend = append(trend, missing)
		}
	}

	dailyCV, _ := variability(recent)
	historyCell := missing
	if ref := median(recent); ref > 0 {
		historyCell = fmt.Sprintf("%s (%+.1f%%, %dd)", duration(ref), delta(ref, now), len(recent))
	}

	if url := past.charts[name]; url != "" {
		historyCell += "\n[![Main timing trend](" + url + ".svg)](" + url + "-full.svg)"
	}

	pair := func(a, b []float64) string { return number("%.6g", median(a)) + " → " + number("%.6g", median(b)) }
	cv := number("%.1f%%", after)

	return row{
		signal: signal,
		change: math.Abs(diff),
		timing: table.Row{id, duration(prev), duration(now), number("%+.1f%%", diff), cv, historyCell, signal},
		detail: table.Row{id, fmt.Sprintf("%d/%d", len(base.times), len(head.times)), number("%.1f%%", before), cv, number("%.3g", variance), test.ci, test.p},
		memory: table.Row{id, pair(base.bytes, head.bytes), pair(base.allocs, head.allocs)},
		trend:  append(trend, number("%.1f%%", dailyCV)),
	}
}

func markdown(header table.Row, rows []table.Row) string {
	t := table.NewWriter()
	t.AppendHeader(header)
	t.AppendRows(rows)

	return t.RenderMarkdown()
}

func render(head, base map[string]*samples, tests map[string]comparison, past history, machine map[string]string) string {
	rows := make([]row, 0, len(head))

	var datad, other []table.Row

	details := make([]table.Row, 0, len(head))
	memory := make([]table.Row, 0, len(head))
	trend := make([]table.Row, 0, len(head))

	counts := make(map[string]int)
	for _, name := range slices.Sorted(maps.Keys(head)) {
		r := summarize(name, head[name], base[name], tests[name], past, base == nil)
		counts[r.signal]++
		rows = append(rows, r)
		if strings.HasPrefix(name, "internal/datad/") {
			datad = append(datad, r.timing)
		} else {
			other = append(other, r.timing)
		}

		details = append(details, r.detail)
		memory = append(memory, r.memory)
		trend = append(trend, r.trend)
	}

	var out strings.Builder
	fmt.Fprintln(&out, "## rc · Go benchmarks")
	if base != nil {
		fmt.Fprintf(&out, "`%.8s` → `%.8s` · %d cases · **%d slower** · %d faster · %d noisy · %d new · %d/7 main days\n\n",
			cmp.Or(os.Getenv("BASE_SHA"), "base"), cmp.Or(os.Getenv("HEAD_SHA"), "head"), len(rows), counts["Slower"], counts["Faster"], counts["Noisy"], counts["New"], len(past.daily))
	} else {
		fmt.Fprintf(&out, "`%.8s` · %d cases · main history %d/7 days · no PR comparison\n\n", cmp.Or(os.Getenv("HEAD_SHA"), "head"), len(rows), len(past.daily))
	}

	fmt.Fprintf(&out, "%s/%s · %s · %s · [Run & raw data](%s)\n\n", machine["goos"], machine["goarch"], cmp.Or(machine["cpu"], "unknown CPU"), machine["go"], cmp.Or(os.Getenv("RUN_URL"), "."))

	var removed []string
	for _, name := range slices.Sorted(maps.Keys(base)) {
		if head[name] == nil {
			removed = append(removed, "`"+name+"`")
		}
	}
	if len(removed) > 0 {
		fmt.Fprintf(&out, "Missing from head: %s\n\n", strings.Join(removed, ", "))
	}

	priority := []string{"Slower", "Noisy", "Faster", "Low n", "New", missing, "Baseline"}
	slices.SortStableFunc(rows, func(a, b row) int {
		return cmp.Or(cmp.Compare(slices.Index(priority, a.signal), slices.Index(priority, b.signal)), cmp.Compare(b.change, a.change))
	})

	top := make([]table.Row, 0, min(5, len(rows)))
	for _, r := range rows[:min(5, len(rows))] {
		top = append(top, r.timing)
	}

	header := table.Row{benchmarkColumn, "Base", "Head", "Δ", "Head CV", "Main 7d (Δ, days)", "Signal"}
	fmt.Fprintln(&out, markdown(header, top))
	if len(datad) > 0 {
		fmt.Fprintf(&out, "\n**Data plane** · %d loopback cases across envd, execd and SSH. Includes client and server work. See the first table below.\n", len(datad))
	}

	fmt.Fprintln(&out, "\nTime/op medians. Lower is better. Slower/faster requires ≥5% and a benchstat signal (α=0.05, ≥6 samples per side). CV >10% on either side takes priority. Advisory only.")
	fmt.Fprintln(&out, "\nMain uses the median of matching daily medians for the previous seven full UTC days. Missing days stay blank. No matching history means no trend estimate.")

	if len(past.charts) > 0 {
		fmt.Fprintln(&out, "\nClick a chart for daily values. Each chart shows seven UTC days from left to right. The dashed line marks the median. Lower is faster. Gaps indicate missing days. Each row uses its own scale.")
	}

	section := func(title string, columns table.Row, body []table.Row) {
		if len(body) > 0 {
			fmt.Fprintf(&out, "\n<details><summary>%s</summary>\n\n%s\n\n</details>\n", title, markdown(columns, body))
		}
	}
	title := "All timings"
	if len(datad) > 0 {
		section(fmt.Sprintf("Data plane · %d loopback benchmarks", len(datad)), header, datad)

		title = "Other timings"
	}

	section(title, header, other)
	section("Samples and noise · CV = sample SD / mean", table.Row{benchmarkColumn, "n base/head", "Base CV", "Head CV", "Head variance (ns²)", "Head CI (95%)", "p-value"}, details)
	section("Memory · base → head", table.Row{benchmarkColumn, "B/op", "allocs/op"}, memory)
	if len(past.daily) > 0 {
		columns := make(table.Row, 1, len(past.days)+2)

		columns[0] = benchmarkColumn
		for _, day := range past.days {
			columns = append(columns, day[5:])
		}

		section("Daily main · UTC", append(columns, "Daily CV"), trend)
	}

	return out.String()
}

func generate(dir string, today time.Time) error {
	head, machine, err := readSamples(filepath.Join(dir, "head.txt"))
	if err != nil {
		return err
	}

	base, other, err := readSamples(filepath.Join(dir, "base.txt"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if base != nil && !maps.Equal(machine, other) {
		return errors.New("base and head ran on different machines")
	}

	machine["go"] = os.Getenv("GO_VERSION")
	machine["profile"] = "go-200ms-v1"
	snapshots, err := readHistory(filepath.Join(dir, "history"), today)
	if err != nil {
		return err
	}

	past := window(today, machine, snapshots)
	err = past.linkCharts(dir, machine)
	if err != nil {
		return err
	}

	tests, err := comparisons(filepath.Join(dir, "benchstat.csv"))
	if err != nil {
		return err
	}

	medians := make(map[string]float64)
	for name, s := range head {
		if _, ok := tests[name]; !ok {
			return fmt.Errorf("missing benchstat timing for %s", name)
		}

		medians[name] = median(s.times)
	}

	current := snapshot{
		Date:    today.UTC().Format(time.DateOnly),
		Machine: machine,
		SHA:     os.Getenv("HEAD_SHA"),
		Medians: medians,
	}
	if os.Getenv("GITHUB_EVENT_NAME") == "schedule" {
		err = writeCharts(filepath.Join(dir, "charts"), today, append(snapshots, current))
		if err != nil {
			return err
		}
	}

	daily, err := json.MarshalIndent(current, "", "  ")
	if err != nil {
		return fmt.Errorf("generate report: %w", err)
	}

	err = os.WriteFile(filepath.Join(dir, "daily.json"), daily, 0o600)
	if err != nil {
		return fmt.Errorf("generate report: %w", err)
	}

	body := render(head, base, tests, past, machine)
	err = os.WriteFile(filepath.Join(dir, "report.md"), []byte(body), 0o600)
	if err != nil {
		return fmt.Errorf("generate report: %w", err)
	}
	if len(body) > 60000 {
		summary, _, _ := strings.Cut(body, "<details>")
		if len(summary) > 60000 {
			summary = "## rc · Go benchmarks\n"
		}

		body = summary + "\nSee the run artifact for full tables.\n"
	}

	err = os.WriteFile(filepath.Join(dir, "comment.md"), []byte(body), 0o600)
	if err != nil {
		return fmt.Errorf("write comment: %w", err)
	}

	return nil
}

func main() {
	if len(os.Args) != 2 {
		log.Fatal("usage: report RESULTS_DIR")
	}

	err := generate(os.Args[1], time.Now())
	if err != nil {
		log.Fatal(err)
	}
}
