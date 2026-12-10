# Shared POSIX /bin/sh preamble (dash in the kopia image, so pipefail is omitted).
# Builds "$@" with common kopia S3 repository flags from ARCHIVE_* env vars.
# --override-hostname/--override-username pin every Job and Workspace Pod to the
# same logical kopia source (rc@workspace) so incremental deduplication and
# snapshot lookup work across ephemeral Pod names.
set -- --override-hostname=workspace --override-username=rc --no-check-for-updates \
  --bucket="$ARCHIVE_BUCKET" --region="$ARCHIVE_REGION" --prefix="$ARCHIVE_PREFIX"
if [ -n "${ARCHIVE_ENDPOINT:-}" ]; then
  set -- "$@" --endpoint="$ARCHIVE_ENDPOINT"
fi
if [ "${ARCHIVE_DISABLE_TLS:-}" = "true" ]; then
  set -- "$@" --disable-tls
fi
