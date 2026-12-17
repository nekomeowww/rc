# Runs inside the archive Job Pod to back up the suspended Workspace's /home PVC:
#  1. Connects to the per-Workspace kopia repo; on first run initializes it and
#     applies the global policy (zstd-fastest compression, keep latest 5
#     snapshots, honor CACHEDIR.TAG, and exclude rebuildable package/download
#     caches) without rewriting S3 policy manifests on every subsequent push.
#  2. Refuses to overwrite an existing archive with an empty /home directory.
#  3. Creates an incremental snapshot and writes the resulting snapshot ID to
#     /dev/termination-log so the controller can store it for direct restore.
if ! kopia repository connect s3 "$@"; then
  kopia repository create s3 "$@"
  kopia policy set --global --disable-file-logging \
    --compression=zstd-fastest \
    --keep-latest=5 \
    --keep-hourly=0 \
    --keep-daily=0 \
    --keep-weekly=0 \
    --keep-monthly=0 \
    --keep-annual=0 \
    --ignore-cache-dirs=true \
    --add-ignore=.cache \
    --add-ignore=.npm/_cacache \
    --add-ignore=.pnpm-store \
    --add-ignore=.cargo/registry/cache \
    --add-ignore=__pycache__ >/dev/null 2>&1 || true
fi
has_entries="$(ls -A "$ARCHIVE_HOME_DIR" | grep -vx 'lost+found' | head -n 1 || true)"
if [ -z "$has_entries" ]; then
  existing_snap="$(kopia snapshot list --all --json --disable-file-logging | sed -n 's/.*"id"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' | head -n 1)"
  if [ -n "$existing_snap" ]; then
    echo "refusing to archive empty $ARCHIVE_HOME_DIR over existing snapshot $existing_snap" >&2
    exit 1
  fi
fi
out="$(kopia snapshot create "$ARCHIVE_HOME_DIR" --json --disable-file-logging)"
snap_id="$(printf '%s\n' "$out" | sed -n 's/.*"id"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' | tail -n 1)"
if [ -n "$snap_id" ]; then
  printf '%s' "$snap_id" > /dev/termination-log
fi
