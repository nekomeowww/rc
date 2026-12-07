# syntax=docker/dockerfile:1.29

ARG RUNNER_IMAGE=ghcr.io/nekomeowww/rc/runner:latest

# ------------------------------------------------------------------------------
# Stage 1: Install Antigravity CLI (agy), Bun, and pnpm
# ------------------------------------------------------------------------------
FROM node:26.14.0-trixie-slim AS agy-tools

ARG TARGETARCH
ARG AGY_VERSION=""

RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates curl \
    && rm -rf /var/lib/apt/lists/*

RUN --mount=type=bind,source=images/packages/bun,target=/tmp/rc-pkg-bun,readonly \
    PREFIX=/opt/agy /tmp/rc-pkg-bun/install.sh

RUN --mount=type=bind,source=images/packages/pnpm,target=/tmp/rc-pkg-pnpm,readonly \
    PREFIX=/opt/agy /tmp/rc-pkg-pnpm/install.sh

RUN --mount=type=bind,source=images/packages/agy,target=/tmp/rc-pkg-agy,readonly \
    PREFIX=/opt/agy AGY_VERSION="${AGY_VERSION}" /tmp/rc-pkg-agy/install.sh

# ------------------------------------------------------------------------------
# Stage 2: Final Antigravity CLI environment image
# ------------------------------------------------------------------------------
FROM ${RUNNER_IMAGE} AS agy

ARG AGY_VERSION=""

LABEL org.opencontainers.image.source="https://github.com/nekomeowww/rc" \
      org.opencontainers.image.title="Antigravity CLI environment" \
      org.opencontainers.image.version="${AGY_VERSION}"

COPY --from=agy-tools /usr/local/bin/node /usr/local/bin/node
COPY --from=agy-tools /opt/agy /opt/agy

# Debian login shells reset PATH, so expose the pinned tools from a standard
# system path used by both interactive shells and Antigravity CLI child
# processes. Keep pnpm's content-addressable store outside the repository so
# development file watchers do not traverse it. The previous persistent-home
# store is replaced by rebuildable local storage; pair it with a per-Worktree
# local virtual store.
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
ln -sfn /opt/agy/bin/agy /usr/local/bin/agy
ln -sfn /opt/agy/bin/bun /usr/local/bin/bun
ln -sfn /opt/agy/bin/bunx /usr/local/bin/bunx
ln -sfn /opt/agy/bin/pnpm /usr/local/bin/pnpm
ln -sfn /opt/agy/bin/pnpx /usr/local/bin/pnpx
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
ENV PATH="/opt/agy/bin:${PATH}" \
    XDG_CACHE_HOME="/tmp/cache" \
    pnpm_config_store_dir="/tmp/cache/pnpm/store"

RUN <<'EOF'
set -eu
test -w /tmp/cache/pnpm/store
test -w /tmp/cache/pnpm/virtual
test "$(pnpm config get storeDir)" = "/tmp/cache/pnpm/store"
EOF

ENTRYPOINT ["agy"]
