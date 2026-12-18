# Typed configuration layers

Declare precedence at the domain entry point. Inputs run from lowest to highest priority. A source identifies a layer and has no inherent rank.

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

To inspect one field inside the schema package, reuse the generated selectors.

```go
runtime := layers.Section(fieldsManagerConfig.Runtime)
image := runtime.Resolve(fieldsRuntimeConfig.RunnerImage)
value := image.ToValue()
winner := image.Source()
history := image.Sources()
```

The [manager store](../../internal/managerconfig/store.go) publishes the complete result. For example, the runtime selector contributes `runtime` and its image selector contributes `runnerImage`. The snapshot records the resulting path as `runtime.runnerImage`. A reused section such as storage gets a different path under each parent.

## Adding a field

The [manager schema](../../internal/managerconfig/types.go) opts into empty strings inheriting the lower value. Use a pointer when an explicit zero, false or empty string must be distinct from omission. Local nested structs resolve each leaf separately. An absent pointer to a section stays nil unless a layer supplies it.

| Declaration | Behavior |
| --- | --- |
| `*bool` | A non-nil pointer wins, including an explicit false. |
| `map[string]string` with `cfval:"atomic"` | Replace and copy the map. An empty map clears its entries. |
| `*resource.Quantity` with `cfval:"atomic"` | Copy the winning value with its typed DeepCopy method. |
| `[]DefaultRule` with `cfval:"clone=cloneRules"` | Replace the list and copy the winner using the domain function. |
| `*corev1.ResourceRequirements` with `cfval:"resolve=resolveResources"` | Pass all supplied sections to a domain resolver. Its [implementation](../../internal/managerconfig/merge.go) records requests and limits by resource name. |

A custom resolver receives a `cfval.Resolver[S, T]` and returns `T`. The resolved section must also support independent copying. For structs, provide a typed `DeepCopy` method. A custom clone function takes and returns the field value, with an outer pointer unwrapped. Preserve nil and empty collections separately.

Run `go generate ./internal/managerconfig` or `make generate`, commit the generated file, then run `go test ./pkg/cfval/... ./internal/managerconfig`. Add a domain test for the winning value and its sources. CI checks for stale generated code.

## Package boundaries

- `cfval` orders sources, resolves typed fields, and tracks assignments. Its lower-level `Layers.ResolveWith` also supports custom merges and explicit clears.
- `cfv` defines the typed field descriptor shared by the runtime and generated code.
- `cfvalutils` adapts Go field shapes to selectors and provides typed copying helpers.
- `cfvalgen` reads Go types and emits package-private selectors, resolvers, and independent copy functions. Only the generation tool needs the Go package loader.

## Working on the generator

[Generate](cfvalgen/generate.go) loads Go types with `go/packages`. The [schema traversal](cfvalgen/schema.go) visits shared sections once and retains declaration order. The [policy code](cfvalgen/policy.go) decides how to read, resolve and copy each field. Add new merge semantics there and keep Go syntax in the [Jennifer renderer](cfvalgen/render.go).

The renderer uses qualified type references so Jennifer can disambiguate imports even inside generic arguments. Generated packages depend on the runtime helpers only. To check that boundary, inspect `go list -deps ./cmd/rc-manager`.
