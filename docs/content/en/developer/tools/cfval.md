<script setup>
import Step from '../../../../.vitepress/components/steps/Step.vue'
import Steps from '../../../../.vitepress/components/steps/Steps.vue'
</script>

# cfval

`pkg/cfval` resolves configuration from several layers and remembers where
each value came from. The manager uses it to merge built-in defaults, the
[`rc-manager-config`](../../configuration/manager-config.md) document,
environment variables, and flags, and to merge Device defaults with a Device
request. The package README is
[`pkg/cfval/README.md`](../../../../../pkg/cfval/README.md).

## The problem it solves

A manager setting can come from four places. When two of them set the same
field, the higher layer must win, an explicit `false` must still count, and an
operator must be able to see which layer won. Doing this by hand for every
field is repetitive and easy to get wrong. Reflection-based merge libraries
are not allowed in rc (see "Kubernetes Struct Merging" in
[`AGENTS.md`](../../../../../AGENTS.md)).

cfval makes precedence explicit at the call site and generates the per-field
code with `cfvalgen`, so there is no reflection at run time.

```mermaid
flowchart LR
  b["Builtin<br/>defaults"] --> c["cfval.Cascade"]
  d["Document<br/>rc-manager-config"] --> c
  e["Environment"] --> c
  x["Explicit<br/>flags"] --> c
  c --> r["Resolution<br/>value + Source() + Sources()"]
  class b,d,e,x env
  class c gateway
  class r workspace
```

## Core API

Layers are listed from lowest to highest priority. A source names a layer; it
has no rank of its own.

```go
layers := cfval.Cascade(
    cfval.From(Builtin, defaults),
    cfval.From(Document, document),
    cfval.From(Environment, environment),
    cfval.From(Explicit, flags),
)
sources := make(map[string][]Origin)
cfg := resolveManagerConfig(layers.WithSources(sources))
```

To read one field, use the selectors that `cfvalgen` generates:

```go
runtime := layers.Section(fieldsManagerConfig.Runtime)
image := runtime.Resolve(fieldsRuntimeConfig.RunnerImage)
value := image.ToValue()
winner := image.Source()
history := image.Sources()
```

A real call site, from `internal/managerconfig/device.go`, resolves Device
settings from three layers:

```go
layers := cfval.Cascade(
	cfval.From(DeviceBuiltin, new(DeviceDefaults())),
	cfval.From(DeviceDefinition, base),
	cfval.From(DeviceRequest, new(projectDeviceRequest(spec))),
)
fields := &deviceFields
cfg := &ResolvedDeviceConfig{
	// ...
	StorageSize:      layers.Resolve(fields.StorageSize),
	StorageClassName: layers.Resolve(fields.StorageClassName),
	VolumeMode:       layers.Resolve(fields.VolumeMode),
	RuntimeClassName: layers.Resolve(fields.RuntimeClassName),
	GPU:              layers.Resolve(fields.GPU),
}
```

`deviceFields` and `projectDeviceRequest` are generated.

### Presence

A selector reads a field as `mo.Option[T]`. A nil pointer is `None`. A pointer
to `false`, zero, or an empty string is `Some`, so an explicit zero value
still wins. `IsClear()` tells an explicit clear apart from an omitted field.

```go
enabled := runtime.Resolve(fieldsRuntimeConfig.PodLevelResources)
value, supplied := enabled.ToOption().Get()
```

## The packages

| Package | Role |
| --- | --- |
| `pkg/cfval` | Orders sources, resolves typed fields, tracks assignments |
| `pkg/cfval/cfv` | The typed field descriptor shared by the runtime and generated code |
| `pkg/cfval/cfvalutils` | Adapts Go field shapes to selectors; typed copy helpers |
| `pkg/cfval/cfvalgen` | Reads Go types and writes package-private selectors, resolvers, and copy functions |

Generated code depends only on the runtime packages. Only the generator needs
the Go package loader.

## Add a manager configuration field

<Steps>

<Step title="Declare the field" icon="i-lucide-file-pen">

Add it to the schema in `internal/managerconfig/types.go`. The manager schema
lets an empty string inherit the lower value. Use a pointer when an explicit
zero, `false`, or empty string must differ from "not set". Pick a `cfval` tag
when the default behavior is not right:

| Declaration | Behavior |
| --- | --- |
| `*bool` | A non-nil pointer wins, including an explicit `false` |
| `map[string]string` with `cfval:"atomic"` | Replaces and copies the whole map; an empty map clears it |
| `*resource.Quantity` with `cfval:"atomic"` | Copies the winner with its typed `DeepCopy` |
| `[]DefaultRule` with `cfval:"clone=cloneRules"` | Replaces the list and copies it with a domain function |
| `*corev1.ResourceRequirements` with `cfval:"resolve=resolveResources"` | Passes every layer to a domain resolver |

</Step>

<Step title="Generate" icon="i-lucide-wand-sparkles">

::: code-group

```sh [make]
make generate
```

```sh [go generate]
go generate ./internal/managerconfig ./cmd/rc-manager
```

:::

The generators are `internal/managerconfig/generate.go` and
`cmd/rc-manager/generate.go`. They write `zz_generated.cfval.go`. Commit the
generated files.

</Step>

<Step title="Test" icon="i-lucide-flask-conical">

```sh
go test ./pkg/cfval/... ./internal/managerconfig ./cmd/rc-manager
```

Add a domain test that checks the winning value and its sources.

</Step>

</Steps>

> [!NOTE]
> The **Tests** workflow reruns `go generate ./internal/managerconfig ./cmd/rc-manager`
> and fails when `zz_generated.cfval.go` changes, so stale generated code
> cannot merge.

## Generation modes

`cfvalgen.Config` has four independent settings:

| Setting | Output |
| --- | --- |
| `Type` | Typed selectors, resolution, and independent copying for a local schema. `CloneOnly` generates copies only. |
| `Fields` | Only the named selectors, including fields of directly imported types |
| `Projects` | A function that copies a list of fields from one type to another, such as `{From: "Storage.Size", To: "StorageSize"}` |
| `Registries` | Binds tagged fields to domain factories by JSON key |

To change the generator itself, start with `cfvalgen/policy.go`, which
decides how each field is read, resolved, and copied. Go syntax is written in
`cfvalgen/render.go` with Jennifer.
