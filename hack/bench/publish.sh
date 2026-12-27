#!/usr/bin/env bash
# Only trusted scheduled main runs receive upload credentials.
set -euo pipefail
shopt -s nullglob
files=(results/charts/*.svg)
(( ${#files[@]} )) || exit 0
: "${BENCH_CHART_BUCKET:?}" "${BENCH_CHART_URL:?}" "${AWS_ACCESS_KEY_ID:?}" "${AWS_SECRET_ACCESS_KEY:?}"
[[ $BENCH_CHART_URL == https://* ]] || exit 1
endpoint=()
if [[ -n ${BENCH_CHART_ENDPOINT:-} ]]; then
  endpoint=(--endpoint-url "$BENCH_CHART_ENDPOINT")
fi
dest="s3://$BENCH_CHART_BUCKET/benchmarks"
aws "${endpoint[@]}" s3 cp results/charts/ "$dest/" --recursive --no-follow-symlinks \
  --exclude '*' --include '*.svg' --content-type image/svg+xml \
  --cache-control 'public,max-age=31536000,immutable' --only-show-errors

# Check one public object before publishing the index last.
printf '%s\n' "${files[@]##*/}" > results/chart-index.txt
curl -fsS --max-time 15 "${BENCH_CHART_URL%/}/${files[0]##*/}" | cmp - "${files[0]}"
aws "${endpoint[@]}" s3 cp results/chart-index.txt "$dest/charts.txt" \
  --content-type text/plain --cache-control 'no-cache' --only-show-errors
