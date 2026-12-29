# echox

`pkg/echox` wraps Echo v5 HTTP handlers so endpoints return typed `(Response, error)` values instead of writing directly to `echo.Context`, and provides a `Register` collector for cleanly mounting Echo routes alongside ConnectRPC or standard `http.Handler` trees.

```go
import "github.com/nekomeowww/rc/pkg/echox"
```

## Primitives

| Symbol | Purpose |
| --- | --- |
| `HandlerFunc` | `func(c *echo.Context) (Response, error)` — enables clean early-return handlers. |
| `Wrap` / `WrapWithErrorMapper` | Adapts a `HandlerFunc` into `echo.HandlerFunc`, rendering `Response`, `ErrorResponse`, or `HTTPWriterError` values and mapping domain errors (such as `*apierrors.Error`) through an optional `ErrorMapper`. |
| `OK[T]`, `JSON[T]`, `NoContent`, `Bytes` | Typed `Response` constructors (`JSONResponse[T]`, `NoContentResponse`, `BytesResponse`). |
| `Register`, `NewRegister` | Collects Echo routes and standard `http.Handler` / ConnectRPC prefixes and mounts them consistently onto an Echo instance. |

## Usage

```go
getHealth := echox.WrapWithErrorMapper(
    func(c *echo.Context) (echox.Response, error) {
        return echox.OK(map[string]string{"status": "ok"}), nil
    },
    mapAPIError,
)
```

## Boundaries

- Depends only on Echo v5 and the standard library; no protocol-specific wire types (`envd`, `execd`) live here.
- Full API reference: `go doc -all ./pkg/echox`.
