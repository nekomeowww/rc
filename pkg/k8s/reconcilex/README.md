# reconcilex

`reconcilex` runs a controller-runtime reconciler as a table of phases. Each
phase owns at most one status condition, `Ready` is derived from the others,
status is written once per pass, and a pass reads its own writes while the
informer cache lags. The design and its reasons are in
[ADR 0017](../../../docs/adr/0017-reconcile-with-watches-cache-and-one-status-write.md).

A maintainer reads two things to know what a controller does: its condition
set and its phase table. Then they read one handler per phase to know how.

```go
import "github.com/nekomeowww/rc/pkg/k8s/reconcilex"
```

The package is part of this module and imports no `internal/` package. The API
reference and the runnable examples are in the Go documentation:
`go doc -all ./pkg/k8s/reconcilex` and `go doc -ex ./pkg/k8s/reconcilex`.

## Quick start

A Widget needs an image and runs one Pod. Its controller declares three
conditions and three phases.

```go
conditions := &reconcilex.ConditionSet{
    Ready:       "Ready",
    ReadyReason: "Ready",
    // Ready copies the first counted condition that is not healthy, in this
    // order, so list a condition before the conditions that need it.
    Types: []*reconcilex.ConditionType{
        {Name: "ImageResolved", CountsTowardReady: true},
        {Name: "PodReady", CountsTowardReady: true},
        // Outdated=True is unhealthy. It does not hold Ready back.
        {Name: "Outdated", Polarity: reconcilex.FalseIsHealthy},
    },
}

pods := &PodPhase{clock: clock.RealClock{}} // a handler type, shown below

widgets := reconcilex.NewController(
    conditions,
    func(w *Widget) *[]metav1.Condition { return &w.Status.Conditions },
    newPass, // builds the state that the phases of one pass share
    []*reconcilex.Phase[*pass]{
        {Owns: "ImageResolved", Handler: reconcilex.ObserveFunc[*pass](observeImage)},
        {Owns: "PodReady", Needs: []string{"ImageResolved"}, Handler: pods},
        {Owns: "Outdated", Handler: reconcilex.ObserveFunc[*pass](observeOutdated)},
    },
    reconcilex.WithObservedGeneration(func(w *Widget) *int64 { return &w.Status.ObservedGeneration }),
)

kube := reconcilex.NewKube(mgr.GetClient(),
    reconcilex.WithLiveReader(mgr.GetAPIReader()),
    reconcilex.WithScheme(mgr.GetScheme()),
)

// New checks the table, so a phase that needs an unknown condition fails
// when the manager starts, not during a pass.
r, err := reconcilex.New("widget", kube, widgets)
```

The pass state usually embeds the `*reconcilex.Pass` and holds what several
phases observe:

```go
type pass struct {
    *reconcilex.Pass[*Widget]
    pod *corev1.Pod // nil when there is no Pod
}

func newPass(p *reconcilex.Pass[*Widget]) (*pass, error) {
    pod, err := p.Get[corev1.Pod](p.Key())
    if err != nil {
        return nil, err
    }

    return &pass{Pass: p, pod: pod}, nil
}
```

A phase with dependencies, or with more than one step, has a handler type. Its
fields hold only long-lived dependencies, because every pass shares it, also
concurrent passes; the data of one pass stays in the pass state:

```go
// PodPhase reports the Widget's Pod and creates it.
type PodPhase struct {
    clock clock.PassiveClock
}

func (p *PodPhase) Observe(s *pass) (reconcilex.Observation, error) { ... } // PhaseHandler
func (p *PodPhase) Act(s *pass) (reconcilex.Observation, error)     { ... } // Actor, optional
```

[`example_test.go`](example_test.go) has the whole controller as the package
`Example`, and one example for each option and Pass method. Run them with
`go test -run Example ./pkg/k8s/reconcilex/`.

| Part | Required | Purpose |
| --- | --- | --- |
| conditions | yes | The condition vocabulary. |
| conditionsOf | yes | Returns the object's `status.conditions` slice. |
| newState | yes | Builds the state the phases of one pass share. |
| phases | yes | The phase table, run top to bottom. |
| `WithObservedGeneration` | no, but recommended | Sets `status.observedGeneration` after a complete pass. |
| `WithFinalizer` | no | Adds the finalizer and runs cleanup while the object is deleted. |
| `WithObserveDeletion` | no | Reports why an object that others hold still exists. |
| `WithStatusWritten` | no | Runs after a pass wrote a status change, for facts that must follow recorded status. |

`New` takes Reconciler options: `WithClock`, `WithEventRecorder`, and
`WithHooks` (see [Hooks](#hooks)).

## Concepts

### The reconciled object and its children

The reconciled object is the object a Reconciler is for, such as a Widget. A
child is an object that a pass creates or claims with the reconciled object as
its controller owner, such as the Widget's Pod. The owner reference lets the
garbage collector delete the child with its owner, and lets a watch on the
child start a pass for the owner.

### A pass

A pass is one `Reconcile` call. From start to end it:

1. Reads the object from the cache. If the cache returns a resourceVersion
   that this controller already wrote past, the pass ends at once; the watch
   event of that write starts the next pass.
2. While the object is being deleted, runs the `WithFinalizer` cleanup instead
   of the phases, and removes the finalizer once the cleanup reports done. An
   object that this controller holds no finalizer on, but that others keep,
   runs `WithObserveDeletion` if it is set and is skipped otherwise.
3. Adds the finalizer, builds the pass state with `newState`, and runs the
   phases in order.
4. Derives `Ready`.
5. Writes status once, and only when it changed. Then it emits the Events the
   phases queued with `Pass.Eventf`, and runs `WithStatusWritten` when status
   was written.
6. Returns the earliest `Pass.RequeueAt` deadline, or the error.

A Ready object with nothing to do makes no writes and no requeue.

### A phase: Observe and Act

A phase is one row of the table: `{Owns, Needs, After, Handler}`. It owns at most one
condition, and its `Handler` runs its steps. The runner finds the steps by
type assertion:

| Interface | Method | Required |
| --- | --- | --- |
| `PhaseHandler[S]` | `Observe(S) (Observation, error)` | when `Owns` is set |
| `Actor[S]` | `Act(S) (Observation, error)` | for housekeeping; optional otherwise |
| `Blocker[S]` | `Blocked(S, metav1.Condition) Observation` | no |

`ObserveFunc[S]` and `ActFunc[S]` turn a function into a handler with one
step, for a phase that needs no dependencies. `Validate` checks that each
handler has the steps its row needs and holds no nil func or pointer, so a
handler written for another state type, or a nil `ObserveFunc`, fails when
the controller starts.

- `Observe` always runs. It reads only, from the cache, and returns
  `reconcilex.Healthy`, `Unhealthy`, or `Unknown` with a reason and a message.
  The condition set turns that into a condition status by polarity. While
  `Observe` or `Blocked` runs, the `Pass` write methods (`Create`, `Apply`,
  `Delete`, `DeleteUnchanged`, `Adopt`, `PatchObject`, `WriteAhead`) fail with
  `ErrWriteInObserve`. Writes made through `Kube()` directly are not checked.
- `Act` runs only when every condition in `Needs` is healthy. It makes the
  writes. It may return a newer observation (for example "Created Pod demo"),
  or the zero `Observation` to keep the observed one.
- When a need is not healthy, `Act` does not run. A healthy observation stays
  healthy, so a running Pod is not reported as pending while another phase
  waits. An unhealthy observation becomes `ReasonBlocked` with the message
  `Waiting for <Need>: <its message>`. Give the handler a `Blocked` method to
  report something else.
- A need must be owned by an earlier phase, so the table reads top to bottom
  and cannot have cycles.
- A phase with no `Owns` is housekeeping (for example history pruning). It sets
  `Name`, and its handler is an `Actor` only.

A Phase is a row of code in the controller table, not a `status.phase` value.
reconcilex writes no phase field; it reports state with conditions, as the
Kubernetes API conventions ask.

**One phase error ends the pass.** When `Observe` or `Act` returns an error,
the later phases do not run, not even their `Observe` step. Status is still
written, `Ready` is Unknown with `ReconcileError`, and the error goes to the
work queue with backoff. An unhealthy need is a wait, not an error, and does
not stop the later phases. On the first pass over a new object, the conditions
of the phases after the error are therefore not written yet. Report a condition
that lasts until someone changes something, such as a refused RBAC request, as
an unhealthy observation, not as an error: an error stops the later phases on
every retry for as long as it lasts.

**The pass state.** `newState` builds the state `S` once per pass, and every
phase reads and writes it. Handlers keep no data of a pass in their fields. A
phase that reads a value an earlier phase writes into `S` names that phase in
`After`, by its `Name`, or by its `Owns` when `Name` is empty, so the table
shows the dependency and `Validate` rejects a table that moves the reader
above the writer. `After` only orders: it never gates `Act` and never turns an
observation into `ReasonBlocked`. That is why `Needs` cannot declare it: a
healthy condition does not mean the writer's `Act` ran, and a housekeeping
writer owns no condition to need. A writer that is skipped or blocked leaves
the value as `newState` built it, so every value passed through `After` must
have a safe zero value. Values that `newState` fills before any phase runs,
such as the cached Pod above, need no declaration.

### Condition ownership and the derived Ready

Every declared condition has exactly one owning phase, and `Ready` is never
owned. A phase that changes a declared condition owned by another phase fails
with `ErrConditionNotOwned`. The runner checks after Observe (before it reads
`Needs`), before `WriteAhead`, and after the phase, even a failed one. It puts
the changed condition back, so the change never reaches status. A phase may still set `Ready` in memory for a later
phase to read; the runner derives it again at the end of the pass. At the end of the pass, `Ready` is True only when every condition that
counts toward Ready is healthy, every one of them observed the current
generation, and every phase ran. Otherwise `Ready` copies the reason and
message of the first counted condition that is not healthy.

That order is the order of `ConditionSet.Types`, not the order of the phase
table. `Validate` does not check the two against each other, so list a
condition in `Types` before the conditions whose phases need it.

Polarity (which status is healthy) and `CountsTowardReady` are separate:
`Outdated` with `FalseIsHealthy` is unhealthy when True and need not hold Ready
back, while `Degraded` can count.

**Undeclared conditions are removed.** On every status write, also while the
object is deleted, the runner removes each condition that is neither `Ready`,
in `Types`, nor in `Retained`, without a log line. A condition that an older
version of the controller wrote does not stay forever, but a condition removed
from `Types` in a new release also disappears from every object, and clients
that read it see it go. List in `Retained` a condition that no phase owns but
that must stay, for example one the finalize hook sets or one another
controller writes on this object.

**Set `WithObservedGeneration`** when the kind has `status.observedGeneration`.
Without it the field is never set, and tools such as kstatus fall back to the
conditions alone, which look healthy even when no controller is running. Each
condition still carries its own `observedGeneration` either way.

### A pass reads its own writes

The informer cache lags the API server. Right after `Create`, the cache may
not show the new child, so a phase that reads it back would see nothing and
create it again. The Reconciler therefore remembers each create, adoption, and
delete it made (these records are called expectations, as in the
kube-controller-manager) until the cache shows it, for at most five minutes.

`Pass.Get` and `Pass.List` overlay these records on the cache: a child this
controller created is returned as created, and a child it deleted is returned
as terminating. A pass after the creating one confirms a create that the cache
still does not show with one uncached read, so a child that someone else
deleted early is forgotten instead of being trusted until the record expires.

Writes made through `pass.Kube().Client()` bypass these records.

### Status is written once per pass

Phases change status in memory, on `pass.Object()`. The runner patches the
status subresource once at the end, with an optimistic lock, and only when it
changed. Metadata and spec of the reconciled object change only through
`PatchObject`; changing them in memory any other way fails the status write.
`WriteAhead` is the one way to write status before the end.

A conflict ends the pass without an error and without a second patch. The
watch event of the competing write starts the next pass. A conflict of
`PatchObject` or `WriteAhead` ends the pass the same way.

### Watches and RequeueAt

A pass starts from a watch event: of the object, of its children, or of
anything mapped to it with `NewWatchHandler` and `FieldIndex`. Wait for
everything you can watch with a watch. `RequeueAt` is only for a real deadline,
such as an idle timeout or a grace period, or for a system that cannot be
watched. Put a `NOTICE:` comment at the call that names which one.

### Cached and live reads

`Get` and `List` read the informer cache: cheap, possibly behind, and overlaid
with the controller's own writes. `GetLive` and `ListLive` read the API server
and are only for the moment right before an irreversible act.

Live means uncached: the read goes to the API server through the reader that
controller-runtime calls the API reader (`mgr.GetAPIReader()`). Pass that
reader with `WithLiveReader`; without it, live reads use the cache.

## Pass vocabulary

Every method below is on `*reconcilex.Pass[T]`, which `newState` receives and
usually embeds.

| Method | What it does | Use it when | Do not use it when |
| --- | --- | --- | --- |
| `Get[U](key)` | Reads from the cache; nil when missing; shows this controller's own creates, adoptions, and deletes. | You read a child or any cached object. | You must see the API server's copy right before an irreversible act. Use `GetLive`. |
| `GetLive[U](key)` | Reads from the API server; nil when missing. | Right before an irreversible act. Add a `NOTICE:`. | Routine reads. Each call is an API request. |
| `List[L](opts...)` | Lists from the cache with the same overlay, filtered by namespace and label selector. | You count children, for example to scale up or down. | You need a field selector to find a child created in this pass: with a field selector, `List` does not add creates the cache lacks. |
| `ListLive[L](opts...)` | Lists from the API server. | As `GetLive`. | Routine counts. |
| `Create(child)` | Sets the controller owner, creates the child, and remembers it. | You create a child. | The child cannot carry an owner reference, such as a cluster-scoped child of a namespaced object. |
| `Delete(child)` | Deletes with a UID precondition; a missing child is not an error; remembers the delete. | You delete a child you control. Check `metav1.IsControlledBy` first for a child found by name. | Another controller can claim the child. Use `DeleteUnchanged`. |
| `DeleteUnchanged(child)` | Deletes with UID and resourceVersion preconditions; reports `false` without an error when the child changed. | A child another controller can claim between your read and your delete, such as a warm Pod. | The child has no resourceVersion: it always counts as changed. |
| `Adopt(child, mutate)` | Makes the reconciled object the controller of a child another owner made, applies `mutate`, and updates it with an optimistic lock. | You claim a child from a pool. On a conflict, try the next candidate. | Other owner references on the child must survive. |
| `Apply(actual, desired)` | Creates `desired` when `actual` is nil; otherwise merges labels, annotations, and the controller owner into the child and patches only when they changed. | You keep a child's labels, annotations, and owner in line. | You expect spec to follow `desired`. |
| `PatchObject(mutate)` | Patches metadata or spec of the reconciled object now, with an optimistic lock. | You add a label or change spec of the reconciled object. | You change status (the runner writes it) or a child. |
| `WriteAhead(record)` | Writes status now. | A fact that the cluster cannot show again would be lost by a crash between two side effects. Add a `NOTICE:`. | The fact can be found again through labels, owner references, or deterministic names. |
| `RequeueAt(deadline)` | Asks for another pass at `deadline`; the earliest one wins; a past deadline is ignored. | A real deadline, or a system that cannot be watched. Add a `NOTICE:`. | Anything a watch reports. |
| `Eventf(related, type, reason, action, note, args...)` | Queues an Event. It is emitted after the status write succeeds or when status did not change, and dropped when the write fails or conflicts. | You tell users about a decision that status records. | You want a debug log. |

### Names that a Kubernetes reader can misread

**`Apply`.** Apply is not server-side apply. It sends no apply configuration
and no field manager. It syncs only the labels, annotations, and controller
owner of an existing child, and never its spec. It adds and overwrites labels
and annotations but never removes one. (controller-runtime's
[`client.Writer.Apply`](https://github.com/kubernetes-sigs/controller-runtime/blob/v0.25.3/pkg/client/interfaces.go#L64-L67)
is server-side apply; the closest upstream helper to this `Apply` is
[`controllerutil.CreateOrPatch`](https://github.com/kubernetes-sigs/controller-runtime/blob/v0.25.3/pkg/controller/controllerutil/controllerutil.go#L355-L369).)
A change to the spec of a child, such as a Pod's containers, is a replace that
the phase runs on purpose.

**`Adopt`.** Adopt takes a child from another owner. This is not upstream
adoption: a Kubernetes controller adopts only orphans that match its selector
and never takes an object that another controller owns. Adopt removes every
owner reference of child, also those that are not the controller, and writes
the child with an Update. (Upstream:
[`ClaimObject`](https://github.com/kubernetes/kubernetes/blob/v1.37.4/pkg/controller/controller_ref_manager.go#L54-L74)
adopts orphans and ignores objects "owned by someone else";
[`AdoptPod`](https://github.com/kubernetes/kubernetes/blob/v1.37.4/pkg/controller/controller_ref_manager.go#L222-L234)
is rejected when another controller reference exists.) The update is the
claim's write-ahead record: its owner reference and labels let a pass that
crashed right after it find the child again.

**`WriteAhead`.** WriteAhead writes only status, not metadata or spec, and only
the status as it stands now. The name comes from a write-ahead record: a note
that is stored before the next side effect so that a crash between the two does
not lose it. It is not a Kubernetes term.

**`GetLive`, `ListLive`, `WithLiveReader`.** Live means uncached: the read goes
to the API server through the reader that controller-runtime calls the API
reader (`mgr.GetAPIReader()`). Pass that reader with WithLiveReader; without
it, live reads use the cache. (controller-runtime:
[`GetAPIReader`](https://github.com/kubernetes-sigs/controller-runtime/blob/v0.25.3/pkg/cluster/cluster.go#L70-L73),
and "a live lookup" in
[`CacheOptions.DisableFor`](https://github.com/kubernetes-sigs/controller-runtime/blob/v0.25.3/pkg/client/client.go#L89-L91).)

**`Phase`.** A Phase is a row of code in the controller table, not a
`status.phase` value. reconcilex writes no phase field; it reports state with
conditions, as the Kubernetes API conventions ask
([api-conventions](https://github.com/kubernetes/community/blob/fe52063599ddeecef8f13aaa405d5d382e87ba49/contributors/devel/sig-architecture/api-conventions.md#L496-L507):
"The pattern of using `phase` is deprecated").

`PatchObject` means what it says: a merge patch with an optimistic lock
([`MergeFromWithOptimisticLock`](https://github.com/kubernetes-sigs/controller-runtime/blob/v0.25.3/pkg/client/patch.go#L59-L67)).
Two details: it always patches the reconciled object, never a child, and
`mutate` runs twice, once on the copy the patch is computed from and, after the
patch succeeds, once on the object the phases see, so it must make the same
change both times. A failed patch leaves the object the phases see unchanged,
so the pass still writes status.

### Short examples

```go
// Get: nil means the child does not exist.
pod, err := s.Get[corev1.Pod](s.Key())

// GetLive: right before an irreversible act.
// NOTICE: a second Pod would mount the ReadWriteOnce volume twice.
pod, err := s.GetLive[corev1.Pod](s.Key())

// List: count replicas, including creates the cache does not show yet.
pods, err := s.List[corev1.PodList](client.InNamespace(w.Namespace), client.MatchingLabels{"example.com/replica-of": w.Name})

// ListLive: as GetLive, for a list.
pods, err := s.ListLive[corev1.PodList](client.InNamespace(w.Namespace))

// Create: the reconciled object becomes the controller owner.
err := s.Create(&corev1.Pod{Namespace: w.Namespace, Name: w.Name, Spec: spec})

// Delete: preconditioned on the UID, so a replacement with the same name stays.
err := s.Delete(pod)

// DeleteUnchanged: a claim between the read and the delete wins.
gone, err := s.DeleteUnchanged(warmPod)

// Adopt: take a warm Pod from the pool; on a conflict, try the next one.
err := s.Adopt(&idle.Items[i], func(pod *corev1.Pod) { pod.Labels["example.com/state"] = "claimed" })

// Apply: keep labels, annotations, and the owner; never spec.
svc, err := s.Apply(existing, desired)

// PatchObject: metadata or spec of the reconciled object.
err := s.PatchObject(func(w *Widget) { w.Labels["example.com/managed"] = "true" })

// WriteAhead: record a fact the cluster cannot show again.
// NOTICE: a crash between the snapshot and the delete would lose its name.
err := s.WriteAhead("snapshot name")

// RequeueAt: a real deadline.
// NOTICE: the idle timeout is a deadline no watch reports.
s.RequeueAt(lastActive.Add(idleTimeout))

// Eventf: emitted only after status records the decision.
s.Eventf(pod, corev1.EventTypeNormal, "Created", "Create", "Created Pod %s", pod.Name)
```

## Rules for phases

| Need | Use |
| --- | --- |
| Report a status field | Set it on `pass.Object()`. The runner writes it at the end. |
| Fail with a reason | `return reconcilex.Observation{}, reconcilex.Fail("PodCreateFailed", err)`. The condition shows the reason and the error still backs off. |
| Fail without a reason | Return the error. The pass ends, status is still written, and `Ready` is never True after it. |
| Keep a condition `Act` set itself | Return the zero `Observation`; it keeps the condition `Act` set, also when `Act` then fails. |
| Change metadata or spec of the object | `pass.PatchObject`. Changing them in memory any other way is an error. |
| Test one step of a handler | `reconcilextest.NewPass(t, obj, objs...)` (or `NewPassFromClient` for custom kinds) builds a pass over a fake client; call `Observe`, `Act`, or `Blocked` on it directly. |

## Hooks

A `Hook` observes passes and phase steps, for tracing and metrics. It is a
struct of optional funcs, shaped like `net/http/httptrace.ClientTrace`:

```go
r, err := reconcilex.New("widget", kube, widgets, reconcilex.WithHooks(tracing, metering))
```

| Func | Runs | Gets |
| --- | --- | --- |
| `PassStart` | when a pass starts | `PassInfo`: the controller name and the object key |
| `PassEnd` | when the pass returns | `PassResult`: outcome, duration, whether status was written, conflict, requeue, error |
| `PhaseStart` | before each Observe or Act step | `PhaseInfo`: the controller, the phase name, and the step |
| `PhaseEnd` | after the step | `PhaseResult`: outcome, duration, API calls the step sent through the Pass, error |

- **Hooks only observe.** There is no `next`. The runner uses only the context
  a Start func returns, and nil keeps the old one. The pass, or the step, runs
  with that context, so its API calls carry a span that the hook started.
- **Order.** Start funcs run in list order, End funcs in reverse, like deferred
  calls. Each End gets the context its own Start returned.
- **Outcomes.** A step reports `healthy`, `unhealthy`, or `unknown` from what it
  observed, `error` when it failed, `blocked` for an Act that waits for a need,
  and `skipped` for a step after a phase error. A pass reports the Ready it
  derived, `blocked` while a deletion waits, `skipped` when it ran nothing, and
  `error`. Every outcome is reported, so a hook counts steps that did not run.
- **API calls** count the writes and live reads sent through Pass methods.
  Calls through `pass.Kube()` are not counted.
- **Cost.** Without hooks a pass does no hook work and allocates nothing more.
  `BenchmarkReconcileHooks` measures one pass with and without hooks.
- **Metric attributes.** Use only the controller, phase, step, and outcome.
  `PassInfo.Key` is for traces; one series per object grows without bound.

`AttachHooks(mgr, hooks...)` returns a manager that carries hooks, and
`WithManagerHooks(mgr)` is the `New` option that adds them, so the manager
setup registers the hooks of every controller in one place.

### WithStatusWritten

`WithStatusWritten(func(p *Pass[T], before, after T))` is a controller option
for facts that must follow recorded status, such as metrics of lifecycle
transitions. It runs with the same rule as queued Events: only after the status
write succeeded, where the Events are emitted. It does not run when status did
not change, when the write conflicted or failed, or when a conflict ended the
pass. `before` is the object as the pass read it, and `after` is the object as
it was written. A transition seen in a pass whose write conflicted is seen
again by the next pass, so recording it here counts it once.

## Testing a controller built on reconcilex

Phases are plain functions of the pass state, and `ConditionSet.DeriveReady`
is pure, so both can be tested without a cluster. To test whole passes, use
controller-runtime's fake client with
[`interceptor.Funcs`](https://pkg.go.dev/sigs.k8s.io/controller-runtime/pkg/client/interceptor)
to model a lagging cache or a failing API call, as
[`widget_test.go`](widget_test.go) does. Behavior that depends on how the API
server assigns resourceVersions belongs in an envtest test, as in
[`apiserver_integration_test.go`](apiserver_integration_test.go)
(`make test-integration-run`).

## Related designs

- **Kubernetes API conventions and design principles.** Level-based behavior,
  conditions keyed by type, polarity, a top-level `Ready`, and a missing
  condition meaning Unknown come from the
  [API conventions](https://github.com/kubernetes/community/blob/fe52063599ddeecef8f13aaa405d5d382e87ba49/contributors/devel/sig-architecture/api-conventions.md#L370-L424),
  which also deprecate `phase`
  ([#L496-L507](https://github.com/kubernetes/community/blob/fe52063599ddeecef8f13aaa405d5d382e87ba49/contributors/devel/sig-architecture/api-conventions.md#L496-L507)).
  `Observe` rebuilds status from the cluster on every pass, as the
  [design principles](https://github.com/kubernetes/design-proposals-archive/blob/acc25e14ca83dfda4f66d8cb1f1b491f26e78ffe/architecture/principles.md#L15-L39)
  ask; `WriteAhead` is the documented exception.
- **Knative `apis.ConditionSet`.** Declared conditions and a derived "happy"
  condition that copies an unhappy dependent
  ([condition_set.go](https://github.com/knative/pkg/blob/5c420018d910964bb56a53dbf92667b4a0e1e7d6/apis/condition_set.go#L282-L411)).
  Knative recomputes it on every `Mark` call, so the result depends on call
  order; reconcilex derives Ready once per pass, in `Types` order, and adds
  ownership, `Needs`, and polarity.
- **Crossplane `ExternalClient`.** `Observe` must not write, and
  `Create`/`Update`/`Delete` follow
  ([managed reconciler](https://github.com/crossplane/crossplane-runtime/blob/e1c8433bd2cd652f5156df30ff769a1b12f0a7e7/pkg/reconciler/managed/reconciler.go#L387-L421));
  its `external-create-pending` annotation
  ([#L1479-L1487](https://github.com/crossplane/crossplane-runtime/blob/e1c8433bd2cd652f5156df30ff769a1b12f0a7e7/pkg/reconciler/managed/reconciler.go#L1479-L1487))
  is a write-ahead record like `WriteAhead`. Crossplane drives one external
  resource from one central `Reconcile`; reconcilex has a table of phases.
- **Cluster API v1beta2 conditions and kstatus.** An opt-in summary, negative
  polarity per type, and missing conditions counted as Unknown
  ([proposal](https://github.com/kubernetes-sigs/cluster-api/blob/ff81afa93c4171f09666235c8ea4b16b5c0f8657/docs/proposals/20240916-improve-status-in-CAPI-resources.md#L176-L268),
  [summary.go](https://github.com/kubernetes-sigs/cluster-api/blob/ff81afa93c4171f09666235c8ea4b16b5c0f8657/util/conditions/summary.go#L51-L60)).
  Cluster API merges the message of every issue; reconcilex copies only the
  first. [kstatus](https://github.com/kubernetes-sigs/cli-utils/blob/acf3906ab512ccc5cdac483585ae96c320ff6f2b/pkg/kstatus/README.md#L25-L70)
  reads `Ready` with `status.observedGeneration`, which is why
  `WithObservedGeneration` is recommended.
- **controller-runtime.** Read all the state, then write; expect a stale cache
  ([FAQ](https://github.com/kubernetes-sigs/controller-runtime/blob/2d47743cb31c055d319b7d84e71babc85a0b52e6/FAQ.md#L11-L43)).
  controller-runtime prescribes no structure inside `Reconcile`; reconcilex is
  one.

## In this repository

Domain and model packages never import `reconcilex` for its pass and never
receive the `Pass`. A phase calls them with plain values and, when they read or
write, with the controller-runtime clients from `pass.Kube()`: `Client()` for
cached reads and writes, `LiveReader()` only right before an irreversible act.
A helper that blocks on something reports it with a
`*conditions.BlockedError` (`pkg/k8s/conditions`), and the phase maps it to an
`Unhealthy` observation.

The Workspace helpers that an `Observe` step calls take a `client.Reader`, so
a write from an `Observe` step does not compile; `checkWritable` sees only the
`Pass` write methods. Writes through `Client()` bypass the expectations of the
Reconciler, so a helper that must read its own creates or adoptions back takes
a small interface that the phase implements with the pass. The Workspace warm
pool claim (`WarmPoolAccess`) and the hot-mount helper and cleanup Pods
(`ChildAccess`) work this way. The other Workspace writes still use the raw
client, and each carries a `NOTICE:` that says why a stale cache cannot make it
create twice or delete the wrong object, or a `REVIEW:` where it can.

The package also holds `FieldIndex`, `NewWatchHandler`, `Registration`, the
admission helpers, and the clock helpers.
