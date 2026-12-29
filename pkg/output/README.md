# output

`pkg/output` renders CLI results consistently across human-readable tables, key-value detail views, JSON, and YAML.

```go
import "github.com/nekomeowww/rc/pkg/output"
```

## Key symbols

| Symbol | Purpose |
| --- | --- |
| `Options` | Holds the selected output format (`FormatTable`, `wide`, `json`, `yaml`), binds `-o` / `--output` flags via `AddFlags(cmd, allowWide)`, and validates selections with `Validate(allowWide)`. |
| `PrintList` / `PrintDetails` | Renders Kubernetes `runtime.Object` lists or single resources using a `Table` / `[]Field` definition in table mode, or full typed JSON/YAML in structured modes. |
| `PrintValue` / `PrintValueDetails` | Same rendering pipeline for arbitrary non-Kubernetes Go structs. |
| Formatting helpers | `Conditions`, `FormatAge`, `Timestamp`, `OptionalTimestamp`, `ValueOrDash`, `PtrOrDash[T]`. |

## Usage

```go
var out output.Options
out.AddFlags(cmd, true)

if err := out.Validate(true); err != nil {
    return err
}

return out.PrintValue(cmd.OutOrStdout(), items, output.Table{
    Columns: []output.Column{
        {Header: "NAME"},
        {Header: "STATUS"},
    },
    Rows: rows,
})
```

## Boundaries

- `pkg/output` depends only on Cobra, `apimachinery`, and formatting libraries; no `rc` CRD or `internal/` imports.
- Full API reference: `go doc -all ./pkg/output`.
