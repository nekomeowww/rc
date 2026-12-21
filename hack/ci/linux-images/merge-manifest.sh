#!/usr/bin/env bash
set -euo pipefail

# Merge per-architecture image digests into a multi-arch manifest list via
# `docker buildx imagetools create`, tag all release tags, and emit `image`
# and `digest` to GITHUB_OUTPUT for attestation.

IMAGE="${IMAGE:?IMAGE is required}"
TAGS="${TAGS:?TAGS is required}"
DIGEST_DIR="${DIGEST_DIR:?DIGEST_DIR is required}"
GITHUB_OUTPUT="${GITHUB_OUTPUT:?GITHUB_OUTPUT is required}"

main() {
  local image_lower="${IMAGE,,}"
  local tag_args=()
  local first_tag=""
  local line

  while IFS= read -r line; do
    [[ -z "${line}" ]] && continue
    tag_args+=(-t "${line}")
    if [[ -z "${first_tag}" ]]; then
      first_tag="${line}"
    fi
  done <<< "${TAGS}"

  if (( ${#tag_args[@]} == 0 )); then
    echo "No tags provided in TAGS." >&2
    exit 1
  fi

  local source_refs=()
  local file digest
  while IFS= read -r file; do
    digest="$(tr -d '[:space:]' < "${file}")"
    if [[ ! "${digest}" =~ ^sha256:[0-9a-f]{64}$ ]]; then
      echo "Invalid digest in ${file}: ${digest}" >&2
      exit 1
    fi
    source_refs+=("${image_lower}@${digest}")
  done < <(find "${DIGEST_DIR}" -type f | LC_ALL=C sort)

  if (( ${#source_refs[@]} == 0 )); then
    echo "No digest files found in ${DIGEST_DIR}." >&2
    exit 1
  fi

  local metadata_file
  metadata_file="$(mktemp)"
  trap 'rm -f "${metadata_file}"' EXIT

  docker buildx imagetools create \
    --metadata-file "${metadata_file}" \
    "${tag_args[@]}" \
    "${source_refs[@]}"

  local index_digest
  index_digest="$(jq -r '.["containerimage.digest"] // empty' "${metadata_file}")"
  if [[ -z "${index_digest}" ]]; then
    index_digest="$(docker buildx imagetools inspect --format '{{.Manifest.Digest}}' "${first_tag}")"
  fi
  if [[ ! "${index_digest}" =~ ^sha256:[0-9a-f]{64}$ ]]; then
    echo "Failed to resolve merged manifest digest: ${index_digest}" >&2
    exit 1
  fi

  echo "Published ${image_lower}@${index_digest}"
  {
    echo "image=${image_lower}"
    echo "digest=${index_digest}"
  } >> "${GITHUB_OUTPUT}"
}

main "$@"
