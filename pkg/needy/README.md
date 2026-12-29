# needy

`pkg/needy` is `rc`'s client, CLI builder, credential helper, and profile library for [needy](https://github.com/nekomeowww/rc). It knows needy's gRPC control-plane API, daemon configuration files, runner/client token formats, and profile schema, and knows nothing about Kubernetes naming or scheduling.

```go
import (
    "github.com/nekomeowww/rc/pkg/needy"
    "github.com/nekomeowww/rc/pkg/needy/profile"
)
```

## Components

| Area | Key symbols | Purpose |
| --- | --- | --- |
| Control-plane client | `Client`, `NewClient`, `Daemon`, `Dialer` | Talks to a needy daemon over gRPC with configurable call/create timeouts and stop grace periods; maps RPC status codes to `ErrNotFound`, `ErrUnauthenticated`, and `ErrPlacementUnavailable`. |
| CLI command builders | `CLI`, `NewCLI`, `Command`, `BridgeDialCommand` | Renders argv for `needy` daemon serving (`WithDaemon*`), actor runners (`WithActor*`), and TCP bridge dialing without hand-assembled shell strings. |
| Credentials & static files | `NewSecret`, `Hash`, `ClientsFile`, `RunnersFile`, `IsMintedCredential` | Mints and hashes static client/runner tokens and renders the daemon's static client/runner YAML files. |
| Profile composition | `NewProfileFromString`, `BuiltinProfile`, [`profile`](profile/) | Parses, modifies, and re-encodes needy run profiles while preserving explicit field presence and `null` overrides (`Profile.Nulls`) across `extends` chains. |

## Usage

Compose a profile from YAML with options, or decode it directly with `pkg/needy/profile`:

```go
rendered, err := needy.NewProfileFromString(baseYAML, opts...)
if err != nil {
    return err
}
```

Render a daemon command line with typed options:

```go
cmd := needy.NewCLI(needy.WithExecutable(needy.ImageExecutable)).DaemonServe(
    needy.WithDaemonListen("0.0.0.0:9090"),
    needy.WithDaemonClientsFile("/etc/needy/clients.yaml"),
    needy.WithDaemonRunnersFile("/etc/needy/runners.yaml"),
)
```

## Boundaries

- `pkg/needy` does not depend on Kubernetes types or `internal/`.
- Kubernetes Pod, Deployment, Service, and Secret wiring for needy actors and daemons lives in `internal/objects/workspaces/needy` and `internal/controllers/needy/`.
- Full API reference: `go doc -all ./pkg/needy` and `go doc -all ./pkg/needy/profile`.
