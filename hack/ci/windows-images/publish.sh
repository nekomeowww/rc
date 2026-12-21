#!/usr/bin/env bash
set -euo pipefail

# Cross-compile Windows rc binaries on Linux, append them onto the verified
# Windows base images via crane, publish all release tags, and verify metadata.

IMAGE_ROOT="${IMAGE_ROOT:?IMAGE_ROOT is required}"
VERSION="${VERSION:?VERSION is required}"
CODEX_VERSION="${CODEX_VERSION:?CODEX_VERSION is required}"
RUNNER_BASE_REF="${RUNNER_BASE_REF:?RUNNER_BASE_REF is required}"
CODEX_BASE_REF="${CODEX_BASE_REF:?CODEX_BASE_REF is required}"
RUNNER_TEMP="${RUNNER_TEMP:?RUNNER_TEMP is required}"
GITHUB_OUTPUT="${GITHUB_OUTPUT:?GITHUB_OUTPUT is required}"

LAYER_TAR="${RUNNER_TEMP}/rc-binaries.tar"

build_rc_binaries_layer() {
  local stage="${RUNNER_TEMP}/windows-rc-stage"
  rm -rf "${stage}"
  mkdir -p "${stage}/rc/bin"

  CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath \
    -o "${stage}/rc/bin/rc-kube.exe" ./cmd/rc-kube
  CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath \
    -o "${stage}/rc/bin/rcctl.exe" ./cmd/rcctl

  # Windows hcsshim layer extraction requires explicit parent directory
  # entries (rc/, rc/bin/) before the binary entries inside them.
  tar --format=posix --owner=0 --group=0 --numeric-owner --sort=name \
    -cf "${LAYER_TAR}" -C "${stage}" rc
  tar -tf "${LAYER_TAR}"
}

append_and_tag() {
  local base_ref="$1"
  local image="$2"
  local primary_tag="$3"
  shift 3

  local pushed_ref digest tag
  pushed_ref="$(
    crane append --platform windows/amd64 \
      -b "${base_ref}" \
      -f "${LAYER_TAR}" \
      -t "${image}:${primary_tag}" | tail -n 1
  )"
  digest="${pushed_ref#*@}"
  if [[ -z "${digest}" || "${digest}" != sha256:* ]]; then
    echo "Published image has unexpected digest: ${pushed_ref}" >&2
    exit 1
  fi

  for tag in "$@"; do
    crane tag "${image}@${digest}" "${tag}" >&2
  done

  printf '%s\n' "${digest}"
}

verify_runner_config() {
  local ref="$1"
  crane config "${ref}" | jq -e '
    .os == "windows"
    and .architecture == "amd64"
    and .config.User == "ContainerUser"
    and (.config.Entrypoint | index("C:\\rc\\entrypoint.ps1") != null)
    and (.config.Env | any(startswith("PATH=C:\\rc\\bin;")))
  ' >/dev/null
}

verify_codex_config() {
  local ref="$1"
  crane config "${ref}" | jq -e --arg cv "${CODEX_VERSION}" '
    .os == "windows"
    and .architecture == "amd64"
    and .config.User == "ContainerUser"
    and (.config.Entrypoint | index("C:\\rc\\entrypoint.ps1") != null)
    and (.config.Env | any(contains("C:\\rc\\bin;")))
    and .config.Labels["org.opencontainers.image.version"] == $cv
  ' >/dev/null
}

main() {
  build_rc_binaries_layer

  local major minor _patch minor_version
  IFS='.' read -r major minor _patch <<< "${VERSION}"
  minor_version="${major}.${minor}"

  local runner_image="${IMAGE_ROOT}/runner-windows"
  local runner_extra_tags=("${minor_version}" "latest")
  if [[ "${major}" != "0" ]]; then
    runner_extra_tags+=("${major}")
  fi
  local runner_digest
  runner_digest="$(append_and_tag "${RUNNER_BASE_REF}" "${runner_image}" "${VERSION}" "${runner_extra_tags[@]}")"
  verify_runner_config "${runner_image}@${runner_digest}"

  local codex_image="${IMAGE_ROOT}/openai-codex-cli-windows"
  local codex_digest
  codex_digest="$(append_and_tag "${CODEX_BASE_REF}" "${codex_image}" "rc-${VERSION}" "${CODEX_VERSION}-rc.${VERSION}" "latest")"
  verify_codex_config "${codex_image}@${codex_digest}"

  {
    echo "runner_digest=${runner_digest}"
    echo "codex_digest=${codex_digest}"
  } >> "${GITHUB_OUTPUT}"
}

main "$@"
