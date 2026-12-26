#!/usr/bin/env bash
# Run from the checkout being measured, including a base without this script.
set -euo pipefail

go test -run '^$' -bench . -benchmem -count="${BENCH_COUNT:-10}" \
  -benchtime="${BENCH_TIME:-200ms}" -p 1 \
  ./internal/datad/{envdserver,execdserver,sshserver} \
  ./internal/objects/workspaces ./internal/objects/workspaces/archive \
  ./pkg/k8s/{podresize,reconcilex,resourceclaim,runtimedef} ./pkg/needy
