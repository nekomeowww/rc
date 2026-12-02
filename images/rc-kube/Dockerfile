# syntax=docker/dockerfile:1.29

# rc-kube image. The controller runs it as the first init container of every
# Linux Workspace and WorkspaceEnvironment runtime Pod:
#
#   /usr/local/bin/rc-kube install /opt/rc/bin
#
# The install command copies rc-kube and the tini next to it into an emptyDir.
# The runtime container then runs that rc-kube, so it always has the version of
# the controller, whatever the Workspace image holds. Both binaries are static,
# and the image needs no shell.
#
# /usr/local/libexec/rc holds the static pixi and proto binaries, and a CA
# bundle for them, that WorkspaceSetupJob builds of pixi and proto overlays
# copy into their work dir. `rc-kube install` does not copy them into runtime
# Pods.

# ------------------------------------------------------------------------------
# Stage 1: Build rc-kube binary
# ------------------------------------------------------------------------------
FROM --platform=$BUILDPLATFORM golang:1.27.4 AS builder

ARG TARGETOS
ARG TARGETARCH
ARG VERSION=""

WORKDIR /workspace
COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN <<'EOF'
set -eu
CGO_ENABLED=0 GOOS="${TARGETOS:-linux}" GOARCH="${TARGETARCH}" \
  go build -trimpath \
    -ldflags "-X github.com/nekomeowww/rc/internal/version.Version=${VERSION}" \
    -o /out/rc-kube ./cmd/rc-kube
EOF

# ------------------------------------------------------------------------------
# Stage 2: Download and verify tini against upstream SHA-256
# ------------------------------------------------------------------------------
FROM --platform=$BUILDPLATFORM debian:bookworm-slim AS tini-downloader

ARG TARGETARCH
# renovate: datasource=github-releases depName=krallin/tini extractVersion=^v(?<version>.*)$
ARG TINI_VERSION=0.19.0

RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates curl \
    && rm -rf /var/lib/apt/lists/*

RUN <<'EOF'
set -eu
case "${TARGETARCH}" in
  amd64|arm64) ;;
  *)
    echo "Unsupported target architecture: ${TARGETARCH}" >&2
    exit 1
    ;;
esac

tini_base="https://github.com/krallin/tini/releases/download/v${TINI_VERSION}"
tini_asset="tini-static-${TARGETARCH}"

curl -fsSLo /tmp/tini "${tini_base}/${tini_asset}"
tini_sha256="$(curl -fsSL "${tini_base}/${tini_asset}.sha256sum" | awk '{ print $1; exit }')"
test -n "${tini_sha256}"
echo "${tini_sha256}  /tmp/tini" | sha256sum --check --strict
install -Dm755 /tmp/tini /out/tini
rm -f /tmp/tini
EOF

# ------------------------------------------------------------------------------
# Stage 3: Download and verify the overlay tools against upstream SHA-256
# ------------------------------------------------------------------------------
FROM --platform=$BUILDPLATFORM debian:bookworm-slim AS overlay-tools-downloader

ARG TARGETARCH
# renovate: datasource=github-releases depName=prefix-dev/pixi extractVersion=^v(?<version>.*)$
ARG PIXI_VERSION=0.85.0
# renovate: datasource=github-releases depName=moonrepo/proto extractVersion=^v(?<version>.*)$
ARG PROTO_VERSION=0.64.1

RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates curl xz-utils \
    && rm -rf /var/lib/apt/lists/*

RUN <<'EOF'
set -eu
case "${TARGETARCH}" in
  amd64) triple=x86_64-unknown-linux-musl ;;
  arm64) triple=aarch64-unknown-linux-musl ;;
  *)
    echo "Unsupported target architecture: ${TARGETARCH}" >&2
    exit 1
    ;;
esac

fetch() {
  curl -fsSL --retry 5 --retry-all-errors -o "/tmp/$2" "$1/$2"
  sha256="$(curl -fsSL --retry 5 --retry-all-errors "$1/$2.sha256" | awk '{ print $1; exit }')"
  test -n "${sha256}"
  echo "${sha256}  /tmp/$2" | sha256sum --check --strict
}

pixi_asset="pixi-${triple}.tar.gz"
fetch "https://github.com/prefix-dev/pixi/releases/download/v${PIXI_VERSION}" "${pixi_asset}"
mkdir -p /tmp/pixi && tar -xzf "/tmp/${pixi_asset}" -C /tmp/pixi
install -Dm755 /tmp/pixi/pixi /out/pixi

proto_asset="proto_cli-${triple}.tar.xz"
fetch "https://github.com/moonrepo/proto/releases/download/v${PROTO_VERSION}" "${proto_asset}"
mkdir -p /tmp/proto && tar -xJf "/tmp/${proto_asset}" -C /tmp/proto --strip-components=1
install -Dm755 /tmp/proto/proto /out/proto
install -Dm755 /tmp/proto/proto-shim /out/proto-shim
# Overlay builds run in the user's base image, which may have no CA
# certificates for the static pixi and proto binaries.
install -Dm644 /etc/ssl/certs/ca-certificates.crt /out/ca-certificates.crt
EOF

# ------------------------------------------------------------------------------
# Stage 4: Final scratch rc-kube image
# ------------------------------------------------------------------------------
FROM scratch AS rc-kube

LABEL org.opencontainers.image.source="https://github.com/nekomeowww/rc" \
      org.opencontainers.image.title="rc-kube"

COPY --from=builder /out/rc-kube /usr/local/bin/rc-kube
COPY --from=tini-downloader /out/tini /usr/local/bin/tini
COPY --from=overlay-tools-downloader /out/ /usr/local/libexec/rc/

USER 65532:65532
ENTRYPOINT ["/usr/local/bin/rc-kube"]
