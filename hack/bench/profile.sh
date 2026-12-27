#!/usr/bin/env bash
set -euo pipefail
for pkg in internal/datad/{envdserver,execdserver,sshserver} pkg/k8s/reconcilex; do
  dir="$PWD/bin/profiles/${pkg##*/}"
  mkdir -p "$dir"
  go test "./$pkg" -run '^$' -bench . -benchtime=500ms -count=1 \
    -o "$dir/bench.test" -outputdir "$dir" -trace trace.out \
    -cpuprofile cpu.pprof -memprofile heap.pprof \
    -blockprofile block.pprof -mutexprofile mutex.pprof
done
