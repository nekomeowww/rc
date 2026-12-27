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
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestClassify(t *testing.T) {
	t.Parallel()
	require.Equal(t, "Slower", classify(8, 2, true, 10))
	require.Equal(t, "Faster", classify(-8, 2, true, 10))
	require.Equal(t, "Noisy", classify(8, 11, true, 10))
	require.Equal(t, "Low n", classify(8, 2, true, 4))
	require.Equal(t, missing, classify(8, 2, false, 10))
	require.Equal(t, missing, classify(2, 2, true, 10))
	require.Equal(t, "New", classify(math.NaN(), 0, false, 0))

	cv, variance := variability([]float64{90, 100, 110})
	require.InDelta(t, 10, cv, 1e-9)
	require.InDelta(t, 100, variance, 1e-9)
}

func TestGenerate(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	write := func(name, body string) {
		t.Helper()
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600))
	}
	today := time.Date(2026, 1, 9, 1, 0, 0, 0, time.UTC)
	read := func() string {
		t.Helper()
		require.NoError(t, generate(dir, today))
		body, err := os.ReadFile(filepath.Join(dir, "comment.md"))
		require.NoError(t, err)

		return string(body)
	}

	const header = "goos: linux\ngoarch: amd64\npkg: example\n"
	write("head.txt", header+strings.Repeat("BenchmarkCall-2 12 80 ns/op 32 B/op 1 allocs/op\n", 10))
	write("benchstat.csv", "pkg: example\n,sec/op,CI\nCall-2,8e-8,2%\n")
	require.Contains(t, read(), "no PR comparison")

	for _, day := range []string{"2026-01-01", "2026-01-02", "2026-01-05", "2026-01-08", "2026-01-09"} {
		path := filepath.Join(dir, "history", day)
		require.NoError(t, os.MkdirAll(path, 0o700))

		raw, err := os.ReadFile(filepath.Join(dir, "daily.json"))
		require.NoError(t, err)

		data := strings.ReplaceAll(string(raw), "2026-01-09", day)
		if day == "2026-01-05" {
			data = strings.ReplaceAll(data, "amd64", "arm64")
		}

		require.NoError(t, os.WriteFile(filepath.Join(path, "daily.json"), []byte(data), 0o600))
	}

	write("base.txt", header+strings.Repeat("BenchmarkCall-2 12 100 ns/op 16 B/op 1 allocs/op\n", 10)+"BenchmarkOld-2 1 1 ns/op 0 B/op 0 allocs/op\n")
	write("head.txt", header+strings.Repeat("BenchmarkCall-2 12 120 ns/op 32 B/op 1 allocs/op\n", 10)+
		"pkg: github.com/nekomeowww/rc/internal/datad/sshserver\nBenchmarkSSH/Exec-2 1 2000000 ns/op 0 B/op 0 allocs/op\n")
	write("benchstat.csv", "pkg: example\n,sec/op,CI,sec/op,CI,vs base,P\nCall-2,1e-7,1%,1.2e-7,2%,+20%,p=0.001 n=10\n"+
		"pkg: github.com/nekomeowww/rc/internal/datad/sshserver\n,sec/op,CI\nSSH/Exec-2,0.002,3%\n")

	body := read()
	for _, part := range []string{"+20.0%", "Slower", "p=0.001", "+50.0%", "16 → 32", "±2%", "ssh/Exec", "±3%", "New", "2/7 main days", "Missing from head"} {
		require.Contains(t, body, part)
	}

	write("benchstat.csv", "")
	require.ErrorContains(t, generate(dir, today), "missing benchstat")
	write("base.txt", "")
	require.ErrorContains(t, generate(dir, today), "no benchmarks")
}
