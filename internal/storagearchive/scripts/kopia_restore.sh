# Runs as the first initContainer of a waking Workspace Pod (or inside a
# standalone native runc restore Job) to repopulate a freshly created /home PVC
# from S3:
#  1. Exits immediately if $ARCHIVE_RESTORE_MARKER exists so container restarts
#     never re-download or overwrite new user writes.
#  2. Connects to the kopia repo with bounded content and metadata caches
#     (backed by the tmpfs /tmp/kopia mount so restore avoids disk double-writes
#     while avoiding a kopia 0.22.3 nil-pointer panic in fetchBlobInternal when
#     content-cache-size-mb=0 and preventing the 5000MB default metadata cache
#     or debug CLI logs from exhausting /tmp/kopia) and restores
#     directly by $ARCHIVE_SNAPSHOT_ID (skipping an extra `kopia snapshot list`
#     round-trip when known).
#  3. Cleans any partial files left behind by an earlier interrupted restore
#     attempt (preserving ext4's root-owned lost+found and making read-only
#     directories writable before removal so retries never fail with EACCES on
#     0444 git packfiles or 0555 Go module cache trees).
#  4. Uses --skip-owners because the container runs as the non-root Workspace
#     UID and cannot chown restored files, then writes the marker.
kopia repository connect s3 "$@"
snap_id="${ARCHIVE_SNAPSHOT_ID:-}"
if [ -z "$snap_id" ] || [ "$snap_id" = "latest" ]; then
  snap_id="$(kopia snapshot list --all --json --disable-file-logging | sed -n 's/.*"id"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' | tail -n 1)"
fi
if [ -n "$snap_id" ]; then
  home_dir="${ARCHIVE_HOME_DIR%/}"
  if [ -n "$home_dir" ] && [ -d "$home_dir" ]; then
    find "$home_dir" -mindepth 1 -maxdepth 1 ! -name 'lost+found' -type d -exec chmod u+rwx {} +
    find "$home_dir" -mindepth 1 -path "$home_dir/lost+found" -prune -o -type d -exec chmod u+rwx {} +
    find "$home_dir" -mindepth 1 -maxdepth 1 ! -name 'lost+found' -exec rm -rf -- {} +
  fi
  kopia snapshot restore --disable-file-logging --skip-owners --parallel="${ARCHIVE_RESTORE_PARALLEL:-8}" "$snap_id" "$ARCHIVE_HOME_DIR"
fi
touch "$ARCHIVE_RESTORE_MARKER"
