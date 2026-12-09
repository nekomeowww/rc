#!/usr/bin/env bash
set -euo pipefail

# renovate: datasource=npm depName=pnpm
DEFAULT_PNPM_VERSION="12.27.0"
PNPM_VERSION="${PNPM_VERSION:-${DEFAULT_PNPM_VERSION}}"
PREFIX="${PREFIX:-/usr/local}"

npm install --global --prefix "${PREFIX}" --allow-scripts=pnpm "pnpm@${PNPM_VERSION}"
npm cache clean --force
test "$("${PREFIX}/bin/pnpm" --version)" = "${PNPM_VERSION}"
