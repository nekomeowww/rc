# syntax=docker/dockerfile:1.29@sha256:572cebbc2b15e6f84c077742952674889cb63cd5e9b80abdffcbe587b6f19183

ARG RUNNER_IMAGE=ghcr.io/nekomeowww/rc/runner:latest@sha256:d5a799ab44027c6b37167ebd9619d910f19ef2156942a3bb9cea0ca237ed4997

# ------------------------------------------------------------------------------
# Stage 1: Install pinned Claude Code, Bun, and pnpm
# ------------------------------------------------------------------------------
FROM node:26.14.0-bookworm-slim@sha256:c54438ba7af5c051f986abcbd084d07111a0c442343f3c27941806a4dddcb57c AS claude-code-tools

# renovate: datasource=npm depName=bun
ARG BUN_VERSION=1.4.5
# renovate: datasource=npm depName=@anthropic-ai/claude-code
ARG CLAUDE_CODE_VERSION=2.1.337
# renovate: datasource=npm depName=pnpm
ARG PNPM_VERSION=12.26.0

RUN <<'EOF'
set -eu
npm install --global --prefix /opt/claude-code \
  --allow-scripts=@anthropic-ai/claude-code,bun,pnpm \
  "@anthropic-ai/claude-code@${CLAUDE_CODE_VERSION}" \
  "bun@${BUN_VERSION}" \
  "pnpm@${PNPM_VERSION}"
npm cache clean --force
test "$(/opt/claude-code/bin/bun --version)" = "${BUN_VERSION}"
test "$(/opt/claude-code/bin/claude --version)" = "${CLAUDE_CODE_VERSION} (Claude Code)"
test "$(/opt/claude-code/bin/pnpm --version)" = "${PNPM_VERSION}"
EOF

# ------------------------------------------------------------------------------
# Stage 2: Final Claude Code environment image
# ------------------------------------------------------------------------------
FROM ${RUNNER_IMAGE} AS claude-code

# renovate: datasource=npm depName=@anthropic-ai/claude-code
ARG CLAUDE_CODE_VERSION=2.1.337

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
  /tmp/cache \
  /tmp/cache/pnpm \
  /tmp/cache/pnpm/store \
  /tmp/cache/pnpm/virtual
EOF
USER 1000:1000

# Repeat the cache default for older/custom RUNNER_IMAGE bases. pnpm 11+ no
# longer reads store settings from npmrc; use explicit install flags as documented
# in skills/use-rc/SKILL.md (https://pnpm.io/settings).
ENV PATH="/opt/claude-code/bin:${PATH}" \
    XDG_CACHE_HOME="/tmp/cache" \
    pnpm_config_store_dir="/tmp/cache/pnpm/store"

RUN <<'EOF'
set -eu
test -w /tmp/cache/pnpm/store
test -w /tmp/cache/pnpm/virtual
test "$(pnpm config get storeDir)" = "/tmp/cache/pnpm/store"
EOF

ENTRYPOINT ["claude"]
