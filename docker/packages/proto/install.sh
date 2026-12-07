#!/usr/bin/env bash
set -euo pipefail

# Download, verify against upstream release SHA-256, and install proto and
# proto-shim into OUT_DIR (default: /out). Set LIBC=musl for static musl binaries.

# NOTICE: env-tools built overlays are keyed by binary digest; recheck
# proto-shim and tools layout handling in enva/pkg/builder/overlays/proto when
# bumping.
# renovate: datasource=github-releases depName=moonrepo/proto extractVersion=^v(?<version>.*)$
DEFAULT_PROTO_VERSION="0.64.2"
PROTO_VERSION="${PROTO_VERSION:-${DEFAULT_PROTO_VERSION}}"
: "${TARGETARCH:?TARGETARCH must be set (amd64 or arm64)}"
OUT_DIR="${OUT_DIR:-/out}"
LIBC="${LIBC:-gnu}"

case "${TARGETARCH}:${LIBC}" in
  amd64:gnu)  proto_target="x86_64-unknown-linux-gnu" ;;
  arm64:gnu)  proto_target="aarch64-unknown-linux-gnu" ;;
  amd64:musl) proto_target="x86_64-unknown-linux-musl" ;;
  arm64:musl) proto_target="aarch64-unknown-linux-musl" ;;
  *) echo "Unsupported TARGETARCH/LIBC: ${TARGETARCH}/${LIBC}" >&2; exit 1 ;;
esac

work_dir="$(mktemp -d)"
trap 'rm -rf "${work_dir}"' EXIT

proto_asset="proto_cli-${proto_target}.tar.xz"
proto_base="https://github.com/moonrepo/proto/releases/download/v${PROTO_VERSION}"

curl -fsSL --retry 5 --retry-all-errors -o "${work_dir}/${proto_asset}" "${proto_base}/${proto_asset}"
proto_sha256="$(curl -fsSL --retry 5 --retry-all-errors "${proto_base}/${proto_asset}.sha256" | awk '{ print $1; exit }')"
test -n "${proto_sha256}"
echo "${proto_sha256}  ${work_dir}/${proto_asset}" | sha256sum --check --strict

mkdir -p "${work_dir}/proto"
tar -xJf "${work_dir}/${proto_asset}" -C "${work_dir}/proto" --strip-components=1
install -Dm755 "${work_dir}/proto/proto" "${OUT_DIR}/proto"
install -Dm755 "${work_dir}/proto/proto-shim" "${OUT_DIR}/proto-shim"
