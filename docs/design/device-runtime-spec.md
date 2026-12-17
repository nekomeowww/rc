# Specification: Device Runtime, Warm Pools, and Standard Endpoint Integration

- **Status**: Proposed (PR #489; CRDs in PR #490, implementation in stacked PRs)
- **Companion Design Doc**: [device-runtime.md](device-runtime.md)
- **Target API Versions**: `devices.rc.ayaka.io/v1alpha1`, `configs.rc.ayaka.io/v1alpha1`, `resource.k8s.io/v1`, `datad.device.v1alpha1` (internal gRPC)

---

## 1. Goals & Non-Goals

### Goals

1. Model cluster-cataloged virtual and physical device profiles (`DeviceDefinition`), persistent instances (`Device`), and pre-booted warm standby pools (`DeviceWarmPool`) under `devices.rc.ayaka.io/v1alpha1`.
2. Extract a standalone, zero-`internal/`-import `pkg/k8s/devicedef` package using Protobuf `oneof`-compatible discriminated unions for driver configuration, parallel to `pkg/k8s/runtimedef`.
3. Reuse `rc`'s merged infrastructure primitives without duplication:
   - `RuntimeDefinition` (`configs.rc.ayaka.io/v1alpha1`) and `pkg/k8s/runtimedef` (`PodRequirements`, `Capabilities`).
   - `pkg/k8s/resourceclaim` for Kubernetes DRA (`resource.k8s.io/v1` `ResourceClaimTemplate`) GPU and generic `resourceClaims`.
   - `pkg/k8s/reconcilex` and `pkg/utils/digest` for controller reconciliation and canonical spec hashing.
   - `rc`'s existing `datad` primitives (`execd` / `ssh`) for command execution and file transfer.
4. Support GPU/DRA pre-warming in `DeviceWarmPool` with strict pool-key matching, atomic 1:1 Pod + PVC ownership transfer, and 0% CPU `Paused` standby pods.
5. Coordinate `Pause` / `Resume` and idle activity detection strictly through an isolated internal gRPC contract (`apis/proto/datad/device/v1alpha1`) between `rc-manager` and `rc-kube`.
6. Enable zero-kubeconfig Workspace-to-Device interconnect via per-Device ClusterIP `Service`, per-Device bearer token `Secret`, and per-Workspace hot-synced Projected Secrets (`/run/rc/devices/`), plus generic `spec.sidecars` / `spec.envFrom` injection for external platform device gateways.

### Non-Goals (v1alpha1)

- **No guest UI automation / phone-use wrapper in `rc`**: `rc` MUST NOT implement, wrap, or translate guest UI automation primitives (`tap`, `swipe`, `type`, accessibility trees, W3C WebDriver adapters, or `idb` shims). Those belong in the runtime image's native input stream, an optional sidecar, or an upper-layer phone-use/computer-use agent. *(Physical chassis/hardware controls such as power/volume/side buttons, foldable hinge angle, and orientation are modeled separately as hardware controls in §3.4.)*
- **No Workspace-initiated `Device` CRUD control proxy**: Workspace Pods cannot create, pause, or delete `Device` CRs via `rc-manager` in v1alpha1 (hosted platforms enforce tenant auth/quotas/billing in their own control plane).
- **No automatic `NetworkPolicy` synthesis**: Network isolation between Workspaces and Device Services is left to cluster operators in v1alpha1.
- **No CSI `VolumeSnapshot` cloning for `DeviceWarmPool`**: Each warm replica owns a dedicated 1:1 writable PVC adopted atomically on claim.
- **No blocking finalizer on `DeviceDefinition`**: Deleting a `DeviceDefinition` is never blocked by referencing `Device` or `DeviceWarmPool` objects (matching `RuntimeDefinition`).

---

## 2. Shared `pkg/k8s/` Package Contracts

All packages under `pkg/k8s/` MUST remain free of `internal/` imports and pass `go test -race ./pkg/k8s/...`.

### 2.1 `pkg/k8s/devicedef` (New)

Parallel to `pkg/k8s/runtimedef`, `pkg/k8s/devicedef` defines the Protobuf `oneof`-compatible driver union, endpoint declarations, image asset declarations, validation, and override semantics.

```go
package devicedef

type DriverKind string

const (
	DriverKindUnset    DriverKind = ""
	DriverKindX86Sim   DriverKind = "x86Sim"
	DriverKindPeachSim DriverKind = "peachSim"
	DriverKindAndroid  DriverKind = "android"
	DriverKindQEMU     DriverKind = "qemu"
	DriverKindExternal DriverKind = "external"
)

type Fidelity string // "Fast" | "High"

type X86SimDriverConfig struct {
	Fidelity    Fidelity `json:"fidelity,omitempty"`
	DisplayPort int32    `json:"displayPort,omitempty"` // default 7380
	NonRoot     *bool    `json:"nonRoot,omitempty"`     // default true
}

type PeachSimDriverConfig struct {
	Fidelity Fidelity `json:"fidelity,omitempty"`
}

type AndroidDriverConfig struct {
	RequireKVM *bool  `json:"requireKVM,omitempty"` // default true
	AVDProfile string `json:"avdProfile,omitempty"`
	ADBPort    int32  `json:"adbPort,omitempty"`    // default 5555
}

type QEMUDriverConfig struct {
	RequireKVM *bool  `json:"requireKVM,omitempty"` // default true
	Machine    string `json:"machine,omitempty"`
	VNCPort    int32  `json:"vncPort,omitempty"`    // default 5900
}

type ExternalDriverConfig struct {
	Address string `json:"address,omitempty"`
}

// DriverConfig is a Protobuf oneof-compatible discriminated union.
// Exactly one branch MUST be set on DeviceDefinition; at most one branch
// MAY be set on Device.spec.driverOverride.
type DriverConfig struct {
	X86Sim   *X86SimDriverConfig   `json:"x86Sim,omitempty"`
	PeachSim *PeachSimDriverConfig `json:"peachSim,omitempty"`
	Android  *AndroidDriverConfig  `json:"android,omitempty"`
	QEMU     *QEMUDriverConfig     `json:"qemu,omitempty"`
	External *ExternalDriverConfig `json:"external,omitempty"`
}
```

#### `pkg/k8s/devicedef` Invariants

1. `(*DriverConfig).Kind() DriverKind` returns the single active branch or `DriverKindUnset`.
2. `(*DriverConfig).Validate(fldPath *field.Path) field.ErrorList` rejects `> 1` set branches (`field.Invalid`) and validates branch-specific ranges (for example port `1..65535`). On `DeviceDefinition`, `0` set branches is rejected (`field.Required`).
3. `(*DriverConfig).ApplyOverride(override *DriverConfig) (DriverConfig, error)`:
   - When `override == nil` or `override.Kind() == DriverKindUnset`, returns a deep copy of the receiver.
   - When `override.Kind() != receiver.Kind()`, returns `ErrDriverMismatch` (matched with `errors.Is`).
   - Otherwise merges non-zero/non-nil override fields onto a deep copy of the active branch.
4. `EndpointSpec`, `EndpointProtocol`, `EndpointTransport`, `ImageAsset`, `FormFactor`, `OSInfo`, and `AssetProvenance` live in `pkg/k8s/devicedef` with deterministic `Validate(fldPath)` and `zz_generated.deepcopy.go`.

### 2.2 Reused `pkg/k8s/` Packages

- `pkg/k8s/runtimedef`: `PodRequirements` (`hostUsers`, `nodeSelector`, `affinity`, `tolerations`) is embedded by pointer in `DeviceRuntimeDefaults`, `DeviceSpec`, and `DeviceWarmPoolSpec`.
- `pkg/k8s/resourceclaim`: Used by `DeviceReconciler` and `DeviceWarmPoolReconciler` to reconcile DRA `ResourceClaimTemplate`s and attach `PodResourceClaim`s.
- `pkg/k8s/reconcilex` and `pkg/utils/digest`: Used for reconciliation helpers and canonical pool-key / definition digests.

---

## 3. API & Configuration Schemas

### 3.1 `DeviceDefinition` (`devices.rc.ayaka.io/v1alpha1`, cluster-scoped)

- Short names: `devdef`, `devdefs`.
- Registered in `internal/rcctl/cluster/restmapper.go` under `clusterScopedKinds` (no discovery round trips in `rcctl`).
- Key `spec` fields:
  - `platform` (`AppleiOS` | `Android` | `LinuxVM` | `RaspberryPi` | `Custom`)
  - `driver` (`devicedef.DriverConfig` — required, exactly one `oneof` branch)
  - `displayName`, `description`, `model`
  - `os` (`devicedef.OSInfo`) and optional `provenance` (`devicedef.AssetProvenance`)
  - `image` (default runtime container image)
  - `assets` (`[]devicedef.ImageAsset`, mounted via Kubernetes `pod.spec.volumes[].image`, KEP-4639)
  - `endpoints` (`[]devicedef.EndpointSpec`, keyed by `name`, advisory native port hints)
  - `formFactor` (`devicedef.FormFactor`)
  - `defaults` (`DeviceRuntimeDefaults`): `runtimeClassName`, `pod` (`*runtimedef.PodRequirements`), `resources`, `gpu` (`*DeviceGPU` with `count`, `memory`, `cores`, `deviceClassName`), `resourceClaims` (`[]corev1.PodResourceClaim`), `storageSize`, `storageClassName`, `volumeMode`, `env`, `idleTimeout`.

### 3.2 `Device` (`devices.rc.ayaka.io/v1alpha1`, namespaced)

- Short names: `dev`, `devs`.
- Key `spec` fields:
  - `definitionRef` (`{ name }`, required)
  - `warmPoolName` (optional same-namespace `DeviceWarmPool` name)
  - `desiredState` (`Running` | `Paused` | `Suspended`, default `Running`)
  - `image`, `runtimeClassName` (optional overrides)
  - `driverOverride` (`*devicedef.DriverConfig`, optional same-driver tunable override)
  - `pod` (`*runtimedef.PodRequirements`), `resources`, `gpu` (`*DeviceGPU`), `resourceClaims` (`[]corev1.PodResourceClaim`)
  - `storage` (`*DeviceStorageSpec`: `size`, `storageClassName`, `volumeMode`)
  - `serviceAccountName`, `imagePullSecrets`
  - `env` (`[]corev1.EnvVar`), `envFrom` (`[]corev1.EnvFromSource`), `sidecars` (`[]corev1.Container`)
  - `attachments` (`[]DeviceWorkspaceAttachment`: `{ workspaceName, alias }`)
  - `idleTimeout`, `maxRunDuration`
  - `endpoints` (`[]devicedef.EndpointSpec`, optional overrides/extensions)
- Key `status` fields:
  - `phase` (`Pending` | `Provisioning` | `Booting` | `Running` | `Paused` | `Suspending` | `Suspended` | `Failed`)
  - `conditions` (`Ready`, `DefinitionResolved`, `StorageReady`, `RuntimeReady`, `EndpointsReady`)
  - `observedGeneration`, `platform`, `driverKind`, `model`
  - `runtimePodName`, `runtimePodIP`, `stateVolumeClaimName`
  - `serviceName`, `accessTokenSecretName`
  - `endpoints` (`[]DeviceEndpointStatus`: `name`, `protocol`, `transport`, `port`, `path`, `serviceAddress`, `ready`)
  - `attachedWorkspaces` (`[]string`)
  - `lastActivityTime`, `runningSince`, `suspendedAt`

### 3.3 `DeviceWarmPool` (`devices.rc.ayaka.io/v1alpha1`, namespaced)

- Short names: `dwp`.
- Key `spec` fields:
  - `definitionRef` (`{ name }`, required)
  - `replicas` (`int32`, `>= 0`)
  - `pauseWhenReady` (`*bool`, default `true`)
  - `image`, `runtimeClassName`, `driverOverride`, `pod`, `resources`, `gpu`, `storage`, `serviceAccountName`, `imagePullSecrets`
- Key `status` fields:
  - `observedGeneration`, `totalReplicas`, `readyReplicas`, `conditions`

### 3.4 Device Lifecycle & Hardware gRPC (`apis/proto/datad/device/v1alpha1/`)

Generated into `apis/sdk/go/datad/device/v1alpha1/` via `buf.gen.yaml`. Split into **two strictly separated services** so controller-only lifecycle operations are never exposed to attached Workspaces or end users, while physical bezel/chassis controls remain cleanly available for UI frames (for example side/volume/action buttons, foldable hinge, and orientation) without crossing into guest UI automation.

#### A. `DeviceLifecycleService` (`lifecycle.proto` — controller-only, isolated port)

Served by `rc-kube` on a dedicated internal port (for example `44774`), **never** advertised in `Device.status.endpoints` or the Workspace-facing `Service`. Authenticated with a controller-only internal bearer token Secret (`rc-device-<name>-internal-token`) or SPIFFE mTLS when `RuntimeDefinition.Capabilities.Trust.SPIFFE` is enabled.

```protobuf
syntax = "proto3";

package datad.device.v1alpha1;

import "google/protobuf/timestamp.proto";

enum GuestState {
  GUEST_STATE_UNSPECIFIED = 0;
  GUEST_STATE_STOPPED = 1;
  GUEST_STATE_BOOTING = 2;
  GUEST_STATE_RUNNING = 3;
  GUEST_STATE_PAUSED = 4;
  GUEST_STATE_STOPPING = 5;
  GUEST_STATE_FAILED = 6;
}

service DeviceLifecycleService {
  // GetStatus reports the live guest state and latest observed endpoint/stream
  // activity so rc-manager can track readiness and enforce spec.idleTimeout.
  rpc GetStatus(GetStatusRequest) returns (GetStatusResponse);

  // Start boots the guest emulator/VM inside an already-scheduled Pod.
  rpc Start(StartRequest) returns (StartResponse);

  // Stop gracefully shuts down the guest and flushes state to the writable PVC
  // before rc-manager terminates the Pod on transition to Suspended.
  rpc Stop(StopRequest) returns (StopResponse);

  // Reboot restarts the guest OS in place without recreating the Kubernetes Pod,
  // preserving node placement, DRA GPU claims, and mounted volumes.
  rpc Reboot(RebootRequest) returns (RebootResponse);

  // Pause freezes guest processes at ~0% CPU while retaining memory/page cache
  // for sub-second resume.
  rpc Pause(PauseRequest) returns (PauseResponse);

  // Resume unfreezes a previously paused guest.
  rpc Resume(ResumeRequest) returns (ResumeResponse);
}
```

#### B. `DeviceHardwareService` (`hardware.proto` — physical chassis & bezel controls)

Exposes **physical hardware-level controls** (analogous to IPMI/Redfish or a phone's physical bezel) declared by `DeviceDefinition.spec.formFactor`. Explicitly excludes guest UI automation (`tap`, `swipe`, `type`, accessibility trees). Unsupported operations on a given device (for example `SetFoldState` on a non-foldable phone) MUST return gRPC `UNIMPLEMENTED`.

```protobuf
syntax = "proto3";

package datad.device.v1alpha1;

enum HardwareButton {
  HARDWARE_BUTTON_UNSPECIFIED = 0;
  HARDWARE_BUTTON_SIDE = 1;
  HARDWARE_BUTTON_LOCK = 2;
  HARDWARE_BUTTON_HOME = 3;
  HARDWARE_BUTTON_VOLUME_UP = 4;
  HARDWARE_BUTTON_VOLUME_DOWN = 5;
  HARDWARE_BUTTON_ACTION = 6;
  HARDWARE_BUTTON_MUTE = 7;
  HARDWARE_BUTTON_BACK = 8;
}

enum Orientation {
  ORIENTATION_UNSPECIFIED = 0;
  ORIENTATION_PORTRAIT = 1;
  ORIENTATION_LANDSCAPE_LEFT = 2;
  ORIENTATION_LANDSCAPE_RIGHT = 3;
  ORIENTATION_PORTRAIT_UPSIDE_DOWN = 4;
}

service DeviceHardwareService {
  // GetHardwareInfo returns static form-factor metadata and current chassis
  // state (orientation, fold angle, supported hardware buttons).
  rpc GetHardwareInfo(GetHardwareInfoRequest) returns (GetHardwareInfoResponse);

  // PressButton triggers a physical hardware button press (with optional hold
  // duration for long-press / power menu / screenshot combos).
  rpc PressButton(PressButtonRequest) returns (PressButtonResponse);

  // SetFoldState adjusts foldable posture (folded/unfolded or hinge angle in degrees).
  rpc SetFoldState(SetFoldStateRequest) returns (SetFoldStateResponse);

  // SetOrientation rotates the physical device orientation.
  rpc SetOrientation(SetOrientationRequest) returns (SetOrientationResponse);
}
```

---

## 4. Planning, Compatibility Invariants & Conditions

### 4.1 Resolution Order (`planDeviceRuntime`)

1. Fetch `DeviceDefinition` by `Device.spec.definitionRef.name`.
   - If missing and the `Device` already has a live Pod, keep the running Pod untouched and set `DefinitionResolved=False (Reason=DefinitionNotFound)`.
   - If missing and no Pod exists (cold start), fail reconciliation without creating resources (`Ready=False, Reason=DefinitionNotFound`).
2. Merge `DeviceDefinition.spec.driver` with `Device.spec.driverOverride` via `DriverConfig.ApplyOverride`.
   - On `devicedef.ErrDriverMismatch`, fail fast (`Ready=False, Reason=DriverMismatch`).
   - Run `Validate` on effective driver, assets, and endpoints (`Ready=False, Reason=InvalidDriverConfig` on failure).
3. Resolve effective `runtimeClassName` (`Device.spec.runtimeClassName` -> `DeviceDefinition.spec.defaults.runtimeClassName` -> cluster default) and evaluate matching `RuntimeDefinition` objects via `pkg/k8s/runtimedef` (`Capabilities` + `PodRequirements`).
4. Layer `PodRequirements` in deterministic order: `RuntimeDefinition.Pod` -> `DeviceDefinition.spec.defaults.pod` -> `Device.spec.pod` (absent fields inherit; set fields override).
5. Resolve GPU & DRA via `pkg/k8s/resourceclaim` (`Device.spec.gpu` -> `DeviceDefinition.spec.defaults.gpu`; `Device.spec.resourceClaims` -> `DeviceDefinition.spec.defaults.resourceClaims`).
6. Build Pod spec in a single pass:
   - Mount each `DeviceDefinition.spec.assets` entry as a read-only `corev1.ImageVolumeSource` (`pod.spec.volumes[].image`).
   - Mount writable state PVC at the driver's data path.
   - Inject `rc-kube` internal lifecycle server + existing `datad` (`execd` / `ssh`) if configured.
   - Append `Device.spec.sidecars`, `env`, and `envFrom`.

### 4.2 Fail-Fast Validation Rules

| Condition / Reason | Trigger |
| --- | --- |
| `DefinitionResolved=False`, `DefinitionNotFound` | Referenced `DeviceDefinition` does not exist |
| `Ready=False`, `DriverMismatch` | `Device.spec.driverOverride` selects a different `oneof` branch than `DeviceDefinition.spec.driver` |
| `Ready=False`, `InvalidDriverConfig` | `devicedef.Validate` reports invalid ports, duplicate endpoint names, or 0/>1 `oneof` branches |
| `Ready=False`, `UnsupportedVolumeMode` | Requested `storage.volumeMode` is rejected by resolved `RuntimeDefinition.Capabilities.Storage.Volume` |
| `Ready=False`, `RuntimeCapabilityConflict` | Driver requires `/dev/kvm` or GPU passthrough incompatible with resolved `RuntimeDefinition` |

### 4.3 `DeviceDefinition` Immutability & Rollover Semantics

- **Running `Device`s**: Editing a `DeviceDefinition` MUST NOT forcibly delete or recreate already-running `Device` Pods. Changes take effect on the next cold start (for example after `Suspended` -> `Running`).
- **`DeviceWarmPool` rollover**: Each warm Pod carries an annotation with the canonical SHA-256 digest (`pkg/utils/digest.SHA256JSONHex`) of the effective pool spec (`DeviceDefinition` generation/digest + `DeviceWarmPool.spec`). Unclaimed warm Pods whose digest no longer matches are terminated and replaced up to `spec.replicas`.
- **Deletion**: `DeviceDefinition` has no blocking finalizer.

### 4.4 `DeviceWarmPool` Invariants

1. **GPU & DRA pre-warming supported**: Unlike `WorkspaceWarmPool`, `DeviceWarmPool` MAY pre-warm GPU/DRA Pods (reconciling per-replica `ResourceClaimTemplate` via `pkg/k8s/resourceclaim` when `gpu.mode == DRA`).
2. **Strict pool-key matching**: A `Device` with `spec.warmPoolName` is eligible to claim a warm Pod ONLY when ALL of the following hold:
   - The `Device` does **not** already own a persistent state PVC (`status.stateVolumeClaimName == ""`, so resuming from `Suspended` always re-attaches the existing PVC and cold-boots).
   - `Device.spec.resourceClaims`, `Device.spec.sidecars`, and `Device.spec.pod` are empty (any per-Device override bypasses the pool and cold-starts).
   - `definitionRef`, effective `image`, `runtimeClassName`, `gpu`, `storageClassName`, and canonical `driver` digest equal the pool's spec.
3. **Atomic 1:1 Pod + PVC adoption**:
   - Each warm replica consists of one warm Pod (`devices.rc.ayaka.io/warmpool-state=available`) and one bound writable PVC (`devices.rc.ayaka.io/warmpool-pvc=<pvc>`).
   - Claiming performs a `resourceVersion`-guarded CAS update flipping the warm Pod label to `claimed` and transferring `ownerReferences` on both the Pod and PVC from the `DeviceWarmPool` to the claiming `Device`.
   - If the warm Pod was frozen (`pauseWhenReady: true`), the `Device` controller invokes internal gRPC `DeviceLifecycleService.Resume` before marking `Ready=True`.
   - On CAS conflict, the controller retries against the next available warm Pod; if none is ready, it falls back to cold boot.

### 4.5 Workspace Interconnect & External Device Gateway

- **Per-Device Service & Token**: Every `Running`/`Paused` `Device` owns:
  - ClusterIP `Service` (`rc-device-<name>`) exposing ONLY `status.endpoints[]` ports (never the internal gRPC lifecycle port).
  - Scoped bearer token `Secret` (`rc-device-<name>-token`).
- **Workspace hot-mount (`/run/rc/devices/`)**:
  - For each `Workspace` referenced by `Device.spec.attachments`, the controller reconciles a per-Workspace Secret (`rc-workspace-<ws>-devices`) containing `manifest.json` (attached device aliases, platform, driverKind, model, `serviceAddress`, and advertised `endpoints`) plus `tokens/<alias>`.
  - Mounted into the Workspace Pod as a read-only Projected Secret at `/run/rc/devices/`, so kubelet hot-syncs attach/detach updates without restarting the Workspace Pod.
- **External Device Gateway**:
  - Hosting platforms inject an outbound-connecting connector container via `Device.spec.sidecars` and scoped credentials via `Device.spec.envFrom` / `Device.spec.env`. The connector dials outbound to the platform's device gateway and bridges HTTP/WebSocket port tunnels and exec relay to `127.0.0.1:<port>` inside the Pod without requiring `rc-data-plane-gateway` or kubeconfig.

### 4.6 RBAC Updates (`config/rbac/role.yaml` & `charts/rc/templates/rbac.yaml`)

- `devices.rc.ayaka.io`: `devicedefinitions`, `devices`, `devicewarmpools` (`get;list;watch;create;update;patch;delete`), plus `/status` (`get;update;patch`) and `/finalizers` (`update`).
- Reuses existing controller RBAC for `configs.rc.ayaka.io/runtimedefinitions` (`get;list;watch`), `resource.k8s.io/resourceclaimtemplates` (`get;list;watch;create;update;patch;delete`), and core `pods`, `persistentvolumeclaims`, `services`, `secrets`, `events`.

---

## 5. Verification Matrix

| Layer | Target Package / Suite | Required Checks |
| --- | --- | --- |
| `pkg/k8s/devicedef` | `go test -race ./pkg/k8s/devicedef/...` | `oneof` validation (0, 1, >1 branches), `ErrDriverMismatch`, `ApplyOverride` immutability, zero `internal/` imports (`make lint-arch`) |
| CRDs & RESTMapper | `make manifests generate fmt vet lint`, `go test -race ./apis/kubernetes/devices/v1alpha1/... ./internal/rcctl/cluster/...` | Generated CRD YAML up to date, `TestRESTMapperMatchesEveryRCCustomResourceDefinition` passes with cluster-scoped `DeviceDefinition`, `k8stest` registers all 3 CRDs |
| Internal Protobuf | `buf lint`, `buf generate` | `apis/proto/datad/device/v1alpha1/lifecycle.proto` generates cleanly into `apis/sdk/go/datad/device/v1alpha1` |
| Controllers | `go test -race ./internal/controllers/devices/...` (same-package `package devices`) | Resolution order, fail-fast conditions (`DriverMismatch`, `DefinitionNotFound`), `DeviceWarmPool` CAS adoption & pool bypass rules, Workspace Projected Secret hot-sync, `DeviceDefinition` rollover digest |
| Data Plane & CLI | `go test -race ./internal/datad/... ./internal/rcctl/commands/devices/...`, `make build build-darwin build-windows` | Internal gRPC port isolation (never in `status.endpoints` or Workspace Service), `Pause`/`Resume`/`GetActivity`, `rcctl devices` subcommands |
| Live Cluster Probe | `hack/bench-device-e2e.sh` (manual / cluster) | OCI `ImageVolume` mount, DRA GPU allocation, rootless `x86sim` boot, `DeviceWarmPool` claim + sub-second `Resume` |
