<script setup>
import Step from '../../../../.vitepress/components/steps/Step.vue'
import Steps from '../../../../.vitepress/components/steps/Steps.vue'
</script>

# metadatagen

Every Kubernetes label and annotation that rc owns is declared once, in YAML
under `apis/metadata/`. `pkg/metadatagen` validates that registry and
generates Go constants and the
[Labels and Annotations](../../reference/labels-and-annotations.md) reference
page from it.

```mermaid
flowchart LR
  y["apis/metadata/*.yaml<br/>one file per domain"] --> g["metadatagen<br/>go generate"]
  g --> go["apis/kubernetes/metadata/<br/>zz_generated.metadata.go"]
  g --> md["docs/content/en/reference/<br/>labels-and-annotations.md"]
  go --> code["Controllers, rc-kube, rcctl"]
  class y repo
  class g gateway
  class go,md storage
  class code workspace
```

## The problem it solves

Label keys spread as string literals drift: a typo creates a second key, and
nobody can list which keys rc writes. With one registry, every key has one Go
constant, one description, a stage, and the resources it applies to. The docs
page is generated from the same data, so it cannot fall behind.

## The registry

There is one YAML file per domain: `configs.yaml`, `devices.yaml`,
`needy.yaml`, `repositories.yaml`, `storagearchive.yaml`, and
`workspaces.yaml`. An entry from `apis/metadata/needy.yaml`:

```yaml
group: needy
labels:
  - name: rc.ayaka.io/actor
    const: LabelNeedyActor
    resources:
      - Pod
      - NetworkPolicy
    internalOnly: false
    stage: Alpha
    description: >-
      Identifies the owning Actor on a needy actor runner Pod, bridge Pod, or
      actor proxy NetworkPolicy.
```

| Field | Required | Meaning |
| --- | --- | --- |
| `name` | yes | The key. Its domain must be `rc.ayaka.io` or a subdomain, such as `workspaces.rc.ayaka.io` |
| `const` | yes | The exported Go constant name |
| `resources` | yes | Kubernetes kinds that carry the key |
| `values` | no | The allowed values, when the set is closed |
| `internalOnly` | no | The key is for rc only, not for users |
| `stage` | yes | `Alpha`, `Beta`, or `Stable` |
| `deprecated` | no | The key is deprecated |
| `prefix` | no | The key is a prefix that ends with `-` |
| `description` | yes | One paragraph for the reference page |

## What it checks

`metadatagen.LoadDir` reads the files strictly (unknown fields fail) and
rejects:

- A file without a `group`, a duplicate group, or a file with no labels and
  no annotations.
- A key outside the domain, or a key that is not a valid Kubernetes qualified
  name.
- A duplicate key, or a duplicate `const`.
- A `const` that is not an exported Go identifier.
- Empty `resources`, an empty value, or an empty description.
- A stage other than `Alpha`, `Beta`, or `Stable`.

## What it generates

`apis/kubernetes/metadata/generate.go` calls `metadatagen.Write`, and
`metadata.go` runs it with `//go:generate go run generate.go`:

```go
err := metadatagen.Write(metadatagen.Config{
	InputDir:       "../../metadata",
	Domain:         metadatagen.DefaultDomain,
	PackagePath:    "github.com/nekomeowww/rc/apis/kubernetes/metadata",
	PackageName:    "metadata",
	GoOutput:       "zz_generated.metadata.go",
	MarkdownOutput: "../../../docs/content/en/reference/labels-and-annotations.md",
})
```

The Go output has one constant per key and a catalog:

```go
const (
	// LabelNeedyActor: Identifies the owning Actor on a needy actor runner Pod,
	// bridge Pod, or actor proxy NetworkPolicy.
	LabelNeedyActor = "rc.ayaka.io/actor"
)

func AllLabels() []Instance
func AllAnnotations() []Instance
```

Code uses the constant instead of the string, as in
`apis/kubernetes/workspaces/v1alpha1/needy_labels.go`:

```go
NeedyActorLabel = metadata.LabelNeedyActor
```

## Add a label or annotation

<Steps>

<Step title="Add the entry" icon="i-lucide-file-plus-2">

Add the entry to the domain file in `apis/metadata/`. Pick the stage
honestly, list every resource that will carry the key, and write a
description a user can act on.

</Step>

<Step title="Generate" icon="i-lucide-wand-sparkles">

::: code-group

```sh [make]
make generate
```

```sh [go generate]
go generate ./apis/kubernetes/metadata
```

:::

Both files are generated. Do not edit `zz_generated.metadata.go` or
`labels-and-annotations.md` by hand.

</Step>

<Step title="Use the constant and test" icon="i-lucide-flask-conical">

Use the new `metadata.Label...` or `metadata.Annotation...` constant in code,
then run:

```sh
go test ./apis/kubernetes/metadata/ ./pkg/metadatagen/
```

`TestGeneratedFilesUpToDate` fails when either generated file differs from
the registry.

</Step>

</Steps>
