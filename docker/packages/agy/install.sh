#!/usr/bin/env bash
set -euo pipefail

# Provenance: Antigravity CLI installer script (https://antigravity.google/cli/install.sh)
# publishes platform manifests with download URLs and SHA-512 checksums at:
# https://antigravity-cli-auto-updater-974169037036.us-central1.run.app/manifests/linux_<arch>.json

# renovate: datasource=custom.antigravity-cli depName=agy
DEFAULT_AGY_VERSION="1.5.26"
AGY_VERSION="${AGY_VERSION:-${DEFAULT_AGY_VERSION}}"
: "${TARGETARCH:?TARGETARCH must be set (amd64 or arm64)}"
PREFIX="${PREFIX:-/usr/local}"

case "${TARGETARCH}" in
  amd64|arm64) ;;
  *) echo "Unsupported TARGETARCH: ${TARGETARCH}" >&2; exit 1 ;;
esac

manifest_url="https://antigravity-cli-auto-updater-974169037036.us-central1.run.app/manifests/linux_${TARGETARCH}.json"
manifest_json="$(curl -fsSL --retry 3 --retry-all-errors "${manifest_url}")"
eval "$(MANIFEST_JSON="${manifest_json}" node -e '
  const m = JSON.parse(process.env.MANIFEST_JSON);
  if (!m.version || !m.url || !m.sha512) process.exit(1);
  for (const [k, v] of [["manifest_version", m.version], ["download_url", m.url], ["expected_sha512", m.sha512]]) {
    console.log(`${k}=${JSON.stringify(String(v))}`);
  }
')"

tmp_dir="$(mktemp -d)"
trap 'rm -rf "${tmp_dir}"' EXIT
curl -fsSL --retry 3 --retry-all-errors -o "${tmp_dir}/agy.tar.gz" "${download_url}"
actual_sha512="$(sha512sum "${tmp_dir}/agy.tar.gz" | awk '{print $1}')"
test "${actual_sha512}" = "${expected_sha512}"
tar -xzf "${tmp_dir}/agy.tar.gz" -C "${tmp_dir}" antigravity
install -Dm755 "${tmp_dir}/antigravity" "${PREFIX}/bin/agy"

test "$("${PREFIX}/bin/agy" --version)" = "${manifest_version}"
