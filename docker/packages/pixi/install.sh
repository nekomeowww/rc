#!/usr/bin/env bash
set -euo pipefail

# Download, verify against upstream release SHA-256, and install static musl
# pixi into OUT_DIR (default: /out).

# NOTICE: env-tools built overlays are keyed by binary digest; recheck pixi
# shell-hook variables in enva/pkg/builder/overlays/pixi when bumping.
# renovate: datasource=github-releases depName=prefix-dev/pixi extractVersion=^v(?<version>.*)$
DEFAULT_PIXI_VERSION="0.86.0"
PIXI_VERSION="${PIXI_VERSION:-${DEFAULT_PIXI_VERSION}}"
: "${TARGETARCH:?TARGETARCH must be set (amd64 or arm64)}"
OUT_DIR="${OUT_DIR:-/out}"

case "${TARGETARCH}" in
  amd64) pixi_target="x86_64-unknown-linux-musl" ;;
  arm64) pixi_target="aarch64-unknown-linux-musl" ;;
  *) echo "Unsupported target architecture: ${TARGETARCH}" >&2; exit 1 ;;
esac

work_dir="$(mktemp -d)"
trap 'rm -rf "${work_dir}"' EXIT

pixi_asset="pixi-${pixi_target}.tar.gz"
pixi_base="https://github.com/prefix-dev/pixi/releases/download/v${PIXI_VERSION}"

curl -fsSL --retry 5 --retry-all-errors -o "${work_dir}/${pixi_asset}" "${pixi_base}/${pixi_asset}"
pixi_sha256="$(curl -fsSL --retry 5 --retry-all-errors "${pixi_base}/${pixi_asset}.sha256" | awk '{ print $1; exit }')"
test -n "${pixi_sha256}"
echo "${pixi_sha256}  ${work_dir}/${pixi_asset}" | sha256sum --check --strict

mkdir -p "${work_dir}/pixi"
tar -xzf "${work_dir}/${pixi_asset}" -C "${work_dir}/pixi"
install -Dm755 "${work_dir}/pixi/pixi" "${OUT_DIR}/pixi"
