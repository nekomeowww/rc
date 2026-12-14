# Runs as the first initContainer of a waking Workspace Pod (or inside a
# standalone native runc restore Job) to repopulate a freshly created /home PVC
# from S3:
#  1. Exits immediately if $ARCHIVE_RESTORE_MARKER exists so container restarts
#     never re-download or overwrite new user writes.
#  2. Connects to the kopia repo with --content-cache-size-mb=64 (backed by
#     the tmpfs /tmp/kopia mount so restore avoids disk double-writes while
#     avoiding a kopia 0.22.3 nil-pointer panic in fetchBlobInternal when
#     content-cache-size-mb=0) and restores
#     directly by $ARCHIVE_SNAPSHOT_ID (skipping an extra `kopia snapshot list`
#     round-trip when known).
#  3. Uses --skip-owners because the container runs as the non-root Workspace
#     UID and cannot chown restored files, then writes the marker.
kopia repository connect s3 --content-cache-size-mb=64 "$@"
snap_id="${ARCHIVE_SNAPSHOT_ID:-}"
if [ -z "$snap_id" ] || [ "$snap_id" = "latest" ]; then
  snap_id="$(kopia snapshot list --all --json | sed -n 's/.*"id"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' | tail -n 1)"
fi
if [ -n "$snap_id" ]; then
  kopia snapshot restore --skip-owners --parallel="${ARCHIVE_RESTORE_PARALLEL:-8}" "$snap_id" "$ARCHIVE_HOME_DIR"
fi
touch "$ARCHIVE_RESTORE_MARKER"
