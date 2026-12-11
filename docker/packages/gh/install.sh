#!/usr/bin/env bash
set -euo pipefail

# Install GitHub CLI (gh) from GitHub Releases (.deb) with SHA-256 verification.
#
# WORKAROUND: GitHub's official APT repository (cli.github.com/packages) only
# retains the single latest version in its Packages index, so pinning a version
# via `apt-get install gh=<ver>` breaks whenever cli/cli publishes a new release
# before Renovate bumps DEFAULT_GH_VERSION. Downloading the pinned release .deb
# directly keeps builds reproducible across upstream releases.

# renovate: datasource=github-releases depName=cli/cli extractVersion=^v(?<version>.*)$
DEFAULT_GH_VERSION="2.107.0"
GH_VERSION="${GH_VERSION:-${DEFAULT_GH_VERSION}}"

arch="$(dpkg --print-architecture)"
case "${arch}" in
  amd64|arm64) ;;
  *)
    echo "Unsupported architecture for gh: ${arch}" >&2
    exit 1
    ;;
esac

base_url="https://github.com/cli/cli/releases/download/v${GH_VERSION}"
deb_name="gh_${GH_VERSION}_linux_${arch}.deb"
checksums_name="gh_${GH_VERSION}_checksums.txt"

tmp_dir="$(mktemp -d)"
trap 'rm -rf "${tmp_dir}"' EXIT

curl -fsSL "${base_url}/${deb_name}" -o "${tmp_dir}/${deb_name}"
curl -fsSL "${base_url}/${checksums_name}" -o "${tmp_dir}/${checksums_name}"

expected_sha256="$(awk -v f="${deb_name}" '$2 == f { print $1; exit }' "${tmp_dir}/${checksums_name}")"
if [[ -z "${expected_sha256}" ]]; then
  echo "Checksum for ${deb_name} not found in ${checksums_name}" >&2
  exit 1
fi
echo "${expected_sha256}  ${tmp_dir}/${deb_name}" | sha256sum --check --strict

apt-get update
apt-get install -y --no-install-recommends "${tmp_dir}/${deb_name}"
gh --version | grep -F "gh version ${GH_VERSION} "
rm -rf /var/lib/apt/lists/*
