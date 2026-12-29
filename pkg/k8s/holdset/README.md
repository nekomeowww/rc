# holdset

`pkg/k8s/holdset` coordinates access to a shared Kubernetes object using an annotation-backed holder set and an irreversible deletion fence.

```go
import "github.com/nekomeowww/rc/pkg/k8s/holdset"
```

## Design

Every mutation (`Acquire`, `Release`, `Close`, `Sweep`) is a compare-and-swap (CAS) on the backing object's `resourceVersion`:

- **Admission and deletion serialize on one write.** `Close` sets the irreversible `Closed` fence and returns the remaining holders; once closed, `Acquire` can no longer admit new holders.
- **No TTLs.** Time passing cannot stop a running consumer, so holders do not expire automatically. Owners call `Release` after their consumers stop; `Sweep` removes stale holders only when a caller-supplied predicate proves the owner is gone and its consumers have stopped.
- **Pluggable storage (`Store`).** Use `AnnotationStore` to store the hold set directly on a CRD or object, or `LeaseStore` to store it on a labeled `coordination.k8s.io/v1` `Lease`.

## Usage

```go
holder := holdset.HolderFor("Workspace", workspaceObj, "read")

res, err := holdset.Acquire(ctx, store, holder, conflictFn)
if err != nil {
    return err
}
// Inspect res for admitted vs blocked/closed outcome.

// On teardown, release once the consumer Pod has stopped:
if err := holdset.Release(ctx, store, holder.Key); err != nil {
    return err
}

// Before deleting the shared resource, close the fence irreversibly:
remaining, err := holdset.Close(ctx, store)
```

## Boundaries

- `pkg/k8s/holdset` operates through `controller-runtime`'s `client.Client` and knows nothing about `rc` CRDs.
- Repository volume access and Worktree mount hold sets build on this package in `internal/objects/repositories/volumeaccess` and `internal/objects/repositories/worktree`.
- Full API reference: `go doc -all ./pkg/k8s/holdset`.
