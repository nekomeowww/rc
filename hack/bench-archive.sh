#!/usr/bin/env bash
# Exercise the Job scripts against a disposable S3 endpoint with no host ports.
set -euo pipefail

client=
store=
network="rc-archive-$$-$RANDOM"
scripts=internal/objects/workspaces/archive/scripts
docker network create --internal "$network" >/dev/null
cleanup() {
  if [[ -n ${client:-} ]]; then docker rm -fv "$client" >/dev/null || true; fi
  if [[ -n ${store:-} ]]; then docker rm -fv "$store" >/dev/null || true; fi
  docker network rm "$network" >/dev/null
}
trap cleanup EXIT

store=$(docker run -d --network "$network" --network-alias storage \
  chrislusf/seaweedfs:3.97 server -dir=/data -s3 -volume.max=4)
for attempt in {1..60}; do
  if docker exec "$store" wget -qO- http://127.0.0.1:8333/ >/dev/null 2>&1; then break; fi
  if (( attempt == 60 )); then docker logs "$store" >&2; exit 1; fi
  sleep 1
done
docker exec -i "$store" weed shell -master=127.0.0.1:9333 >&2 <<'WEED'
s3.bucket.create -name bench
s3.configure -user bench -access_key bench -secret_key bench -actions Read,Write,List,Tagging -apply
WEED

client=$(docker run -d --network "$network" --entrypoint sh \
  -e AWS_ACCESS_KEY_ID=bench -e AWS_SECRET_ACCESS_KEY=bench -e KOPIA_PASSWORD=bench \
  -e ARCHIVE_ENDPOINT=storage:8333 -e ARCHIVE_DISABLE_TLS=true \
  -e ARCHIVE_BUCKET=bench -e ARCHIVE_REGION=us-east-1 \
  -e KOPIA_CONFIG_PATH=/tmp/kopia/repository.config -e KOPIA_CACHE_DIRECTORY=/tmp/kopia/cache \
  -e KOPIA_LOG_DIR=/tmp/kopia/logs -e HOME=/tmp \
  kopia/kopia:0.22.3 -c 'touch /dev/termination-log && chown 1000 /dev/termination-log && exec sleep 1800')
docker cp "$scripts" "$client:/scripts"

docker exec -i --user 1000:1000 "$client" sh -eu <<'SH'
mkdir /tmp/src
dd if=/dev/urandom of=/tmp/src/data bs=1M count=64 status=none
printf '| cycle | push ms | restore ms |\n|---|---|---|\n'
for cycle in 1 2 3 4 5; do
  export ARCHIVE_PREFIX="run-$cycle/" ARCHIVE_HOME_DIR=/tmp/src
  unset ARCHIVE_SNAPSHOT_ID
  : > /dev/termination-log
  mkdir /tmp/kopia
  start=$(date +%s%N)
  ( . /scripts/kopia_connect.sh; . /scripts/kopia_push.sh ) >&2
  push=$(( ($(date +%s%N) - start) / 1000000 ))
  ARCHIVE_SNAPSHOT_ID=$(cat /dev/termination-log)
  test -n "$ARCHIVE_SNAPSHOT_ID"
  export ARCHIVE_SNAPSHOT_ID
  export ARCHIVE_HOME_DIR=/tmp/dst ARCHIVE_RESTORE_MARKER=/tmp/dst/.restored
  rm -rf /tmp/kopia
  mkdir /tmp/kopia /tmp/dst
  start=$(date +%s%N)
  ( . /scripts/kopia_connect.sh; . /scripts/kopia_restore.sh ) >&2
  restore=$(( ($(date +%s%N) - start) / 1000000 ))
  test -f "$ARCHIVE_RESTORE_MARKER"
  cmp /tmp/src/data /tmp/dst/data
  printf '| %s | %s | %s |\n' "$cycle" "$push" "$restore"
  rm -rf /tmp/kopia /tmp/dst
done
SH
