#!/usr/bin/env bash
set -euo pipefail

# renovate: datasource=npm depName=bun
DEFAULT_BUN_VERSION="1.4.5"
BUN_VERSION="${BUN_VERSION:-${DEFAULT_BUN_VERSION}}"
PREFIX="${PREFIX:-/usr/local}"

npm install --global --prefix "${PREFIX}" --allow-scripts=bun "bun@${BUN_VERSION}"
npm cache clean --force
test "$("${PREFIX}/bin/bun" --version)" = "${BUN_VERSION}"
