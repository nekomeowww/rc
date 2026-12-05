# syntax=docker/dockerfile:1.29@sha256:572cebbc2b15e6f84c077742952674889cb63cd5e9b80abdffcbe587b6f19183

# rc-kube image. The controller runs it as the first init container of every
# Linux Workspace and WorkspaceEnvironment runtime Pod:
#
#   /usr/local/bin/rc-kube install /opt/rc/bin
#
# The install command copies rc-kube and the tini next to it into an emptyDir.
# The runtime container then runs that rc-kube, so it always has the version of
# the controller, whatever the Workspace image holds. Both binaries are static,
# and the image needs no shell.

# ------------------------------------------------------------------------------
# Stage 1: Build rc-kube binary
# ------------------------------------------------------------------------------
FROM --platform=$BUILDPLATFORM golang:1.27.4@sha256:6c84d962396dfb090cedb41e7ec9e9f979888641bb159a317a2bcb11c4f99bd5 AS builder

ARG TARGETOS
ARG TARGETARCH
ARG VERSION=""

WORKDIR /workspace
COPY go.mod go.sum ./
# rc requires the enva module through a replace directive.
COPY enva/go.mod enva/go.sum ./enva/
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
FROM --platform=$BUILDPLATFORM debian:bookworm-slim@sha256:e67eeead736ff7bbe258ef088bff683635c561b1fcfefad0806c1df4ab49ce0e AS tini-downloader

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
# Stage 3: Final scratch rc-kube image
# ------------------------------------------------------------------------------
FROM scratch AS rc-kube

LABEL org.opencontainers.image.source="https://github.com/nekomeowww/rc" \
      org.opencontainers.image.title="rc-kube"

COPY --from=builder /out/rc-kube /usr/local/bin/rc-kube
COPY --from=tini-downloader /out/tini /usr/local/bin/tini

USER 65532:65532
ENTRYPOINT ["/usr/local/bin/rc-kube"]
