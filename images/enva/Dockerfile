# syntax=docker/dockerfile:1.29

# enva image. A WorkspaceSetupJob Pod runs it for the stages that talk to
# the registry, and copies its enva into the user's base image for the
# stage that runs the setup:
#
#   /usr/local/bin/enva install /opt/rc/enva
#   /usr/local/bin/enva prepare|publish ...
#
# /usr/local/libexec/enva holds the static pixi and proto binaries, and a
# CA bundle for them, that builds of pixi and proto overlays use. All
# binaries are static, and the image needs no shell.

# ------------------------------------------------------------------------------
# Stage 1: Build enva
# ------------------------------------------------------------------------------
FROM --platform=$BUILDPLATFORM golang:1.27.4 AS builder

ARG TARGETOS
ARG TARGETARCH

# enva is its own Go module and depends on nothing else in the repository.
WORKDIR /workspace/enva
COPY enva/go.mod enva/go.sum ./
RUN go mod download

COPY enva/ ./
RUN <<'EOF'
set -eu
CGO_ENABLED=0 GOOS="${TARGETOS:-linux}" GOARCH="${TARGETARCH}" \
  go build -trimpath -o /out/enva ./cmd/enva
EOF

# ------------------------------------------------------------------------------
# Stage 2: Download and verify the overlay tools against upstream SHA-256
# ------------------------------------------------------------------------------
FROM --platform=$BUILDPLATFORM debian:bookworm-slim AS overlay-tools-downloader

ARG TARGETARCH
# NOTICE: built overlays are keyed by the digest of these binaries
# (toolsDigest in enva/pkg/builder/overlay.go), so a bump builds new
# overlays. Recheck the pixi shell-hook variables in
# enva/pkg/builder/overlays/pixi and the proto-shim and tools layout
# handling in enva/pkg/builder/overlays/proto when bumping.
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
install -Dm755 /tmp/pixi/pixi /out/tools/pixi

proto_asset="proto_cli-${triple}.tar.xz"
fetch "https://github.com/moonrepo/proto/releases/download/v${PROTO_VERSION}" "${proto_asset}"
mkdir -p /tmp/proto && tar -xJf "/tmp/${proto_asset}" -C /tmp/proto --strip-components=1
install -Dm755 /tmp/proto/proto /out/tools/proto
install -Dm755 /tmp/proto/proto-shim /out/tools/proto-shim
# Overlay builds run in the user's base image, which may have no CA
# certificates for the static pixi and proto binaries.
install -Dm644 /etc/ssl/certs/ca-certificates.crt /out/tools/ca-certificates.crt
EOF


# ------------------------------------------------------------------------------
# Stage 3: Final scratch enva image
# ------------------------------------------------------------------------------
FROM scratch AS enva

LABEL org.opencontainers.image.source="https://github.com/nekomeowww/rc" \
      org.opencontainers.image.title="enva"

COPY --from=builder /out/enva /usr/local/bin/enva
COPY --from=overlay-tools-downloader /out/tools/ /usr/local/libexec/enva/
# The scratch image has no system trust store, and enva reaches registries over
# TLS (resolving base images, pulling Features, pushing). Go reads this path on
# Linux, so the same bundle the overlay tools use serves enva itself.
COPY --from=overlay-tools-downloader /out/tools/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt

USER 65532:65532
ENTRYPOINT ["/usr/local/bin/enva"]
