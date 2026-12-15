# syntax=docker/dockerfile:1.29

# block-archive image. Standalone native runc archive/restore Jobs run it to
# stream allocated ext4 blocks directly between raw Block PVCs and S3 using
# e2fsck, partclone.ext4, multi-core zstd, and the AWS CLI.

FROM debian:bookworm-slim

LABEL org.opencontainers.image.source="https://github.com/nekomeowww/rc" \
      org.opencontainers.image.title="block-archive"

RUN apt-get update \
    && apt-get install -y --no-install-recommends \
        awscli \
        ca-certificates \
        e2fsprogs \
        partclone \
        zstd \
    && rm -rf /var/lib/apt/lists/*
