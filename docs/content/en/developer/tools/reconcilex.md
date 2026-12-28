<script setup>
import PhaseTableDemo from '../../../../.vitepress/components/developer/PhaseTableDemo.vue'
import Step from '../../../../.vitepress/components/steps/Step.vue'
import Steps from '../../../../.vitepress/components/steps/Steps.vue'
</script>

# reconcilex

`pkg/k8s/reconcilex` (<RcReconcilex />) executes controller-runtime reconcilers as declarative phase tables, powering every rc controller. Full API guide: [`pkg/k8s/reconcilex/README.md`](../../../../../pkg/k8s/reconcilex/README.md); design rationale: [ADR 0017](../../../../adr/0017-reconcile-with-watches-cache-and-one-status-write.md).

## The problem it solves {#the-problem-it-solves}

ADR 0017 traces a reconciler that polled dependencies every two seconds, performed uncached API reads on every pass, and patched status mid-pass—each burning API requests and triggering redundant reconciles. `reconcilex` makes the low-cost path the default:

<Cards min="18rem">

<Card icon="i-lucide-radio" title="Watches, not timers">

Passes wake from watch events. Reserve `RequeueAt` for real deadlines, each documented with a `NOTICE:`.

</Card>

<Card icon="i-lucide-database" title="Cached reads">

`Get` and `List` read the informer cache with an overlay of the controller's own writes. Reserve `GetLive` for checks right before an irreversible act.

</Card>

<Card icon="i-lucide-save" title="One status write">

Phases mutate status in memory; the runner issues at most one status patch at the end, only when status changed.

</Card>

<Card icon="i-lucide-table-properties" title="Phases own conditions">

Each phase owns at most one condition. `Ready` is always derived, never owned.

</Card>

</Cards>

## Try the phase table {#try-the-phase-table}

Interactive quick-start `Widget` from the package README: `PodReady` depends on `ImageResolved`, and `Outdated` uses `FalseIsHealthy` polarity. Toggle observations below to see which `Act` steps execute and how `Ready` derives.

<PhaseTableDemo />

Key mechanics illustrated above:

- **Observation vs action:** `Observe` always runs and is read-only; `Act` runs only when every condition listed in `Needs` is healthy.
- **Blocked propagation:** While a dependency is unhealthy, a healthy observation stays healthy, while an unhealthy observation transitions to reason `Blocked` (`Waiting for <Need>: <message>`).
- **Ready derivation:** `Ready` is `True` only when every condition with `CountsTowardReady: true` is healthy; otherwise it mirrors the first unhealthy counted condition in `ConditionSet.Types` order.
- **Non-blocking conditions:** `Outdated` is unhealthy when `True`, yet does not hold `Ready` back.

## Core API {#core-api}

Each controller defines a `ConditionSet` and an ordered phase slice (quick-start example from the README):

```go
conditions := &reconcilex.ConditionSet{
    Ready:       "Ready",
    ReadyReason: "Ready",
    Types: []*reconcilex.ConditionType{
        {Name: "ImageResolved", CountsTowardReady: true},
        {Name: "PodReady", CountsTowardReady: true},
        {Name: "Outdated", Polarity: reconcilex.FalseIsHealthy},
    },
}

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

// New checks the table, so a bad table fails when the manager starts.
r, err := reconcilex.New("widget", kube, widgets)
```

Phase handler interfaces (use `ObserveFunc[S]` and `ActFunc[S]` to wrap plain single-step functions):

| Interface | Method | Required |
| --- | --- | --- |
| `PhaseHandler[S]` | `Observe(S) (Observation, error)` | When the phase `Owns` a condition |
| `Actor[S]` | `Act(S) (Observation, error)` | Required for housekeeping phases; optional otherwise |
| `Blocker[S]` | `Blocked(S, metav1.Condition) Observation` | No |

### A real controller {#a-real-controller}

The <RcCredential /> controller (`internal/controllers/configs/credential/controller.go`) is among the smallest—one counted condition and one phase:

```go
var conditions = &reconcilex.ConditionSet{
	Ready:       configsv1alpha1.CredentialConditionReady,
	ReadyReason: configsv1alpha1.CredentialReasonReady,
	Types: []*reconcilex.ConditionType{
		{
			Name:              configsv1alpha1.CredentialConditionSecretsReady,
			CountsTowardReady: true,
		},
	},
}

// ...
[]*reconcilex.Phase[*secretsready.State[*configsv1alpha1.Credential]]{
	// SecretsReady observes the referenced Secrets in the cache and
	// labels the ones without the rc cache label.
	{Owns: configsv1alpha1.CredentialConditionSecretsReady, Handler: secretsReady},
},
```

Its `SetupWithManager` registers a `FieldIndex` over referenced <KubernetesSecret /> names so Secret watch events wake only matching Credentials instead of polling.

## One pass {#one-pass}

```mermaid
flowchart TB
  read["Read the object from the cache"] --> del{"Being deleted?"}
  del -- yes --> fin["Run WithFinalizer cleanup"]
  del -- no --> state["Add finalizer, build pass state"]
  state --> phases["Run phases top to bottom<br/>Observe, then Act if Needs are healthy"]
  phases --> ready["Derive Ready"]
  ready --> write["Write status once, if it changed"]
  write --> ret["Return the earliest RequeueAt, or the error"]
  class read,state,phases gateway
  class ready,write workspace
  class fin storage
```

Error vs wait semantics:

- **Phase errors abort the pass:** Later phases are skipped, status is still patched with `Ready=Unknown` (`ReconcileError`), and controller-runtime backs off the error in the work queue.
- **Unhealthy needs wait quietly:** Waiting on a dependency is not an error. Report persistent failures (such as a refused RBAC call) as unhealthy observations rather than retry loops.

## Add a controller {#add-a-controller}

<Steps>

<Step title="Scaffold the API" icon="i-lucide-box">

Scaffold new kinds with `kubebuilder create api`, add `+kubebuilder:rbac` markers, and run `make manifests generate`.

</Step>

<Step title="Lay out the package" icon="i-lucide-folder-code">

Place the controller in `internal/controllers/<group>/<obj>/` as `package <obj>ctrl`:

- `controller.go`: condition set, phase table, and `SetupWithManager`
- `pass.go`: per-pass shared state
- `watches.go`: field indexes and watch mappers
- `finalizer.go`: deletion cleanup
- `${mechanism}_${part}.go`: all other files

Follow [Package naming](../project-structure.md#package-naming) for packages and import aliases.

</Step>

<Step title="Write the phases" icon="i-lucide-list-ordered">

Keep `Observe` read-only and perform writes in `Act` via the `Pass` (`Create`, `Apply`, `Delete`, `PatchObject`). Domain helpers in `internal/objects` and `internal/models` accept plain `client.Client` and `client.Reader`—never the `Pass`—and surface blocking states with `conditions.BlockedError`.

</Step>

<Step title="Wake it with watches" icon="i-lucide-radio">

Wire `Owns`, `Watches`, `FieldIndex`, and `NewWatchHandler` for every resource the controller reads. Annotate every `RequeueAt`, `GetLive`, and `ListLive` call with a `NOTICE:` explaining why no watch or cache covers it.

</Step>

<Step title="Check ownership" icon="i-lucide-shield-check">

Verify `metav1.IsControlledBy` before reading status from, or executing commands inside, any child resource looked up by name.

</Step>

</Steps>

The `k8s/convergent-reconcile` and `k8s/watch-cache-exceptions` [alint](alint.md) rules audit controllers against these invariants; a missing `NOTICE:` on `RequeueAt` is the most common finding.

## Test a controller {#test-a-controller}

| Scope | Approach |
| --- | --- |
| Single handler step | Build a pass over a fake client with `reconcilextest.NewPass(t, obj, objs...)` (or `NewPassFromClient` for custom kinds) and invoke `Observe`, `Act`, or `Blocked` directly |
| `Ready` derivation | Test `ConditionSet.DeriveReady` directly as a pure function |
| Full passes | Use controller-runtime's fake client with `interceptor.Funcs` to simulate cache lag or API errors |
| API server semantics | Run `envtest` via `make test-integration-run` |
| Runnable examples | `go test -run Example ./pkg/k8s/reconcilex/`; list them with `go doc -ex ./pkg/k8s/reconcilex` |
