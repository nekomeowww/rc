# metadatagen

`pkg/metadatagen` loads declarative Kubernetes label and annotation registry YAML files (such as `apis/metadata/*.yaml`) and generates typed Go constants, machine-readable catalogs, and Markdown reference documentation.

```go
import "github.com/nekomeowww/rc/pkg/metadatagen"
```

## Why a registry

Keeping Kubernetes labels and annotations in YAML files as a single source of truth ensures:

- Consistent domain prefixes (`DefaultDomain = "rc.ayaka.io"`) checked by `ValidateKey`.
- One set of generated Go constants shared by controllers, models, and CLI commands (no drift or typos).
- Always-up-to-date Markdown reference docs (`docs/content/en/reference/labels-and-annotations.md`).

## Usage

Load a registry directory, generate outputs in memory, or write them directly to disk:

```go
catalog, err := metadatagen.LoadDir("apis/metadata", metadatagen.DefaultDomain)
if err != nil {
    return err
}
_ = catalog

if err := metadatagen.Write(metadatagen.Config{
    InputDir:       "apis/metadata",
    Domain:         metadatagen.DefaultDomain,
    PackagePath:    "github.com/nekomeowww/rc/apis/kubernetes/metadata",
    PackageName:    "metadata",
    GoOutput:       "apis/kubernetes/metadata",
    MarkdownOutput: "docs/content/en/reference/labels-and-annotations.md",
}); err != nil {
    return err
}
```

In this repository, edit files under [`apis/metadata/`](../../apis/metadata/) and run `make generate` to regenerate both the Go packages under `apis/kubernetes/metadata/` and the documentation page.

## Boundaries

- `pkg/metadatagen` is domain-agnostic; supply any custom domain via `Config` / `LoadDir` / `ValidateKey`.
- Full API reference: `go doc -all ./pkg/metadatagen`.
