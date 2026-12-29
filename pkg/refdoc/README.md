# refdoc

`pkg/refdoc` renders VitePress-safe Markdown reference pages from Go and Kubernetes sources of truth. Because VitePress compiles every Markdown file into a Vue component, raw HTML tags or `{{ ... }}` Vue interpolations in CRD descriptions, Cobra flag help, or Helm comments would break the docs build; `refdoc` escapes them systematically.

```go
import (
    "github.com/nekomeowww/rc/pkg/refdoc"
    "github.com/nekomeowww/rc/pkg/refdoc/clidoc"
    "github.com/nekomeowww/rc/pkg/refdoc/crddoc"
    "github.com/nekomeowww/rc/pkg/refdoc/helmdoc"
)
```

## Subpackages

| Package | Input | Output |
| --- | --- | --- |
| `refdoc` | Strings & Markdown fragments | Shared VitePress-safe helpers: `Text`, `Prose`, `Cell`, `Code`, `ProseCode`, `Block`, `Paragraphs`, `Anchor`, `Header`, `WriteFile`. |
| `refdoc/crddoc` | `CustomResourceDefinition` YAML files (`LoadDir`) | Field-by-field OpenAPI v3 schema reference tables (`Render(crddoc.Page)`). |
| `refdoc/clidoc` | Cobra `*cobra.Command` trees | Single-page CLI command, usage, example, and flag references (`Render` / `WriteFile`), with optional deterministic `Replacement` rules for host-dependent defaults. |
| `refdoc/helmdoc` | Helm chart `values.yaml` bytes (`Parse`) | Key-path, type, default, and leading-comment reference tables (`Render(helmdoc.Page)`). |

## Usage

Render a Helm `values.yaml` reference page:

```go
out, err := helmdoc.Render(helmdoc.Page{
    Title:  "Helm Values",
    Intro:  "Chart configuration keys.",
    Values: rawValues,
})
if err != nil {
    return err
}
if err := refdoc.WriteFile("docs/content/en/reference/helm-values.md", out); err != nil {
    return err
}
```

In this repository, `make docs-reference` (also invoked by `make generate`) runs all three generators to keep `docs/content/en/reference/` aligned with `config/crd/bases/`, `cmd/*/refdocs.go`, and `charts/rc/values.yaml`.

## Boundaries

- `pkg/refdoc` has no `internal/` imports and can be reused for any VitePress site backed by Kubebuilder CRDs, Cobra CLIs, or Helm charts.
- Full API reference: `go doc -all ./pkg/refdoc/...`.
