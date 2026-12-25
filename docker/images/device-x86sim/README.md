# x86sim Device runtime image

This directory packages the rootless [`x86sim`](https://github.com/x86sim/x86sim)
runtime image used by `rc` `Device` Pods configured with `driver.x86Sim`.

## License and asset boundaries

- **`x86sim` is GPLv3** while `rc` is Apache-2.0. The image downloads and
  unpacks the upstream `x86sim` release at build time so `x86sim` runs strictly
  across the process boundary (the `rc-kube` `device` Module -> `/opt/x86sim/AppRun`)
  and is never linked into `rc`.
- **Apple simulator runtime assets are not included.** Mount `applesim` and
  `devicemodels` at runtime as read-only OCI `ImageVolume`s via
  `DeviceDefinition.spec.assets`.

## What the image provides

- Pre-extracted upstream `x86sim` AppImage at `/opt/x86sim/AppRun` (and
  `/usr/local/bin/x86sim`), requiring no FUSE inside the Pod and matching
  `X86SimDriver`'s default binary search path.
- Vulkan/GL/Mesa userspace libraries (`libvulkan1`, `mesa-vulkan-drivers`,
  `libglvnd0`, `vulkan-tools`) for hardware Metal-over-Vulkan when a GPU is
  attached via Kubernetes DRA or extended resources.
- Unprivileged `sim` user (`1000:1000`) compatible with
  `securityContext.runAsNonRoot: true`, `allowPrivilegeEscalation: false`, and
  `capabilities.drop: ["ALL"]`.
- `X86SIM_DATA=/var/lib/rc-device/x86sim`,
  `X86SIM_CACHE=/var/lib/rc-device/cache/x86sim`, and
  `X86SIM_DARLING_MODE=nonroot` so simulator state and AOT caches persist on
  `rc`'s per-Device PVC mounted at `/var/lib/rc-device`.
- Target platform: **`linux/amd64` only** (upstream `x86sim` publishes `x86_64`
  AppImages).

## Local build and smoke test

Build and load locally with Docker Buildx (cross-arch extraction uses
`unsquashfs` on `$BUILDPLATFORM`, so building on Apple Silicon does not require
FUSE or x86_64 emulation during extraction):

```bash
docker buildx build \
  --platform linux/amd64 \
  -f docker/images/device-x86sim/Dockerfile \
  --tag test.$(id -un).local/nekomeowww/rc/device-x86sim:0.18.0 \
  --load \
  docker/images/device-x86sim
```

Verify the loaded image:

```bash
docker run --rm --platform linux/amd64 \
  test.$(id -un).local/nekomeowww/rc/device-x86sim:0.18.0 \
  version
```

Build and push to a private registry:

```bash
docker buildx build \
  --platform linux/amd64 \
  -f docker/images/device-x86sim/Dockerfile \
  --tag registry.example.com/rc/device-x86sim:0.18.0 \
  --push \
  docker/images/device-x86sim
```

Or via `Makefile`:

```bash
make docker-build-device-x86sim DEVICE_X86SIM_IMG=registry.example.com/rc/device-x86sim:0.18.0
make docker-push-device-x86sim DEVICE_X86SIM_IMG=registry.example.com/rc/device-x86sim:0.18.0
```

Override the upstream version or pin an explicit checksum (by default the
Dockerfile fetches and verifies against the upstream release `SHA256SUMS`):

```bash
docker buildx build \
  --platform linux/amd64 \
  --build-arg X86SIM_VERSION=0.18.0 \
  --build-arg X86SIM_SHA256=64bc07a8d1a887876b0814e8fee9350ed1f80aa4d06b5284c179dc64f74247bc \
  -f docker/images/device-x86sim/Dockerfile \
  --tag registry.example.com/rc/device-x86sim:0.18.0 \
  --push \
  docker/images/device-x86sim
```

Release CI (`release-images.yaml`, `extra` set) publishes `linux/amd64` images
to `ghcr.io/nekomeowww/rc/device-x86sim`.

## Packaging Apple simulator assets as an OCI ImageVolume

`DeviceDefinition.spec.assets` mounts read-only OCI `ImageVolume`s (`KEP-4639`).
Package extracted `applesim/` and `devicemodels/` directories from a local Xcode
toolchain into a `FROM scratch` OCI image in a separate private build directory:

```dockerfile
# syntax=docker/dockerfile:1.29
FROM scratch
COPY applesim /applesim
COPY devicemodels /devicemodels
```

```bash
docker buildx build \
  --platform linux/amd64 \
  --tag registry.example.com/apple/applesim:<ios-version>-<build> \
  --push \
  /path/to/staged-assets
```

Reference both the runtime image and asset image in your `DeviceDefinition`
(see `config/samples/devices_v1alpha1_devicedefinition.yaml`).
