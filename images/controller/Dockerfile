# syntax=docker/dockerfile:1.29@sha256:572cebbc2b15e6f84c077742952674889cb63cd5e9b80abdffcbe587b6f19183

# ------------------------------------------------------------------------------
# Stage 1: Build controller manager binary
# ------------------------------------------------------------------------------
FROM --platform=$BUILDPLATFORM golang:1.27.4@sha256:6c84d962396dfb090cedb41e7ec9e9f979888641bb159a317a2bcb11c4f99bd5 AS builder

ARG TARGETOS
ARG TARGETARCH
# The release version. The manager uses it to select the rc-kube image of the
# same version.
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
    -o /out/manager ./cmd/main.go
EOF

# ------------------------------------------------------------------------------
# Stage 2: Final distroless controller image
# ------------------------------------------------------------------------------
FROM gcr.io/distroless/static:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5 AS controller

LABEL org.opencontainers.image.source="https://github.com/nekomeowww/rc" \
      org.opencontainers.image.title="rc controller"

WORKDIR /
COPY --from=builder /out/manager /manager

USER 65532:65532
ENTRYPOINT ["/manager"]
