# Specification: Runtime Profiles, Sysbox Unprivileged DinD, and Kubernetes DRA GPU

- **Status**: Proposed
- **Companion Design Doc**: [runtime-profiles-and-dra-gpu.md](runtime-profiles-and-dra-gpu.md)
- **Target API Versions**: `workspaces.rc.ayaka.io/v1alpha1`, `config.rc.ayaka.io/v1alpha1`, `resource.k8s.io/v1`

---

## 1. Goals & Non-Goals

### Goals
1. Support `runc`, `gvisor` (`nvproxy`), `sysbox-runc`, and `kata-*` in the same cluster through a data-driven `RuntimeProfile` capability model without RuntimeClass string checks in Pod builders.
2. Support unprivileged Docker-in-Docker (`hostUsers: false`, `privileged: false`, `Filesystem` PVC) on `sysbox-runc`, including `WorkspaceWarmPool` pre-warming and in-place `pods/resize`.
3. Support Kubernetes DRA GPU allocation (`resource.k8s.io/v1` `ResourceClaimTemplate`) for both `Workspace.spec.gpu` (via `gpu.mode: dra`) and generic `Workspace.spec.resourceClaims`.
4. Preserve `ResourceRequirements.Claims` across `PodLevelResources` and `pods/resize`, and fan out claims to both `rc-kube` and `docker` sidecars when DinD is enabled.
5. Auto-generate `/etc/cdi/nvidia.yaml` inside `rc-kube docker-lazy` when `/dev/nvidia0` is present, propagating HAMi `/etc/ld.so.preload`, `/usr/local/vgpu`, and `CUDA_DEVICE_*` so nested `docker run --gpus all` works and cannot bypass HAMi limits.
6. Fix `defaults.workspace.runtimeClassName` wiring, `WorkspaceWarmPool` `RuntimeClassName` matching, and `runner-wayland` Sway DRM render-node readability checks.

### Non-Goals
- Pre-warming GPU or DRA Pods in `WorkspaceWarmPool` (GPU/DRA Workspaces always cold-start).
- Automating host-level `sysbox-deploy-k8s`, containerd v3 drop-ins, or host `/dev/dri/renderD*` udev rules from `rc-controller-manager`.
- Introducing a new Cluster-scoped `RuntimeProfile` CRD (profiles live in `rc-manager-config`).

---

## 2. Shared `pkg/k8s/` Package Contracts

All packages under `pkg/k8s/` MUST remain free of `internal/` imports and pass `go test -race ./pkg/k8s/...`.

### 2.1 `pkg/k8s/resourceclaim` (New)

```go
package resourceclaim

import (
	corev1 "k8s.io/api/core/v1"
	resourcev1 "k8s.io/api/resource/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const (
	// ReservedWorkspaceGPUClaimName is the PodResourceClaim name synthesized
	// from Workspace.spec.gpu when gpu.mode is "dra".
	ReservedWorkspaceGPUClaimName = "rc-gpu"
)

// GPURequest describes a single DRA GPU allocation request.
type GPURequest struct {
	DeviceClassName   string
	Count             int64
	Memory            *resource.Quantity
	MemoryCapacityKey string // defaults to "memory"
	Cores             int64
	CoresCapacityKey  string // defaults to "cores"
}

// ComputeSpecHash returns an 8-character lowercase hex SHA-256 prefix over the
// canonical JSON representation of a ResourceClaimTemplateSpec.
func ComputeSpecHash(spec resourcev1.ResourceClaimTemplateSpec) (string, error)

// BuildGPUTemplate constructs an immutable, Workspace-owned ResourceClaimTemplate
// named "<ownerName>-gpu-<hash8>".
func BuildGPUTemplate(
	namespace string,
	ownerName string,
	ownerRef metav1.OwnerReference,
	req GPURequest,
	labels map[string]string,
) (*resourcev1.ResourceClaimTemplate, error)

// MergePodClaims merges a synthesized GPU PodResourceClaim (if non-nil) with
// user-provided PodResourceClaims. Returns an error on duplicate claim names
// or if a user claim collides with ReservedWorkspaceGPUClaimName.
func MergePodClaims(
	synthesized *corev1.PodResourceClaim,
	userClaims []corev1.PodResourceClaim,
) ([]corev1.PodResourceClaim, error)

// BuildContainerClaims converts PodResourceClaims into container-level
// corev1.ResourceClaim references in deterministic order.
func BuildContainerClaims(podClaims []corev1.PodResourceClaim) []corev1.ResourceClaim

// ComputePodClaimsHash returns a deterministic digest over PodResourceClaims
// for inclusion in Workspace Pod topology hashes.
func ComputePodClaimsHash(podClaims []corev1.PodResourceClaim) (string, error)

// ListStaleTemplates returns owned templates whose name differs from activeName
// so the controller can garbage-collect superseded immutable templates after
// Pod rollover.
func ListStaleTemplates(
	owned []resourcev1.ResourceClaimTemplate,
	activeName string,
) []resourcev1.ResourceClaimTemplate
```

### 2.2 `pkg/k8s/podresize` (Updated)

- `NonResizableResources(req corev1.ResourceRequirements) corev1.ResourceRequirements` MUST copy `req.Claims` (deep-cloned slice) onto the returned struct.
- `ResizableOnlyResources(req corev1.ResourceRequirements) corev1.ResourceRequirements` continues to carry only `cpu` and `memory` (no `Claims`, since Kubernetes `pod.Spec.Resources` does not accept `Claims`).
- `EqualResources` / resize diff checks MUST ignore `Claims` (claim changes are handled via topology hash Pod replacement, not `pods/resize`).

### 2.3 `pkg/k8s/corev1x` and `pkg/k8s/metav1x` (New Thin Facades)

Thin, side-effect-free facades over `corev1` and `metav1` (delegating to `pkg/k8s/conditions`, `pkg/k8s/podresize`, `pkg/k8s/volumeclaim`, and `pkg/k8s/resourceclaim` where applicable):

- `pkg/k8s/corev1x`:
  - `CloneResourceRequirements(req corev1.ResourceRequirements) corev1.ResourceRequirements`
  - `AttachClaims(container *corev1.Container, claims []corev1.ResourceClaim)`
  - `EnsureEnvVar(envs []corev1.EnvVar, env corev1.EnvVar) []corev1.EnvVar`
  - `SetPrivileged(sc *corev1.SecurityContext, privileged bool) *corev1.SecurityContext`
- `pkg/k8s/metav1x`:
  - `NewControllerOwnerRef(owner metav1.Object, gvk schema.GroupVersionKind) metav1.OwnerReference`
  - `MergeStringMap(maps ...map[string]string) map[string]string`
  - Re-export/delegate common condition accessors from `pkg/k8s/conditions`.

---

## 3. API & Configuration Schemas

### 3.1 `Workspace.spec` (`apis/kubernetes/workspaces/v1alpha1/workspace_types.go`)

```go
type WorkspaceGPU struct {
	// count is the number of GPUs to allocate.
	// +kubebuilder:validation:Minimum=1
	Count int32 `json:"count"`

	// memory is the per-GPU device memory limit (e.g. "2Gi").
	// +optional
	Memory *resource.Quantity `json:"memory,omitempty"`

	// cores is the per-GPU SM compute percentage (1-100).
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=100
	// +optional
	Cores int32 `json:"cores,omitempty"`

	// deviceClassName overrides managerConfig.gpu.dra.deviceClassName when
	// gpu.mode is "dra". Ignored in "extended" mode.
	// +optional
	DeviceClassName string `json:"deviceClassName,omitempty"`
}

// On WorkspaceSpec:
	// resourceClaims attaches arbitrary Kubernetes DRA PodResourceClaims to
	// the Workspace Pod (rc-kube, and docker sidecar when Docker is enabled).
	// Workspaces with resourceClaims always bypass WorkspaceWarmPool.
	// +optional
	ResourceClaims []corev1.PodResourceClaim `json:"resourceClaims,omitempty"`
```

### 3.2 `rc-manager-config` (`config.rc.ayaka.io/v1alpha1`)

```yaml
apiVersion: config.rc.ayaka.io/v1alpha1
gpu:
  mode: dra # "extended" (default) | "dra"
  # Extended-resource names (used when mode == "extended"):
  resource: nvidia.com/gpu
  memoryResource: nvidia.com/gpumem
  coresResource: nvidia.com/gpucores
  # DRA settings (used when mode == "dra"):
  dra:
    deviceClassName: hami-core-gpu.project-hami.io
    driverType: host-device # "host-device" (default) | "vfio"
    memoryCapacityKey: memory
    coresCapacityKey: cores

# Optional per-RuntimeClass capability overrides (key is exact name or glob pattern).
runtimeProfiles:
  kata-*:
    dind: privileged          # "none" | "unprivileged" | "privileged" | "unsafe-privileged"
    blockVolumes: true
    inPlaceResize: false
    gpu: vfio                 # "none" | "host-device" | "nvproxy" | "vfio"
    spiffeTransport: pcr-only # "csi-or-pcr" | "pcr-only"
    lxcfs: false
  sysbox-*:
    hostUsers: false
    dind: unprivileged
    blockVolumes: false
    inPlaceResize: true
    gpu: host-device
    spiffeTransport: csi-or-pcr
    lxcfs: false
  gvisor*:
    dind: none
    blockVolumes: false
    inPlaceResize: true
    gpu: nvproxy
    spiffeTransport: csi-or-pcr
    lxcfs: false
  "":
    dind: unsafe-privileged
    blockVolumes: false
    inPlaceResize: true
    gpu: host-device
    spiffeTransport: csi-or-pcr
    lxcfs: true
```

#### Backward Compatibility Rules
1. If `gpu.mode` is omitted, it defaults to `"extended"` (identical to current behavior).
2. If `runtimeProfiles` is omitted, built-in defaults apply for `kata-*`, `sysbox-*`, `gvisor*`, and `""` (`runc`), and legacy `docker.runtimeClass` / `docker.nodeSelector` / `docker.tolerations` continue to overlay the matching profile.
3. Unknown YAML keys continue to fail strict decoding with `ConfigReloadFailed` (preserving last valid snapshot).

### 3.3 CEL `when` Context Extensions (`internal/managerconfig/`)

Add two boolean fields to the `workspace` map in CEL `when` evaluation (`defaults.rules[]` and `rollouts.*.rules[]`):

- `workspace.hasGPU` (`bool`): `true` when `workspace.Spec.GPU != nil && workspace.Spec.GPU.Count > 0`.
- `workspace.hasResourceClaims` (`bool`): `true` when `len(workspace.Spec.ResourceClaims) > 0`.

Example rule routing GPU/DRA Workspaces to Sysbox + Filesystem while keeping Kata + Block as default:

```yaml
defaults:
  workspace:
    runtimeClassName: kata-clh-runtime-rs
    storage:
      storageClassName: block-csi
      volumeMode: Block
    docker:
      enabled: true
  rules:
    - name: route-gpu-to-sysbox
      when: "workspace.hasGPU || workspace.hasResourceClaims"
      workspace:
        runtimeClassName: sysbox-runc
        storage:
          volumeMode: Filesystem
rollouts:
  homeVolumeMode:
    default: Block
    rules:
      - name: filesystem-for-sysbox
        matchRuntimeClasses: ["sysbox-*"]
        value: Filesystem
  dockerStorageVolumeMode:
    default: block
    rules:
      - name: filesystem-for-sysbox-docker
        matchRuntimeClasses: ["sysbox-*"]
        value: filesystem
```

---

## 4. Planning, Compatibility Invariants & Conditions

### 4.1 Resolution Order
1. Effective `runtimeClassName`: `workspace.Spec.RuntimeClassName` → matching `defaults.rules[].workspace.runtimeClassName` → `defaults.workspace.runtimeClassName` → (legacy fallback: `docker.runtimeClass` only if `docker.enabled && runtimeClassName == ""`).
2. Look up `RuntimeProfile`: exact match in `managerConfig.runtimeProfiles`, else first glob match in `managerConfig.runtimeProfiles`, else built-in profile match, else default `runc` profile.
3. Evaluate `rollouts` (`homeVolumeMode`, `dockerStorageVolumeMode`, `lxcfsDir`, `dockerDinDImage`, `features.dockerLazy`, archival flags) with the resolved `runtimeClassName`.

### 4.2 Fail-Fast Validation Rules

If any check below fails, reconciliation MUST NOT create or update the runtime Pod; it sets `Ready=False` (`IncompatibleRuntimeCapabilities`) and `Degraded=True` (`IncompatibleRuntimeCapabilities`) with an actionable message:

| Check | Failure Condition |
| --- | --- |
| DinD support | `docker.enabled && profile.DinD == DinDNone` |
| Unsafe `runc` DinD | `docker.enabled && profile.DinD == DinDUnsafePrivileged && !docker.allowUnsafeDefaultRuntime` |
| Block home PVC | `homeVolumeMode == Block && !profile.BlockVolumes` |
| Block Docker PVC | `docker.enabled && dockerStorageVolumeMode == block && !profile.BlockVolumes` |
| GPU support | `spec.gpu != nil && profile.GPU == GPUNone` |
| DRA driver vs Runtime | `spec.gpu != nil && gpu.mode == dra && gpu.dra.driverType == host-device && profile.GPU == GPUVFIO` |
| DRA driver vs Runtime | `spec.gpu != nil && gpu.mode == dra && gpu.dra.driverType == vfio && profile.GPU != GPUVFIO` |
| SPIFFE on microVM | `spec.dataPlane.enabled && profile.SPIFFETransport == SPIFFEPCROnly && dataPlane.podCertificateSigner == ""` |
| Reserved claim collision | `gpu.mode == dra && spec.gpu != nil` and `spec.resourceClaims` contains name `"rc-gpu"` |

### 4.3 Pod Construction (`internal/runtime/platform/`)

- `WorkspacePodIntent` receives resolved, runtime-agnostic fields:
  - `RuntimeClassName *string`
  - `HostUsers *bool` (set to `false` when `profile.HostUsers` is `false`)
  - `Docker.Privileged bool` (`true` for `privileged`/`unsafe-privileged`, `false` for `unprivileged`)
  - `PodResourceClaims []corev1.PodResourceClaim`
  - `ContainerResourceClaims []corev1.ResourceClaim` (attached to `rc-kube`, and also to `docker` sidecar when `Docker.Enabled`)
- `pod.Spec.Resources` (when `PodLevelResources=true`) receives `podresize.ResizableOnlyResources(intent.Resources)`.
- `rc-kube` container receives `podresize.NonResizableResources(intent.Resources)` plus `ContainerResourceClaims`.
- `docker` sidecar receives `ContainerResourceClaims` (and no `Privileged: true` when `Docker.Privileged == false`).
- `RuntimeClassRequiresPodRebuildForResize` is replaced by `!profile.InPlaceResize`.

### 4.4 `WorkspaceWarmPool` Invariants

1. `warmPodMatchesWorkspace` MUST compare effective `RuntimeClassName` (nil-safe string equality).
2. `workspaceEligibleForWarmPool` MUST return `false` (cold-start fallback) when `workspace.Spec.GPU != nil || len(workspace.Spec.ResourceClaims) > 0`.
3. `WorkspaceWarmPool` reconciler resolves `RuntimeProfile` through the exact same planner, enabling pre-warmed `sysbox-runc` Pods with `hostUsers: false`, unprivileged DinD, `Filesystem` PVCs, and post-claim in-place `pods/resize`.

### 4.5 RBAC Updates

Add to `internal/controllers/workspaces/workspace_controller.go` RBAC markers (and regenerate `config/rbac/role.yaml` + `charts/rc/templates/rbac.yaml`):

```go
// +kubebuilder:rbac:groups=resource.k8s.io,resources=resourceclaimtemplates,verbs=get;list;watch;create;update;patch;delete
```

---

## 5. In-Pod Runtime Specs

### 5.1 `rc-kube docker-lazy` Auto-CDI (`/etc/cdi/nvidia.yaml`)

Before starting `dockerd` in `cmd/rc-kube` / `internal/runtime/rckube/docker_lazy.go`:

1. Check `os.Stat("/dev/nvidia0")`. If absent, skip CDI generation.
2. If `/etc/cdi/nvidia.yaml` already exists and is non-empty, preserve it (allows custom DinD images to override).
3. Otherwise generate a valid CDI v0.6.0 spec (`kind: nvidia.com/gpu`, device `all`) containing:
   - Existing device nodes matching `/dev/nvidia*` and `/dev/dri/*`
   - Existing host-injected NVIDIA user-space shared libraries (`/usr/lib/x86_64-linux-gnu/libcuda.so*`, `libnvidia-ml.so*`, `libnvidia-ptxjitcompiler.so*`, `libnvidia-nvvm.so*`, `libnvidia-opencl.so*`, `libGLX_nvidia.so*`, `libEGL_nvidia.so*`, `libGLESv2_nvidia.so*`, `/usr/bin/nvidia-smi`, `/usr/share/glvnd/egl_vendor.d/10_nvidia.json`, `/etc/vulkan/icd.d/nvidia_icd.json`)
   - **HAMi enforcement**: When `/usr/local/vgpu` exists, mount `/usr/local/vgpu` (read-only) and `/etc/ld.so.preload` (read-only, if present) into the CDI spec, and propagate all current `CUDA_DEVICE_*` environment variables (`CUDA_DEVICE_MEMORY_LIMIT_*`, `CUDA_DEVICE_SM_LIMIT_*`, `CUDA_DEVICE_MEMORY_SHARED_CACHE`, etc.) so nested `docker run --gpus all` containers cannot bypass HAMi VRAM or SM caps.

### 5.2 `runner-wayland` Sway Launch Script

In `docker/images/runner-wayland/rootfs/usr/local/libexec/rc-wayland/sway`:

```sh
if [ -z "${WLR_RENDERER:-}" ]; then
  render_node=""
  for dev in /dev/dri/renderD*; do
    if [ -r "$dev" ] && [ -w "$dev" ]; then
      render_node="$dev"
      break
    fi
  done
  if [ -n "$render_node" ]; then
    export WLR_RENDERER=gles2
    export WLR_DRM_DEVICES="${WLR_DRM_DEVICES:-$render_node}"
  else
    export WLR_RENDERER=pixman
  fi
fi
```

---

## 6. Phased PR Slices & Verification Matrix

| Slice | Scope | Required Tests & Verification |
| --- | --- | --- |
| **PR 1** | Wire `defaults.workspace.runtimeClassName`; fix `warmPodMatchesWorkspace` `RuntimeClassName` check; fix `runner-wayland` Sway script; add `pkg/k8s/corev1x`, `pkg/k8s/metav1x`, and `podresize` `Claims` preservation; commit Design Doc + Spec | Unit tests (`go test -race ./pkg/k8s/... ./internal/controllers/workspaces/...`), regression test for cross-runtime warm pool mismatch, `make lint` |
| **PR 2** | `RuntimeProfile` model + built-in defaults (`runc`, `gvisor`, `sysbox-*`, `kata-*`) + `managerConfig.runtimeProfiles`; `IncompatibleRuntimeCapabilities` validation; `hostUsers: false` + unprivileged DinD + Sysbox WarmPool; CEL `workspace.hasGPU` / `workspace.hasResourceClaims` | Table-driven compatibility tests covering all 4 runtimes × DinD/Block/GPU/SPIFFE; WarmPool Sysbox pre-warm + in-place resize test; `make lint test` |
| **PR 3** | `pkg/k8s/resourceclaim`; CRD `spec.gpu.deviceClassName` + `spec.resourceClaims`; `managerConfig.gpu.mode: dra`; `ResourceClaimTemplate` create/rotate/GC lifecycle; topology hash + WarmPool bypass; RBAC & Helm chart sync | `make manifests generate`; unit tests for template hashing, immutable rollover GC, Suspend/Wake, reserved `rc-gpu` collision, `PodLevelResources` + `Claims` preservation; live cluster smoke test on `sysbox-runc` + `hami-dra` |
| **PR 4** | `rc-kube docker-lazy` auto-CDI (`/etc/cdi/nvidia.yaml`) with HAMi propagation | Unit tests for CDI YAML generation (plain NVIDIA vs HAMi present vs custom CDI pre-existing); live `docker run --gpus all` test verifying `nvidia-smi` reports HAMi-capped VRAM inside nested DinD |
