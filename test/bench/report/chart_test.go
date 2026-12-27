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
package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestSparkline(t *testing.T) {
	t.Parallel()

	var series [7]*float64

	series[0] = new(100.0)
	require.Empty(t, sparkline(series))
	series[1] = new(100.0)
	series[3] = new(100.0)
	svg := sparkline(series)
	require.Equal(t, 3, strings.Count(svg, "<circle"))
	require.Equal(t, 1, strings.Count(svg, "stroke-width"))
	require.Contains(t, svg, `cx="63.00" cy="16.00"`)

	series[6] = new(120.0)
	require.Contains(t, sparkline(series), `cx="123.00" cy="4.00"`)
}

func TestWriteCharts(t *testing.T) {
	const name = "case"

	t.Setenv("CB_DATA_URL", "https://example.com/benchmarks/")
	dir := t.TempDir()
	today := time.Date(2026, 1, 8, 2, 0, 0, 0, time.UTC)
	machine := map[string]string{"cpu": "a"}
	records := []snapshot{
		{Date: "2026-01-01", Machine: machine, Medians: map[string]float64{name: 100}},
		{Date: "2026-01-04", Machine: machine, Medians: map[string]float64{name: 120}},
		{Date: "2026-01-06", Machine: map[string]string{"cpu": "b"}, Medians: map[string]float64{name: 300}},
		{Date: "2026-01-08", Machine: machine, Medians: map[string]float64{name: 95}},
	}
	require.NoError(t, writeCharts(dir, today, records))
	files, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Len(t, files, 4)

	past := window(today, machine, records)
	require.NoError(t, past.linkCharts(dir, machine))
	require.Empty(t, past.charts)

	var index strings.Builder
	for _, file := range files {
		index.WriteString(file.Name() + "\n")
	}

	require.NoError(t, os.WriteFile(filepath.Join(dir, "charts.txt"), []byte(index.String()), 0o600))
	require.NoError(t, past.linkCharts(dir, machine))
	require.Contains(t, past.charts[name], "https://example.com/benchmarks/")

	body := render(map[string]*samples{name: {times: []float64{100}}}, nil, nil, past, machine)
	require.Contains(t, body, "[![Main timing trend]("+past.charts[name]+".svg)]("+past.charts[name]+"-full.svg)")

	next := window(today.AddDate(0, 0, 1), machine, records)
	require.NoError(t, next.linkCharts(dir, machine))
	require.NotEmpty(t, next.charts[name])
	require.NotEqual(t, past.charts[name], next.charts[name])

	onlySmall := strings.TrimPrefix(past.charts[name], "https://example.com/benchmarks/") + ".svg"
	require.NoError(t, os.WriteFile(filepath.Join(dir, "charts.txt"), []byte(onlySmall), 0o600))
	require.NoError(t, past.linkCharts(dir, machine))
	require.Empty(t, past.charts)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "charts.txt"), []byte(index.String()), 0o600))

	records[1].Medians[name] = 121

	require.NoError(t, past.linkCharts(dir, machine))
	require.Empty(t, past.charts)
}
