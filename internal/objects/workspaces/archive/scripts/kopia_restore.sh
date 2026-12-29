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
#  3. Makes existing non-lost+found directories writable (u+rwx) before resuming
#     so retries can create missing entries inside previously restored read-only
#     trees (such as 0555 Go module caches). Unlike Velero/VolSync root restore
#     movers (which rely on uid=0 / CAP_DAC_OVERRIDE), rc runs restore-home as
#     the non-root Workspace UID. Using `find ... -type d` avoids following
#     symlinks and preserves file modes; Kopia re-applies directory modes (such
#     as 0555) when finalizing each directory.
#  4. Restores with Kopia's built-in resumable atomic flags (kopia 0.22.3
#     `kopia snapshot restore --help`):
#     - --write-files-atomically: writes each file via a temp file + atomic
#       rename (same crash-safe model as rsync's default temp-file swap) so an
#       OOMKill or Spot preemption never leaves a truncated file at the final
#       path.
#     - --skip-existing: skips files and symlinks already present on disk,
#       enabling resumable retries without re-downloading completed objects or
#       failing with EACCES on 0444 files (such as .git/objects/pack/*.pack)
#       that Kopia's default in-place O_WRONLY|O_TRUNC open cannot overwrite as
#       non-root. Safe because --write-files-atomically ensures any committed
#       file at the target path is complete.
#     - --skip-owners: required because the container runs as non-root and
#       cannot chown restored files.
#     - NOTICE: --delete-extra is intentionally omitted; on ext4 PVCs it tries
#       to remove root-owned 0700 lost+found (absent from the snapshot) and
#       fails with `openfdat .../lost+found: permission denied`.
if [ -f "$ARCHIVE_RESTORE_MARKER" ]; then
  exit 0
fi
kopia repository connect s3 "$@"
snap_id="${ARCHIVE_SNAPSHOT_ID:-}"
if [ -z "$snap_id" ] || [ "$snap_id" = "latest" ]; then
  snap_id="$(kopia snapshot list --all --json --disable-file-logging | sed -n 's/.*"id"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' | tail -n 1)"
fi
if [ -n "$snap_id" ]; then
  home_dir="${ARCHIVE_HOME_DIR%/}"
  if [ -n "$home_dir" ] && [ -d "$home_dir" ]; then
    # Unlock any top-level read-only directories first so the recursive pass can
    # descend, while pruning ext4's root-owned lost+found without entering it.
    find "$home_dir" -mindepth 1 -maxdepth 1 ! -name 'lost+found' -type d -exec chmod u+rwx {} +
    find "$home_dir" -mindepth 1 -path "$home_dir/lost+found" -prune -o -type d -exec chmod u+rwx {} +
  fi
  kopia snapshot restore --disable-file-logging --skip-owners --write-files-atomically --skip-existing --parallel="${ARCHIVE_RESTORE_PARALLEL:-8}" "$snap_id" "$ARCHIVE_HOME_DIR"
fi
touch "$ARCHIVE_RESTORE_MARKER"
