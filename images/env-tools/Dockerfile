# syntax=docker/dockerfile:1.29@sha256:572cebbc2b15e6f84c077742952674889cb63cd5e9b80abdffcbe587b6f19183

# env-tools image. Linux WorkspaceEnvironment build Pods mount it read-only as
# an image volume at /opt/rc/env-tools, selecting that directory with subPath:
#
#   /opt/rc/env-tools/pixi                   builds pixi overlays
#   /opt/rc/env-tools/proto                  builds proto overlays
#   /opt/rc/env-tools/proto-shim             the shim proto links its tools to
#   /opt/rc/env-tools/mise                   installs userSpace tools, builds mise overlays
#   /opt/rc/env-tools/ca-certificates.crt    the CA bundle the tools trust
#
# The layout is enva's builder.DefaultToolsDir. The binaries are static, and
# the image holds nothing else: no shell and no Go binary.

# ------------------------------------------------------------------------------
# Stage 1: Download and verify the tools against upstream SHA-256
# ------------------------------------------------------------------------------
FROM --platform=$BUILDPLATFORM debian:bookworm-slim@sha256:e67eeead736ff7bbe258ef088bff683635c561b1fcfefad0806c1df4ab49ce0e AS tools-downloader

ARG TARGETARCH
# NOTICE: built overlays are keyed by the digest of these binaries
# (toolsDigest in enva/pkg/builder/overlay.go), so a bump builds new
# overlays. Recheck the pixi shell-hook variables in
# enva/pkg/builder/overlays/pixi and the proto-shim and tools layout
# handling in enva/pkg/builder/overlays/proto when bumping.
# renovate: datasource=github-releases depName=prefix-dev/pixi extractVersion=^v(?<version>.*)$
ARG PIXI_VERSION=0.86.0
# renovate: datasource=github-releases depName=moonrepo/proto extractVersion=^v(?<version>.*)$
ARG PROTO_VERSION=0.64.2
# NOTICE: the builder turns `mise env --json` output into the activation of
# userSpace tools and mise overlays (enva/pkg/builder/toolmanagers/misecli), and
# isolates an overlay's config with MISE_CEILING_PATHS and
# MISE_GLOBAL_CONFIG_FILE; recheck both when bumping.
# renovate: datasource=github-releases depName=jdx/mise extractVersion=^v(?<version>.*)$
ARG MISE_VERSION=2026.12.3

RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates curl xz-utils \
    && rm -rf /var/lib/apt/lists/*

RUN <<'EOF'
set -eu
case "${TARGETARCH}" in
  amd64) triple=x86_64-unknown-linux-musl mise_arch=x64 ;;
  arm64) triple=aarch64-unknown-linux-musl mise_arch=arm64 ;;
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
# mise publishes one checksum list per release instead of a file per asset.
# Reference: https://mise.jdx.dev/installing-mise.html#github-releases
mise_url="https://github.com/jdx/mise/releases/download/v${MISE_VERSION}"
mise_asset="mise-v${MISE_VERSION}-linux-${mise_arch}-musl.tar.gz"
curl -fsSL --retry 5 --retry-all-errors -o "/tmp/${mise_asset}" "${mise_url}/${mise_asset}"
sha256="$(curl -fsSL --retry 5 --retry-all-errors "${mise_url}/SHASUMS256.txt" | awk -v asset="./${mise_asset}" '$2 == asset { print $1; exit }')"
test -n "${sha256}"
echo "${sha256}  /tmp/${mise_asset}" | sha256sum --check --strict
mkdir -p /tmp/mise && tar -xzf "/tmp/${mise_asset}" -C /tmp/mise
install -Dm755 /tmp/mise/mise/bin/mise /out/tools/mise
# Overlay builds run in the user's base image, which may have no CA
# certificates for the static pixi and proto binaries.
install -Dm644 /etc/ssl/certs/ca-certificates.crt /out/tools/ca-certificates.crt
EOF

# ------------------------------------------------------------------------------
# Stage 2: Final scratch env-tools image
# ------------------------------------------------------------------------------
FROM scratch AS env-tools

LABEL org.opencontainers.image.source="https://github.com/nekomeowww/rc" \
      org.opencontainers.image.title="env-tools"

COPY --from=tools-downloader /out/tools/ /opt/rc/env-tools/
