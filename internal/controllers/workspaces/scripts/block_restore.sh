# Runs inside a standalone native runc restore Job Pod to stream an ext4-block
# archive from S3 directly onto a freshly provisioned raw Block PVC:
#  1. Resolves the ext4-block snapshot ID from $ARCHIVE_SNAPSHOT_ID (supporting
#     "latest" by listing the newest .pcl.zst object under ext4-block/).
#  2. Streams s3://<bucket>/<prefix>/ext4-block/<id>.pcl.zst through multi-core
#     zstd decompression directly into partclone.ext4 -r on /dev/rc-block-home
#     without mounting the filesystem or requiring a mount-home sidecar.
set -eu
dev="${ARCHIVE_BLOCK_DEVICE:-/dev/rc-block-home}"
prefix="${ARCHIVE_PREFIX%/}"
s3_dir="s3://${ARCHIVE_BUCKET}/${prefix}/ext4-block"

set -- --region "$ARCHIVE_REGION"
if [ -n "${ARCHIVE_ENDPOINT_URL:-}" ]; then
  set -- "$@" --endpoint-url "$ARCHIVE_ENDPOINT_URL"
fi
if [ "${ARCHIVE_DISABLE_TLS:-}" = "true" ]; then
  set -- "$@" --no-verify-ssl
fi

snap_id="${ARCHIVE_SNAPSHOT_ID#ext4-block:}"
if [ -z "$snap_id" ] || [ "$snap_id" = "latest" ]; then
  latest_file="$(aws s3 ls "${s3_dir}/" "$@" 2>/dev/null | awk '{print $NF}' | grep '\.pcl\.zst$' | sort -r | head -n 1 || true)"
  snap_id="${latest_file%.pcl.zst}"
fi
if [ -z "$snap_id" ]; then
  echo "ARCHIVE_SNAPSHOT_ID is required for ext4-block restore" >&2
  exit 1
fi
s3_uri="${s3_dir}/${snap_id}.pcl.zst"

rc_dir="$(mktemp -d)"
trap 'rm -rf "$rc_dir"' EXIT
(
  if ! aws s3 cp "$s3_uri" - "$@"; then
    echo 1 > "$rc_dir/aws.fail"
    exit 1
  fi
) | (
  if ! zstd -d -T0 -c; then
    echo 1 > "$rc_dir/zstd.fail"
    exit 1
  fi
) | partclone.ext4 -r -q -s - -o "$dev"

if [ -f "$rc_dir/aws.fail" ] || [ -f "$rc_dir/zstd.fail" ]; then
  echo "ext4-block restore stream failed" >&2
  exit 1
fi
