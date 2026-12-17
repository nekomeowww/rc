# Polish Repo Journal: Devices CRD, x86sim Driver, and Zero-Kubeconfig Data Plane

- **Date**: 2026-12-17
- **Branch**: `feat/devices-crd-and-x86sim`
- **Baseline commit**: `a376d481`

## Summary of Architectural & Polish Changes

1. **New `devices.rc.ayaka.io/v1alpha1` API group**:
   - `DeviceDefinition` (cluster-scoped catalog): declares `platform`, `driver`, `model`, `os`, `provenance`, read-only OCI `ImageVolume` `assets`, `formFactor` metadata (for UI clients), and runtime defaults.
   - `Device` (namespaced runtime): references a `DeviceDefinition`, supports dynamic `attachments` to same-namespace `Workspace` objects, `idleTimeout`/`maxRunDuration`, and exposes `status.serviceName`, `status.controlEndpoint`, and `status.streamEndpoint` for zero-kubeconfig access.
2. **Zero-kubeconfig Workspace/Agent interaction**:
   - `DeviceReconciler` provisions a per-Device ClusterIP `Service` (`device-<name>`) and a scoped bearer token `Secret` (`<name>-device-token`), plus `rc-data-plane-gateway` routes `/namespaces/:namespace/devices/:name/{control,stream}/*`.
   - Workspaces and external LobeHub / `lh` CLI clients never need a kubeconfig or Kubernetes ServiceAccount token to control or stream a Device.
3. **Cold-audit & linter polish**:
   - Fixed fail-open token resolution bug in `KubernetesDeviceResolver.ResolveDevice` (now propagates Secret read errors instead of falling back to empty token).
   - Fixed duplicate `WriteHeader` in `deviceProxyHandler` by returning `nil, nil` after `proxy.ServeHTTP`.
   - Fixed concurrent screenshot temp-file race in `X86SimBackend.CaptureScreenshot` via `os.CreateTemp` and staging directory leak in `stageAppFromURL` / `stageAppReader`.
   - Unified `pkg/deviceproto.Client` HTTP execution behind `doRequest`, replaced positional booleans with `UploadInstallRequest`, and added `url.Values` query encoding.
   - Split monolithic `internal/rcctl/commands/devices/cmd.go` into focused files (`cmd.go`, `create.go`, `install.go`, `lifecycle.go`, `portforward.go`) and `internal/datad/sandbox/device/server.go` into `activity.go`, `staging.go`, and `server.go`.

## Benchmark Notes (Measured via `hack/bench-device-e2e.sh`)

- Invoking the unpacked `x86sim` Rust binary directly vs. the Python `simbox` wrapper reduced in-Pod CLI latency by **5.6x** (326 ms vs. 1814 ms including `kubectl exec` overhead).
- Network block storage (iSCSI over wireless) exhibited ~124 ms latency for a 3 KB random read, stalling emulator `SpringBoard` mmap I/O; using read-only Kubernetes `ImageVolume`s (3.1 s cold pull for 17 MB compressed asset layer, 0 s warm mount) plus local NVMe (`local-path`) for writable state eliminates this bottleneck.

## Deferred Follow-Up Candidates

- **WebRTC + NVENC streaming backend**: `Device.Spec.Stream.Transport` already models `Auto | WebRTC | WebCodecs`. Implementing direct `simfb.ring` -> NVENC -> `pion/webrtc` + DataChannel inside `rc-kube` will remove the WebSocket/WebCodecs fallback for native mobile/desktop clients.
- **`DeviceWarmPool` + `freeze/thaw` checkpointing**: Pre-warming devices to home screen and suspending via `x86sim freeze/thaw` (<300 ms wake) is the next latency lever after local NVMe + `ImageVolume`.
- **Additional drivers**: `EmulatorCuttlefish`, `EmulatorAndroid`, `PeachSim`, and `HardwareBridge` are typed in `DeviceDriver` and ready to register in `DriverRegistry`.
- **Automatic Workspace env projection**: Projecting attached `Device` endpoints and scoped tokens directly into attached `Workspace` Pods as mounted files/env vars can be added to the Workspace reconciler as the next slice.
