#!/usr/bin/env bash
# Run from a directory containing head/ and optionally base/.
set -euo pipefail
tools=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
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
  (cd "$tree" && BENCH_COUNT=5 BENCH_TIME=200ms bash "$tools/hack/bench-go.sh") | tee -a "results/$tree.txt"
done

(cd "$tools" && go build -o ../benchstat golang.org/x/perf/cmd/benchstat)
./benchstat "${files[@]}" > results/benchstat.txt
./benchstat -format csv "${files[@]}" > results/benchstat.csv
(cd "$tools" && GO_VERSION=$(go env GOVERSION) go run ./test/bench/report ../results)
