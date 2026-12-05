# syntax=docker/dockerfile:1.29@sha256:572cebbc2b15e6f84c077742952674889cb63cd5e9b80abdffcbe587b6f19183

ARG RUNNER_IMAGE=ghcr.io/nekomeowww/rc/runner:latest@sha256:d5a799ab44027c6b37167ebd9619d910f19ef2156942a3bb9cea0ca237ed4997

# ------------------------------------------------------------------------------
# Stage 1: Install pinned Claude Code, OpenAI Codex CLI, Antigravity CLI (agy),
# Bun, and pnpm
# ------------------------------------------------------------------------------
FROM node:26.14.0-bookworm-slim@sha256:c54438ba7af5c051f986abcbd084d07111a0c442343f3c27941806a4dddcb57c AS agents-tools

ARG TARGETARCH
# renovate: datasource=custom.antigravity-cli depName=agy
ARG AGY_VERSION=1.5.25
# renovate: datasource=npm depName=bun
ARG BUN_VERSION=1.4.5
# renovate: datasource=npm depName=@anthropic-ai/claude-code
ARG CLAUDE_CODE_VERSION=2.1.337
# renovate: datasource=npm depName=@openai/codex
ARG CODEX_VERSION=0.174.0
# renovate: datasource=npm depName=pnpm
ARG PNPM_VERSION=12.26.0

# Provenance: Antigravity CLI installer script (https://antigravity.google/cli/install.sh)
# publishes platform manifests with download URLs and SHA-512 checksums at:
# https://antigravity-cli-auto-updater-974169037036.us-central1.run.app/manifests/linux_<arch>.json
RUN <<'EOF'
set -eu
apt-get update
apt-get install -y --no-install-recommends \
  ca-certificates \
  curl
rm -rf /var/lib/apt/lists/*

case "${TARGETARCH}" in
  amd64) npm_arch="x64" ;;
  arm64) npm_arch="arm64" ;;
  *) echo "Unsupported TARGETARCH: ${TARGETARCH}" >&2; exit 1 ;;
esac

# NOTICE: Install @anthropic-ai/claude-code-linux-<arch> explicitly alongside
# @anthropic-ai/claude-code so transient npm fetch errors retry or fail loudly
# instead of being silently skipped as an optionalDependency.
npm install --global --prefix /opt/agents \
  --allow-scripts=@anthropic-ai/claude-code,bun,pnpm \
  "@anthropic-ai/claude-code@${CLAUDE_CODE_VERSION}" \
  "@anthropic-ai/claude-code-linux-${npm_arch}@${CLAUDE_CODE_VERSION}" \
  "@openai/codex@${CODEX_VERSION}" \
  "bun@${BUN_VERSION}" \
  "pnpm@${PNPM_VERSION}"
npm cache clean --force

manifest_url="https://antigravity-cli-auto-updater-974169037036.us-central1.run.app/manifests/linux_${TARGETARCH}.json"
manifest_json="$(curl -fsSL --retry 3 --retry-all-errors "${manifest_url}")"
eval "$(MANIFEST_JSON="${manifest_json}" node -e '
  const m = JSON.parse(process.env.MANIFEST_JSON);
  if (!m.version || !m.url || !m.sha512) process.exit(1);
  for (const [k, v] of [["manifest_version", m.version], ["download_url", m.url], ["expected_sha512", m.sha512]]) {
    console.log(`${k}=${JSON.stringify(String(v))}`);
  }
')"

tmp_dir="$(mktemp -d)"
trap 'rm -rf "${tmp_dir}"' EXIT
curl -fsSL --retry 3 --retry-all-errors -o "${tmp_dir}/agy.tar.gz" "${download_url}"
actual_sha512="$(sha512sum "${tmp_dir}/agy.tar.gz" | awk '{print $1}')"
test "${actual_sha512}" = "${expected_sha512}"
tar -xzf "${tmp_dir}/agy.tar.gz" -C "${tmp_dir}" antigravity
install -m 0755 "${tmp_dir}/antigravity" /opt/agents/bin/agy

test "$(/opt/agents/bin/agy --version)" = "${manifest_version}"
test "$(/opt/agents/bin/bun --version)" = "${BUN_VERSION}"
test "$(/opt/agents/bin/claude --version)" = "${CLAUDE_CODE_VERSION} (Claude Code)"
test "$(/opt/agents/bin/codex --version)" = "codex-cli ${CODEX_VERSION}"
test "$(/opt/agents/bin/pnpm --version)" = "${PNPM_VERSION}"
EOF

# ------------------------------------------------------------------------------
# Stage 2: Final runner image bundled with coding agents
# ------------------------------------------------------------------------------
FROM ${RUNNER_IMAGE} AS runner-agents

# renovate: datasource=custom.antigravity-cli depName=agy
ARG AGY_VERSION=1.5.25
# renovate: datasource=npm depName=@anthropic-ai/claude-code
ARG CLAUDE_CODE_VERSION=2.1.337
# renovate: datasource=npm depName=@openai/codex
ARG CODEX_VERSION=0.174.0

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
  /tmp/cache \
  /tmp/cache/pnpm \
  /tmp/cache/pnpm/store \
  /tmp/cache/pnpm/virtual
EOF
USER 1000:1000

# Repeat the cache default for older/custom RUNNER_IMAGE bases. pnpm 11+ no
# longer reads store settings from npmrc; use explicit install flags as documented
# in skills/use-rc/SKILL.md (https://pnpm.io/settings).
ENV PATH="/opt/agents/bin:${PATH}" \
    XDG_CACHE_HOME="/tmp/cache" \
    pnpm_config_store_dir="/tmp/cache/pnpm/store"

RUN <<'EOF'
set -eu
test -w /tmp/cache/pnpm/store
test -w /tmp/cache/pnpm/virtual
test "$(pnpm config get storeDir)" = "/tmp/cache/pnpm/store"
agy --version
claude --version
codex --version
EOF
