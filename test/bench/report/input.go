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
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/perf/benchfmt"
)

const module = "github.com/nekomeowww/rc/"

type samples struct {
	times, bytes, allocs []float64
}

type snapshot struct {
	Date    string             `json:"date"`
	Machine map[string]string  `json:"machine"`
	SHA     string             `json:"sha"`
	Medians map[string]float64 `json:"medians"`
}

func readSamples(path string) (map[string]*samples, map[string]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, fmt.Errorf("read %s: %w", path, err)
	}
	defer func() { _ = f.Close() }()

	reader := benchfmt.NewReader(f, path)
	cases := make(map[string]*samples)

	machine := make(map[string]string)
	for reader.Scan() {
		switch result := reader.Result().(type) {
		case *benchfmt.SyntaxError:
			return nil, nil, result
		case *benchfmt.Result:
			for _, key := range []string{"goos", "goarch", "cpu"} {
				v := result.GetConfig(key)
				if old, ok := machine[key]; ok && old != v {
					return nil, nil, fmt.Errorf("mixed %s in %s", key, path)
				}
				if v != "" {
					machine[key] = v
				}
			}

			name := strings.TrimPrefix(result.GetConfig("pkg"), module) + "/" + string(result.Name)
			seconds, timed := result.Value("sec/op")
			bytes, sized := result.Value("B/op")
			allocs, counted := result.Value("allocs/op")
			if !timed || !sized || !counted {
				return nil, nil, fmt.Errorf("%s requires time and -benchmem metrics", name)
			}
			if cases[name] == nil {
				cases[name] = &samples{}
			}

			s := cases[name]
			// Preserve the original precision for daily medians and threshold comparisons.
			ns := seconds * 1e9
			for _, v := range result.Values {
				if v.OrigUnit == "ns/op" {
					ns = v.OrigValue
				}
			}

			s.times = append(s.times, ns)
			s.bytes = append(s.bytes, bytes)
			s.allocs = append(s.allocs, allocs)
		}
	}

	err = reader.Err()
	if err != nil {
		return nil, nil, fmt.Errorf("read %s: %w", path, err)
	}
	if len(cases) == 0 {
		return nil, nil, fmt.Errorf("no benchmarks in %s", path)
	}

	return cases, machine, nil
}

type comparison struct {
	ci, p       string
	significant bool
}

func comparisons(path string) (map[string]comparison, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	defer func() { _ = f.Close() }()

	reader := csv.NewReader(f)
	// Each package and unit has its own table. New packages have only a head column.
	reader.FieldsPerRecord = -1
	rows, err := reader.ReadAll()
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}

	out := make(map[string]comparison)

	var (
		pkg    string
		timing bool
	)
	for _, row := range rows {
		switch {
		case strings.HasPrefix(row[0], "pkg: "):
			pkg = strings.TrimPrefix(strings.TrimPrefix(row[0], "pkg: "), module)
			timing = false
		case row[0] == "":
			timing = len(row) > 1 && row[1] == "sec/op"
		case timing && row[0] != "geomean":
			c := comparison{p: missing, ci: missing}

			var ci string
			switch len(row) {
			case 3:
				ci = row[2]
			case 7:
				ci = row[4]
				if strings.HasPrefix(row[6], "p=") {
					c.p, _, _ = strings.Cut(row[6], " ")
					c.significant = row[5] != "" && row[5] != "~"
				}
			default:
				return nil, fmt.Errorf("unexpected benchstat column count for %s", row[0])
			}
			if strings.HasSuffix(ci, "%") {
				c.ci = "±" + ci
			}

			out[pkg+"/"+row[0]] = c
		}
	}

	return out, nil
}

type history struct {
	days  []string
	daily map[string]map[string]float64
}

func readHistory(dir string, today time.Time, machine map[string]string) (history, error) {
	past := history{daily: make(map[string]map[string]float64)}
	for i := 7; i > 0; i-- {
		day := today.UTC().AddDate(0, 0, -i).Format(time.DateOnly)
		past.days = append(past.days, day)
		raw, err := os.ReadFile(filepath.Join(dir, day, "daily.json"))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return past, fmt.Errorf("read history for %s: %w", day, err)
		}

		var s snapshot

		err = json.Unmarshal(raw, &s)
		if err != nil {
			return past, fmt.Errorf("read history for %s: %w", day, err)
		}
		if day == s.Date && maps.Equal(machine, s.Machine) {
			past.daily[day] = s.Medians
		}
	}

	return past, nil
}
