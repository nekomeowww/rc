#!/usr/bin/env bash
set -euo pipefail

# renovate: datasource=npm depName=@openai/codex
DEFAULT_CODEX_VERSION="0.177.3"
CODEX_VERSION="${CODEX_VERSION:-${DEFAULT_CODEX_VERSION}}"
PREFIX="${PREFIX:-/usr/local}"

npm install --global --prefix "${PREFIX}" "@openai/codex@${CODEX_VERSION}"
npm cache clean --force
test "$("${PREFIX}/bin/codex" --version)" = "codex-cli ${CODEX_VERSION}"
