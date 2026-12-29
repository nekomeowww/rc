# runtimedef

`pkg/k8s/runtimedef` models Kubernetes `RuntimeClass` capabilities (`runc`, `gVisor`, `Sysbox`, `Kata Containers`) and Pod-level scheduling requirements using Protobuf `oneof`-compatible discriminated unions and native `corev1` types, with zero reflection-based merging.

```go
import "github.com/nekomeowww/rc/pkg/k8s/runtimedef"
```

## Concepts

- **Built-in presets (`ResolveDefault`)**: Given a `runtimeClassName`, resolves a sensible default `Definition` describing how that isolation runtime handles Docker, GPUs, LXCFS, and in-place Pod resizing.
- **Discriminated union capabilities**:
  - `DockerCapability`: `Disabled`, `Privileged`, `Unprivileged`, `UnsafePrivileged`
  - `GPUCapability`: `Disabled`, `HostDevice`, `NVProxy`, `VFIO`
  - `ResourceResizeBehavior`: `InPlace`, `Rebuild`
- **Composable overrides**: Operators layer explicit capability or scheduling overrides onto a base preset without reflection, producing a validated `ResolvedRuntime` and `AppliedDefinition`.
- **CRD-ready (`+kubebuilder:object:generate=true`)**: Types embed cleanly into Kubernetes CRDs (such as `configs.rc.ayaka.io/v1alpha1` `RuntimeDefinition`) while remaining usable without any `rc` CRD imports.

## Usage

```go
base := runtimedef.ResolveDefault("kata-clh")
// Inspect or override individual capabilities with typed constructors:
base.Capabilities.Docker = runtimedef.NewDockerCapabilityPrivileged()
base.Capabilities.GPU = runtimedef.NewGPUCapabilityVFIO()
base.Capabilities.Resize = runtimedef.NewResourceResizeBehaviorRebuild()
```

## Boundaries

- `pkg/k8s/runtimedef` defines pure capability data models, presets, and validation; it never reads Kubernetes clusters or renders Pod specs directly.
- Cluster-scoped `RuntimeDefinition` reconciliation and Pod rendering consume this package from `internal/objects/configs/runtimedefinition` and `internal/k8s/podspec`.
- Full API reference: `go doc -all ./pkg/k8s/runtimedef`.
