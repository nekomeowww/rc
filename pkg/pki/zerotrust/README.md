# zerotrust

`pkg/pki/zerotrust` defines provider-agnostic workload identity mTLS abstractions and dynamic external TLS certificate reloading, with a SPIFFE/SPIRE implementation in [`providerspiffe`](providerspiffe/).

```go
import (
    "github.com/nekomeowww/rc/pkg/pki/zerotrust"
    "github.com/nekomeowww/rc/pkg/pki/zerotrust/providerspiffe"
)
```

## Components

| Package | Key symbols | Purpose |
| --- | --- | --- |
| `zerotrust` | `Provider`, `ReloadingExternalServerTLSConfig` | Core mTLS provider interface plus a file-watching server `*tls.Config` for externally terminated TLS (for example cert-manager secrets on an ingress or gateway). |
| `zerotrust/providerspiffe` | `Provider`, `X509Source`, `NewX509Source`, `NewFileX509Source`, `MTLSServerConfig`, `MTLSClientConfig`, `WorkspaceID` | SPIFFE/SPIRE-backed mTLS supporting both the SPIFFE Workload API socket (`csi.spiffe.io`) and projected certificate directories (`PodCertificateRequest` for microVMs such as Kata). |
| Test helpers | `TestCA`, `NewTestCA`, `NewEphemeralCA`, `StaticSource` | In-memory SPIFFE CA and SVID minting for fast unit and integration tests without running SPIRE. |

## Usage

Create an mTLS server or client `tls.Config` backed by a SPIFFE `X509Source`:

```go
src, err := providerspiffe.NewFileX509Source(ctx, "/var/run/spiffe/certs")
if err != nil {
    return err
}
defer src.Close()

targetID, err := providerspiffe.WorkspaceID(trustDomain, "development", "dev")
if err != nil {
    return err
}

tlsCfg := providerspiffe.MTLSClientConfig(src, targetID, []string{"h2", "http/1.1"})
```

For unit tests, mint real X.509-SVIDs in memory:

```go
ca := providerspiffe.NewTestCA(t, spiffeid.RequireTrustDomainFromString("example.org"))
```

## Boundaries

- `pkg/pki/zerotrust` contains no gateway routing logic, Kubernetes clients, or `internal/` imports.
- Gateway and Pod-side data-plane wiring live in `internal/datad/gateway` and `internal/datad/dataplane`.
- Full API reference: `go doc -all ./pkg/pki/zerotrust/...`.
