# syntax=docker/dockerfile:1.29

# Rootless x86sim Apple simulator runtime image for rc Device Pods.
#
# License boundary: x86sim is GPLv3 while rc is Apache-2.0. This image packages
# the upstream x86sim release as an external container runtime crossed only via
# the process boundary (the rc-kube device Module -> /opt/x86sim/AppRun). Apple
# simulator runtime assets (applesim / devicemodels) are NOT bundled here; mount
# them at runtime as read-only OCI ImageVolumes via DeviceDefinition.spec.assets.

# ------------------------------------------------------------------------------
# Stage 1: Download, verify, and extract the upstream x86sim AppImage without FUSE
# ------------------------------------------------------------------------------
# renovate: datasource=github-releases depName=x86sim/x86sim extractVersion=^v(?<version>.*)$
ARG X86SIM_VERSION=0.18.0

FROM --platform=$BUILDPLATFORM debian:trixie-slim AS x86sim-extract

ARG X86SIM_VERSION
ARG X86SIM_SHA256=""
ARG X86SIM_DOWNLOAD_URL=""

RUN apt-get update \
    && apt-get install -y --no-install-recommends \
        binutils \
        ca-certificates \
        curl \
        squashfs-tools \
    && rm -rf /var/lib/apt/lists/*

RUN <<'EOF'
set -eu
asset="x86sim-${X86SIM_VERSION}-x86_64.AppImage"
release_base="https://github.com/x86sim/x86sim/releases/download/v${X86SIM_VERSION}"
url="${X86SIM_DOWNLOAD_URL:-${release_base}/${asset}}"
curl -fsSL --retry 5 --retry-delay 2 --retry-all-errors -o /tmp/x86sim.AppImage "${url}"

expected_sha256="${X86SIM_SHA256}"
if [ -z "${expected_sha256}" ]; then
  curl -fsSL --retry 5 --retry-delay 2 --retry-all-errors -o /tmp/SHA256SUMS "${release_base}/SHA256SUMS"
  expected_sha256="$(awk -v file="${asset}" '$2 == file { print $1; exit }' /tmp/SHA256SUMS)"
  rm -f /tmp/SHA256SUMS
  if ! printf '%s\n' "${expected_sha256}" | grep -Eq '^[0-9a-f]{64}$'; then
    echo "failed to resolve SHA-256 for ${asset} from ${release_base}/SHA256SUMS" >&2
    exit 1
  fi
fi
echo "${expected_sha256}  /tmp/x86sim.AppImage" | sha256sum --check --strict

# Type 2 AppImages store the SquashFS payload immediately after the ELF section
# header table (e_shoff + e_shnum * e_shentsize). Extracting with unsquashfs
# avoids requiring FUSE or x86_64 emulation during cross-arch builds.
eval "$(readelf -h /tmp/x86sim.AppImage | awk '
  /Start of section headers:/ { printf "shoff=%s\n", $5 }
  /Size of section headers:/  { printf "shentsize=%s\n", $5 }
  /Number of section headers:/ { printf "shnum=%s\n", $5 }
')"
offset=$((shoff + shnum * shentsize))
magic="$(dd if=/tmp/x86sim.AppImage bs=1 skip="${offset}" count=4 2>/dev/null)"
if [ "${magic}" != "hsqs" ]; then
  echo "unexpected AppImage payload magic at offset ${offset}: ${magic}" >&2
  exit 1
fi

unsquashfs -no-xattrs -o "${offset}" -d /opt/x86sim /tmp/x86sim.AppImage
chmod -R a+rX /opt/x86sim
chmod 0755 /opt/x86sim/AppRun
test -x /opt/x86sim/AppRun
rm -f /tmp/x86sim.AppImage
EOF

# ------------------------------------------------------------------------------
# Stage 2: Final rootless x86sim Device runtime image (linux/amd64 only)
# ------------------------------------------------------------------------------
FROM debian:trixie-slim AS device-x86sim

ARG TARGETARCH
ARG X86SIM_VERSION

LABEL org.opencontainers.image.source="https://github.com/nekomeowww/rc" \
      org.opencontainers.image.title="rc Device x86sim runtime" \
      org.opencontainers.image.version="${X86SIM_VERSION}"

RUN <<'EOF'
set -eu
if [ "${TARGETARCH:-}" != "amd64" ]; then
  echo "device-x86sim only supports linux/amd64 (got TARGETARCH=${TARGETARCH:-unset})" >&2
  exit 1
fi
EOF

RUN bash -eu <<'EOF'
packages=(
  ca-certificates
  curl
  file
  iproute2
  libegl1
  libgl1
  libgles2
  libglvnd0
  libglx0
  libvulkan1
  mesa-vulkan-drivers
  netcat-openbsd
  pciutils
  procps
  tar
  vulkan-tools
  xz-utils
)
apt-get update
apt-get install -y --no-install-recommends "${packages[@]}"
rm -rf /var/lib/apt/lists/*
EOF

COPY --from=x86sim-extract /opt/x86sim /opt/x86sim

RUN <<'EOF'
set -eu
groupadd --gid 1000 sim
useradd --uid 1000 --gid 1000 --home-dir /var/lib/rc-device --no-create-home --shell /bin/bash sim
install -d -m 0755 -o 1000 -g 1000 \
  /var/lib/rc-device \
  /var/lib/rc-device/x86sim \
  /var/lib/rc-device/cache \
  /var/lib/rc-device/cache/x86sim
ln -sfn /opt/x86sim/AppRun /usr/local/bin/x86sim
EOF

# Point x86sim state and AOT caches at /var/lib/rc-device so rc's per-Device
# persistent state PVC retains translated binaries and simulator data across
# suspend/resume cycles.
ENV HOME="/var/lib/rc-device" \
    XDG_DATA_HOME="/var/lib/rc-device" \
    XDG_CACHE_HOME="/var/lib/rc-device/cache" \
    X86SIM_DATA="/var/lib/rc-device/x86sim" \
    X86SIM_CACHE="/var/lib/rc-device/cache/x86sim" \
    X86SIM_DARLING_MODE="nonroot"

USER 1000:1000
WORKDIR /var/lib/rc-device

# Default x86sim interactive display and input stream port.
EXPOSE 7380

ENTRYPOINT ["/opt/x86sim/AppRun"]
CMD ["version"]
