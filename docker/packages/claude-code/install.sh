#!/usr/bin/env bash
set -euo pipefail

# renovate: datasource=npm depName=@anthropic-ai/claude-code
DEFAULT_CLAUDE_CODE_VERSION="2.1.337"
CLAUDE_CODE_VERSION="${CLAUDE_CODE_VERSION:-${DEFAULT_CLAUDE_CODE_VERSION}}"
: "${TARGETARCH:?TARGETARCH must be set (amd64 or arm64)}"
PREFIX="${PREFIX:-/usr/local}"

case "${TARGETARCH}" in
  amd64) npm_arch="x64" ;;
  arm64) npm_arch="arm64" ;;
  *) echo "Unsupported TARGETARCH: ${TARGETARCH}" >&2; exit 1 ;;
esac

# NOTICE: Install @anthropic-ai/claude-code-linux-<arch> explicitly alongside
# @anthropic-ai/claude-code so transient npm fetch errors retry or fail loudly
# instead of being silently skipped as an optionalDependency.
npm install --global --prefix "${PREFIX}" \
  --allow-scripts=@anthropic-ai/claude-code \
  "@anthropic-ai/claude-code@${CLAUDE_CODE_VERSION}" \
  "@anthropic-ai/claude-code-linux-${npm_arch}@${CLAUDE_CODE_VERSION}"
npm cache clean --force
test "$("${PREFIX}/bin/claude" --version)" = "${CLAUDE_CODE_VERSION} (Claude Code)"
