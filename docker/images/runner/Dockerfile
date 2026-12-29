# syntax=docker/dockerfile:1.29

# ------------------------------------------------------------------------------
# Stage 1: Build rcctl and rc-kube binaries
# ------------------------------------------------------------------------------
FROM --platform=$BUILDPLATFORM golang:1.27.5 AS rc-binaries

WORKDIR /workspace
COPY go.mod go.sum ./
# rc requires the enva module through a replace directive.
COPY enva/go.mod enva/go.sum ./enva/
RUN --mount=type=cache,target=/go/pkg/mod \
    go mod download

COPY . .

ARG TARGETOS
ARG TARGETARCH

RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build <<'EOF'
set -eu
CGO_ENABLED=0 GOOS="${TARGETOS:-linux}" GOARCH="${TARGETARCH}" \
  go build -trimpath -o /out/rcctl ./cmd/rcctl
CGO_ENABLED=0 GOOS="${TARGETOS:-linux}" GOARCH="${TARGETARCH}" \
  go build -trimpath -o /out/rc-kube ./cmd/rc-kube
EOF

# ------------------------------------------------------------------------------
# Stage 2: Download and verify version managers (mise, proto)
# ------------------------------------------------------------------------------
FROM --platform=$BUILDPLATFORM debian:trixie-slim AS tools

RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates curl xz-utils \
    && rm -rf /var/lib/apt/lists/*

ARG TARGETARCH

RUN --mount=type=bind,source=docker/packages/mise,target=/tmp/rc-pkg-mise,readonly \
    /tmp/rc-pkg-mise/install.sh

RUN --mount=type=bind,source=docker/packages/proto,target=/tmp/rc-pkg-proto,readonly \
    /tmp/rc-pkg-proto/install.sh

# ------------------------------------------------------------------------------
# Stage 3: Final Linux Workspace runner image
# ------------------------------------------------------------------------------
FROM node:26.15.1-trixie-slim AS runner

LABEL org.opencontainers.image.source="https://github.com/nekomeowww/rc" \
      org.opencontainers.image.title="rc runner"

# Install system packages. Playwright Chromium runtime dependencies are baked in
# because unprivileged Workspace processes cannot elevate privileges at runtime.
RUN bash -eu <<'EOF'
packages=(
  # Core CLI, shell, archive, and process utilities
  bash btop ca-certificates curl git git-lfs gzip htop jq
  openssh-client openssh-sftp-server procps ripgrep sudo tar tini tmux
  unzip vim wget xz-utils zip

  # Native build toolchain
  build-essential cmake pkg-config python3

  # Fonts (Latin, CJK, Emoji)
  fonts-freefont-ttf fonts-ipafont-gothic fonts-liberation
  fonts-noto-color-emoji fonts-tlwg-loma-otf fonts-unifont fonts-wqy-zenhei
  xfonts-scalable

  # Playwright / Chromium headless runtime libraries
  libasound2t64 libatk-bridge2.0-0t64 libatk1.0-0t64 libatomic1 libatspi2.0-0t64
  libcairo2 libcups2t64 libdbus-1-3 libdrm2 libfontconfig1 libfreetype6
  libgbm1 libglib2.0-0t64 libnspr4 libnss3 libpango-1.0-0
  libx11-6 libxcb1 libxcomposite1 libxdamage1 libxext6 libxfixes3
  libxkbcommon0 libxrandr2 xvfb
)
apt-get update
apt-get install -y --no-install-recommends "${packages[@]}"
rm -rf /var/lib/apt/lists/*
EOF

RUN --mount=type=bind,source=docker/packages/gh,target=/tmp/rc-pkg-gh,readonly \
  /tmp/rc-pkg-gh/install.sh

RUN --mount=type=bind,source=docker/packages/docker-cli,target=/tmp/rc-pkg-docker-cli,readonly \
  /tmp/rc-pkg-docker-cli/install.sh

RUN --mount=type=bind,source=docker/packages/corepack,target=/tmp/rc-pkg-corepack,readonly \
  /tmp/rc-pkg-corepack/install.sh

RUN --mount=type=bind,source=docker/packages/lobehub-cli,target=/tmp/rc-pkg-lobehub-cli,readonly \
  /tmp/rc-pkg-lobehub-cli/install.sh

RUN --mount=type=bind,source=docker/packages/agent-browser,target=/tmp/rc-pkg-agent-browser,readonly \
  /tmp/rc-pkg-agent-browser/install.sh

# Configure unprivileged runtime users and home-backed cache directory.
# Keeping caches under /home/agent/.cache keeps pnpm/tool stores on the same
# filesystem as repositories (enabling hardlinks and fast local storage IOPS)
# while kopia archiving already excludes .cache.
RUN <<'EOF'
set -eu
usermod --login agent --home /home/agent --move-home --shell /bin/bash node
groupmod --new-name agent node
groupadd --gid 65532 rc
useradd --uid 65532 --gid 65532 --create-home --shell /bin/bash rc
git config --system --add safe.directory '*'
install -d -m 0700 -o 1000 -g 1000 /home/agent/.cache
install -d -m 0755 -o 1000 -g 1000 /workspace
EOF

# Source the rc-env profile stub that rc-kube writes at Pod start (see
# internal/rckube/shell/activation.go): login shells through /etc/profile.d,
# interactive bash through /etc/bash.bashrc, and sh through ENV, which rc-kube
# sets.
RUN <<'EOF'
set -eu
cat > /etc/profile.d/zz-rc-env.sh <<'PROFILE'
if [ -r /run/rc/env/profile.sh ]; then . /run/rc/env/profile.sh; fi
PROFILE
cat /etc/profile.d/zz-rc-env.sh >> /etc/bash.bashrc
EOF

# Linux runtime Pods run the rc-kube and tini injected by the controller from
# the rc-kube image. The copies below serve tools that invoke the runner image
# directly (for example, rcctl reading logs of a suspended Workspace).
COPY --from=rc-binaries /out/rcctl /usr/local/bin/rcctl
COPY --from=rc-binaries /out/rc-kube /usr/local/bin/rc-kube
COPY --from=tools /out/mise /usr/local/bin/mise
COPY --from=tools /out/proto /usr/local/bin/proto
COPY --from=tools /out/proto-shim /usr/local/bin/proto-shim

ENV SHELL="/bin/bash" \
    XDG_CACHE_HOME="/home/agent/.cache"

USER 1000:1000
RUN <<'EOF'
set -eu
test -w /home/agent/.cache
agent-browser --version
chromium --version
EOF
WORKDIR /workspace

ENTRYPOINT ["rc-kube"]
