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
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/nekomeowww/rc/pkg/utils/digest"
)

func window(today time.Time, machine map[string]string, snapshots []snapshot) history {
	past := history{daily: make(map[string]map[string]float64)}
	for i := 7; i > 0; i-- {
		past.days = append(past.days, today.UTC().AddDate(0, 0, -i).Format(time.DateOnly))
	}

	for _, s := range snapshots {
		if slices.Contains(past.days, s.Date) && maps.Equal(s.Machine, machine) {
			past.daily[s.Date] = s.Medians
		}
	}

	return past
}

// A missing date breaks the line. Scale around the weekly median with at
// least 10% headroom so small fluctuations do not fill the entire plot.
func sparkline(values [7]*float64) string {
	var observed []float64
	for _, v := range values {
		if v != nil {
			observed = append(observed, *v)
		}
	}
	if len(observed) < 2 {
		return ""
	}

	center := median(observed)
	span := max(center*.1, center-observed[0], observed[len(observed)-1]-center)
	if span == 0 {
		span = 1
	}

	var svg strings.Builder
	svg.WriteString(`<svg xmlns="http://www.w3.org/2000/svg" width="126" height="32" viewBox="0 0 126 32"><title>Main daily time per operation, oldest to newest</title><path d="M3 16H123" stroke="#89929b" stroke-dasharray="3 3"/>`)

	var lastY float64
	for i, v := range values {
		if v == nil {
			continue
		}

		x := 3 + i*20
		y := 16 - 12*(*v-center)/span
		if i > 0 && values[i-1] != nil {
			fmt.Fprintf(&svg, `<path d="M%d %.2fL%d %.2f" fill="none" stroke="#388bfd" stroke-width="2"/>`, x-20, lastY, x, y)
		}

		fmt.Fprintf(&svg, `<circle cx="%d" cy="%.2f" r="2.6" fill="#388bfd"/>`, x, y)
		lastY = y
	}

	svg.WriteString("</svg>")

	return svg.String()
}

type chart struct{ file, svg string }

func chartFiles(past history, machine map[string]string) (map[string]chart, error) {
	series := make(map[string][7]*float64)
	for i, day := range past.days {
		for name, value := range past.daily[day] {
			values := series[name]
			values[i] = &value
			series[name] = values
		}
	}

	files := make(map[string]chart)
	for name, values := range series {
		svg := sparkline(values)
		if svg == "" {
			continue
		}

		key, err := digest.SHA256JSONHex([]any{machine, name, past.days, values, svg})
		if err != nil {
			return nil, fmt.Errorf("identify chart: %w", err)
		}

		files[name] = chart{file: key + ".svg", svg: svg}
	}

	return files, nil
}

// Publish both windows so PRs on either side of UTC midnight can use the
// same public index. Group runners separately even when main changes CPU midweek.
func writeCharts(dir string, today time.Time, snapshots []snapshot) error {
	var machines []map[string]string
	for _, s := range snapshots {
		if !slices.ContainsFunc(machines, func(m map[string]string) bool { return maps.Equal(m, s.Machine) }) {
			machines = append(machines, s.Machine)
		}
	}

	for _, machine := range machines {
		for offset := range 2 {
			past := window(today.AddDate(0, 0, offset), machine, snapshots)
			files, err := chartFiles(past, machine)
			if err != nil {
				return err
			}

			for _, image := range files {
				err = os.MkdirAll(dir, 0o755)
				if err != nil {
					return fmt.Errorf("create charts: %w", err)
				}

				err = os.WriteFile(filepath.Join(dir, image.file), []byte(image.svg), 0o600)
				if err != nil {
					return fmt.Errorf("write chart: %w", err)
				}
			}
		}
	}

	return nil
}

func (past *history) linkCharts(dir string, machine map[string]string) error {
	raw, err := os.ReadFile(filepath.Join(dir, "charts.txt"))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read chart index: %w", err)
	}

	entries := strings.Fields(string(raw))
	base := strings.TrimSuffix(os.Getenv("BENCH_CHART_URL"), "/")
	if !strings.HasPrefix(base, "https://") || len(entries) == 0 {
		return nil
	}

	files, err := chartFiles(*past, machine)
	if err != nil {
		return err
	}

	past.charts = make(map[string]string)
	for name, image := range files {
		if slices.Contains(entries, image.file) {
			past.charts[name] = base + "/" + image.file
		}
	}

	return nil
}
