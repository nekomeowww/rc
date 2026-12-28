<script setup>
import PhaseTableDemo from '../../../../.vitepress/components/developer/PhaseTableDemo.vue'
import Step from '../../../../.vitepress/components/steps/Step.vue'
import Steps from '../../../../.vitepress/components/steps/Steps.vue'
</script>

# reconcilex

`pkg/k8s/reconcilex` runs a controller-runtime reconciler as a table of
phases. Every rc controller is built on it. The package README,
[`pkg/k8s/reconcilex/README.md`](../../../../../pkg/k8s/reconcilex/README.md),
is the full guide; the reasons are in
[ADR 0017](../../../../adr/0017-reconcile-with-watches-cache-and-one-status-write.md).

## The problem it solves

ADR 0017 starts from a controller that polled its dependencies every two
seconds, read some objects from the API server on every pass, and wrote
status in the middle of a pass. Each of those costs API requests and wakes
the controller again. reconcilex makes the cheap path the easy one:

<Cards min="18rem">

<Card icon="i-lucide-radio" title="Watches, not timers">

A pass starts from a watch event. `RequeueAt` is only for a real deadline, with a `NOTICE:`.

</Card>

<Card icon="i-lucide-database" title="Cached reads">

`Get` and `List` read the cache and overlay the controller's own writes. `GetLive` is for the moment before an irreversible act.

</Card>

<Card icon="i-lucide-save" title="One status write">

Phases change status in memory. The runner patches it once, at the end, and only when it changed.

</Card>

<Card icon="i-lucide-table-properties" title="Phases own conditions">

Each phase owns at most one condition. `Ready` is derived, never owned.

</Card>

</Cards>

## Try the phase table

This is the quick-start Widget from the README. `PodReady` needs
`ImageResolved`, and `Outdated` uses the `FalseIsHealthy` polarity. Flip an
observation and watch which `Act` steps run and how `Ready` is derived.

<PhaseTableDemo />

What the demo shows:

- `Observe` always runs and only reads. `Act` runs only when every condition
  in `Needs` is healthy.
- While a need is unhealthy, a healthy observation stays healthy, and an
  unhealthy one becomes reason `Blocked` with `Waiting for <Need>: <message>`.
- `Ready` is True only when every condition that counts toward Ready is
  healthy. Otherwise it copies the first counted condition that is not
  healthy, in the order of `ConditionSet.Types`.
- `Outdated` is unhealthy when True, and it does not hold `Ready` back.

## Core API

A controller declares its condition set and its phase table. This is the
README quick start:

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

A phase handler implements the steps it needs:

| Interface | Method | Required |
| --- | --- | --- |
| `PhaseHandler[S]` | `Observe(S) (Observation, error)` | When the phase `Owns` a condition |
| `Actor[S]` | `Act(S) (Observation, error)` | For housekeeping phases; optional otherwise |
| `Blocker[S]` | `Blocked(S, metav1.Condition) Observation` | No |

`ObserveFunc[S]` and `ActFunc[S]` wrap a plain function as a one-step
handler.

### A real controller

The Credential controller, `internal/controllers/configs/credential/controller.go`,
is one of the smallest. It has one counted condition and one phase:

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

Its `SetupWithManager` registers a `FieldIndex` on the Secret names a
Credential references, so a Secret event wakes only the Credentials that use
it, instead of a timer.

## One pass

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

One phase error ends the pass: later phases do not run, status is still
written with `Ready` Unknown and reason `ReconcileError`, and the error backs
off in the work queue. An unhealthy need is a wait, not an error. Report a
lasting problem, such as a refused RBAC request, as an unhealthy observation.

## Add a controller

<Steps>

<Step title="Scaffold the API" icon="i-lucide-box">

Use `kubebuilder create api` for a new kind, add the `+kubebuilder:rbac`
markers, and run `make manifests generate`.

</Step>

<Step title="Lay out the package" icon="i-lucide-folder-code">

Put it in `internal/controllers/<group>/<obj>/` as `package <obj>ctrl`.
`controller.go` holds the condition set, the phase table, and
`SetupWithManager`; `pass.go` the pass state; `watches.go` field indexes and
mappers; `finalizer.go` the cleanup. Name other files
`${mechanism}_${part}.go`. Package and alias names follow
[Package naming](../project-structure.md#package-naming).

</Step>

<Step title="Write the phases" icon="i-lucide-list-ordered">

`Observe` reads; `Act` writes through
the `Pass` (`Create`, `Apply`, `Delete`, `PatchObject`). Domain helpers in
`internal/objects` and `internal/models` take plain `client.Client` and
`client.Reader` values, never the `Pass`, and report a blocking condition with
`conditions.BlockedError`.

</Step>

<Step title="Wake it with watches" icon="i-lucide-radio">

Use `Owns`, `Watches`, `FieldIndex`, and `NewWatchHandler` on everything the
controller reads. Put a `NOTICE:` at every `RequeueAt` call and every
`GetLive` or `ListLive` call, saying why no watch or cache covers it.

</Step>

<Step title="Check ownership" icon="i-lucide-shield-check">

Before a phase uses the status of a child it found by name, or runs a command
in it, check `metav1.IsControlledBy`.

</Step>

</Steps>

The `k8s/convergent-reconcile` and `k8s/watch-cache-exceptions`
[alint](alint.md) rules review controllers for these rules. A missing
`NOTICE:` at a `RequeueAt` call is the most frequent finding.

## Test a controller

| What | How |
| --- | --- |
| One step of a handler | `reconcilextest.NewPass(t, obj, objs...)` (or `NewPassFromClient` for custom kinds) builds a pass over a fake client; call `Observe`, `Act`, or `Blocked` on it |
| Ready derivation | `ConditionSet.DeriveReady` is pure; test it directly |
| Whole passes | controller-runtime's fake client with `interceptor.Funcs` to model a lagging cache or a failing call |
| API server behavior | envtest, `make test-integration-run` |
| Examples | `go test -run Example ./pkg/k8s/reconcilex/`; `go doc -ex ./pkg/k8s/reconcilex` lists them |
