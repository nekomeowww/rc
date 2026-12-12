# syntax=docker/dockerfile:1.29

ARG RUNNER_IMAGE=ghcr.io/nekomeowww/rc/runner:latest

# ------------------------------------------------------------------------------
# Stage 1: Install pinned Claude Code, OpenAI Codex CLI, Antigravity CLI (agy),
# Bun, and pnpm
# ------------------------------------------------------------------------------
FROM node:26.14.0-trixie-slim AS agents-tools

ARG TARGETARCH
ARG AGY_VERSION=""
ARG CLAUDE_CODE_VERSION=""
ARG CODEX_VERSION=""

RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates curl \
    && rm -rf /var/lib/apt/lists/*

RUN --mount=type=bind,source=docker/packages/bun,target=/tmp/rc-pkg-bun,readonly \
    PREFIX=/opt/agents /tmp/rc-pkg-bun/install.sh

RUN --mount=type=bind,source=docker/packages/pnpm,target=/tmp/rc-pkg-pnpm,readonly \
    PREFIX=/opt/agents /tmp/rc-pkg-pnpm/install.sh

RUN --mount=type=bind,source=docker/packages/claude-code,target=/tmp/rc-pkg-claude-code,readonly \
    PREFIX=/opt/agents CLAUDE_CODE_VERSION="${CLAUDE_CODE_VERSION}" /tmp/rc-pkg-claude-code/install.sh

RUN --mount=type=bind,source=docker/packages/codex,target=/tmp/rc-pkg-codex,readonly \
    PREFIX=/opt/agents CODEX_VERSION="${CODEX_VERSION}" /tmp/rc-pkg-codex/install.sh

RUN --mount=type=bind,source=docker/packages/agy,target=/tmp/rc-pkg-agy,readonly \
    PREFIX=/opt/agents AGY_VERSION="${AGY_VERSION}" /tmp/rc-pkg-agy/install.sh

# ------------------------------------------------------------------------------
# Stage 2: Final runner image bundled with coding agents
# ------------------------------------------------------------------------------
FROM ${RUNNER_IMAGE} AS runner-agents

ARG AGY_VERSION=""
ARG CLAUDE_CODE_VERSION=""
ARG CODEX_VERSION=""

LABEL org.opencontainers.image.source="https://github.com/nekomeowww/rc" \
      org.opencontainers.image.title="rc runner with coding agents" \
      org.opencontainers.image.description="rc runner image bundled with Claude Code, OpenAI Codex CLI, and Antigravity CLI" \
      io.github.nekomeowww.rc.agy.version="${AGY_VERSION}" \
      io.github.nekomeowww.rc.claude-code.version="${CLAUDE_CODE_VERSION}" \
      io.github.nekomeowww.rc.codex.version="${CODEX_VERSION}"

COPY --from=agents-tools /usr/local/bin/node /usr/local/bin/node
COPY --from=agents-tools /opt/agents /opt/agents

# Debian login shells reset PATH, so expose the pinned tools from a standard
# system path used by both interactive shells and agent child processes. Keep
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
ln -sfn /opt/agents/bin/agy /usr/local/bin/agy
ln -sfn /opt/agents/bin/bun /usr/local/bin/bun
ln -sfn /opt/agents/bin/bunx /usr/local/bin/bunx
ln -sfn /opt/agents/bin/claude /usr/local/bin/claude
ln -sfn /opt/agents/bin/codex /usr/local/bin/codex
ln -sfn /opt/agents/bin/pnpm /usr/local/bin/pnpm
ln -sfn /opt/agents/bin/pnpx /usr/local/bin/pnpx
install -d -m 0700 -o agent -g agent \
  /home/agent/.cache \
  /home/agent/.cache/pnpm \
  /home/agent/.cache/pnpm/store \
  /home/agent/.cache/pnpm/virtual
EOF
USER 1000:1000

# Keep caches under /home/agent/.cache so pnpm hardlinks on the same filesystem
# as repositories (kopia archiving already excludes .cache). Scale V8's heap
# limit to the container memory limit instead of capping at V8's 4 GiB default.
ENV PATH="/opt/agents/bin:${PATH}" \
    XDG_CACHE_HOME="/home/agent/.cache" \
    pnpm_config_store_dir="/home/agent/.cache/pnpm/store" \
    NODE_OPTIONS="--max-old-space-size-percentage=65"

RUN <<'EOF'
set -eu
test -w /home/agent/.cache/pnpm/store
test -w /home/agent/.cache/pnpm/virtual
test "$(pnpm config get storeDir)" = "/home/agent/.cache/pnpm/store"
agy --version
claude --version
codex --version
EOF
