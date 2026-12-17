# Device Runtime Design

> **Status:** Proposed. See the formal [Device Runtime Specification](device-runtime-spec.md)
> for normative schemas, invariants, fail-fast rules, and the verification matrix.
> Implementation lands in stacked PRs.

## Problem

Workspaces in `rc` model Linux development machines. Mobile, embedded, and
virtual-appliance workflows (iOS simulators, Android emulators, QEMU Linux VMs,
Raspberry Pi targets) introduce infrastructure requirements that do not fit a
plain Workspace:

1. **Cluster-cataloged device profiles and large read-only assets.** Simulator
   runtimes, device models, and firmware images are multi-gigabyte immutable
   artifacts that should be declared once per cluster and mounted read-only via
   Kubernetes OCI `ImageVolume` rather than baked into every container image or
   copied into every PVC.
2. **Heterogeneous compute and acceleration.** Different drivers need different
   runtime capabilities—for example, GPU/Vulkan passthrough (DRA or extended
   resources) for rootless `x86sim` iOS simulation, `/dev/kvm` for Android or
   QEMU guests, or physical node affinity for attached hardware. Device
   scheduling reuses `rc`'s cluster-scoped `RuntimeDefinition`
   (`configs.rc.ayaka.io/v1alpha1`), `pkg/k8s/runtimedef` (`PodRequirements`
   and `Capabilities`), and `pkg/k8s/resourceclaim` DRA helpers rather than
   inventing a parallel runtime model.
3. **Strict infrastructure boundary (no UI automation wrapper in `rc`).** `rc`
   is a Kubernetes runtime orchestrator, not a mobile UI automation or
   phone-use framework. `rc` must **not** wrap or translate UI automation
   primitives (`tap`, `swipe`, accessibility trees, WebDriver adapters). Those
   belong in the device runtime image, an optional sidecar, or an upper-layer
   computer-use/phone-use agent.
4. **Fast startup and idle reclamation.** Full OS cold boots are slow and
   memory-intensive. Clusters need pre-booted warm pools (`DeviceWarmPool`),
   low-overhead CPU freeze (`Paused`), and activity-driven suspension
   (`Suspended`) while preserving writable device state.
5. **Flexible external connectivity without kubeconfig.** Self-hosted users
   connect via `rcctl` and `rc`'s existing `datad` primitives (`execd`/`ssh`),
   while hosted platforms that operate their own outbound device gateway (for
   example an external WebSocket gateway with HTTP/WS port tunneling and exec
   relay) need a clean way to attach a connector sidecar and scoped credentials
   without requiring `rc-data-plane-gateway` or Kubernetes API access.

## Architecture Overview

Device management is split into three decoupled layers:

```text
+-----------------------------------------------------------------------+
| Control Plane (devices.rc.ayaka.io/v1alpha1)                          |
|  - DeviceDefinition (cluster): platform, driver, assets, endpoints    |
|  - Device (namespaced): lifecycle, storage, warm-pool claim, status   |
|  - DeviceWarmPool (namespaced): pre-booted standby Pods               |
|  - Reuses RuntimeDefinition (pkg/k8s/runtimedef) & pkg/k8s/resourceclaim|
+-----------------------------------+-----------------------------------+
                                    | reconciles Pod, PVC, Service, Secret
                                    v
+-----------------------------------------------------------------------+
| Device Runtime Pod                                                    |
|  - Read-only OCI ImageVolume mounts (simulator parts, device models)  |
|  - Writable state PVC (prefer local NVMe for emulator I/O)            |
|  - Native runtime ports (for example stream :7380, adb :5555, vnc)    |
|  - Existing rc datad primitives (execd / ssh) for exec & file copy    |
|  - Optional platform connector sidecar (outbound WS / tunnel / exec)  |
+-----------------------------------+-----------------------------------+
                                    |
          +-------------------------+-------------------------+
          | Self-hosted / direct                              | External platform gateway
          v                                                   v
  rcctl / rc-data-plane-gateway                     Outbound connector sidecar
  (execd, ssh, port-forward/tunnel)                 -> Platform Device Gateway
                                                       (HTTP/WS port tunnel + exec relay)
```

## Layer 1: Control Plane Resources

### `DeviceDefinition` (cluster-scoped)

`DeviceDefinition` is the cluster catalog of supported device profiles. Cluster
operators publish one definition per supported OS/model/driver combination, and
users discover them with `rcctl devices list-possible`.

Key fields:

- `platform`: target OS family (`AppleiOS`, `Android`, `LinuxVM`,
  `RaspberryPi`, `Custom`).
- `driver`: runtime execution backend (`Emulatorx86Sim`, `EmulatorPeachSim`,
  `EmulatorAndroid`, `EmulatorQEMU`, `External`).
- `formFactor`: UI metadata for web and CLI clients (category, screen
  dimensions, unfolded dimensions for foldables, hardware buttons, optional 3D
  model asset reference).
- `os`: OS name, version, build identifier, and asset provenance metadata
  (source host OS/version/tool used to extract the OCI asset).
- `assets`: read-only OCI images mounted into the Pod via Kubernetes
  `pod.spec.volumes[].image` (`ImageVolume`, KEP-4639).
- `endpoints`: native network ports exposed by the driver container (name,
  protocol hint, transport, port, optional HTTP path prefix).
- `defaults`: default container image, `runtimeClassName` (evaluated against
  cluster-wide `RuntimeDefinition` policies via `pkg/k8s/runtimedef`),
  `pod` overlays (`*runtimedef.PodRequirements`: `hostUsers`, `nodeSelector`,
  `affinity`, `tolerations`), DRA/extended GPU configuration (`deviceClassName`,
  `count`, `memory`, `cores`, `resourceClaims`), resource requests/limits,
  environment variables, and rendering fidelity defaults.

### Alignment with `RuntimeDefinition` and Workspace DRA GPU

`DeviceDefinition` and `Device` reuse `rc`'s merged `RuntimeDefinition` and
DRA infrastructure (`pkg/k8s/runtimedef`, `pkg/k8s/resourceclaim`,
`pkg/k8s/reconcilex`) instead of creating a parallel abstraction:

- **Shared `PodRequirements` overlay:** `DeviceRuntimeDefaults`, `DeviceSpec`,
  and `DeviceWarmPoolSpec` all use `*runtimedef.PodRequirements` (`hostUsers`,
  `nodeSelector`, `affinity`, `tolerations`) with the same absent-field
  inheritance semantics as `RuntimeDefinitionSpec.Pod`.
- **Cluster-wide `RuntimeDefinition` matching:** Device Pods resolve effective
  `runtimeClassName` capabilities (GPU mode, `VolumeMode`, SPIFFE, LXCFS,
  in-place resize) and Pod overlays from matching `RuntimeDefinition` objects.
- **DRA and extended GPU:** `DeviceGPU` mirrors `WorkspaceGPU` (`count`,
  `memory`, `cores`, `deviceClassName`), `DeviceSpec` / `DeviceRuntimeDefaults`
  accept `resourceClaims` (`[]corev1.PodResourceClaim`), and the Device
  controller delegates DRA `ResourceClaimTemplate` management to
  `pkg/k8s/resourceclaim`.

### `Device` (namespaced)

`Device` represents a user-owned virtual or physical device instance backed by
a `DeviceDefinition`.

Key capabilities:

- **Lifecycle (`spec.desiredState`):**
  - `Running`: Pod is running and serving its native runtime ports.
  - `Paused`: Pod remains resident with guest processes frozen at ~0% CPU for
    sub-second resume.
  - `Suspended`: Pod is terminated to reclaim compute/GPU while the writable
    state PVC is preserved.
- **Idle suspension (`spec.idleTimeout`):** Controller monitors Pod activity
  and transitions an idle `Device` to `Suspended` when no activity occurs
  within the timeout.
- **Warm pool adoption (`spec.warmPoolRef`):** When set on creation, the
  controller atomically claims a ready standby Pod from the named
  same-namespace `DeviceWarmPool`, transfers ownership/labels, and unpauses it
  if needed instead of cold-booting a new Pod.
- **Workspace attachment (`spec.attachments`):** Binds the Device to one or more
  same-namespace Workspaces. The Device controller creates a dedicated
  ClusterIP `Service` and a per-Device bearer token `Secret` so attached
  Workspaces can reach the Device without Kubernetes API credentials.
- **Optional sidecar & env injection (`spec.sidecars`, `spec.env`,
  `spec.envFrom`):** Allows hosting platforms to attach an outbound-connecting
  gateway agent or specialized computer-use sidecar to the Device Pod using
  standard Kubernetes container and Secret primitives, without coupling `rc`
  CRDs to any specific platform.
- **Native endpoint advertisement (`status.endpoints`):** Reports the live
  ports exposed by the Device Pod (`name`, `protocol`, `transport`, `port`,
  `serviceAddress`, `ready`).

### `DeviceWarmPool` (namespaced)

`DeviceWarmPool` maintains `spec.replicas` pre-booted Pods for a
`DeviceDefinition`.

- Standby Pods boot the guest OS in the background and optionally freeze at
  idle (`spec.pauseWhenReady: true`) so they consume negligible CPU while
  holding warm memory/page cache.
- When a `Device` claims a standby Pod, the `DeviceWarmPool` controller
  replenishes the pool back to `spec.replicas`.

## Layer 2: Strict Infrastructure Boundary (No UI Automation in `rc`)

`rc` does **not** define, wrap, or translate phone-use or UI automation APIs
(such as `tap`, `swipe`, `type`, accessibility tree scraping, or W3C WebDriver
adapters inside `rc-kube`).

- **Native runtime capabilities stay native:** If a runtime image ships
  `x86sim` (local CLI + native `:7380` display/input stream), `adb` (`:5555`),
  `vnc` (`:5900`), or a community computer-use / phone-use server (such as WDA,
  `idb`, Maestro, or a computer-use sidecar), `rc` simply runs the container
  and advertises its ports in `status.endpoints`.
- **Command execution & file transfer reuse `rc` `datad`:** Installing an app
  bundle (`.app` / `.ipa` / `.apk`), running `x86sim` / `adb` / `simctl`, or
  reading logs uses `rc`'s existing `execd` / `envd` / `ssh` primitives (or an
  external gateway's exec relay), never a bespoke device REST API.
- **Internal controller-to-Pod coordination only:** Any `rc`-defined internal
  contract under `apis/proto/datad/device/v1alpha1/` is strictly scoped to
  infrastructure coordination between `rc-manager` and `rc-kube` (activity
  reporting for idle suspension and process-group freeze/resume for `Paused`
  state and `DeviceWarmPool`).

## Layer 3: Connectivity — Self-Hosted (`rcctl`) vs. External Device Gateways

`rc` supports two complementary access topologies so neither self-hosted users
nor hosted platforms are forced into a single gateway:

### 1. Self-hosted / Direct Cluster (`rcctl` & Workspace Interconnect)

- **Direct user access:** Users interact with Devices via `rcctl devices` and
  `rc`'s existing `execd`/`ssh` channels plus port forwarding for native
  runtime ports (`:7380`, `adb:5555`, `vnc:5900`).
- **Workspace-to-Device interconnect (no Pod restart, no kubeconfig):**
  - Each `Device` owns a ClusterIP `Service` (`rc-device-<name>`) and a
    per-Device bearer token `Secret`.
  - When a `Device` is attached to a `Workspace` (`spec.attachments`), the
    controller updates a per-Workspace projected Secret mounted at
    `/run/rc/devices/` (`manifest.json` listing attached aliases, service
    addresses, and native endpoints, plus `tokens/<alias>`). Kubelet syncs the
    volume live without restarting the Workspace Pod, and NetworkPolicies can
    restrict Device Service traffic strictly to attached Workspaces.
- **Workspace-initiated lifecycle control (strictly zero-kubeconfig):**
  Workspaces never receive cluster kubeconfigs. In hosted multi-tenant
  environments, lifecycle actions (`create`, `pause`, `resume`, `delete`) go
  through the hosting platform's control plane (which enforces tenant auth,
  quotas, and billing). For standalone self-hosted clusters, an optional
  Workspace-scoped control proxy (authenticated via SPIFFE SVID or short-lived
  Workspace token) enforces ownership (`ownerReference` cascade) and per-
  Workspace device quotas.

### 2. External Platform Device Gateway (for example CLI & Web UI Integration)

Hosted platforms that already operate their own edge **device gateway** (and do
not expose `rc-data-plane-gateway` to end users or external CLIs) connect
without modifying `rc` core:

1. **Provisioning & credential injection:** The platform's control plane
   creates a `Device` CR and injects a connector sidecar (`spec.sidecars`) plus
   a scoped managed-device credential Secret (`spec.envFrom` / `spec.env`).
2. **Outbound connection from the Device Pod:** The connector sidecar dials
   outbound (for example via WebSocket) to the platform's device gateway and
   registers the Device under the owning user or workspace principal.
3. **Display streaming & interactive UI:** The platform's web UI connects to
   the platform's device gateway, which tunnels HTTP and WebSocket traffic
   (such as `x86sim`'s `127.0.0.1:7380` display stream or VNC) directly into
   the Pod over the outbound connection—no kubeconfig and no inbound cluster
   exposure required.
4. **CLI & agent interaction:** External CLIs and cloud agents interact with
   the Device through the platform's existing device gateway APIs (device
   presence, exec relay, tool/RPC dispatch, and port tunnels), running native
   device tools or phone-use agents inside the Pod.

## Driver Notes & Operational Considerations

### `Emulatorx86Sim` (Apple iOS without KVM or root)

- Runs unprivileged (`runAsNonRoot: true`, all Linux capabilities dropped)
  without `/dev/kvm`; requires GPU/Vulkan access via DRA or extended resources.
- **License boundary:** `x86sim` is GPLv3 while `rc` is Apache-2.0. `x86sim`
  always runs as an external container/binary across the process boundary and
  is never linked into `rc`.
- **Storage I/O:** AOT translation and simulator boot generate heavy random
  reads and writes. Operators should configure a local NVMe `StorageClass`
  rather than high-latency network block storage.
- **Memory headroom:** Boot and post-boot background AOT populate significant
  page cache in addition to guest RSS. Memory limits should be sized per
  profile in `DeviceDefinition.spec.defaults.resources`.

## Rollout Plan

1. **PR 1 (this document):** Architecture design and shared vocabulary in
   `docs/TERMS_AND_CONCEPTS.md`.
2. **PR 2 (CRDs & codegen):** `apis/kubernetes/devices/v1alpha1/` types
   reusing `pkg/k8s/runtimedef.PodRequirements` and Workspace DRA GPU
   conventions, generated CRD YAML, DeepCopy, and sample manifests.
3. **PR 3 (Internal proto & SDK):** `apis/proto/datad/device/v1alpha1/` strictly
   for internal `rc-manager` <-> `rc-kube` activity reporting and freeze/resume.
4. **PR 4 (Controllers):** `DeviceDefinition`, `Device`, and `DeviceWarmPool`
   reconcilers, driver planners reusing `RuntimeDefinition`,
   `pkg/k8s/resourceclaim`, and `pkg/k8s/reconcilex`, plus RBAC.
5. **PR 5 (Data plane & CLI):** Generic endpoint forwarding, `rc-kube`
   lifecycle/activity hook, and `rcctl devices` subcommands.
