# reconcilex

`reconcilex` runs a controller-runtime reconciler as a table of phases. Each
phase owns at most one condition. The rules come from
[ADR 0017](../../../docs/adr/0017-reconcile-with-watches-cache-and-one-status-write.md).

A maintainer reads two things to know what a controller does: its condition
set and its phase table. Then they read one function per phase to know how.

## Write a controller

1. Declare the conditions. `Ready` is derived, never owned. List a condition
   before the conditions that need it, because `Ready` copies the first one
   that is not healthy.

   ```go
   var conditions = &reconcilex.ConditionSet{
       Ready:       "Ready",
       ReadyReason: "Ready",
       Types: []*reconcilex.ConditionType{
           {Name: "ImageResolved", CountsTowardReady: true},
           {Name: "PodReady", CountsTowardReady: true},
           // Outdated=True is unhealthy. It does not hold Ready back.
           {Name: "Outdated", Polarity: reconcilex.FalseIsHealthy},
       },
   }
   ```

   Polarity (which status is healthy) and `CountsTowardReady` are separate.

   When the runner writes status, it removes every condition that is neither
   `Ready`, in `Types`, nor in `Retained`, so a condition that an older
   version of the controller wrote does not stay forever. List in `Retained`
   a condition that no phase owns but that must stay, for example one that
   the finalize hook sets or one another controller writes on this object.

2. Write the phase table. A phase has an `Observe` step and an `Act` step.

   ```go
   phases := []*reconcilex.Phase[*pass]{
       {Owns: "ImageResolved", Observe: observeImage},
       {Owns: "PodReady", Needs: []string{"ImageResolved"}, Observe: observePod, Act: startPod},
       {Owns: "Outdated", Observe: observeOutdated},
       {Name: "PruneHistory", Act: pruneHistory}, // housekeeping: owns nothing
   }
   ```

   - `Observe` always runs. It reads only from the cache and returns
     `reconcilex.Healthy`, `Unhealthy`, or `Unknown` with a reason and a
     message. The runner turns that into a condition status by polarity.
   - `Act` runs only when every condition in `Needs` is healthy. It makes the
     writes. It may return a newer observation (for example "Created Pod
     demo"), or the zero `Observation` to keep the observed one. When `Act`
     sets its owned condition itself, as it does to write that condition
     ahead with `WriteAhead`, the zero `Observation` keeps the condition
     `Act` set, also when `Act` then fails.
   - When a need is not healthy, `Act` does not run. A healthy observation
     stays healthy, so a running Pod is not reported as pending while another
     phase waits. An unhealthy observation becomes `ReasonBlocked` with the
     message `Waiting for <Need>: <its message>`. Set `Blocked` to report
     something else.
   - A need must be owned by an earlier phase, so the table reads top to
     bottom and cannot have cycles.

3. Build the Controller with `NewController`, and the reconciler from it once,
   at setup. `NewController` takes the required parts as parameters, so leaving
   one out does not compile; the optional hooks are options. `New` checks the
   table and fails when a condition has no owner or two owners, a need names
   an unknown or later condition, or a phase is malformed.

   ```go
   widgets := reconcilex.NewController(
       conditions,
       func(w *Widget) *[]metav1.Condition { return &w.Status.Conditions },
       newPass,
       phases,
       reconcilex.WithFinalizer("example.com/cleanup", cleanup),
       reconcilex.WithObservedGeneration(func(w *Widget) *int64 { return &w.Status.ObservedGeneration }),
   )

   r, err := reconcilex.New("widget", kube, widgets, reconcilex.WithClock(clk), reconcilex.WithEventRecorder(recorder))
   ```

   | Hook | Required | Purpose |
   | --- | --- | --- |
   | conditions | yes | The condition vocabulary. |
   | conditionsOf | yes | Returns the object's `status.conditions` slice. |
   | newState | yes | Builds the state the phases of one pass share. |
   | phases | yes | The phase table, run top to bottom. |
   | `WithFinalizer` | no | Adds the finalizer and runs cleanup while the object is deleted. |
   | `WithObservedGeneration` | no | Sets `status.observedGeneration` after a complete pass. |
   | `WithObserveDeletion` | no | Reports why an object kept by others still exists. |

   `newState` usually embeds the `*reconcilex.Pass` and holds what several
   phases observe:

   ```go
   type pass struct {
       *reconcilex.Pass[*Widget]
       pod *corev1.Pod // nil when there is no Pod
   }
   ```

See [`example_test.go`](example_test.go) for the whole controller.

## What one pass does

1. Reads the object from the cache. If the cache returns a resourceVersion
   that this controller already wrote past, the pass ends at once. The watch
   event of that write starts the next pass.
2. While the object is being deleted, runs the `WithFinalizer` hook instead
   of the phases, and removes the finalizer once it reports done. A kind that holds
   no finalizer, but is kept by others (for example by foreground garbage
   collection), can set `WithObserveDeletion` to report why it still exists.
3. Adds the finalizer, builds the pass state, and runs the phases in order.
4. Derives `Ready`. It is True only when every counted condition is healthy,
   every counted condition observed the current generation, and every phase
   ran. Otherwise it copies the first counted condition that is not healthy.
5. Writes status once, with an optimistic lock, and only when it changed.
   Then it emits the Events queued with `Pass.Eventf`.
6. Returns the earliest `Pass.RequeueAt` deadline, or the error.

A Ready object with nothing to do makes no writes and no requeue.

## Rules for phases

| Need | Use |
| --- | --- |
| Read a child | `pass.Get[corev1.Pod](key)`. It returns nil when the child does not exist. It reads this controller's own writes: a child it created that the cache does not show yet is returned, and a child it deleted is returned as terminating. A pass after the one that created the child confirms it with one uncached read while the cache still does not show it, so a child someone else deleted early is not trusted. |
| Count children | `pass.List[corev1.PodList](opts...)`. It reads this controller's own creates, adoptions, and deletes as `Get` does, so a scale-up that counts from it never creates the same replica twice while the cache lags. |
| Claim a child another owner made | `pass.Adopt(child, mutate)`. One update, locked on the resourceVersion the pass read, replaces the owner with the reconciled object and applies `mutate` (for example a state label). It is the claim's write-ahead record. A competing claim gets a conflict. |
| Delete a child another controller can claim | `pass.DeleteUnchanged(child)`. It also preconditions on the resourceVersion, so a claim between the read and the delete wins. |
| Read before an irreversible act | `pass.GetLive` or `pass.ListLive`, with a `NOTICE:` that names the act. |
| Create, update, or delete a child | `pass.Create`, `pass.Apply`, `pass.Delete`. They set the controller owner, record expectations, and precondition deletes on the UID. Check `metav1.IsControlledBy` before you use or delete a child found by name. |
| Report a status field | Set it on `pass.Object()`. The runner writes it at the end. |
| Change metadata or spec of the object | `pass.PatchObject(func(obj T) { ... })`. Changing them in memory any other way is an error. |
| Wait for a deadline | `pass.RequeueAt(deadline)`, with a `NOTICE:` that names the deadline or the system that cannot be watched. Wait for everything else with a watch. |
| Fail with a reason | `return reconcilex.Observation{}, reconcilex.Fail("PodCreateFailed", err)`. The condition shows the reason and the error still backs off. |
| Fail without a reason | Return the error. The pass ends, status is still written, and `Ready` is never True after it. |
| Write a record before the end | `pass.WriteAhead("adopted Pod")`, only when the fact cannot be found again from the cluster and a crash would lose it. Add a `NOTICE:` that names the crash. |

A status write conflict ends the pass without an error and without a second
patch. The watch event of the competing write starts the next pass. A conflict
of `PatchObject` or `WriteAhead` ends the pass the same way, in the phases and
in the finalize hook.

## Domain helpers

Domain and model packages never import `reconcilex` for its pass and never
receive the `Pass`. A phase calls them with plain values and, when they read or
write, with the controller-runtime clients from `pass.Kube()`: `Client()` for
cached reads and writes, `LiveReader()` only right before an irreversible act.
A helper that blocks on something reports it with a
`*conditions.BlockedError` (`pkg/k8s/conditions`), and the phase maps it to an
`Unhealthy` observation. Writes through these clients bypass the expectations
of the Reconciler, so a helper that must read its own adoption back takes a
small interface that the phase implements with the pass (for example the
Workspace warm pool claim).

The package also holds `FieldIndex`, `NewWatchHandler`, `Registration`, the
admission helpers, and the clock helpers.
