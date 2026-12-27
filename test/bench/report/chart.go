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
	"image/color"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	svg "github.com/ajstarks/svgo/float"
	"gonum.org/v1/plot"
	"gonum.org/v1/plot/plotter"
	"gonum.org/v1/plot/vg"
	"gonum.org/v1/plot/vg/draw"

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

	var out strings.Builder

	canvas := svg.New(&out)
	canvas.Startview(126, 32, 0, 0, 126, 32)
	canvas.Title("Main daily time per operation, oldest to newest")
	canvas.Line(3, 16, 123, 16, "stroke:#89929b;stroke-dasharray:3 3")

	var lastY float64
	for i, v := range values {
		if v == nil {
			continue
		}

		x := float64(3 + i*20)
		y := 16 - 12*(*v-center)/span
		if i > 0 && values[i-1] != nil {
			canvas.Line(x-20, lastY, x, y, "stroke:#388bfd;stroke-width:2")
		}

		canvas.Circle(x, y, 2.6, "fill:#388bfd")
		lastY = y
	}

	canvas.End()

	return out.String()
}

func fullChart(name string, days []string, values [7]*float64) (string, error) {
	var observed []float64
	for _, v := range values {
		if v != nil {
			observed = append(observed, *v)
		}
	}

	center := median(observed)

	unit, scale := "ns", 1.0
	switch {
	case center >= 1e6:
		unit, scale = "ms", 1e6
	case center >= 1e3:
		unit, scale = "µs", 1e3
	}

	graph := plot.New()
	graph.Title.Text = strings.Trim(label(name), "`") + "  ·  main"
	graph.Y.Label.Text = "Time per operation (" + unit + ")"
	graph.X.Label.Text = "UTC day   ·   dashed median " + duration(center) + "   ·   lower is faster"
	graph.Title.Padding = 8
	graph.Title.TextStyle.Font.Size = 14
	graph.X.Label.Padding = 8
	graph.Y.Label.Padding = 6

	ticks := slices.Clone(days)
	for i, v := range values {
		value := missing
		if v != nil {
			value = duration(*v)
		}

		ticks[i] += "\n" + value
	}

	graph.NominalX(ticks...)

	grid := plotter.NewGrid()
	grid.Vertical.Color = nil
	grid.Horizontal.Color = color.Gray{Y: 230}
	reference := plotter.NewFunction(func(float64) float64 { return center / scale })
	reference.Samples = 2
	reference.Color = color.Gray{Y: 120}
	reference.Dashes = []vg.Length{4, 4}
	graph.Add(grid, reference)
	// Draw each consecutive run separately so missing days stay blank.
	for i := 0; i < len(values); {
		if values[i] == nil {
			i++
			continue
		}

		var points plotter.XYs
		for i < len(values) && values[i] != nil {
			points = append(points, plotter.XY{X: float64(i), Y: *values[i] / scale})
			i++
		}

		line, dots, err := plotter.NewLinePoints(points)
		if err != nil {
			return "", fmt.Errorf("plot daily measurements: %w", err)
		}

		line.Color = color.RGBA{R: 30, G: 100, B: 210, A: 255}
		line.Width = 2
		dots.Color = line.Color
		dots.Shape = draw.CircleGlyph{}
		dots.Radius = 4
		graph.Add(line, dots)
	}

	graph.X.Min, graph.X.Max = -.2, 6.2
	padding := max((graph.Y.Max-graph.Y.Min)*.15, center/scale*.05, 0.001)
	graph.Y.Min = max(0, graph.Y.Min-padding)
	graph.Y.Max += padding
	writer, err := graph.WriterTo(8*vg.Inch, 3.5*vg.Inch, "svg")
	if err != nil {
		return "", fmt.Errorf("create SVG plot: %w", err)
	}

	var out strings.Builder

	_, err = writer.WriteTo(&out)
	if err != nil {
		return "", fmt.Errorf("write SVG plot: %w", err)
	}

	return out.String(), nil
}

type chart struct{ key, small, full string }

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
		small := sparkline(values)
		if small == "" {
			continue
		}

		full, err := fullChart(name, past.days, values)
		if err != nil {
			return nil, err
		}

		key, err := digest.SHA256JSONHex([]any{machine, name, past.days, values, small, full})
		if err != nil {
			return nil, fmt.Errorf("identify chart: %w", err)
		}

		files[name] = chart{key: key, small: small, full: full}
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

				for suffix, body := range map[string]string{".svg": image.small, "-full.svg": image.full} {
					err = os.WriteFile(filepath.Join(dir, image.key+suffix), []byte(body), 0o600)
					if err != nil {
						return fmt.Errorf("write chart: %w", err)
					}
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
	base := strings.TrimSuffix(os.Getenv("CB_DATA_URL"), "/")
	if !strings.HasPrefix(base, "https://") || len(entries) == 0 {
		return nil
	}

	files, err := chartFiles(*past, machine)
	if err != nil {
		return err
	}

	past.charts = make(map[string]string)
	for name, image := range files {
		if slices.Contains(entries, image.key+".svg") && slices.Contains(entries, image.key+"-full.svg") {
			past.charts[name] = base + "/" + image.key
		}
	}

	return nil
}
