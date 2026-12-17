# Runs inside a standalone native runc archive Job Pod to stream allocated ext4
# blocks from a raw Block PVC directly to S3 via partclone.ext4 + zstd -T0 -3:
#  1. Runs e2fsck -p -f on the unmounted raw block device (exit 0..3 = clean or
#     repaired; >=4 fails) so ext4 superblock/bitmap metadata is consistent.
#  2. Streams only allocated ext4 blocks (partclone.ext4 -c) through multi-core
#     zstd (-T0 -3) directly to S3 without mounting the filesystem or requiring
#     a mount-home sidecar.
#  3. Prunes older ext4-block objects beyond the latest 5 (matching Kopia's
#     --keep-latest=5 retention) and writes ext4-block:<snap_id> to
#     /dev/termination-log so the controller records the snapshot format
#     without CRD schema changes.
set -eu
dev="${ARCHIVE_BLOCK_DEVICE:-/dev/rc-block-home}"
term_log="${ARCHIVE_TERMINATION_LOG:-/dev/termination-log}"
prefix="${ARCHIVE_PREFIX%/}"
snap_id="${ARCHIVE_SNAPSHOT_ID:-$(date -u +%Y%m%dT%H%M%SZ)}"
s3_dir="s3://${ARCHIVE_BUCKET}/${prefix}/ext4-block"
s3_uri="${s3_dir}/${snap_id}.pcl.zst"

set -- --region "$ARCHIVE_REGION"
if [ -n "${ARCHIVE_ENDPOINT_URL:-}" ]; then
  set -- "$@" --endpoint-url "$ARCHIVE_ENDPOINT_URL"
fi
if [ "${ARCHIVE_DISABLE_TLS:-}" = "true" ]; then
  set -- "$@" --no-verify-ssl
fi

fsck_rc=0
e2fsck -p -f "$dev" || fsck_rc=$?
if [ "$fsck_rc" -ge 4 ]; then
  echo "e2fsck failed on $dev with exit code $fsck_rc" >&2
  exit "$fsck_rc"
fi

rc_dir="$(mktemp -d)"
trap 'rm -rf "$rc_dir"' EXIT
(
  if ! partclone.ext4 -c -q -s "$dev" -o -; then
    echo 1 > "$rc_dir/partclone.fail"
    exit 1
  fi
) | (
  if ! zstd -T0 -3 -c; then
    echo 1 > "$rc_dir/zstd.fail"
    exit 1
  fi
) | aws s3 cp - "$s3_uri" "$@"

if [ -f "$rc_dir/partclone.fail" ] || [ -f "$rc_dir/zstd.fail" ]; then
  echo "ext4-block archive stream failed" >&2
  exit 1
fi

# Best-effort retention: keep only the latest 5 ext4-block archives under s3_dir.
old_keys="$(aws s3 ls "${s3_dir}/" "$@" 2>/dev/null | awk '{print $NF}' | grep '\.pcl\.zst$' | sort -r | tail -n +6 || true)"
for key in $old_keys; do
  aws s3 rm "${s3_dir}/${key}" "$@" >/dev/null 2>&1 || true
done

printf 'ext4-block:%s' "$snap_id" > "$term_log"
