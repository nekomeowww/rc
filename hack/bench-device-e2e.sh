#!/usr/bin/env bash
# End-to-end latency benchmark for an rc-managed Device runtime and control/stream pipeline.
# Usage:
#   DEVICE_CONTROL_URL=http://127.0.0.1:44773 DEVICE_STREAM_URL=http://127.0.0.1:7380 \
#   DEVICE_TOKEN=<token> ./hack/bench-device-e2e.sh
#
# Optional Kubernetes Pod checks (measures in-Pod storage & native binary latency):
#   KUBE_NAMESPACE=default KUBE_POD=duo-1 KUBE_CONTAINER=device ./hack/bench-device-e2e.sh

set -euo pipefail

CONTROL_URL="${DEVICE_CONTROL_URL:-}"
STREAM_URL="${DEVICE_STREAM_URL:-}"
TOKEN="${DEVICE_TOKEN:-}"
KUBE_NS="${KUBE_NAMESPACE:-}"
KUBE_POD="${KUBE_POD:-}"
KUBE_CONTAINER="${KUBE_CONTAINER:-}"
ITERATIONS="${BENCH_ITERATIONS:-5}"

now_ms() {
  python3 -c 'import time; print(int(time.perf_counter() * 1000))'
}

measure_http() {
  local label="$1"
  local method="$2"
  local url="$3"
  local body="${4:-}"
  local total=0
  local min=999999
  local max=0

  for _ in $(seq 1 "$ITERATIONS"); do
    local t0 t1 dt
    t0=$(now_ms)
    if [[ -n "$body" ]]; then
      curl -fsS -o /dev/null -X "$method" \
        -H "Content-Type: application/json" \
        ${TOKEN:+-H "Authorization: Bearer $TOKEN"} \
        -d "$body" \
        "$url"
    else
      curl -fsS -o /dev/null -X "$method" \
        ${TOKEN:+-H "Authorization: Bearer $TOKEN"} \
        "$url"
    fi
    t1=$(now_ms)
    dt=$((t1 - t0))
    total=$((total + dt))
    ((dt < min)) && min=$dt
    ((dt > max)) && max=$dt
  done

  local avg=$((total / ITERATIONS))
  printf "| %-28s | %6d ms | %6d ms | %6d ms |\n" "$label" "$min" "$avg" "$max"
}

echo "## rc Device E2E Latency Benchmark (iterations=$ITERATIONS)"
echo ""
echo "| Probe                        |       Min |       Avg |       Max |"
echo "| ---------------------------- | --------: | --------: | --------: |"

if [[ -n "$CONTROL_URL" ]]; then
  measure_http "control GET /health" GET "${CONTROL_URL%/}/health"
  measure_http "control GET /info" GET "${CONTROL_URL%/}/info"
  measure_http "control GET /activity" GET "${CONTROL_URL%/}/activity"
  measure_http "control GET /stream/session" GET "${CONTROL_URL%/}/stream/session"
  measure_http "control GET /screenshot" GET "${CONTROL_URL%/}/screenshot"
  measure_http "control POST /input/button" POST "${CONTROL_URL%/}/input/button" '{"button":"volup"}'
fi

if [[ -n "$STREAM_URL" ]]; then
  measure_http "stream GET / (HTML/entry)" GET "${STREAM_URL%/}/"
fi

if [[ -n "$KUBE_NS" && -n "$KUBE_POD" ]]; then
  cflag=()
  [[ -n "$KUBE_CONTAINER" ]] && cflag=(-c "$KUBE_CONTAINER")

  t0=$(now_ms)
  kubectl -n "$KUBE_NS" exec "$KUBE_POD" "${cflag[@]}" -- sh -c '
    bin=$(ls /root/.local/share/x86sim/app/*/tools/launcher/target/release/x86sim 2>/dev/null | tail -n1)
    if [ -n "$bin" ]; then "$bin" device list >/dev/null; fi
  '
  t1=$(now_ms)
  printf "| %-28s | %6d ms | %6d ms | %6d ms |\n" "in-Pod native x86sim CLI" "$((t1 - t0))" "$((t1 - t0))" "$((t1 - t0))"

  t0=$(now_ms)
  kubectl -n "$KUBE_NS" exec "$KUBE_POD" "${cflag[@]}" -- sh -c '
    if command -v simbox >/dev/null 2>&1; then simbox native devices >/dev/null; fi
  '
  t1=$(now_ms)
  printf "| %-28s | %6d ms | %6d ms | %6d ms |\n" "in-Pod simbox Python CLI" "$((t1 - t0))" "$((t1 - t0))" "$((t1 - t0))"
fi
