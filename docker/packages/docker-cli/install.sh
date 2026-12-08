#!/usr/bin/env bash
set -euo pipefail

# Install Docker CLI, Buildx, and Compose client plugins (no daemon) from
# Docker's official Debian APT repository so Workspaces with spec.docker
# enabled can talk to the in-Pod dockerd sidecar out of the box:
# https://docs.docker.com/engine/install/debian/

keyring="/etc/apt/keyrings/docker.asc"
source_list="/etc/apt/sources.list.d/docker.list"

mkdir -p -m 755 /etc/apt/keyrings
curl -fsSL https://download.docker.com/linux/debian/gpg -o "${keyring}"
chmod go+r "${keyring}"

# shellcheck disable=SC1091
codename="$(. /etc/os-release && printf '%s' "${VERSION_CODENAME}")"
mkdir -p -m 755 /etc/apt/sources.list.d
echo "deb [arch=$(dpkg --print-architecture) signed-by=${keyring}] https://download.docker.com/linux/debian ${codename} stable" \
  > "${source_list}"

apt-get update
apt-get install -y --no-install-recommends \
  docker-ce-cli \
  docker-buildx-plugin \
  docker-compose-plugin
docker --version
docker compose version
rm -rf /var/lib/apt/lists/*
