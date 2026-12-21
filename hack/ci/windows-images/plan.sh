#!/usr/bin/env bash
set -euo pipefail

# Resolve release metadata, compute content hashes for Windows base images,
# and check whether those base tags already exist in GHCR.

TAG="${TAG:?TAG is required}"
REBUILD_BASE="${REBUILD_BASE:-false}"
GITHUB_REPOSITORY="${GITHUB_REPOSITORY:?GITHUB_REPOSITORY is required}"
GITHUB_OUTPUT="${GITHUB_OUTPUT:?GITHUB_OUTPUT is required}"

CODEX_DOCKERFILE="docker/images/openai-codex-cli-windows/Dockerfile"

validate_tag() {
  if [[ ! "${TAG}" =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
    echo "tag must be a stable v-prefixed semantic version (for example v0.28.0)." >&2
    exit 1
  fi
}

read_codex_version() {
  local version
  version="$(sed -n 's/^ARG CODEX_VERSION=\([0-9][0-9.]*\)$/\1/p' "${CODEX_DOCKERFILE}" | head -n 1)"
  if [[ -z "${version}" ]]; then
    echo "Missing pinned CODEX_VERSION in ${CODEX_DOCKERFILE}." >&2
    exit 1
  fi
  printf '%s\n' "${version}"
}

compute_runner_base_hash() {
  sha256sum \
    docker/images/runner-windows/.dockerignore \
    docker/images/runner-windows/Dockerfile \
    docker/images/runner-windows/entrypoint.ps1 \
    docker/images/runner-windows/install-tools.ps1 \
    docker/images/runner-windows/prepare-assets.ps1 \
    docker/images/runner-windows/prepare-ci-assets.ps1 \
    docker/images/runner-windows/register-fonts.ps1 \
    docker/images/runner-windows/verify-toolchain.ps1 \
    | sha256sum | cut -c1-12
}

compute_codex_base_hash() {
  local runner_hash="$1"
  {
    echo "runner_base_hash=${runner_hash}"
    sha256sum \
      docker/images/openai-codex-cli-windows/.dockerignore \
      docker/images/openai-codex-cli-windows/Dockerfile
  } | sha256sum | cut -c1-12
}

manifest_exists() {
  local ref="$1"
  local out
  if out="$(docker manifest inspect "${ref}" 2>&1)"; then
    return 0
  fi
  if grep -qiE 'manifest unknown|no such manifest|not found' <<<"${out}"; then
    return 1
  fi
  echo "Unexpected error inspecting ${ref}: ${out}" >&2
  exit 1
}

main() {
  validate_tag

  local version codex_version image_root
  version="${TAG#v}"
  codex_version="$(read_codex_version)"
  image_root="ghcr.io/${GITHUB_REPOSITORY,,}"

  local runner_hash codex_hash runner_base_ref codex_base_ref
  runner_hash="$(compute_runner_base_hash)"
  codex_hash="$(compute_codex_base_hash "${runner_hash}")"
  runner_base_ref="${image_root}/runner-windows:base-${runner_hash}"
  codex_base_ref="${image_root}/openai-codex-cli-windows:base-${codex_hash}"

  local need_runner_base need_codex_base
  if [[ "${REBUILD_BASE}" == "true" ]]; then
    need_runner_base="true"
    need_codex_base="true"
  else
    if manifest_exists "${runner_base_ref}"; then
      need_runner_base="false"
    else
      need_runner_base="true"
    fi

    if [[ "${need_runner_base}" == "true" ]]; then
      need_codex_base="true"
    elif manifest_exists "${codex_base_ref}"; then
      need_codex_base="false"
    else
      need_codex_base="true"
    fi
  fi

  echo "Runner base: ${runner_base_ref} (rebuild=${need_runner_base})"
  echo "Codex base:  ${codex_base_ref} (rebuild=${need_codex_base})"

  {
    echo "version=${version}"
    echo "codex_version=${codex_version}"
    echo "image_root=${image_root}"
    echo "runner_base_ref=${runner_base_ref}"
    echo "codex_base_ref=${codex_base_ref}"
    echo "need_runner_base=${need_runner_base}"
    echo "need_codex_base=${need_codex_base}"
  } >> "${GITHUB_OUTPUT}"
}

main "$@"
