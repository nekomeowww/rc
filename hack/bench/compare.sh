#!/usr/bin/env bash
# Run from a directory containing head/ and optionally base/.
set -euo pipefail
mkdir -p results
files=(results/head.txt)
trees=(head head)
if [[ -d base ]]; then
  files=(results/base.txt results/head.txt)
  # Reverse the order for the second half to reduce bias from runner drift.
  trees=(base head head base)
fi
for file in "${files[@]}"; do : > "$file"; done
for tree in "${trees[@]}"; do
  (cd "$tree" && BENCH_COUNT=5 BENCH_TIME=200ms bash ../head/hack/bench-go.sh) | tee -a "results/$tree.txt"
done

go install golang.org/x/perf/cmd/benchstat@v0.0.0-20261209194708-331cfee220ce
benchstat "${files[@]}" > results/benchstat.txt
benchstat -format csv "${files[@]}" > results/benchstat.csv
GO_VERSION=$(go env GOVERSION) python3 head/hack/bench/report.py results
