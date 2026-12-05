# syntax=docker/dockerfile:1.29@sha256:572cebbc2b15e6f84c077742952674889cb63cd5e9b80abdffcbe587b6f19183

ARG RUNNER_IMAGE=ghcr.io/nekomeowww/rc/runner:latest@sha256:d5a799ab44027c6b37167ebd9619d910f19ef2156942a3bb9cea0ca237ed4997

# ------------------------------------------------------------------------------
# Stage 1: Install pinned OpenAI Codex CLI, Bun, and pnpm
# ------------------------------------------------------------------------------
FROM node:26.14.0-bookworm-slim@sha256:c54438ba7af5c051f986abcbd084d07111a0c442343f3c27941806a4dddcb57c AS codex

# renovate: datasource=npm depName=bun
ARG BUN_VERSION=1.4.5
# renovate: datasource=npm depName=@openai/codex
ARG CODEX_VERSION=0.174.0
# renovate: datasource=npm depName=pnpm
ARG PNPM_VERSION=12.26.0

RUN <<'EOF'
set -eu
npm install --global --prefix /opt/openai \
  "@openai/codex@${CODEX_VERSION}" \
  "bun@${BUN_VERSION}" \
  "pnpm@${PNPM_VERSION}"
npm cache clean --force
test "$(/opt/openai/bin/bun --version)" = "${BUN_VERSION}"
test "$(/opt/openai/bin/codex --version)" = "codex-cli ${CODEX_VERSION}"
test "$(/opt/openai/bin/pnpm --version)" = "${PNPM_VERSION}"
EOF

# ------------------------------------------------------------------------------
# Stage 2: Final OpenAI Codex CLI environment image
# ------------------------------------------------------------------------------
FROM ${RUNNER_IMAGE} AS openai-codex-cli

# renovate: datasource=npm depName=@openai/codex
ARG CODEX_VERSION=0.174.0

LABEL org.opencontainers.image.source="https://github.com/nekomeowww/rc" \
      org.opencontainers.image.title="OpenAI Codex CLI environment" \
      org.opencontainers.image.version="${CODEX_VERSION}"

COPY --from=codex /usr/local/bin/node /usr/local/bin/node
COPY --from=codex /opt/openai /opt/openai

# Debian login shells reset PATH, so expose the pinned tools from a standard
# system path used by both interactive shells and Codex child processes. Keep
# pnpm's content-addressable store outside the repository so development file
# watchers do not traverse it. The previous persistent-home store is replaced
# by rebuildable local storage; pair it with a per-Worktree local virtual store.
USER root
# RUNNER_IMAGE is overridable, so keep the native build toolchain explicit for
# older or custom Debian-compatible runner images.
RUN <<'EOF'
set -eu
apt-get update
apt-get install -y --no-install-recommends \
  build-essential \
  cmake \
  pkg-config \
  python3
rm -rf /var/lib/apt/lists/*
ln -sfn /opt/openai/bin/bun /usr/local/bin/bun
ln -sfn /opt/openai/bin/bunx /usr/local/bin/bunx
ln -sfn /opt/openai/bin/codex /usr/local/bin/codex
ln -sfn /opt/openai/bin/pnpm /usr/local/bin/pnpm
ln -sfn /opt/openai/bin/pnpx /usr/local/bin/pnpx
install -d -m 0700 -o agent -g agent \
  /tmp/cache \
  /tmp/cache/pnpm \
  /tmp/cache/pnpm/store \
  /tmp/cache/pnpm/virtual
EOF
USER 1000:1000

# Repeat the cache default for older/custom RUNNER_IMAGE bases. pnpm 11+ no
# longer reads store settings from npmrc; use explicit install flags as documented
# in skills/use-rc/SKILL.md (https://pnpm.io/settings).
ENV PATH="/opt/openai/bin:${PATH}" \
    XDG_CACHE_HOME="/tmp/cache" \
    pnpm_config_store_dir="/tmp/cache/pnpm/store"

RUN <<'EOF'
set -eu
test -w /tmp/cache/pnpm/store
test -w /tmp/cache/pnpm/virtual
test "$(pnpm config get storeDir)" = "/tmp/cache/pnpm/store"
EOF

ENTRYPOINT ["codex"]
