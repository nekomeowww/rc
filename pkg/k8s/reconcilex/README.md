# Reconcile one resource

Register a function with `WithReconciler`. The runner fetches the object, handles
its finalizer, runs the normal callbacks in order and flushes pending changes.
Keep the controller-runtime result at the public `Reconcile` boundary.

| Return from a callback | Effect |
| --- | --- |
| `nil` | Continue with the next callback. |
| `reconcilex.Stop()` | Stop this pass. Wait for a watch or an existing timer. |
| `reconcilex.RequeueAfter(d)` | Stop and retry after d. A nonpositive delay requests the next loop. |
| `reconcilex.RequeueUntil(c.Now(), deadline)` | Stop until the deadline. A zero deadline continues. A past deadline requests the next loop. |
| `reconcilex.Reject(reason, message)` | Pass a permanent rejection to the configured condition handler. |
| `err` | Propagate the failure to the work queue. Wrap with `%w` to add context. |

Use `c.RequeueAfter(d)` or `c.RequeueUntil(deadline)` and return `nil` when
independent work can continue. The earliest pending timer wins. The runner
retains a finalizer until its cleanup callback returns nil. A control signal
from cleanup keeps the finalizer in place.

With `WithRunnerOptimisticLock`, a status patch conflict schedules a fresh
reconcile after 250 ms. Return checkpoint errors to the runner. It skips
the stale flush and the post-reconcile hook. A separate failure joined to
the conflict still reaches the work queue. Direct `Scope.Checkpoint` and
`Scope.Flush` callers can inspect the conflict with `apierrors.IsConflict`.

## Return observations directly

A helper can return an object and an error. Its caller propagates a non-nil
error unchanged, including control signals. For example, after checking
ownership, a controller that watches its Pod can wait for deletion.

```go
func waitForPod(c *reconcilex.Context[*corev1.Pod]) error {
    if !c.Object().DeletionTimestamp.IsZero() {
        return reconcilex.Stop()
    }
    return nil
}
```

See [Workspace](../../../internal/controllers/workspaces/workspace_controller.go)
for a parent passing observations to its children. Keep mutable objects local
to the current pass. Join concurrent work before returning and let one caller
apply the results to the object and its status.

## Hooks and per-request values

A hook calls its inner function once or short-circuits it. The first hook
registered is the outermost. Forward the original error so the runner can
classify it. Use `IsControlError` to keep normal waits out of failure metrics.
An operational failure joined with a control signal still fails the pass.

```go
type base = reconcilex.Context[*corev1.Pod]
type request struct {
    *base
    started time.Time
}

func logDuration(next reconcilex.ReconcilerFunc[*request]) reconcilex.ReconcilerFunc[*request] {
    return func(c *request) error {
        err := next(c)
        slog.DebugContext(c, "Reconciled Pod", "elapsed", c.Now().Sub(c.started))
        return err
    }
}

func register(observe, apply reconcilex.ReconcilerFunc[*request]) reconcilex.RunnerOption[*corev1.Pod] {
    run := reconcilex.Chain(observe, apply).WithHooks(logDuration).Adapt(func(c *base) *request {
        return &request{
            base: c,
            started: c.Now(),
        }
    })
    return reconcilex.WithReconciler(run)
}
```

Adapt the whole chain to allocate shared state once per pass. Read `c.Object()`
again after a checkpoint that may replace the current snapshot. Use
`GetOne` and `ListMany` for live observations and their `Cached` variants
when the informer view is sufficient.
