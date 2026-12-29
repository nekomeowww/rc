# tlsmux

`pkg/tlsmux` is a stdlib-based TLS protocol demultiplexer. It terminates TLS on a single listener, inspects negotiated ALPN and SNI, optionally peeks initial plaintext bytes without consuming them (`PeekedConn`), and dispatches accepted connections to custom handlers or channel-backed `net.Listener`s (`ChanListener`) such as `http.Server` or an SSH server.

```go
import "github.com/nekomeowww/rc/pkg/tlsmux"
```

## Primitives

| Symbol | Purpose |
| --- | --- |
| `Mux`, `New` | Accepts connections via `pkg/netx` retry backoff, performs the TLS handshake with `WithHandshakeTimeout`, and routes each connection through ordered `Matcher` rules. |
| `MatchALPN`, `MatchPrefix`, `MatchSSHPrefix`, `MatchAny` | Route on negotiated ALPN first, or fall back to peeking the initial plaintext bytes (`WithPeekBytes`) when clients do not advertise a custom ALPN. |
| `PeekedConn`, `NewPeekedConn` | Buffers peeked bytes and replays them transparently on subsequent `Read` calls. |
| `ChanListener`, `NewChanListener` | Bridges matched connections into any Go server expecting a `net.Listener`. |
| `WithHTTPFallback`, `WithDefaultHandler` | Routes unmatched connections directly to an `http.Handler` or custom fallback `Handler`. |

## Usage

Multiplex SSH and HTTPS on one mTLS port:

```go
mux, err := tlsmux.New(
    tlsCfg,
    tlsmux.WithPeekBytes(4),
    tlsmux.WithHTTPFallback(httpHandler),
)
if err != nil {
    return err
}

mux.Handle(
    tlsmux.MatchAny(
        tlsmux.MatchALPN("rc-ssh/1"),
        tlsmux.MatchSSHPrefix(),
    ),
    sshHandler,
)

return mux.Serve(ctx, listener)
```

## Boundaries

- `pkg/tlsmux` depends only on the standard library and `pkg/netx`.
- Full API reference: `go doc -all ./pkg/tlsmux`.
