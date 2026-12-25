# Specification: Runtime Definitions, Sysbox Unprivileged DinD, and Kubernetes DRA GPU

> **Migration notice (2026-12-25):** the `internal/` package paths below predate the
> process-zone restructure. `internal/runtime/platform` is now `internal/k8s/podspec`,
> `internal/runtime/rckube` is `internal/rckube/supervisor` (with `shell`, `editsession`,
> and `install` split out), `internal/execution` is `internal/common/process` and
> `internal/k8s/podexec`, `internal/lifecycle` is `internal/common/lifecycle` and
> `internal/rckube/actions`, `internal/storagearchive` is `internal/objects/workspaces/archive`,
> `internal/repositoryaccess` and `internal/worktrees` are under `internal/objects/repositories/`,
> and the Pod-side protocol servers are `internal/datad/{envdserver,execdserver,sshserver,deviceserver}`.
> See the AGENTS.md project structure for the current layout.

- **Status**: Implemented (PRs #482–#486)
- **Companion Design Doc**: [runtime-profiles-and-dra-gpu.md](runtime-profiles-and-dra-gpu.md)
- **Target API Versions**: `configs.rc.ayaka.io/v1alpha1`, `workspaces.rc.ayaka.io/v1alpha1`, `config.rc.ayaka.io/v1alpha1`, `resource.k8s.io/v1`

> **Migration notice (ADR 0016):** RuntimeDefinitions no longer stack.
> Exactly one definition, the selecting one with the highest priority, applies
> to a workload; a tie at the top fails resolution. Its Pod requirements
> combine with the workload's by one rule per field, and conflicts fail
> resolution. Manager config `docker.nodeSelector` and `docker.tolerations`
> (and their flags) are removed; express them as a RuntimeDefinition. Resize
> behavior comes only from Capabilities. See
> [ADR 0016](../adr/0016-resolve-one-runtime-definition-per-workload.md).
> The sections below describe the design before that decision.

---

## 1. Goals & Non-Goals

### Goals
1. Support `runc`, `gvisor` (`runsc`/`nvproxy`), `sysbox-runc`, and `kata-*` in the same cluster through a declarative `RuntimeDefinition` capability model with zero RuntimeClass string checks in Pod builders.
2. Support unprivileged Docker-in-Docker (`hostUsers: false`, non-privileged `docker` sidecar, `Filesystem` PVC) on `sysbox-runc`, including `WorkspaceWarmPool` pre-warming and in-place `pods/resize`.
3. Support Kubernetes DRA GPU allocation (`resource.k8s.io/v1` `ResourceClaimTemplate`) for both `Workspace.spec.gpu` (via `gpu.mode: DRA`) and generic `Workspace.spec.resourceClaims`.
4. Preserve `ResourceRequirements.Claims` across `PodLevelResources`, `SplitDockerResources`, and `pods/resize`, and fan out claims to both `rc-kube` and `docker` sidecars in a single Pod render pass.
5. Auto-generate `/etc/cdi/nvidia.yaml` (CNCF CDI `specs-go` v1.1.0) inside `rc-kube` lazy Docker when `/dev/nvidia[0-9]*` is present, propagating HAMi `/usr/local/vgpu` (`rw,nosuid,nodev,rbind`), `/etc/ld.so.preload`, and `CUDA_DEVICE_*` so nested `docker run --device nvidia.com/gpu=all` containers enforce HAMi limits.

### Non-Goals
- Pre-warming GPU or DRA Pods in `WorkspaceWarmPool` (GPU/DRA Workspaces always cold-start).
- Automating host-level `sysbox-deploy-k8s`, containerd drop-ins, or host `/dev/dri/renderD*` udev rules from `rc-controller-manager`.

---

## 2. Shared `pkg/k8s/` Package Contracts

All packages under `pkg/k8s/` MUST remain free of `internal/` imports and pass `go test -race ./pkg/k8s/...`.

### 2.1 `pkg/k8s/runtimedef` (New)

Uses Protobuf `oneof`-compatible discriminated unions (at most one branch set, enforced by `Validate`) and native Kubernetes `corev1` scheduling/volume types. The same `Definition` type represents both a resolved runtime definition and a partial rule override (absent sub-messages inherit from the base definition; setting a `oneof` union replaces that union).

```go
package runtimedef

type SPIFFEMode string // "CSI" | "PodCertificate"

type DockerCapabilityDisabled struct{}
type DockerCapabilityUnprivileged struct{}
type DockerCapabilityPrivileged struct{}
type DockerCapabilityUnsafePrivileged struct{}

type DockerCapability struct {
	Disabled         *DockerCapabilityDisabled         `json:"disabled,omitempty"`
	Unprivileged     *DockerCapabilityUnprivileged     `json:"unprivileged,omitempty"`
	Privileged       *DockerCapabilityPrivileged       `json:"privileged,omitempty"`
	UnsafePrivileged *DockerCapabilityUnsafePrivileged `json:"unsafePrivileged,omitempty"`
}

type SPIFFECapability struct {
	Modes []SPIFFEMode `json:"modes,omitempty"`
}

type TrustCapability struct {
	SPIFFE *SPIFFECapability `json:"spiffe,omitempty"`
}

type GPUCapabilityDisabled struct{}
type GPUCapabilityHostDevice struct{}
type GPUCapabilityNVProxy struct{}
type GPUCapabilityVFIO struct{}

type GPUCapability struct {
	Disabled   *GPUCapabilityDisabled   `json:"disabled,omitempty"`
	HostDevice *GPUCapabilityHostDevice `json:"hostDevice,omitempty"`
	NVProxy    *GPUCapabilityNVProxy    `json:"nvproxy,omitempty"`
	VFIO       *GPUCapabilityVFIO       `json:"vfio,omitempty"`
}

type ResourceResizeBehaviorInPlace struct{}
type ResourceResizeBehaviorRebuild struct{}

type ResourceResizeBehavior struct {
	InPlace *ResourceResizeBehaviorInPlace `json:"inPlace,omitempty"`
	Rebuild *ResourceResizeBehaviorRebuild `json:"rebuild,omitempty"`
}

type ResourceResizeCapability struct {
	ResizeBehavior *ResourceResizeBehavior `json:"resizeBehavior,omitempty"`
}

type ResourcesCapability struct {
	GPU    *GPUCapability            `json:"gpu,omitempty"`
	CPU    *ResourceResizeCapability `json:"cpu,omitempty"`
	Memory *ResourceResizeCapability `json:"memory,omitempty"`
}

type StorageVolumeCapability struct {
	Modes []corev1.PersistentVolumeMode `json:"modes,omitempty"` // "Filesystem" | "Block"
}

type ToggleCapability struct {
	Supported *bool `json:"supported,omitempty"`
}

type StorageCapability struct {
	Volume *StorageVolumeCapability `json:"volume,omitempty"`
	LXCFS  *ToggleCapability        `json:"lxcfs,omitempty"`
}

type Capabilities struct {
	Docker    *DockerCapability    `json:"docker,omitempty"`
	Trust     *TrustCapability     `json:"trust,omitempty"`
	Resources *ResourcesCapability `json:"resources,omitempty"`
	Storage   *StorageCapability   `json:"storage,omitempty"`
}

type PodRequirements struct {
	HostUsers    *bool               `json:"hostUsers,omitempty"`
	NodeSelector map[string]string   `json:"nodeSelector,omitempty"`
	Affinity     *corev1.Affinity    `json:"affinity,omitempty"`
	Tolerations  []corev1.Toleration `json:"tolerations,omitempty"`
}

type Definition struct {
	Pod          *PodRequirements `json:"pod,omitempty"`
	Capabilities *Capabilities    `json:"capabilities,omitempty"`
}

func ResolveDefault(runtimeClassName string) Definition
func (d Definition) ApplyOverride(override Definition) Definition
func (d Definition) Validate(fldPath *field.Path) field.ErrorList
```

### 2.2 `pkg/k8s/resourceclaim` (New)

```go
package resourceclaim

type GPURequest struct {
	DeviceClassName   string
	Count             int64
	Memory            *resource.Quantity
	MemoryCapacityKey string // defaults to "memory"
	Cores             int64
	CoresCapacityKey  string // defaults to "cores"
}

type GPUTemplateSpec struct {
	Namespace string
	OwnerName string
	OwnerRef  metav1.OwnerReference
	Request   GPURequest
	Labels    map[string]string
}

func BuildGPUTemplate(spec GPUTemplateSpec) (*resourcev1.ResourceClaimTemplate, error)
func MergePodClaims(synthesized *corev1.PodResourceClaim, userClaims []corev1.PodResourceClaim) ([]corev1.PodResourceClaim, error)
func BuildContainerClaims(podClaims []corev1.PodResourceClaim) []corev1.ResourceClaim
func AttachClaims(container *corev1.Container, claims []corev1.ResourceClaim)
func ComputePodClaimsHash(podClaims []corev1.PodResourceClaim) (string, error)
```

### 2.3 `pkg/k8s/podresize` (Updated)

- `NonResizableResources(req corev1.ResourceRequirements) corev1.ResourceRequirements` MUST deep-clone `req.Claims` onto the returned struct.
- `ResizableOnlyResources(req corev1.ResourceRequirements) corev1.ResourceRequirements` continues to carry only `cpu` and `memory` (no `Claims`, since Kubernetes `pod.Spec.Resources` does not accept `Claims`).
- `EqualResources` / resize diff checks MUST ignore `Claims` (claim changes are handled via plan fingerprint Pod replacement, not `pods/resize`).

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
	// gpu.mode is "DRA". Ignored in "Extended" mode.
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

### 3.2 Cluster-Scoped `RuntimeDefinition` CRD (`configs.rc.ayaka.io/v1alpha1`)

```yaml
apiVersion: configs.rc.ayaka.io/v1alpha1
kind: RuntimeDefinition
metadata:
  name: sysbox-gpu
spec:
  priority: 10
  match:
    runtimeClasses: ["sysbox-*"]
    when: "hasGPU || hasResourceClaims"
  pod:
    hostUsers: false
    nodeSelector:
      sysbox-runtime: running
    affinity: {}
    tolerations: []
  capabilities:
    docker:
      unprivileged: {}
    trust:
      spiffe:
        modes: [CSI, PodCertificate]
    resources:
      gpu:
        hostDevice: {}
      cpu:
        resizeBehavior:
          inPlace: {}
      memory:
        resizeBehavior:
          inPlace: {}
    storage:
      volume:
        modes: [Filesystem]
      lxcfs:
        supported: false
```

### 3.3 `rc-manager-config` (`config.rc.ayaka.io/v1alpha1`)

```yaml
apiVersion: config.rc.ayaka.io/v1alpha1
gpu:
  mode: DRA # "Extended" (default) | "DRA"
  # Extended-resource names (used when mode == "Extended"):
  resource: nvidia.com/gpu
  memoryResource: nvidia.com/gpumem
  coresResource: nvidia.com/gpucores
  # DRA settings (used when mode == "DRA"):
  dra:
    deviceClassName: gpu.example.com
    driverType: HostDevice # "HostDevice" (default) | "VFIO"
    memoryCapacityKey: memory
    coresCapacityKey: cores
```

#### Backward Compatibility Rules
1. If `gpu.mode` is omitted, it defaults to `"Extended"`.
2. When no `RuntimeDefinition` CRs exist in the cluster, `runtimedef.ResolveDefault` applies built-in defaults for `kata-*`, `sysbox-*`, `gvisor*`/`runsc*`, and default `runc`, and legacy `docker.runtimeClass` / `docker.nodeSelector` / `docker.tolerations` continue to work.
3. Invalid `oneof` unions (multiple branches set) or unsupported enum values are rejected at CRD admission via Kubernetes CEL `x-kubernetes-validations` and enum schemas.

### 3.3 CEL `when` Context Extensions (`internal/managerconfig/`)

Expose two boolean fields on the rollout and `runtimeDefinitions` CEL evaluation context:

- `hasGPU` (`bool`, also `workspace.hasGPU`): `true` when `workspace.Spec.GPU != nil && workspace.Spec.GPU.Count > 0`.
- `hasResourceClaims` (`bool`, also `workspace.hasResourceClaims`): `true` when `len(workspace.Spec.ResourceClaims) > 0`.

---

## 4. Planning, Compatibility Invariants & Conditions

### 4.1 Resolution Order (`planRuntimeDefinition`)
1. Effective `runtimeClassName` via `effectiveRuntimeClassName`: explicit `spec.runtimeClassName` → `docker.runtimeClass` (when Docker is enabled) → `defaults.workspace.runtimeClassName`.
2. Resolve `runtimedef.Definition` via `managerconfig.ResolveRuntimeDefinition(evalCtx, cfg.runtimeDefinitions)` (starts from `runtimedef.ResolveDefault(rcName)` and overlays matching `RuleMatcher` rules in order).
3. Validate runtime compatibility and compute placement overlay (`pod.nodeSelector`, `pod.affinity`, `pod.tolerations`) and Docker storage volume mode downgrade (default `block` → `filesystem` when `!def.SupportsVolumeMode(corev1.PersistentVolumeBlock)`).

### 4.2 Fail-Fast Validation Rules

If any check below fails, reconciliation MUST NOT create or update the runtime Pod; it sets `Ready=False` (`IncompatibleRuntimeCapabilities`) with an actionable message:

| Check | Failure Condition |
| --- | --- |
| DinD support | `docker.enabled && def.Capabilities.Docker.Disabled != nil` |
| Unsafe `runc` DinD | `docker.enabled && def.Capabilities.Docker.UnsafePrivileged != nil && !docker.allowUnsafeDefaultRuntime` |
| Block home PVC | `homeVolumeMode == Block && !def.SupportsVolumeMode(corev1.PersistentVolumeBlock)` |
| GPU support | `hasGPU && def.Capabilities.Resources.GPU.Disabled != nil` |
| DRA driver vs Runtime | `hasGPU && gpu.mode == DRA && driverType == HostDevice && def.Capabilities.Resources.GPU.VFIO != nil` |
| DRA driver vs Runtime | `hasGPU && gpu.mode == DRA && driverType == VFIO && (GPU.HostDevice != nil \|\| GPU.NVProxy != nil)` |
| SPIFFE on microVM | `dataPlane.enabled && !def.SupportsSPIFFEMode(SPIFFEModeCSI) && dataPlane.podCertificateSigner == ""` |
| Reserved claim collision | `gpu.mode == DRA && hasGPU` and `spec.resourceClaims` contains name `"rc-gpu"` |

### 4.3 Single-Pass Pod Construction (`internal/runtime/platform/`)

- `WorkspacePodIntent` carries resolved, runtime-agnostic fields:
  - `HostUsers *bool`
  - `Docker.Unprivileged bool` (omits `Privileged: true` on the `docker` sidecar when `true`)
  - `PodResourceClaims []corev1.PodResourceClaim`
  - `ContainerResourceClaims []corev1.ResourceClaim` (attached to `rc-kube`, and to `docker` sidecar in `dockerSidecarWiring`)
- `SplitDockerResources` preserves `Claims`.
- `pod.Spec.Resources` (when `PodLevelResources=true`) receives `podresize.ResizableOnlyResources(intent.Resources)`; `rc-kube` retains `podresize.NonResizableResources(intent.Resources)`.

### 4.4 `WorkspaceWarmPool` Invariants

1. `WorkspaceWarmPool` resolves `RuntimeDefinition` through the shared `planRuntimeDefinition` and `effectiveRuntimeClassName` helpers.
2. `warmPoolTemplateHash` includes `defaultRuntimeClassName` and the resolved `runtimedef.Definition`.
3. Workspaces with `spec.gpu != nil` or `len(spec.resourceClaims) > 0` always bypass `WorkspaceWarmPool`.

### 4.5 RBAC Updates

In `internal/controllers/workspaces/workspace_controller.go` (regenerating `config/rbac/role.yaml` and `charts/rc/templates/rbac.yaml`):

```go
// +kubebuilder:rbac:groups=resource.k8s.io,resources=resourceclaimtemplates,verbs=get;list;watch;create;update;patch;delete
```

---

## 5. In-Pod Runtime Contracts

### 5.1 `rc-kube` Lazy Docker Auto-CDI (`internal/runtime/dindcdi`)

Before starting lazy `dockerd` in `cmd/rc-kube/docker_lazy.go`:

1. If `/etc/cdi/nvidia.yaml` already exists and is non-empty, preserve it.
2. Check for `/dev/nvidia[0-9]*`. If absent, skip CDI generation.
3. Render a CNCF `tags.cncf.io/container-device-interface/specs-go` (`cdiVersion: 1.1.0`, `kind: nvidia.com/gpu`, device `all`) YAML spec and write it atomically via temp file + rename:
   - Existing non-directory device nodes matching `/dev/nvidia*` and `/dev/dri/*`
   - Existing host-injected NVIDIA CLI, multi-arch driver libraries (`x86_64-linux-gnu`, `aarch64-linux-gnu`, `lib64`), and EGL/Vulkan ICD JSONs (`ro,nosuid,nodev,bind`)
   - **HAMi enforcement**: When `/usr/local/vgpu` exists, mount `/usr/local/vgpu` (`rw,nosuid,nodev,rbind`) and `/etc/ld.so.preload` (`ro,nosuid,nodev,bind`, if present), and propagate all `CUDA_DEVICE_*` environment variables (plus `NVIDIA_VISIBLE_DEVICES`).

### 5.2 `runner-wayland` Sway Launch Script (PR #482)

In `docker/images/runner-wayland/rootfs/usr/local/libexec/rc-wayland/sway`, honor `WLR_RENDERER` when explicitly set, and otherwise scan `/dev/dri/renderD*` for a readable/writable render node before enabling `gles2` (falling back to `pixman`).

---

## 6. Verification Matrix

| PR | Scope | Verification |
| --- | --- | --- |
| **#482** | `runner-wayland` Sway DRM render-node scan | Merged (`39606e35`) |
| **#483** | `pkg/k8s/runtimedef`, `pkg/k8s/resourceclaim`, `pkg/k8s/podresize` | `make fmt vet lint`, `go test -race ./pkg/k8s/...`, CI 9/9 green |
| **#484** | Workspace DRA CRD fields & `resourceclaimtemplates` RBAC | `make manifests generate fmt vet lint`, CI 9/9 green |
| **#485** | 4-layer `RuntimeDefinition` planner, Sysbox DinD, WarmPool parity | `make fmt vet lint`, `go test -race` on `managerconfig`/`platform`/`workspaces`, CI 9/9 green |
| **#486** | DRA GPU reconciler + GC, `internal/runtime/dindcdi`, KWOK E2E | `make fmt vet lint`, `go test -race`, KWOK E2E, live cluster E2E (Sysbox + HAMi DRA + nested DinD `nvidia-smi` with 2048 MiB cap) |
