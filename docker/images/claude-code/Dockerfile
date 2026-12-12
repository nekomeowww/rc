# syntax=docker/dockerfile:1.29

ARG RUNNER_IMAGE=ghcr.io/nekomeowww/rc/runner:latest

# ------------------------------------------------------------------------------
# Stage 1: Install pinned Claude Code, Bun, and pnpm
# ------------------------------------------------------------------------------
FROM node:26.14.0-trixie-slim AS claude-code-tools

ARG TARGETARCH
ARG CLAUDE_CODE_VERSION=""

RUN --mount=type=bind,source=docker/packages/bun,target=/tmp/rc-pkg-bun,readonly \
    PREFIX=/opt/claude-code /tmp/rc-pkg-bun/install.sh

RUN --mount=type=bind,source=docker/packages/pnpm,target=/tmp/rc-pkg-pnpm,readonly \
    PREFIX=/opt/claude-code /tmp/rc-pkg-pnpm/install.sh

RUN --mount=type=bind,source=docker/packages/claude-code,target=/tmp/rc-pkg-claude-code,readonly \
    PREFIX=/opt/claude-code CLAUDE_CODE_VERSION="${CLAUDE_CODE_VERSION}" /tmp/rc-pkg-claude-code/install.sh

# ------------------------------------------------------------------------------
# Stage 2: Final Claude Code environment image
# ------------------------------------------------------------------------------
FROM ${RUNNER_IMAGE} AS claude-code

ARG CLAUDE_CODE_VERSION=""

LABEL org.opencontainers.image.source="https://github.com/nekomeowww/rc" \
      org.opencontainers.image.title="Claude Code environment" \
      org.opencontainers.image.version="${CLAUDE_CODE_VERSION}"

COPY --from=claude-code-tools /usr/local/bin/node /usr/local/bin/node
COPY --from=claude-code-tools /opt/claude-code /opt/claude-code

# Debian login shells reset PATH, so expose the pinned tools from a standard
# system path used by both interactive shells and Claude Code child processes.
# Keep pnpm's content-addressable store outside the repository so development
# file watchers do not traverse it. The previous persistent-home store is
# replaced by rebuildable local storage; pair it with a per-Worktree local
# virtual store.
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
ln -sfn /opt/claude-code/bin/bun /usr/local/bin/bun
ln -sfn /opt/claude-code/bin/bunx /usr/local/bin/bunx
ln -sfn /opt/claude-code/bin/claude /usr/local/bin/claude
ln -sfn /opt/claude-code/bin/pnpm /usr/local/bin/pnpm
ln -sfn /opt/claude-code/bin/pnpx /usr/local/bin/pnpx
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
ENV PATH="/opt/claude-code/bin:${PATH}" \
    XDG_CACHE_HOME="/home/agent/.cache" \
    pnpm_config_store_dir="/home/agent/.cache/pnpm/store" \
    NODE_OPTIONS="--max-old-space-size-percentage=65"

RUN <<'EOF'
set -eu
test -w /home/agent/.cache/pnpm/store
test -w /home/agent/.cache/pnpm/virtual
test "$(pnpm config get storeDir)" = "/home/agent/.cache/pnpm/store"
EOF

ENTRYPOINT ["claude"]
