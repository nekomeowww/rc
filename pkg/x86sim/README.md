# x86sim

`pkg/x86sim` provides typed CLI command builders, state/cache directory helpers, and a process-boundary client for driving the rootless `x86sim` Apple simulator CLI without raw shell string assembly or `internal/` coupling.

```go
import "github.com/nekomeowww/rc/pkg/x86sim"
```

## Components

| Area | Key symbols | Purpose |
| --- | --- | --- |
| Process client | `Client`, `NewClient`, `WithBinaryPath`, `WithDataDir`, `WithDeviceDir`, `WithCacheDir` | Executes `x86sim` subcommands across the process boundary, parses structured JSON responses, and guards against unsupported schemas (`ErrUnsupportedSchema`) or missing binaries (`ErrBinaryNotFound`). |
| Command builder | `CLI`, `NewCLI`, `Command`, `BuildRCodesignSignCommand` | Builds deterministic `x86sim` and `rcodesign` invocations with `WithCLIDataDir`, `WithCLIDeviceDir`, `WithCLICacheDir`, `WithCLIPhone`, and `WithExtraEnv`. |
| State & cache helpers | `ResolveDataDir`, `ResolveDeviceDir`, `ResolveCacheDir`, `ReconcileCacheVersion`, `HasInstalledRuntime`, `HasProvisionedDevice` | Computes normalized device slugs (`SanitizeDeviceSlug`, `DeviceDirName`), tracks runtime/device readiness on disk, and invalidates stale caches across version changes. |
| Assets & LaunchDaemons | `ParseAssetLink`, `EnsureAssetLinks`, `EnsureSWCDLaunchDaemon`, `RenderSWCDLaunchDaemonPlist` | Wires read-only OCI `ImageVolume` simulator assets into the writable data directory via symlinks and provisions the `com.apple.swcd` LaunchDaemon plist. |

## Usage

```go
client := x86sim.NewClient(
    x86sim.WithBinaryPath(x86sim.DefaultExecutable),
    x86sim.WithDataDir(dataDir),
    x86sim.WithDeviceDir(deviceDir),
    x86sim.WithCacheDir(cacheDir),
)
```

Before booting a simulator, link mounted simulator assets and reconcile cache state:

```go
if err := x86sim.EnsureAssetLinks(links, dataDir); err != nil {
    return err
}
if err := x86sim.ReconcileCacheVersion(cacheDir, runtimeVersion); err != nil {
    return err
}
```

## Boundaries

- `pkg/x86sim` handles only the `x86sim` binary interface and local filesystem layout; it has no Kubernetes or CRD imports.
- Kubernetes `Device` / `DeviceDefinition` orchestration and Pod-side HTTP streaming live in `internal/controllers/devices/` and `internal/datad/deviceserver/`.
- Full API reference: `go doc -all ./pkg/x86sim`.
