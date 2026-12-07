#!/usr/bin/env bash
set -euo pipefail

# renovate: datasource=npm depName=corepack
DEFAULT_COREPACK_VERSION="0.37.0"
COREPACK_VERSION="${COREPACK_VERSION:-${DEFAULT_COREPACK_VERSION}}"

npm install --global --ignore-scripts "corepack@${COREPACK_VERSION}"
npm cache clean --force
corepack --version
