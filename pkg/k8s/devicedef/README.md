# devicedef

`pkg/k8s/devicedef` defines virtual and physical Device driver configurations, endpoint declarations, OCI `ImageVolume` asset descriptors, and form-factor metadata using Protobuf `oneof`-compatible discriminated unions.

```go
import "github.com/nekomeowww/rc/pkg/k8s/devicedef"
```

## Schema building blocks

| Area | Key types | Purpose |
| --- | --- | --- |
| Driver union | `DriverConfig`, `DriverKind`, `X86SimDriverConfig`, `PeachSimDriverConfig`, `AndroidDriverConfig`, `QEMUDriverConfig`, `ExternalDriverConfig` | Discriminated union selecting one driver backend and its typed configuration; detects mismatched overrides via `ErrDriverMismatch`. |
| Endpoints | `EndpointSpec`, `EndpointProtocol`, `EndpointTransport`, `ValidateEndpoints` | Declares device endpoints (stream, control, etc.) and transports (`HTTP`, etc.) with `field.ErrorList` validation. |
| Assets | `ImageAsset`, `AssetKind`, `AssetProvenance`, `ValidateAssets` | Describes read-only OCI `ImageVolume` simulator/ROM assets attached to a device Pod. |
| Form factor & OS | `FormFactor`, `FormCategory`, `Fidelity`, `HardwareButton`, `OSInfo` | Captures screen/device class (`Phone`, etc.), fidelity profile, hardware buttons, and guest OS metadata. |

## Validation

Use Kubernetes `apimachinery` field-path validation directly in webhooks or reconcilers:

```go
var errs field.ErrorList
errs = append(errs, devicedef.ValidateAssets(field.NewPath("spec", "assets"), assets)...)
errs = append(errs, devicedef.ValidateEndpoints(field.NewPath("spec", "endpoints"), endpoints)...)
```

## Boundaries

- Tagged with `+kubebuilder:object:generate=true` so types embed cleanly into `devices.rc.ayaka.io/v1alpha1` CRDs without introducing CRD dependencies here.
- Driver execution (such as running `x86sim`) lives in dedicated driver packages like [`pkg/x86sim`](../../x86sim/README.md) and `internal/controllers/devices/`.
- Full API reference: `go doc -all ./pkg/k8s/devicedef`.
