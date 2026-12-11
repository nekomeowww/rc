#!/usr/bin/env bash
set -euo pipefail

# renovate: datasource=npm depName=@lobehub/cli
DEFAULT_LOBEHUB_CLI_VERSION="0.0.455"
LOBEHUB_CLI_VERSION="${LOBEHUB_CLI_VERSION:-${DEFAULT_LOBEHUB_CLI_VERSION}}"

npm install --global --ignore-scripts "@lobehub/cli@${LOBEHUB_CLI_VERSION}"
test "$(lh --version)" = "${LOBEHUB_CLI_VERSION}"
test "$(lobe --version)" = "${LOBEHUB_CLI_VERSION}"
test "$(lobehub --version)" = "${LOBEHUB_CLI_VERSION}"
rm -rf /tmp/lobehub
npm cache clean --force
