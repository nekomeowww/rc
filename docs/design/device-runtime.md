# Device Runtime Design

> **Status:** Proposed. The CRDs (`DeviceDefinition`, `Device`, `DeviceWarmPool`)
> and data-plane integrations described here are rolled out in stacked PRs.

## Problem

Workspaces in `rc` model Linux development machines. Mobile, embedded, and
virtual-appliance workflows (iOS simulators, Android emulators, QEMU Linux VMs,
Raspberry Pi targets) introduce requirements that do not fit a plain Workspace:

1. **Cluster-cataloged device profiles and large read-only assets.** Simulator
   runtimes, device models, and firmware images are multi-gigabyte immutable
   artifacts that should be declared once per cluster and mounted read-only via
   Kubernetes OCI `ImageVolume` rather than baked into every container image or
   copied into every PVC.
2. **Heterogeneous compute and acceleration.** Different drivers need different
   runtime primitives—for example, GPU/Vulkan scheduling (DRA or extended
   resources) for rootless `x86sim` iOS simulation, `/dev/kvm` for Android or
   QEMU guests, or physical node affinity for attached hardware—while still
   running unprivileged where the driver allows it.
3. **Standard device protocols, not a bespoke API.** Existing mobile and VM
   ecosystems already standardize on W3C WebDriver (WebDriverAgent / Appium),
   ADB, Meta `idb`, OpenSSH, WebRTC, VNC/RFB, and `rc`'s own `envd`/`execd`
   sandbox protocols. Inventing a proprietary `/input/tap` REST API isolates
   `rc` from Appium, Maestro, `adb`, `scrcpy`, and browser WebRTC clients.
4. **Fast startup and idle reclamation.** Full OS cold boots are slow and
   memory-intensive. Clusters need pre-booted warm pools (`DeviceWarmPool`),
   low-overhead CPU freeze (`Paused`), and activity-driven suspension
   (`Suspended`) while preserving writable device state.
5. **Zero-kubeconfig Workspace integration.** A Workspace (or an external
   client such as a CLI or web UI) should be able to interact with an attached
   Device using scoped per-Device credentials via `rc-data-plane-gateway` or an
   in-cluster Service, never a kubeconfig.

## Architecture Overview

Device management is split into three decoupled planes:

```text
+-----------------------------------------------------------------------+
| Control Plane (devices.rc.ayaka.io/v1alpha1)                          |
|  - DeviceDefinition (cluster): platform, driver, assets, endpoints    |
|  - Device (namespaced): lifecycle, storage, warm-pool claim, status   |
|  - DeviceWarmPool (namespaced): pre-booted standby Pods               |
+-----------------------------------+-----------------------------------+
                                    | reconciles Pod, PVC, Service, Secret
                                    v
+-----------------------------------------------------------------------+
| Data Plane Gateway (internal/datad/gateway)                           |
|  - Authenticates requests against per-Device bearer token Secret      |
|  - Protocol-agnostic HTTP/WS reverse proxy & TCP/TLS tunnel           |
|  - Routes by named Device Endpoint (webdriver, adb, webrtc, ssh, ...) |
+-----------------------------------+-----------------------------------+
                                    | forwards native protocol traffic
                                    v
+-----------------------------------------------------------------------+
| Device Runtime Pod                                                    |
|  - Read-only OCI ImageVolume mounts (simulator parts, device models)  |
|  - Writable state PVC (prefer local NVMe for emulator I/O)            |
|  - Native protocol servers (W3C WebDriver, ADB, WebRTC, SSH, execd)   |
|  - Thin internal rc-kube hook for activity reporting & pause/resume   |
+-----------------------------------------------------------------------+
```

## Plane 1: Control Plane Resources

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
- `endpoints`: default standard protocol endpoints exposed by this driver
  (name, protocol, port, transport, optional HTTP path prefix).
- `runtime`: default container image, GPU/DRA hints, resource requests/limits,
  node selectors, environment variables, and rendering fidelity defaults.

### `Device` (namespaced)

`Device` represents a user-owned virtual or physical device instance backed by
a `DeviceDefinition`.

Key capabilities:

- **Lifecycle (`spec.desiredState`):**
  - `Running`: Pod is running and serving its advertised endpoints.
  - `Paused`: Pod remains resident with guest processes frozen at ~0% CPU for
    sub-second resume.
  - `Suspended`: Pod is terminated to reclaim compute/GPU while the writable
    state PVC is preserved.
- **Idle suspension (`spec.idleTimeout`):** Controller queries internal Pod
  activity (active display streams and endpoint traffic) and transitions an
  idle `Device` to `Suspended` when no activity occurs within the timeout.
- **Warm pool adoption (`spec.warmPoolRef`):** When set on creation, the
  controller atomically claims a ready standby Pod from the named
  same-namespace `DeviceWarmPool`, transfers ownership/labels, and unpauses it
  if needed instead of cold-booting a new Pod.
- **Workspace attachment (`spec.workspaces`):** Binds the Device to one or more
  same-namespace Workspaces. The Device controller creates a dedicated
  ClusterIP `Service` and a per-Device bearer token `Secret` so attached
  Workspaces can reach the Device without Kubernetes API credentials.
- **Standard endpoint advertisement (`status.endpoints`):** Reports the live
  list of reachable endpoints (`name`, `protocol`, `transport`, `port`,
  `serviceAddress`, `path`) once the Pod is ready.

### `DeviceWarmPool` (namespaced)

`DeviceWarmPool` maintains `spec.replicas` pre-booted Pods for a
`DeviceDefinition`.

- Standby Pods boot the guest OS in the background and optionally freeze at
  idle (`spec.pauseWhenReady: true`) so they consume negligible CPU while
  holding warm memory/page cache.
- When a `Device` claims a standby Pod, the `DeviceWarmPool` controller
  replenishes the pool back to `spec.replicas`.

## Plane 2: Standard Protocol Endpoints

Rather than defining a proprietary device-control protocol, `rc` standardizes
on established protocols per capability and lets each driver advertise only the
endpoints it natively supports:

| Capability | Standard Protocol(s) | Typical Drivers |
| --- | --- | --- |
| UI automation (tap, swipe, type, accessibility tree, app launch) | **W3C WebDriver** (`webdriver`, e.g. WebDriverAgent / Appium) | `Emulatorx86Sim`, `EmulatorPeachSim`, `EmulatorAndroid` |
| Native mobile debug bridge & app install | **ADB** (`adb`, TCP `5555`) / **Meta `idb`** (`idb`, gRPC) | `EmulatorAndroid`, `Emulatorx86Sim` |
| Interactive display & input streaming | **WebRTC** (`webrtc`, video + DataChannel) / **VNC (RFB)** (`vnc`) / **scrcpy** (`scrcpy`) | All graphical drivers |
| Shell, command execution, file copy, log streaming | **OpenSSH** (`ssh`) / **OpenSandbox `execd`** (`execd`) / **E2B `envd`** (`envd`) | All drivers (reusing existing `rc` `datad` protocols) |
| Low-level VM / hardware console | **Serial** (`serial`), **QMP** (`qmp`), **SPICE** (`spice`) | `EmulatorQEMU`, `RaspberryPi` |

### Protocol Adaptation Rule

When a driver (such as `Emulatorx86Sim`) does not yet ship an in-guest W3C
WebDriver server natively, `rc-kube` may expose a thin **protocol adapter**
under `internal/datad/sandbox/protocol/` that speaks standard W3C WebDriver on
the wire and translates commands to the local driver runtime. Clients (Appium,
Maestro, AI mobile agents, `rcctl`, external CLIs) still speak standard W3C
WebDriver with zero `rc`-specific client code.

### Internal Controller-to-Pod Contract

Only infrastructure operations that have no external device standard—specifically
**activity reporting** (for idle suspension) and **process-group freeze/resume**
(for `Paused` state and `DeviceWarmPool`)—belong in an internal Protobuf/gRPC
contract under `apis/proto/datad/device/v1alpha1/`. This internal contract is
for `rc-manager` <-> `rc-kube` coordination and is not exposed as a public
device-automation API.

## Plane 3: Protocol-Agnostic Gateway & Tunneling

`rc-data-plane-gateway` resolves `(namespace, deviceName, endpointName)` from
the Kubernetes `Device` object and validates the caller's bearer token against
`Device.status.accessTokenSecretName` (failing closed if the Secret cannot be
read).

Depending on the advertised endpoint's `transport`:

- **`HTTP` / `WebSocket`** (W3C WebDriver, WebRTC signaling, `execd`/`envd`):
  proxied directly under
  `/namespaces/:namespace/devices/:name/endpoints/:endpoint/*`.
- **`TCP` / `gRPC`** (ADB, `idb`, VNC, SSH, serial): tunneled over TLS/ALPN or
  WebSocket upgrade (reusing `pkg/tlsmux`), allowing `rcctl devices tunnel
  <name> <endpoint>` to bind a local port so native tools (`adb connect`,
  `scrcpy`, `vncviewer`, `ssh`) work unmodified.

## Driver Notes & Operational Considerations

### `Emulatorx86Sim` (Apple iOS without KVM or root)

- Runs unprivileged (`runAsNonRoot: true`, all Linux capabilities dropped)
  without `/dev/kvm`; requires GPU/Vulkan access (for example via DRA or
  extended resources).
- **License boundary:** `x86sim` is GPLv3 while `rc` is Apache-2.0. `x86sim`
  always runs as an external container/binary across the process boundary and
  is never linked into `rc`.
- **Storage I/O:** AOT translation and simulator boot generate heavy random
  reads and writes. Operators should configure a local NVMe `StorageClass`
  rather than high-latency network block storage.
- **Memory headroom:** Boot and post-boot background AOT populate significant
  page cache in addition to guest RSS. Memory limits should be sized per
  profile in `DeviceDefinition.spec.runtime.resources`.

## Rollout Plan

1. **PR 1 (this document):** Architecture design and shared vocabulary in
   `docs/TERMS_AND_CONCEPTS.md`.
2. **PR 2 (CRDs & codegen):** `apis/kubernetes/devices/v1alpha1/` types,
   generated CRD YAML, DeepCopy, and sample manifests.
3. **PR 3 (Internal proto & SDK):** `apis/proto/datad/device/v1alpha1/` for
   internal lifecycle/activity coordination between `rc-manager` and `rc-kube`.
4. **PR 4 (Controllers):** `DeviceDefinition`, `Device`, and `DeviceWarmPool`
   reconcilers, driver planners, and RBAC.
5. **PR 5 (Data plane & CLI):** Gateway endpoint proxy/tunnel, standard
   protocol adapters in `rc-kube`, and `rcctl devices` subcommands.
