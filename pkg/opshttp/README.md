# opshttp

`pkg/opshttp` hosts operational HTTP endpoints (`/healthz`, and optionally `/debug/pprof/` and `/metrics`) on a dedicated lightweight listener, keeping probes and diagnostics separate from data-plane listeners and avoiding expensive container `exec` probes.

```go
import "github.com/nekomeowww/rc/pkg/opshttp"
```

## Why HTTP `/healthz` instead of Exec probes

In isolated runtimes such as Kata Containers microVMs, Kubelet `Exec` probes traverse CRI → `containerd-shim` → `kata-agent` and fork/exec the in-Pod binary on every tick, adding CPU jitter and readiness latency. An in-process HTTP `/healthz` endpoint avoids process spawning while gating `200 OK` on a live readiness predicate (`WithReadinessCheck`).

## Usage

```go
srv := opshttp.New(
    ":18080",
    opshttp.WithReadinessCheck(supervisor.Ready),
    opshttp.WithPprof(enablePprof),
    opshttp.WithMetricsHandler(promhttp.Handler()),
)

if err := srv.Start(ctx); err != nil {
    return err
}
```

Bind `:18080` (all interfaces) rather than `127.0.0.1` when serving Kubelet `HTTPGet` probes, because Kubelet dials the Pod IP from the host network namespace.

## Boundaries

- Standard-library `net/http` server; zero `internal/` or Kubernetes dependencies.
- Full API reference: `go doc -all ./pkg/opshttp`.
