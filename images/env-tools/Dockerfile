# syntax=docker/dockerfile:1.29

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
FROM --platform=$BUILDPLATFORM debian:trixie-slim AS tools-downloader

ARG TARGETARCH

RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates curl xz-utils \
    && rm -rf /var/lib/apt/lists/*

RUN --mount=type=bind,source=images/packages/pixi,target=/tmp/rc-pkg-pixi,readonly \
    OUT_DIR=/out/tools /tmp/rc-pkg-pixi/install.sh

RUN --mount=type=bind,source=images/packages/proto,target=/tmp/rc-pkg-proto,readonly \
    OUT_DIR=/out/tools LIBC=musl /tmp/rc-pkg-proto/install.sh

RUN --mount=type=bind,source=images/packages/mise,target=/tmp/rc-pkg-mise,readonly \
    OUT_DIR=/out/tools LIBC=musl /tmp/rc-pkg-mise/install.sh

# Overlay builds run in the user's base image, which may have no CA
# certificates for the static pixi and proto binaries.
RUN install -Dm644 /etc/ssl/certs/ca-certificates.crt /out/tools/ca-certificates.crt

# ------------------------------------------------------------------------------
# Stage 2: Final scratch env-tools image
# ------------------------------------------------------------------------------
FROM scratch AS env-tools

LABEL org.opencontainers.image.source="https://github.com/nekomeowww/rc" \
      org.opencontainers.image.title="env-tools"

COPY --from=tools-downloader /out/tools/ /opt/rc/env-tools/
