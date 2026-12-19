#!/usr/bin/env bash
set -euo pipefail

# Download, verify against upstream release SHASUMS256.txt, and install mise
# into OUT_DIR (default: /out). Set LIBC=musl for static musl binaries.
# Reference: https://mise.jdx.dev/installing-mise.html#github-releases

# NOTICE: env-tools built overlays are keyed by binary digest, and enva's
# misecli turns `mise env --json` output into activation while isolating config
# with MISE_CEILING_PATHS and MISE_GLOBAL_CONFIG_FILE; recheck when bumping.
# renovate: datasource=github-releases depName=jdx/mise extractVersion=^v(?<version>.*)$
DEFAULT_MISE_VERSION="2026.12.12"
MISE_VERSION="${MISE_VERSION:-${DEFAULT_MISE_VERSION}}"
: "${TARGETARCH:?TARGETARCH must be set (amd64 or arm64)}"
OUT_DIR="${OUT_DIR:-/out}"
LIBC="${LIBC:-gnu}"

case "${TARGETARCH}" in
  amd64) mise_arch="x64" ;;
  arm64) mise_arch="arm64" ;;
  *) echo "Unsupported target architecture: ${TARGETARCH}" >&2; exit 1 ;;
esac

case "${LIBC}" in
  gnu)
    mise_asset="mise-v${MISE_VERSION}-linux-${mise_arch}.tar.xz"
    tar_flag="-xJf"
    ;;
  musl)
    mise_asset="mise-v${MISE_VERSION}-linux-${mise_arch}-musl.tar.gz"
    tar_flag="-xzf"
    ;;
  *) echo "Unsupported LIBC: ${LIBC} (expected gnu or musl)" >&2; exit 1 ;;
esac

work_dir="$(mktemp -d)"
trap 'rm -rf "${work_dir}"' EXIT

mise_base="https://github.com/jdx/mise/releases/download/v${MISE_VERSION}"
curl -fsSL --retry 5 --retry-all-errors -o "${work_dir}/${mise_asset}" "${mise_base}/${mise_asset}"
mise_sha256="$(
  curl -fsSL --retry 5 --retry-all-errors "${mise_base}/SHASUMS256.txt" \
    | awk -v asset="${mise_asset}" '$2 == asset || $2 == ("./" asset) { print $1; exit }'
)"
test -n "${mise_sha256}"
echo "${mise_sha256}  ${work_dir}/${mise_asset}" | sha256sum --check --strict

mkdir -p "${work_dir}/mise"
tar "${tar_flag}" "${work_dir}/${mise_asset}" -C "${work_dir}/mise" --strip-components=2 mise/bin/mise
install -Dm755 "${work_dir}/mise/mise" "${OUT_DIR}/mise"
