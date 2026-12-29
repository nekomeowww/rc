# syncx

`pkg/syncx` provides small, race-tested concurrency primitives built on Go's standard library and `golang.org/x/sync/singleflight`.

```go
import "github.com/nekomeowww/rc/pkg/syncx"
```

## Primitives

| Type | Purpose |
| --- | --- |
| `Semaphore` (`NewSemaphore(limit)`) | Context-aware bounded concurrency limiter without external channel boilerplate. |
| `Queue[T]` (`NewQueue[T](capacity)`) | Close-safe bounded FIFO queue where concurrent producers cannot panic on send-after-close. |
| `Broadcaster[T]` (`NewBroadcaster[T](bufferSize)`) | Fan-out pub/sub broadcaster with bounded per-subscriber buffers for streaming logs or events. |
| `Poller[T]` | Singleflight-coalesced readiness/state poller so concurrent callers share one in-flight probe instead of stampeding the target. |

## Usage

```go
sem := syncx.NewSemaphore(4)
if err := sem.Acquire(ctx); err != nil {
    return err
}
defer sem.Release()
```

```go
q := syncx.NewQueue[string](64)
defer q.Close()
```

## Boundaries

- Pure Go concurrency helpers; zero `internal/` or Kubernetes dependencies.
- Run race tests: `go test -race ./pkg/syncx/...`.
- Full API reference: `go doc -all ./pkg/syncx`.
