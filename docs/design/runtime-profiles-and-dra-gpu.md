# Runtime Profiles, Sysbox DinD, and Kubernetes DRA GPU Support

## Context

`rc` originally assumed a narrow set of runtime pairings:

- Docker-in-Docker (`docker.enabled: true`) meant a single cluster-wide `docker.runtimeClass` (typically Kata CLH) running a `privileged: true` sidecar with optional raw `Block` volumes.
- GPU allocation (`spec.gpu`) meant Kubernetes extended resources (`nvidia.com/gpu`, `nvidia.com/gpumem`, `nvidia.com/gpucores`), which are incompatible with Kubernetes Dynamic Resource Allocation (DRA) drivers such as `hami-dra` or `k8s-dra-driver-gpu`.
- Runtime-specific behavior (`kata*` resize rebuilds, LXCFS disabling, Block volume gating) was scattered across controllers and Pod builders via ad-hoc string checks.

Supporting `runc`, `gvisor`, `sysbox-runc` (unprivileged user-namespace DinD + host-kernel GPU sharing), and `kata-*` (microVM DinD + `Block` volumes) in the same cluster requires separating **Workspace intent**, **RuntimeClass capabilities**, and **Kubernetes resource lifecycle**.

---

## Architecture Overview

```mermaid
flowchart LR
    WS["Workspace.spec + ManagerConfig<br/>(DinD, GPU, ResourceClaims, Storage, DataPlane)"] --> Route["1. Defaults & CEL Rules<br/>(select RuntimeClass, Storage, DinD)"]
    Route --> Profile["2. RuntimeProfile Matrix<br/>(built-in defaults + managerConfig overrides)"]
    Profile --> Plan["3. Compatibility & Pod Plan<br/>(validate capabilities; fail fast with Degraded)"]
    Plan --> Build["4. Builders & pkg/k8s/*<br/>(Pod, PVC, ResourceClaimTemplate — zero runtime sniffing)"]
```

---

## 1. `pkg/k8s/` Packaging Strategy

Keep cohesive, zero-`internal/` capability subpackages under `pkg/k8s/` and add thin convenience facades (`corev1x`, `metav1x`) for common builders:

| Package | Responsibility |
| --- | --- |
| `pkg/k8s/resourceclaim` *(new)* | Pure DRA helpers: deterministic `ResourceClaimTemplate` construction from GPU specs, semantic spec hashing (`<ws>-gpu-<hash8>`), `PodResourceClaim` & container `ResourceClaim` merging, and template reconciliation/GC helpers |
| `pkg/k8s/podresize` *(updated)* | Preserves `ResourceRequirements.Claims` across `NonResizableResources` and `ResizableOnlyResources` so Pod-level CPU/memory resize never drops DRA claims |
| `pkg/k8s/corev1x` *(new, thin facade)* | Ergonomic, nil-safe builders and accessors for `corev1` primitives (Container/Pod resources, SecurityContext, Volume/VolumeMount, EnvVar) delegating to domain subpackages |
| `pkg/k8s/metav1x` *(new, thin facade)* | Ergonomic `metav1` helpers (controller `OwnerReference` wiring, label/annotation merge, delegating condition helpers to `pkg/k8s/conditions`) |

---

## 2. `RuntimeProfile` Capability Matrix

Replace scattered `strings.HasPrefix(rc, "kata")` checks and the single `docker.runtimeClass` constraint with a data-driven `RuntimeProfile`.

### Built-in Defaults

| Pattern | `hostUsers` | `dind` | `blockVolumes` | `inPlaceResize` | `gpu` | `spiffeTransport` | `lxcfs` |
| --- | :---: | :---: | :---: | :---: | :---: | :---: | :---: |
| `kata-*` | `nil` (host) | `privileged` | `true` | `false` | `vfio` | `pcr-only` | `false` |
| `sysbox-*` | `false` | `unprivileged` | `false` | `true` | `host-device` | `csi-or-pcr` | `false` |
| `gvisor*` | `nil` (host) | `none` | `false` | `true` | `nvproxy`[^gvisor-nvproxy] | `csi-or-pcr` | `false` |
| `""` (`runc`) | `nil` (host) | `unsafe-privileged`[^unsafe] | `false` | `true` | `host-device` | `csi-or-pcr` | `true` |

[^unsafe]: Only permitted when `docker.allowUnsafeDefaultRuntime: true`.
[^gvisor-nvproxy]: gVisor supports NVIDIA CUDA compute via Sentry `nvproxy` (`--nvproxy` on `runsc`) using host-injected `/dev/nvidia*` devices (extended resources or DRA). It does not support DinD or DRM/KMS (`/dev/dri/renderD*`) hardware display rendering. Operators whose `runsc` nodes do not enable `--nvproxy` can override `gpu: none` in `runtimeProfiles`.

`gpu` capability modes:

- **`host-device`**: Direct host `/dev/nvidia*` and `/dev/dri/*` injection (extended resources or DRA, including HAMi slicing and Sway EGL/Vulkan hardware rendering).
- **`nvproxy`**: gVisor Sentry NVIDIA ioctl proxy (`runsc --nvproxy`); supports CUDA compute via extended resources or DRA, without DinD or DRM/KMS display rendering.
- **`vfio`**: PCIe VFIO / mdev passthrough into a microVM (`kata-*`); requires a VFIO-capable DRA driver (not host-device HAMi slicing).
- **`none`**: GPU allocation rejected at Plan time.

### `rc-manager-config` Overrides & Backward Compatibility

- Add optional `runtimeProfiles` map in `config.rc.ayaka.io/v1alpha1` keyed by RuntimeClass name or glob pattern, allowing operators to override capabilities and per-profile `nodeSelector` / `tolerations`.
- Legacy `docker.runtimeClass`, `docker.nodeSelector`, and `docker.tolerations` remain fully supported and map onto the corresponding profile when `runtimeProfiles` is omitted.
- **Explicit routing & fail-fast validation**:
  - Expose `workspace.hasGPU` and `workspace.hasResourceClaims` in `defaults.rules` / `rollouts` CEL `when` contexts so operators can route GPU/DRA Workspaces to `sysbox-runc` + `Filesystem` while keeping default DinD Workspaces on `kata-*` + `Block`.
  - If the resolved `RuntimeProfile` cannot satisfy the Workspace's requirements (for example `sysbox-runc` + `volumeMode: Block`, `gvisor` + `docker.enabled: true`, or `kata-*` + `host-device` GPU without VFIO), reconciliation sets `Degraded=True` (`reason: IncompatibleRuntimeCapabilities`) instead of creating a Pod doomed to fail.
- **Builder decoupling**: `internal/runtime/platform/` receives resolved booleans/enums on `WorkspacePodIntent` (`HostUsers`, `DockerPrivileged`, `HomeBlockVolume`, `PodResourceClaims`, `ContainerResourceClaims`) and performs zero RuntimeClass name sniffing.

---

## 3. GPU & Generic Kubernetes DRA (`ResourceClaim`)

### Workspace CRD (`WorkspaceSpec`)

Support both the concise GPU abstraction and generic DRA passthrough:

1. **`spec.gpu` (existing, extended)**:
   - Keeps `count`, `memory`, `cores`; adds optional `deviceClassName` override.
   - Controlled cluster-wide via `rc-manager-config`:
     ```yaml
     gpu:
       mode: extended # "extended" (default) or "dra"
       dra:
         deviceClassName: hami-core-gpu.project-hami.io
         memoryCapacityKey: memory
         coresCapacityKey: cores
     ```
   - In `dra` mode, `spec.gpu` synthesizes a reserved Pod claim named `rc-gpu` backed by an auto-managed `ResourceClaimTemplate`.
2. **`spec.resourceClaims` (new)**:
   - Allows attaching arbitrary Kubernetes DRA `PodResourceClaim` entries (`name`, `resourceClaimName`, or `resourceClaimTemplateName`) directly to a Workspace.
   - Rejects user claims named `rc-gpu` when `spec.gpu` is also active in `dra` mode.

### `ResourceClaimTemplate` Lifecycle (`pkg/k8s/resourceclaim`)

- **Naming & ownership**: Auto-generated templates are named `<workspace>-gpu-<hash8>` (from a canonical hash of the resolved DRA request spec) and carry a controller `OwnerReference` to the `Workspace`.
- **Create / update**: Because `ResourceClaimTemplate.spec` is immutable in Kubernetes, changing `spec.gpu` computes a new `<hash8>`, creates the new template, updates the Pod topology hash to rebuild the Pod referencing the new template, and garbage-collects unreferenced stale templates owned by the Workspace once the Pod has rolled over.
- **Suspend / wake**: Suspending a Workspace deletes its runtime Pod; Kubernetes immediately garbage-collects the template-derived `ResourceClaim`, releasing the GPU slice for other Workspaces. The `ResourceClaimTemplate` itself is retained so waking the Workspace avoids extra template recreation.
- **Delete**: Deleting the Workspace cascades template deletion via `OwnerReference`.

### Container Claim Fan-Out

- All resolved claims (`rc-gpu` + `spec.resourceClaims`) are attached to `rc-kube`.
- Whenever DinD (`docker.enabled: true`) is enabled, **all resolved claims are also attached to the `docker` sidecar** so nested containers can consume the same allocated devices.

---

## 4. Interactions with Core `rc` Subsystems

### `PodLevelResources` & In-Place Resize

- `pod.Spec.Resources` holds resizable `cpu`/`memory` only; `rc-kube` retains non-resizable extended resources and `Resources.Claims`.
- `pkg/k8s/podresize` preserves `Claims` when constructing filtered `ResourceRequirements`.
- `workspaceTopologyHash` includes the canonical DRA claim list so GPU/claim changes trigger Pod rebuilds while same-QoS CPU/memory changes continue using `pods/resize` on runtimes with `inPlaceResize: true` (`runc`, `gvisor`, `sysbox-runc`).

### `WorkspaceWarmPool`

- **Fix RuntimeClass matching**: `warmPodMatchesWorkspace` must compare effective `RuntimeClassName` so mixed Kata/Sysbox/runc clusters never adopt a warm Pod from the wrong runtime.
- **Sysbox warm pools**: Pre-warmed `sysbox-runc` Pods (including unprivileged DinD and post-claim in-place resize) are fully supported.
- **GPU / DRA cold-start invariant**: Any Workspace with `spec.gpu != nil` or `len(spec.resourceClaims) > 0` always bypasses `WorkspaceWarmPool` and cold-starts (DRA claims are immutable on Pods and warm Pods must not hold idle GPUs).

### Nested DinD `--gpus all` & HAMi Enforcement (`rc-kube docker-lazy`)

- Docker 29 resolves `--gpus` natively via CDI (`/etc/cdi/*.yaml`).
- Before starting `dockerd`, `rc-kube docker-lazy` checks for `/dev/nvidia0` inside the `docker` sidecar. When present, it generates `/etc/cdi/nvidia.yaml` containing:
  - `/dev/nvidia*` and `/dev/dri/*` device nodes
  - Host-injected NVIDIA user-space libraries (`libcuda.so*`, `libnvidia-ml.so*`, EGL/Vulkan ICDs)
  - When HAMi is detected (`/usr/local/vgpu` and `/etc/ld.so.preload` / `CUDA_DEVICE_*`), mounts `/usr/local/vgpu` + `/etc/ld.so.preload` and propagates `CUDA_DEVICE_*` environment variables into the CDI spec so nested `docker run --gpus all` containers cannot bypass HAMi VRAM or SM core limits.

### `runner-wayland` Sway Hardware Rendering

- Update `docker/images/runner-wayland/rootfs/usr/local/libexec/rc-wayland/sway` to:
  1. Respect an explicit `WLR_RENDERER` environment override;
  2. Scan `/dev/dri/renderD*` with a readability check (`test -r`) instead of only `test -e /dev/dri/renderD128`, falling back cleanly to `pixman` if no readable DRM render node is present.

---

## 5. End-to-End Decision Walkthroughs (`ManagerConfig` × `Workspace CR`)

Every reconciliation passes through the same 4-stage pipeline:

1. **Defaults & CEL Routing**: Merge `Workspace.spec` ← `defaults.rules[]` (matching `workspace.hasGPU`, `workspace.hasResourceClaims`, namespace, labels) ← `defaults.workspace` → resolves `runtimeClassName`, `storage.volumeMode`, `docker.enabled`, `warmPoolRef`.
2. **RuntimeProfile Lookup**: Resolve `RuntimeProfile` from `managerConfig.runtimeProfiles` (exact/glob match) falling back to built-in defaults.
3. **Compatibility Validation**:
   - `docker.enabled == true` requires `profile.dind != none` (and `allowUnsafeDefaultRuntime` if `unsafe-privileged`).
   - `homeVolumeMode == Block` or `dockerStorageVolumeMode == block` requires `profile.blockVolumes == true`.
   - `spec.gpu != nil` requires `profile.gpu != none`, and when `gpu.mode == dra` with a host-device driver (e.g. `hami-core-gpu`), requires `profile.gpu` in `{host-device, nvproxy}` (whereas `vfio` requires a VFIO driver).
   - `spec.dataPlane.enabled == true` with `profile.spiffeTransport == pcr-only` requires `dataPlane.podCertificateSigner != ""`.
   - Any violation sets `Degraded=True` (`IncompatibleRuntimeCapabilities`) and stops before creating a Pod.
4. **Build & Execute**: Emit PVC(s), `ResourceClaimTemplate` (if `gpu.mode == dra`), and Pod (`hostUsers`, `docker` sidecar privilege, `PodLevelResources`, `Claims`, SPIFFE volume).

### Concrete Scenarios

#### Scenario A: Mixed Kata + Sysbox Cluster, Plain Workspace (`spec: {}`)
- **`rc-manager-config`**: Default `kata-clh-runtime-rs` + `Block` PVC + `docker.enabled: true` + `dataPlane.podCertificateSigner: spiffe.io/spire`; `defaults.rules` routes `workspace.hasGPU` to `sysbox-runc` + `Filesystem`.
- **Pipeline**: `hasGPU == false` → stays on `kata-clh-runtime-rs` (`dind: privileged`, `blockVolumes: true`, `inPlaceResize: false`, `spiffeTransport: pcr-only`).
- **Generated K8s objects**: `Block` Home PVC + `Block` ephemeral Docker PVC + Kata Pod (`privileged: true` `docker` sidecar, `PodLevelResources`, `PodCertificate` volume, no `ResourceClaimTemplate`).
- **Runtime capabilities**:
  - ✅ VM-level kernel isolation, DinD (`overlay2` on `virtio-blk`), `docker.lazy`, SPIFFE Data Plane (`PodCertificate`), WarmPool (when `dataPlane.enabled: false` and resources match).
  - ❌ No host-device GPU, no in-place CPU/memory resize (rebuilds Pod on resize), Sway falls back to software `pixman`.

#### Scenario B: Same Mixed Cluster, GPU + DinD Workspace (`spec.gpu: {count: 1, memory: 2Gi, cores: 25}`, `spec.docker.enabled: true`)
- **`rc-manager-config`**: `gpu.mode: dra` (`hami-core-gpu.project-hami.io`), `defaults.rules` matches `workspace.hasGPU` → sets `runtimeClassName: sysbox-runc`, `storage.volumeMode: Filesystem`, `dockerStorageVolumeMode: filesystem`.
- **Pipeline**: Resolves `sysbox-*` profile (`hostUsers: false`, `dind: unprivileged`, `blockVolumes: false`, `inPlaceResize: true`, `gpu: host-device`). All checks pass. Bypasses `WorkspaceWarmPool` (GPU present).
- **Generated K8s objects**:
  - `Filesystem` Home PVC + `Filesystem` Docker PVC (host-mounted ext4)
  - `ResourceClaimTemplate/<ws>-gpu-<hash8>` (`OwnerReference` → Workspace, `memory: 2048Mi`, `cores: "25"`)
  - `sysbox-runc` Pod (`hostUsers: false`, `docker` sidecar **without** `privileged: true`, `PodLevelResources` for CPU/memory, `rc-gpu` claim attached to **both** `rc-kube` and `docker`).
- **Runtime capabilities**:
  - ✅ Full native PCIe CUDA speed with HAMi 2GiB / 25% SM enforcement, `nvidia-smi` inside Workspace, unprivileged DinD (`overlayfs`), nested `docker run --gpus all` via auto-generated `/etc/cdi/nvidia.yaml` (preserving HAMi limits), Sway EGL/Vulkan hardware rendering (when `/dev/dri/renderD*` is readable), in-place CPU/memory resize, SPIFFE Data Plane (CSI or PCR).
  - ❌ No VM kernel boundary (shares host kernel via User Namespace), no `Block` PVCs, no WarmPool pre-warming.

#### Scenario C: gVisor Sandbox Cluster with `nvproxy`, AI Agent GPU Workspace (`spec.runtimeClassName: gvisor`, `spec.gpu: {count: 1, memory: 4Gi}`, `spec.docker.enabled: false`)
- **`rc-manager-config`**: `gpu.mode: dra`, `gvisor*` profile (`dind: none`, `gpu: nvproxy`, `blockVolumes: false`, `inPlaceResize: true`), `rollouts.archiveRestoreMode: job` for `gvisor`.
- **Pipeline**: `docker.enabled == false`, `Filesystem` PVC, `gpu: nvproxy` compatible with CUDA DRA → passes. Bypasses WarmPool (GPU present).
- **Generated K8s objects**: `Filesystem` Home PVC + `ResourceClaimTemplate/<ws>-gpu-<hash8>` + `gvisor` Pod (`rc-gpu` claim on `rc-kube`, `PodLevelResources` for CPU/memory).
- **Runtime capabilities**:
  - ✅ User-space Sentry kernel isolation, NVIDIA CUDA compute via `nvproxy` (and `nvidia-smi`), in-place CPU/memory resize, SPIFFE Data Plane (CSI or PCR), native `runc` Job Kopia restore.
  - ❌ No DinD (`dind: none`), no `Block` PVCs, no DRM/KMS Sway hardware rendering (Sway uses `pixman`), no WarmPool.

#### Scenario D: Sysbox WarmPool Claim (No GPU, `spec.docker.enabled: true`, `spec.dataPlane.enabled: false`)
- **Pipeline**: Matches `WorkspaceWarmPool` on `runtimeClassName == sysbox-runc`, `HomeBlockVolume == false`, `docker == true`, `QoS`, and `StorageClass`.
- **Generated K8s objects**: Adopts pre-warmed `sysbox-runc` Pod (`<1s`) and applies in-place `pods/resize` if CPU/memory differs within the same QoS class.
- **Runtime capabilities**:
  - ✅ `<1s` fresh start, unprivileged DinD immediately ready, in-place CPU/memory resize.
  - ❌ Falls back to cold start if `spec.gpu`, `spec.resourceClaims`, or `spec.dataPlane.enabled: true` is requested.

#### Scenario E: Incompatible Requests (Fail-Fast `Degraded=True`)
- **E1 (`kata-clh-runtime-rs` + `hami-core-gpu` host-device DRA without VFIO)**: `profile.gpu == vfio` conflicts with host-device DRA driver → `Degraded=True (IncompatibleRuntimeCapabilities)`, no Pod created.
- **E2 (`sysbox-runc` + explicit `spec.storage.volumeMode: Block`)**: `profile.blockVolumes == false` → `Degraded=True (IncompatibleRuntimeCapabilities)`, no Pod created.
- **E3 (`gvisor` + `spec.docker.enabled: true`)**: `profile.dind == none` → `Degraded=True (IncompatibleRuntimeCapabilities)`, no Pod created.

### Execution Capability Summary

| Capability at Runtime | `runc` | `gvisor` (`nvproxy`) | `sysbox-runc` | `kata-clh` |
| --- | :---: | :---: | :---: | :---: |
| **Isolation boundary** | Host kernel | Sentry user-space kernel | Host kernel + UserNS | KVM microVM |
| **DinD** | ⚠️ Unsafe privileged | ❌ | ✅ Unprivileged | ✅ Privileged (in VM) |
| **Nested `docker run --gpus all`** | ✅ (CDI) | ❌ | ✅ (CDI + HAMi enforced) | ✅ (VFIO only) |
| **CUDA compute (`nvidia-smi` / PyTorch)** | ✅ | ✅ (`nvproxy`) | ✅ | ✅ (VFIO only) |
| **HAMi fractional GPU slicing** | ✅ | ⚠️ (`nvproxy` ioctl-dependent) | ✅ | ❌ |
| **Sway GPU hardware rendering (`/dev/dri`)** | ✅ | ❌ (`pixman`) | ✅ (with readable `renderD*`) | ⚠️ (VFIO only) |
| **Raw `Block` PVC (`virtio-blk`)** | ❌ | ❌ | ❌ | ✅ |
| **In-place CPU/memory `pods/resize`** | ✅ | ✅ | ✅ | ❌ (Pod rebuild) |
| **`WorkspaceWarmPool` (non-GPU, non-DP)** | ✅ | ✅ | ✅ | ✅ (exact resources) |
| **SPIFFE Data Plane mTLS** | CSI / PCR | CSI / PCR | CSI / PCR | PCR only |

---

## 6. Implementation Plan (4 Incremental PRs)

1. **PR 1 — Foundation fixes & `pkg/k8s/` facades**:
   - Wire `defaults.workspace.runtimeClassName` into Workspace/WarmPool resolution.
   - Fix `warmPodMatchesWorkspace` to enforce matching `RuntimeClassName`.
   - Fix `runner-wayland` Sway script (`test -r` + `/dev/dri/renderD*` scan).
   - Add `pkg/k8s/corev1x` and `pkg/k8s/metav1x` thin facades and preserve `Claims` in `pkg/k8s/podresize`.
2. **PR 2 — `RuntimeProfile` & Sysbox unprivileged DinD**:
   - Introduce `RuntimeProfile` capability table + `rc-manager-config` `runtimeProfiles` overrides + `IncompatibleRuntimeCapabilities` validation.
   - Support `hostUsers: false`, unprivileged DinD sidecar, `Filesystem` PVC routing, and `sysbox-runc` WarmPools.
   - Expose `workspace.hasGPU` / `workspace.hasResourceClaims` in CEL `when` rules.
3. **PR 3 — Kubernetes DRA GPU & `pkg/k8s/resourceclaim`**:
   - Add `pkg/k8s/resourceclaim` (`ResourceClaimTemplate` lifecycle, spec hashing, GC, container claim attachment).
   - Add `gpu.mode: dra` in `rc-manager-config`, `spec.gpu.deviceClassName`, `spec.resourceClaims`, RBAC for `resourceclaimtemplates`, topology hashing, and WarmPool DRA bypass.
4. **PR 4 — DinD nested GPU CDI (`rc-kube docker-lazy`)**:
   - Auto-generate `/etc/cdi/nvidia.yaml` (with HAMi `libvgpu.so` + `/etc/ld.so.preload` + `CUDA_DEVICE_*` propagation) when `/dev/nvidia0` is present in the `docker` sidecar.
