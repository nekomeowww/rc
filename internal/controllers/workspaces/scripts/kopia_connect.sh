# Shared POSIX /bin/sh preamble (dash in the kopia image, so pipefail is omitted).
# Builds "$@" with common kopia S3 repository flags from ARCHIVE_* env vars.
# --override-hostname/--override-username pin every Job and Workspace Pod to the
# same logical kopia source (rc@workspace) so incremental deduplication and
# snapshot lookup work across ephemeral Pod names.
# --disable-file-logging prevents Kopia's default debug CLI file logs from
# filling the bounded /tmp/kopia tmpfs on large-tree restores.
# Any extraArgs configured under storageArchive.kopia.extraArgs arrive in "$@"
# and are appended after the built-in flags so operators can override defaults.
set -- --disable-file-logging --override-hostname=workspace --override-username=rc --no-check-for-updates \
  --content-cache-size-mb="${ARCHIVE_KOPIA_CONTENT_CACHE_MB:-64}" \
  --content-cache-size-limit-mb="${ARCHIVE_KOPIA_CONTENT_CACHE_MB:-64}" \
  --metadata-cache-size-mb="${ARCHIVE_KOPIA_METADATA_CACHE_MB:-128}" \
  --metadata-cache-size-limit-mb="${ARCHIVE_KOPIA_METADATA_CACHE_MB:-128}" \
  --bucket="$ARCHIVE_BUCKET" --region="$ARCHIVE_REGION" --prefix="$ARCHIVE_PREFIX" \
  "$@"
if [ -n "${ARCHIVE_ENDPOINT:-}" ]; then
  set -- "$@" --endpoint="$ARCHIVE_ENDPOINT"
fi
if [ "${ARCHIVE_DISABLE_TLS:-}" = "true" ]; then
  set -- "$@" --disable-tls
fi
