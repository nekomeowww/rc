#!/usr/bin/env bash
set -euo pipefail

# Install GitHub CLI (gh) from GitHub's official Debian APT repository instead
# of Debian's frozen distro package:
# https://github.com/cli/cli/blob/trunk/docs/install_linux.md#debian

# renovate: datasource=github-releases depName=cli/cli extractVersion=^v(?<version>.*)$
DEFAULT_GH_VERSION="2.106.1"
GH_VERSION="${GH_VERSION:-${DEFAULT_GH_VERSION}}"

keyring="/etc/apt/keyrings/githubcli-archive-keyring.gpg"
source_list="/etc/apt/sources.list.d/github-cli.list"

mkdir -p -m 755 /etc/apt/keyrings
curl -fsSL https://cli.github.com/packages/githubcli-archive-keyring.gpg -o "${keyring}"
chmod go+r "${keyring}"

mkdir -p -m 755 /etc/apt/sources.list.d
echo "deb [arch=$(dpkg --print-architecture) signed-by=${keyring}] https://cli.github.com/packages stable main" \
  > "${source_list}"

apt-get update
apt-get install -y --no-install-recommends "gh=${GH_VERSION}"
gh --version | grep -F "gh version ${GH_VERSION} "
rm -rf /var/lib/apt/lists/*
