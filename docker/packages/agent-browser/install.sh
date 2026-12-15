#!/usr/bin/env bash
set -euo pipefail

# renovate: datasource=npm depName=agent-browser
DEFAULT_AGENT_BROWSER_VERSION="0.45.1"
AGENT_BROWSER_VERSION="${AGENT_BROWSER_VERSION:-${DEFAULT_AGENT_BROWSER_VERSION}}"
PREFIX="${PREFIX:-/usr/local}"
BROWSER_HOME="${AGENT_BROWSER_HOME:-/opt/agent-browser}"

arch="${TARGETARCH:-$(dpkg --print-architecture)}"
case "${arch}" in
  amd64) npm_arch="x64" ;;
  arm64) npm_arch="arm64" ;;
  *)
    echo "Unsupported architecture for agent-browser: ${arch}" >&2
    exit 1
    ;;
esac

# NOTICE: Install @agent-browser/cli-linux-<arch>-gnu explicitly alongside
# agent-browser so transient npm fetch errors retry or fail loudly instead of
# being silently skipped as an optionalDependency.
npm install --global --prefix "${PREFIX}" \
  --allow-scripts=agent-browser \
  "agent-browser@${AGENT_BROWSER_VERSION}" \
  "@agent-browser/cli-linux-${npm_arch}-gnu@${AGENT_BROWSER_VERSION}"
npm cache clean --force

"${PREFIX}/bin/agent-browser" --version | grep -F "agent-browser ${AGENT_BROWSER_VERSION}"

# Install Chromium outside /home/agent because Workspace Pods mount a persistent
# home PVC over /home/agent at runtime. Exposing the binary on PATH as chromium
# lets agent-browser and `agent-browser doctor` discover it without blocking
# user-installed browsers under $HOME/.agent-browser or
# AGENT_BROWSER_EXECUTABLE_PATH overrides.
if [[ "${arch}" == "amd64" ]]; then
  mkdir -p "${BROWSER_HOME}"
  HOME="${BROWSER_HOME}" "${PREFIX}/bin/agent-browser" install
  chmod -R a+rX "${BROWSER_HOME}"

  chrome_bin="$(find "${BROWSER_HOME}/.agent-browser/browsers" -maxdepth 3 -type f -name chrome | sort -r | head -n 1)"
  if [[ -z "${chrome_bin}" || ! -x "${chrome_bin}" ]]; then
    echo "Failed to locate installed Chrome binary under ${BROWSER_HOME}/.agent-browser/browsers" >&2
    exit 1
  fi

  ln -sfn "${chrome_bin}" "${PREFIX}/bin/chromium"
  "${PREFIX}/bin/chromium" --version
else
  # WORKAROUND: agent-browser 0.45.0 rejects `agent-browser install` on linux/arm64.
  # Root cause: the released 0.45.0 CLI hardcodes a Linux ARM64 refusal before
  # querying Chrome for Testing.
  # Remove when: a released agent-browser version supports `agent-browser install` on linux/arm64.
  apt-get update
  apt-get install -y --no-install-recommends chromium
  rm -rf /var/lib/apt/lists/*
  chromium --version
fi
