# pkg/utils

Small, dependency-minimal utility packages shared across `rc`.

| Package | Purpose | Key symbols |
| --- | --- | --- |
| `digest` | Deterministic canonical-JSON SHA-256 hashing for specs and topologies (no hand-rolled `json.Marshal` + `sha256`). | `SHA256JSON`, `SHA256JSONHex`, `SHA256JSONHexPrefix` |
| `humantime` | Human-readable duration and relative timestamp formatting for CLI tables and logs. | `go doc ./pkg/utils/humantime` |
| `yamlx` | Sorted, diff-friendly YAML marshaling of named entries. | `go doc ./pkg/utils/yamlx` |

Run tests:

```sh
go test -race ./pkg/utils/...
```
