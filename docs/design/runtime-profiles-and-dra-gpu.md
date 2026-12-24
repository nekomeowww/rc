# Runtime Definitions, Sysbox DinD, and Kubernetes DRA GPU Support

> **Migration notice (2026-12-25):** the `internal/` package paths below predate the
> process-zone restructure. `internal/runtime/platform` is now `internal/k8s/podspec`,
> `internal/runtime/rckube` is `internal/rckube/supervisor` (with `shell`, `editsession`,
> and `install` split out), `internal/execution` is `internal/common/process` and
> `internal/k8s/podexec`, `internal/lifecycle` is `internal/common/lifecycle` and
> `internal/rckube/actions`, `internal/storagearchive` is `internal/objects/workspaces/archive`,
> `internal/repositoryaccess` and `internal/worktrees` are under `internal/objects/repositories/`,
> and the Pod-side protocol servers are `internal/datad/{envdserver,execdserver,sshserver,deviceserver}`.
> See the AGENTS.md project structure for the current layout.

> **Migration notice (ADR 0016):** RuntimeDefinitions no longer stack.
> Exactly one definition, the selecting one with the highest priority, applies
> to a workload; a tie at the top fails resolution. Its Pod requirements
> combine with the workload's by one rule per field, and conflicts fail
> resolution. Manager config `docker.nodeSelector` and `docker.tolerations`
> (and their flags) are removed; express them as a RuntimeDefinition. Resize
> behavior comes only from Capabilities. See
> [ADR 0016](../adr/0016-resolve-one-runtime-definition-per-workload.md).
> The sections below describe the design before that decision.

## Context

`rc` originally assumed a narrow set of runtime pairings:

- Docker-in-Docker (`docker.enabled: true`) meant a single cluster-wide `docker.runtimeClass` (typically Kata CLH) running a `privileged: true` sidecar with optional raw `Block` volumes.
- GPU allocation (`spec.gpu`) meant Kubernetes extended resources (`nvidia.com/gpu`, `nvidia.com/gpumem`, `nvidia.com/gpucores`), which are incompatible with Kubernetes Dynamic Resource Allocation (DRA) drivers such as HAMi DRA or the NVIDIA Kubernetes DRA driver.
- Runtime-specific behavior (`kata*` resize rebuilds, LXCFS disabling, Block volume gating) was scattered across controllers and Pod builders via ad-hoc string checks.

Supporting `runc`, `gvisor` (`runsc` with `nvproxy`), `sysbox-runc` (unprivileged user-namespace DinD + host-kernel GPU sharing), and `kata-*` (microVM DinD + `Block` volumes) in the same cluster requires separating **cluster policy**, **Workspace intent**, **Pod rendering**, and **Kubernetes reconciliation** into four unidirectional layers.

---

## Architecture Overview (4-Layer Unidirectional Pipeline)

```mermaid
flowchart LR
    L0["Layer 0: Cluster Policy<br/>pkg/k8s/runtimedef + internal/managerconfig"] --> L1["Layer 1: Pure Planner (IR, zero K8s I/O)<br/>planRuntimeDefinition + planWorkspaceGPU"]
    L1 --> L2["Layer 2: Single-Pass Pod Renderer<br/>internal/runtime/platform"]
    L1 --> L3["Layer 3: Thin Reconcilers<br/>Workspace, WorkspaceWarmPool, DRA GC"]
    L2 --> L3
```

- **Layer 0 (Cluster Policy)**: `pkg/k8s/runtimedef` defines a single Protobuf `oneof`-compatible `Definition` (`PodRequirements` using native `corev1` fields + nested `Capabilities` unions and mode sets) and built-in defaults; Cluster-scoped **`RuntimeDefinition`** CRDs (`configs.rc.ayaka.io/v1alpha1`, `shortName: rdef, runtimedef`) let operators manage per-runtime/per-cluster overlays independently via GitOps and controller `.Watches()`, while `internal/managerconfig` holds `gpu.mode` (`Extended` | `DRA`) and `gpu.dra`.
- **Layer 1 (Pure Planner / IR)**: `planRuntimeDefinition` and `planWorkspaceGPU` compute effective RuntimeClass, placement, DinD privilege, Block PVC compatibility, container resources, and optional `ResourceClaimTemplate` with zero cluster I/O, shared by both `Workspace` and `WorkspaceWarmPool`.
- **Layer 2 (Single-Pass Pod Renderer)**: `internal/runtime/platform` renders `HostUsers`, `PodResourceClaims`, `ContainerResourceClaims`, and unprivileged DinD sidecars directly in one pass with zero RuntimeClass string sniffing and no post-hoc Pod mutation.
- **Layer 3 (Thin Reconcilers)**: `WorkspaceReconciler` and `WorkspaceWarmPoolReconciler` persist PVCs, `ResourceClaimTemplate`s (watched via `.Owns`), and Pods, failing fast with `Ready=False` (`IncompatibleRuntimeCapabilities`) before creating an invalid Pod.

---

## 1. Shared `pkg/k8s/` Packages

Keep cohesive, zero-`internal/` domain packages under `pkg/k8s/` (no thin `corev1x`/`metav1x` wrapper facades):

| Package | Responsibility |
| --- | --- |
| `pkg/k8s/runtimedef` *(new)* | Protobuf `oneof`-compatible `Definition` (`PodRequirements{HostUsers, NodeSelector, Affinity, Tolerations}` + `Capabilities{Docker, Trust.SPIFFE.Modes, Resources.{GPU, CPU.ResizeBehavior, Memory.ResizeBehavior}, Storage.{Volume.Modes, LXCFS}}`), `ResolveDefault`, `ApplyOverride`, and `Validate(*field.Path)` |
| `pkg/k8s/resourceclaim` *(new)* | Domain-agnostic DRA helpers: `GPUTemplateSpec` / `GPURequest`, deterministic `BuildGPUTemplate` (`<owner>-gpu-<hash8>` with DNS-1123 truncation), `MergePodClaims`, `BuildContainerClaims`, `AttachClaims`, and order-independent `ComputePodClaimsHash` |
| `pkg/k8s/podresize` *(updated)* | Preserves `ResourceRequirements.Claims` across `NonResizableResources` while `ResizableOnlyResources` carries only `cpu`/`memory`, and `EqualResources` ignores `Claims` |

---

## 2. `RuntimeDefinition` Capability Matrix

Replace scattered RuntimeClass prefix checks with a declarative `runtimedef.Definition`.

### Built-in Defaults (`runtimedef.ResolveDefault`)

| RuntimeClass | `pod.hostUsers` | `capabilities.docker` (`oneof`) | `storage.volume.modes` | `cpu` / `memory` `resizeBehavior` (`oneof`) | `resources.gpu` (`oneof`) | `trust.spiffe.modes` | `storage.lxcfs.supported` |
| --- | :---: | :---: | :---: | :---: | :---: | :---: | :---: |
| `kata-*` | `nil` (host) | `privileged: {}` | `[Filesystem, Block]` | `rebuild: {}` | `vfio: {}` | `[PodCertificate]` | `false` |
| `sysbox-*` | `false` | `unprivileged: {}` | `[Filesystem]` | `rebuild: {}` | `hostDevice: {}` | `[CSI, PodCertificate]` | `false` |
| `gvisor*` / `runsc*` | `nil` (host) | `disabled: {}` | `[Filesystem]` | `rebuild: {}` | `nvproxy: {}`[^gvisor-nvproxy] | `[CSI, PodCertificate]` | `false` |
| default (`""` / `runc`) | `nil` (host) | `unsafePrivileged: {}`[^unsafe] | `[Filesystem, Block]` | `inPlace: {}` | `hostDevice: {}` | `[CSI, PodCertificate]` | `true` |

[^unsafe]: On the default `runc` runtime, DinD still requires `docker.allowUnsafeDefaultRuntime: true`.
[^gvisor-nvproxy]: gVisor supports NVIDIA CUDA compute via Sentry `nvproxy` (`--nvproxy` on `runsc`) using host-injected `/dev/nvidia*` devices (extended resources or DRA), without DinD or DRM/KMS display rendering. Operators whose `runsc` nodes do not enable `--nvproxy` can override `capabilities.resources.gpu.disabled: {}` via `runtimeDefinitions`.

`capabilities.resources.gpu` (`oneof` branches):

- **`hostDevice`** (`GPUCapabilityHostDevice`): Host `/dev/nvidia*` and `/dev/dri/*` injection (extended resources or host-device DRA, including HAMi slicing and Sway EGL/Vulkan rendering).
- **`nvproxy`** (`GPUCapabilityNVProxy`): gVisor Sentry NVIDIA ioctl proxy (`runsc --nvproxy`) for CUDA compute.
- **`vfio`** (`GPUCapabilityVFIO`): PCIe VFIO / mdev passthrough into a microVM (`kata-*`); requires a VFIO-capable DRA driver.
- **`disabled`** (`GPUCapabilityDisabled`): GPU allocation rejected at plan time.

### Cluster-Scoped `RuntimeDefinition` CRD & Backward Compatibility

- `RuntimeDefinition` (`configs.rc.ayaka.io/v1alpha1`, `scope: Cluster`) declares `spec.priority` (lower runs first, ties break by `metadata.name`), `spec.match` (`runtimeClasses`, `namespaces`, `labels`, `annotations`, CEL `when`), `spec.pod` (`hostUsers`, `nodeSelector`, `affinity`, `tolerations`), and `spec.capabilities` (Protobuf `oneof` unions with CRD CEL `x-kubernetes-validations`).
- `WorkspaceReconciler` and `WorkspaceWarmPoolReconciler` watch `RuntimeDefinition` via `.Watches()` and list from the informer cache. When no `RuntimeDefinition` CRs exist in the cluster, `runtimedef.ResolveDefault` provides zero-config built-in defaults.
- Legacy `docker.runtimeClass`, `docker.nodeSelector`, and `docker.tolerations` remain supported.
- Effective RuntimeClass precedence is unified in one helper (`effectiveRuntimeClassName`): explicit `spec.runtimeClassName` → `docker.runtimeClass` (when Docker is enabled) → `defaults.workspace.runtimeClassName`.
- **CEL predicates**: `hasGPU` and `hasResourceClaims` (`bool`, plus `workspace.hasGPU` / `workspace.hasResourceClaims`) are exposed in both rollout and `RuntimeDefinition.spec.match.when` CEL evaluation contexts.

---

## 3. GPU & Generic Kubernetes DRA (`ResourceClaim`)

### Workspace CRD (`WorkspaceSpec`)

Support both the concise GPU shorthand and generic DRA passthrough:

1. **`spec.gpu` (existing, extended)**:
   - Keeps `count`, `memory`, `cores`; adds optional `deviceClassName` override.
   - Controlled cluster-wide via `rc-manager-config`:
     ```yaml
     gpu:
       mode: DRA # "Extended" (default) or "DRA"
       dra:
         deviceClassName: gpu.example.com
         driverType: HostDevice # "HostDevice" (default) or "VFIO"
         memoryCapacityKey: memory
         coresCapacityKey: cores
     ```
   - In `DRA` mode, `spec.gpu` synthesizes a reserved Pod claim named `rc-gpu` backed by an auto-managed `ResourceClaimTemplate`, and omits extended GPU resources (`nvidia.com/gpu`, etc.) from container `resources.limits`.
2. **`spec.resourceClaims` (new)**:
   - Attaches arbitrary Kubernetes DRA `PodResourceClaim` entries (`name`, `resourceClaimName`, or `resourceClaimTemplateName`) directly to the Workspace Pod.
   - Rejects user claims named `rc-gpu` when `spec.gpu` is also active in `DRA` mode.

### `ResourceClaimTemplate` Lifecycle

- **Naming & ownership**: Synthesized templates are named `<workspace>-gpu-<hash8>` (truncated safely to the DNS-1123 subdomain limit), carry a controller `OwnerReference` to the `Workspace` plus the `workspaces.rc.ayaka.io/workspace` label, and are watched via `.Owns(&resourcev1.ResourceClaimTemplate{})`.
- **Ownership & termination safety**: Before adopting an existing template with the computed name, the controller verifies `metav1.IsControlledBy` (rejecting foreign collisions) and checks `DeletionTimestamp` (retrying if terminating).
- **Create / update / mode switch**: Because `ResourceClaimTemplate.spec` is immutable, changing `spec.gpu` computes a new `<hash8>`, updates the Pod plan fingerprint (`PodClaimsHash`), and garbage-collects superseded Workspace-owned templates once no runtime Pod references them — including when switching `gpu.mode` from `DRA` back to `Extended`.
- **Suspend / delete**: Suspending deletes the runtime Pod so Kubernetes releases the template-derived `ResourceClaim`; deleting the Workspace cascades template deletion via `OwnerReference`.

### Container Claim Fan-Out

- All resolved claims (`rc-gpu` + `spec.resourceClaims`) are attached to `rc-kube`.
- When DinD (`docker.enabled: true`) is enabled, all resolved claims are also attached to the `docker` sidecar in the same single-pass Pod render.

---

## 4. Interactions with Core `rc` Subsystems

### `PodLevelResources` & In-Place Resize

- `pod.Spec.Resources` holds resizable `cpu`/`memory` only; `rc-kube` retains non-resizable extended resources and `Resources.Claims`.
- `workspace_controller.go` uses `effectiveWorkspaceResources` in the Pod replacement / in-place resize path so DRA Pods never re-inject extended GPU resources during resize comparisons.
- `workspaceTopologyHash` includes the order-independent `PodClaimsHash` so GPU/claim changes trigger Pod rebuilds while same-QoS CPU/memory changes continue using `pods/resize` on runtimes with `inPlaceResize: true`.

### `WorkspaceWarmPool`

- `WorkspaceWarmPoolReconciler` shares `planRuntimeDefinition` and `effectiveRuntimeClassName` with `WorkspaceReconciler`.
- `warmPoolTemplateHash` includes `defaultRuntimeClassName` and the resolved `runtimedef.Definition` so warm Pods roll over when cluster `runtimeDefinitions` change.
- Pre-warmed `sysbox-runc` Pods (unprivileged DinD, `hostUsers: false`, `Filesystem` PVCs, in-place resize) are supported.
- Any Workspace with `spec.gpu != nil` or `len(spec.resourceClaims) > 0` bypasses `WorkspaceWarmPool` and cold-starts.

### Nested DinD GPU via Automatic CNCF CDI (`internal/runtime/dindcdi`)

- Before starting lazy `dockerd`, `cmd/rc-kube/docker_lazy.go` calls `dindcdi.EnsureSpec("/", "/etc/cdi/nvidia.yaml", os.Environ())`.
- Uses official CNCF `tags.cncf.io/container-device-interface/specs-go` (`cdiVersion: 1.1.0`, `kind: nvidia.com/gpu`, device `all`) and writes `/etc/cdi/nvidia.yaml` atomically via temp file + rename when `/dev/nvidia[0-9]*` is present and no non-empty file already exists.
- Discovers `/dev/nvidia*` and `/dev/dri/*` device nodes (skipping directories such as `/dev/dri/by-path`), multi-arch driver libraries (`x86_64-linux-gnu`, `aarch64-linux-gnu`, `lib64`), `nvidia-smi`, EGL/Vulkan ICDs, and when HAMi is present, mounts `/usr/local/vgpu` (`rw,nosuid,nodev,rbind`) and `/etc/ld.so.preload` (`ro,nosuid,nodev,bind`) plus `CUDA_DEVICE_*` environment variables so nested `docker run --device nvidia.com/gpu=all` containers enforce HAMi VRAM/SM caps.

### `runner-wayland` Sway Hardware Rendering

- Updated in PR #482 (`39606e35`): respects `WLR_RENDERER` and scans `/dev/dri/renderD*` with readability/writability checks before selecting `gles2`, falling back to `pixman` otherwise.

---

## 5. Execution Capability Summary

| Capability at Runtime | `runc` | `gvisor` (`nvproxy`) | `sysbox-runc` | `kata-clh` |
| --- | :---: | :---: | :---: | :---: |
| **Isolation boundary** | Host kernel | Sentry user-space kernel | Host kernel + UserNS | KVM microVM |
| **DinD** | ⚠️ Unsafe privileged | ❌ | ✅ Unprivileged | ✅ Privileged (in VM) |
| **Nested DinD GPU (CDI)** | ✅ | ❌ | ✅ (HAMi enforced) | ✅ (VFIO only) |
| **CUDA compute (`nvidia-smi`)** | ✅ | ✅ (`nvproxy`) | ✅ | ✅ (VFIO only) |
| **HAMi fractional GPU slicing** | ✅ | ⚠️ (`nvproxy`-dependent) | ✅ | ❌ |
| **Sway GPU rendering (`/dev/dri`)** | ✅ | ❌ (`pixman`) | ✅ (readable `renderD*`) | ⚠️ (VFIO only) |
| **Raw `Block` PVC** | ❌ | ❌ | ❌ | ✅ |
| **In-place CPU/memory resize** | ✅ | ✅ | ✅ | ❌ (Pod rebuild) |
| **`WorkspaceWarmPool` (non-GPU)** | ✅ | ✅ | ✅ | ✅ |
| **SPIFFE Data Plane mTLS** | CSI / PCR | CSI / PCR | CSI / PCR | PCR only |

---

## 6. Delivery Slices

| PR | Scope | Status |
| --- | --- | --- |
| **#482** | `runner-wayland` Sway DRM render-node scan and `WLR_RENDERER` override | Merged (`39606e35`) |
| **#483** | `pkg/k8s/runtimedef`, `pkg/k8s/resourceclaim`, and `pkg/k8s/podresize` `Claims` preservation | Ready for review |
| **#484** | `Workspace.spec.gpu.deviceClassName`, `Workspace.spec.resourceClaims`, generated CRD/DeepCopy, and `resourceclaimtemplates` RBAC | Ready for review |
| **#485** | 4-layer `RuntimeDefinition` planner, `managerconfig` PascalCase enums & `runtimeDefinitions`, single-pass Pod rendering, Sysbox unprivileged DinD, and `WorkspaceWarmPool` parity | Ready for review |
| **#486** | DRA GPU planner/reconciler + GC, `internal/runtime/dindcdi` CNCF CDI generator in `rc-kube`, and KWOK E2E tests | Ready for review |
