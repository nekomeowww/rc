# apierrors

`pkg/apierrors` defines a protocol-agnostic `*apierrors.Error` carrying an HTTP status code, a gRPC `codes.Code`, a canonical string `Code`, optional response headers, and Go `errors.Is` / `errors.As` cause wrapping.

```go
import "github.com/nekomeowww/rc/pkg/apierrors"
```

## Why one error type

Handlers in `rc`'s data plane and control plane serve multiple protocols (REST/Echo, ConnectRPC, gRPC, OpenSandbox `execd`, E2B `envd`). Returning `*apierrors.Error` from domain logic keeps protocol serialization at the boundary:

- Protocol adapters (`pkg/execd`, `pkg/envd`) translate `*apierrors.Error` into their wire error payloads.
- gRPC / grpc-gateway servers consume `GRPCStatus()` / `AsStatus()` directly, and `FromGRPCStatus(err)` converts inbound gRPC errors back into `*apierrors.Error`.

## Usage

```go
if !exists {
    return apierrors.NotFound("workspace not found")
}

// Inspect at an HTTP boundary:
if apiErr, ok := apierrors.As(err); ok {
    // apiErr.HTTPStatus, apiErr.Code, apiErr.Message, apiErr.Headers
}
```

Constructors cover standard cases: `BadRequest`, `Unauthorized`, `Forbidden`, `NotFound`, `Conflict`, `TooManyRequests`, `Timeout`, `Internal`, `BadGateway`, `ServiceUnavailable`, plus `New(...)` for custom mappings.

## Boundaries

- Zero `internal/` or framework imports; depends only on stdlib and `google.golang.org/grpc/codes` / `status`.
- Full API reference: `go doc -all ./pkg/apierrors`.
