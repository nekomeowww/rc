# ImageVolume, Nix, and Rootless BuildKit Evidence

> Captured: 2026-11-30
> Scope: Live validation of Kubernetes OCI `ImageVolume`, HAMi DRA GPU PyTorch/Triton/`torch.compile`, Nix `/nix/store` `subPath` mounting, and rootless BuildKit Dev Container Feature compilation.
> Related: [EnvSpec Architecture Design](2026-11-30-envspec-architecture-design.md), [EnvSpec API & Schema Spec](2026-11-30-envspec-api-spec.md)

## 1. Test Environments (Role & Hardware Only)

- **Cluster A (Self-hosted mixed-OS Kubernetes cluster):** Kubernetes `v1.36.3`, Debian 13 Linux nodes (`amd64`, `containerd 2.3.3`), GPU node with RTX 3090 (driver `610.57.04`, CUDA UMD `13.3`, scheduled via HAMi DRA `hami-core-gpu.project-hami.io`), TrueNAS iSCSI CSI with `VolumeSnapshotClass`.
- **Cluster B (Managed AWS EKS cluster):** Kubernetes `v1.37.1`, Amazon Linux 2023 nodes (`amd64`, `containerd 2.3.7`, SELinux enabled), AWS EBS CSI (no `VolumeSnapshot` CRDs / no direct PVC cloning).

All experiments ran in disposable namespaces and were deleted immediately after verification.

## 2. Measured Results

| Experiment | Cluster | Result | Cold / Warm Latency | Key Observation |
| --- | --- | --- | --- | --- |
| **Exp 1A:** Non-root (`uid=1000`, `drop ALL`) `debian:bookworm-slim` + `ImageVolume` (`oci-ml-python:3.13` at `/opt/rc/setups/py`, `ro`) | Cluster A & Cluster B | **PASS on both** | Cluster B: 8s cold / **<1s** warm<br>Cluster A: 14.4s pull / **~1s** warm | Native `ImageVolume` works out-of-the-box on K8s 1.36+ / `containerd >= 2.3` (including AL2023 SELinux). |
| **Exp 1B:** Plain `debian:bookworm-slim` + `ImageVolume` (`oci-ml-pytorch:py3.13-cu13.0-2.10.0`, 5.61 GB) + HAMi DRA RTX 3090 | Cluster A | **PASS** (eager CUDA, Triton JIT, `torch.compile`, `gcc`, `nvcc`) | 4m32s cold pull / **~1s** warm | Eager CUDA matmul succeeded with zero extra env vars; Triton JIT & `torch.compile` passed with `PATH`, `USER`, and writable cache env vars. |
| **Exp 2A:** Plain `debian:bookworm-slim` (`glibc 2.36`, `uid=1000`, `drop ALL`) + `ImageVolume` (`ghcr.io/nixos/nix:latest`, `subPath: nix/store` -> `/nix/store`, `ro`) | Cluster A | **PASS** | 42.2s cold pull (171 MB) / **1.50s** warm | Nix binaries (`glibc 2.44`) ran side-by-side with Debian 12 (`glibc 2.36`) with zero Nix daemon and zero ABI conflict; non-Nix `busybox:1.37` `ImageVolume` failed with `GLIBC_2.38 not found`. |
| **Exp 2B:** Two `ImageVolume`s in one Pod & duplicate `/nix/store` mountPath | Cluster A | **Confirmed** | Two distinct mounts: **1.48s** warm | K8s API immediately rejected duplicate `mountPath: /nix/store` (`must be unique`). |
| **Exp 3:** Rootless `moby/buildkit:v0.33.0-rootless` + `jq` (apt cache mount) + pre-fetched `ghcr.io/devcontainers/features/go:1` (bind-mount) | Cluster A | **PASS** | Cold exec: ~88s<br>Warm solve: **0.4s** / full export **5s** | `go 1.24.2` + `jq 1.6` verified as `uid=1000`; **`LEFTOVERS_FOUND=0`** across all 6 OCI layers. |

## 3. Empirical Gotchas Confirmed

1. **BuildKit rejects Dev Container Feature OCI refs in `llb.Image()` / `COPY --from=`:**
   `encountered unknown type application/vnd.devcontainers; children may not be fetched`.
   Blobs with `application/vnd.devcontainers.layer.v1+tar` and `.tgz` title annotations are **uncompressed POSIX tar**.
2. **Debian `/etc/apt/apt.conf.d/docker-clean`** silently defeats `/var/cache/apt` cache mounts unless removed first.
3. **`ImageVolume` `subPath` rejects absolute symlinks:**
   Mounting `subPath: root/.nix-profile` fails with `ImageVolumeMountFailed: openat root/.nix-profile: path escapes from parent`. Mount real directory `subPath: nix/store` instead.
4. **Hardcoded shebangs (`#!/app/.pixi/envs/default/bin/python3.13`)** break direct CLI scripts (`pip`) when mounted off-prefix; build at the canonical mount path (`/opt/rc/setups/<name>`) or rewrite shebangs.
5. **`torch.compile` (`TorchInductor`) crashes on `uid=1000` without `/etc/passwd`** (`KeyError: getpwuid(): uid not found: 1000`) unless `USER` and `LOGNAME` are set.
6. **Minimal base images without `ca-certificates`** cause `pixi` (`reqwest`) panics and Nix `curl: (60)` TLS failures unless `ca-certificates` or `pkgs.cacert` + `SSL_CERT_FILE` is provided.
7. **Read-only `ImageVolume` bytecode writes** fail with `EROFS` unless `PYTHONPYCACHEPREFIX` (or `PYTHONDONTWRITEBYTECODE=1`) is set.
8. **K8s 1.36+ rootless BuildKit Pod spec:** Use `securityContext.appArmorProfile.type: Unconfined` (not deprecated beta annotations), `seccompProfile.type: Unconfined`, `SETUID`/`SETGID`, `runAsUser: 1000`, `BUILDKITD_FLAGS=--oci-worker-no-process-sandbox`, and explicit `kubernetes.io/os=linux` + `kubernetes.io/arch=amd64` nodeSelectors.

## 4. Reproducible Verification Manifests

### 4.1 `ImageVolume` + HAMi DRA PyTorch / Triton / `torch.compile`

```yaml
apiVersion: v1
kind: Pod
metadata:
  name: exp-imgvol-pytorch
spec:
  restartPolicy: Never
  nodeSelector:
    kubernetes.io/os: linux
    kubernetes.io/arch: amd64
  securityContext:
    runAsNonRoot: true
    runAsUser: 1000
    runAsGroup: 1000
  containers:
    - name: main
      image: debian:bookworm-slim
      command: ["sh", "-ec"]
      args:
        - |
          export PATH="/opt/rc/setups/pytorch/app/.pixi/envs/default/bin:$PATH"
          python3 -c 'import torch; print(torch.__version__, torch.cuda.is_available())'
      env:
        - { name: HOME, value: /tmp }
        - { name: USER, value: agent }
        - { name: LOGNAME, value: agent }
        - { name: XDG_CACHE_HOME, value: /tmp/.cache }
        - { name: PYTHONPYCACHEPREFIX, value: /tmp/pycache }
        - { name: TRITON_CACHE_DIR, value: /tmp/triton-cache }
        - { name: TORCHINDUCTOR_CACHE_DIR, value: /tmp/inductor-cache }
      securityContext:
        allowPrivilegeEscalation: false
        capabilities:
          drop: ["ALL"]
      volumeMounts:
        - name: setup-pytorch
          mountPath: /opt/rc/setups/pytorch
          readOnly: true
  volumes:
    - name: setup-pytorch
      image:
        reference: ghcr.io/nekomeowww/oci-ml-pytorch:py3.13-cu13.0-2.10.0
        pullPolicy: IfNotPresent
```

### 4.2 Nix `/nix/store` `ImageVolume` + `subPath`

```yaml
apiVersion: v1
kind: Pod
metadata:
  name: exp-nix-store
spec:
  restartPolicy: Never
  nodeSelector:
    kubernetes.io/os: linux
    kubernetes.io/arch: amd64
  securityContext:
    runAsNonRoot: true
    runAsUser: 1000
    runAsGroup: 1000
    seccompProfile:
      type: RuntimeDefault
  containers:
    - name: main
      image: public.ecr.aws/docker/library/debian:bookworm-slim
      command: ["sh", "-ec"]
      args:
        - |
          PROFILE=$(ls -d /nix/store/*-root-profile-env | head -n 1)
          CACERT=$(ls /nix/store/*-nss-cacert-*/etc/ssl/certs/ca-bundle.crt | head -n 1)
          export PATH="$PROFILE/bin:$PATH"
          export SSL_CERT_FILE="$CACERT"
          git --version && curl -fsSI https://example.com | head -n 1
      securityContext:
        allowPrivilegeEscalation: false
        capabilities:
          drop: ["ALL"]
      volumeMounts:
        - name: nix-store
          mountPath: /nix/store
          subPath: nix/store
          readOnly: true
  volumes:
    - name: nix-store
      image:
        reference: ghcr.io/nixos/nix:latest
        pullPolicy: IfNotPresent
```

### 4.3 Rootless BuildKit Dev Container Feature Pattern

```dockerfile
# syntax=docker/dockerfile:1.7
# Feature tarball pre-fetched and extracted to build context `features/go/`
FROM public.ecr.aws/docker/library/debian:bookworm-slim

RUN useradd -m -u 1000 -s /bin/bash agent
RUN rm -f /etc/apt/apt.conf.d/docker-clean \
    && echo 'Binary::apt::APT::Keep-Downloaded-Packages "true";' > /etc/apt/apt.conf.d/keep-cache

RUN --mount=type=cache,target=/var/cache/apt,sharing=locked \
    --mount=type=cache,target=/var/lib/apt,sharing=locked \
    apt-get update && apt-get install -y --no-install-recommends jq ca-certificates curl

RUN --mount=type=bind,source=features/go,target=/tmp/build-features/go,rw \
    --mount=type=cache,target=/var/cache/apt,sharing=locked \
    --mount=type=cache,target=/var/lib/apt,sharing=locked \
    cd /tmp/build-features/go \
    && VERSION="1.24.2" INSTALLGOTOOLS="false" \
       _REMOTE_USER="agent" _REMOTE_USER_HOME="/home/agent" \
       _CONTAINER_USER="agent" _CONTAINER_USER_HOME="/home/agent" \
       ./install.sh

ENV GOROOT=/usr/local/go GOPATH=/go PATH=/usr/local/go/bin:/go/bin:$PATH
WORKDIR /workspace
USER 1000:1000
```
