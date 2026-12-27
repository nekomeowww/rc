#!/usr/bin/env bash
# Read only successful, scheduled main runs from this workflow.
set -euo pipefail
runs=$(gh api "repos/$GITHUB_REPOSITORY/actions/workflows/bench.yml/runs?branch=main&event=schedule&status=success&per_page=30" \
  --jq '.workflow_runs[] | [.created_at[0:10], .id] | @tsv')
start=$(date -u -d '7 days ago' +%F)
today=$(date -u +%F)
while read -r day run; do
  if [[ "$day" < "$start" || "$day" > "$today" || "$day" == "$today" || -e "results/history/$day/daily.json" ]]; then
    continue
  fi
  gh run download "$run" -R "$GITHUB_REPOSITORY" -n main-daily -D "results/history/$day" ||
    echo "::warning::No snapshot for $day (run $run)"
done <<< "$runs"

# Read only the public index. A failed fetch leaves the numeric report intact.
if [[ "$GITHUB_EVENT_NAME" == pull_request && ${BENCH_CHART_URL:-} == https://* && -d results/history ]]; then
  curl -fsS --max-time 10 --max-filesize 1048576 "${BENCH_CHART_URL%/}/charts.txt" -o results/charts.tmp &&
    mv results/charts.tmp results/charts.txt
fi
