# filecopy

`pkg/filecopy` copies a single file or directory tree over any `io.Reader` / `io.Writer` as a standard tar stream. Both `rcctl` and `rc-kube` use it, so file transfer works without requiring a `tar` binary inside runner images.

```go
import "github.com/nekomeowww/rc/pkg/filecopy"
```

## API

| Function | Purpose |
| --- | --- |
| `Pack(output io.Writer, source string) error` | Streams a file or directory tree at `source` as tar entries into `output`. |
| `Unpack(input io.Reader, destination string) error` | Extracts a tar stream from `input` into `destination`, guarding against path traversal. |

## Usage

```go
pr, pw := io.Pipe()
go func() {
    pw.CloseWithError(filecopy.Pack(pw, "./src"))
}()
if err := filecopy.Unpack(pr, "/workspace/dst"); err != nil {
    return err
}
```

## Boundaries

- Standard-library only; no `internal/` or Kubernetes dependencies.
- Full API reference: `go doc -all ./pkg/filecopy`.
