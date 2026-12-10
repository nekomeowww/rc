# Runs inside the archive Job Pod to back up the suspended Workspace's /home PVC:
#  1. Connects to the per-Workspace kopia repo, initializing it on first run.
#  2. Applies global policy (zstd-fastest compression, keep latest 2 snapshots,
#     and exclude rebuildable package/download caches).
#  3. Creates an incremental snapshot and writes the resulting snapshot ID to
#     /dev/termination-log so the controller can store it for direct restore.
kopia repository connect s3 "$@" || kopia repository create s3 "$@"
kopia policy set --global \
  --compression=zstd-fastest \
  --keep-latest=2 \
  --keep-hourly=0 \
  --keep-daily=0 \
  --keep-weekly=0 \
  --keep-monthly=0 \
  --keep-annual=0 \
  --add-ignore=.cache \
  --add-ignore=.npm/_cacache \
  --add-ignore=.pnpm-store \
  --add-ignore=.cargo/registry/cache \
  --add-ignore=__pycache__ >/dev/null 2>&1 || true
out="$(kopia snapshot create "$ARCHIVE_HOME_DIR" --json)"
snap_id="$(printf '%s\n' "$out" | sed -n 's/.*"id"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' | tail -n 1)"
if [ -n "$snap_id" ]; then
  printf '%s' "$snap_id" > /dev/termination-log
fi
