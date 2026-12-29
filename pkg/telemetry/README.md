# telemetry

`pkg/telemetry` bootstraps the OpenTelemetry SDK from standard `OTEL_*` environment variables and provides W3C `traceparent` HTTP and Echo helpers.

```go
import "github.com/nekomeowww/rc/pkg/telemetry"
```

## Key symbols

| Symbol | Purpose |
| --- | --- |
| `Init(ctx, Config)` | Initializes OpenTelemetry tracing and metrics providers using `ServiceName` / `ServiceVersion` defaults (overridden by `OTEL_SERVICE_NAME`, `OTEL_EXPORTER_OTLP_*`, etc.) and returns a `ShutdownFunc`. |
| `DefaultMetricViews()` | Standard histogram bucket views shared across `rc` components. |
| `Propagator()` / `NewPropagator()` | Configured W3C TraceContext + Baggage `TextMapPropagator`. |
| `ExtractHTTPHeaders` / `InjectHTTPHeaders` | Propagates trace context across outbound and inbound `http.Header`s. |
| `TraceparentFromContext`, `WriteTraceparentHeader`, `TraceparentResponseHandler`, `TraceparentResponseMiddleware` | Exposes the active W3C `Traceparent` header on HTTP / Echo responses so clients and operators can correlate failed requests with traces. |

## Usage

```go
shutdown, err := telemetry.Init(ctx, telemetry.Config{
    ServiceName:    "rc-manager",
    ServiceVersion: version,
})
if err != nil {
    return err
}
defer func() { _ = shutdown(context.Background()) }()
```

## Boundaries

- Domain-specific metric instruments belong in `internal/metrics`, not here.
- Full API reference: `go doc -all ./pkg/telemetry`.
