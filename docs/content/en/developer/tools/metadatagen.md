<script setup>
import Step from '../../../../.vitepress/components/steps/Step.vue'
import Steps from '../../../../.vitepress/components/steps/Steps.vue'
</script>

# metadatagen

Every <Kubernetes /> label and annotation owned by rc is declared once in YAML under `apis/metadata/`. `pkg/metadatagen` validates that registry and generates <TechGo /> constants plus the [Labels and Annotations](../../reference/labels-and-annotations.md) reference page.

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

## The problem it solves {#the-problem-it-solves}

Raw string label keys drift across packages—a typo silently introduces a second key, and no single inventory lists what rc writes. A single registry binds each key to one <TechGo /> constant, description, maturity stage, and target resource list, and renders the reference page from the same source so docs cannot drift.

## The registry {#the-registry}

Each domain owns one YAML file: `configs.yaml`, `devices.yaml`, `needy.yaml`, `repositories.yaml`, `storagearchive.yaml`, and `workspaces.yaml`. Sample entry from `apis/metadata/needy.yaml`:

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
| `name` | yes | Metadata key; domain must be `rc.ayaka.io` or a subdomain (e.g., `workspaces.rc.ayaka.io`) |
| `const` | yes | Exported <TechGo /> constant name |
| `resources` | yes | <Kubernetes /> kinds that carry the key |
| `values` | no | Allowed values when the domain is closed |
| `internalOnly` | no | Reserved for rc internals rather than end users |
| `stage` | yes | `Alpha`, `Beta`, or `Stable` |
| `deprecated` | no | Marks the key as deprecated |
| `prefix` | no | Indicates a key prefix ending in `-` |
| `description` | yes | One-paragraph explanation rendered on the reference page |

## What it checks {#what-it-checks}

`metadatagen.LoadDir` decodes files strictly (rejecting unknown fields) and fails on:

- Missing `group`, duplicate groups, or files declaring neither labels nor annotations.
- Keys outside the configured domain or invalid <Kubernetes /> qualified names.
- Duplicate keys or duplicate `const` names.
- Unexported or invalid <TechGo /> identifiers in `const`.
- Empty `resources`, empty `values` items, or empty descriptions.
- Any `stage` outside `Alpha`, `Beta`, and `Stable`.

## What it generates {#what-it-generates}

`apis/kubernetes/metadata/generate.go` invokes `metadatagen.Write`, wired via `//go:generate go run generate.go` in `metadata.go`:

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

The generated <TechGo /> file emits one constant per key alongside a runtime catalog:

```go
const (
	// LabelNeedyActor: Identifies the owning Actor on a needy actor runner Pod,
	// bridge Pod, or actor proxy NetworkPolicy.
	LabelNeedyActor = "rc.ayaka.io/actor"
)

func AllLabels() []Instance
func AllAnnotations() []Instance
```

Callers reference the generated constant instead of string literals, as in `apis/kubernetes/workspaces/v1alpha1/needy_labels.go`:

```go
NeedyActorLabel = metadata.LabelNeedyActor
```

## Add a label or annotation {#add-a-label-or-annotation}

<Steps>

<Step title="Add the entry" icon="i-lucide-file-plus-2">

Add the entry to the matching domain file under `apis/metadata/`. Set an accurate `stage`, list every <Kubernetes /> resource that carries the key, and write an actionable description.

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

Both outputs are generated—never edit `zz_generated.metadata.go` or `labels-and-annotations.md` by hand.

</Step>

<Step title="Use the constant and test" icon="i-lucide-flask-conical">

Reference the new `metadata.Label...` or `metadata.Annotation...` constant in code, then verify:

```sh
go test ./apis/kubernetes/metadata/ ./pkg/metadatagen/
```

`TestGeneratedFilesUpToDate` fails if either generated file diverges from the YAML registry.

</Step>

</Steps>
