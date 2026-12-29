# enva

`enva` is a standalone Go module (`github.com/nekomeowww/rc/enva`) that detects, plans, builds, and activates Workspace environments described by `EnvSpec`.

It is kept self-contained so it can eventually live in its own repository: packages under `enva/` must not import anything from `github.com/nekomeowww/rc`. The root module consumes `enva` through `go.mod` (`replace`) and `go.work`, and exposes its commands through `cmd/rc-kube` (`rc-kube env ...` and the `enva` symlink inside Workspaces).

## Architecture

An environment flows through four stages:

```text
Repository / EnvSpec / devcontainer.json
        │
        ▼
  detect + toolchains   ──► infer toolchains & versions from a repo
        │
        ▼
      plan              ──► resolve ordered install units & build steps
        │
        ▼
  builder + install     ──► execute steps, snapshot rootfs diffs (fslayer),
  + feature + registry      extract Dev Container Features, push OCI layers
        │
        ▼
    activation          ──► render shell environment & switch prefixes via enva
```

For interactive editing sessions (`rcctl env edit` / `rcctl env commit`), `fsproposal` inspects filesystem deltas against a baseline and proposes a reviewable `EnvSpec` diff.

## Packages

| Package | Responsibility |
| --- | --- |
| `pkg/envspec` | `EnvSpec` schema, validation, canonical JSON build keys, and `devcontainer.json` import (`NewFromDevcontainer`). |
| `pkg/devcontainer` | Dev Container configuration model and JSONC parsing. |
| `pkg/detect` | Repository inspection runner that dispatches toolchain detectors. |
| `pkg/toolchains` | Language and tool-manager detectors (`pixi`, `proto`, `mise`, Go, Node, Python, Rust, etc.). |
| `pkg/plan` | Deterministic installation plan derived from an `EnvSpec`. |
| `pkg/install` | Unit installers that materialize planned packages into a Home or Prefix target. |
| `pkg/activation` | Shell activation scripts and PATH/env layering for mounted Prefix environments. |
| `pkg/builder` | Prepare, run, and publish stages, step execution, overlay handling, and secret redaction. |
| `pkg/fslayer` | Root filesystem snapshot, diffing, and OCI tar-layer writer. |
| `pkg/fspath` | Safe path normalization and prefix containment helpers. |
| `pkg/feature` | Dev Container Feature OCI fetching, validation, dependency ordering, and extraction. |
| `pkg/registry` | OCI registry reads, manifest assembly, and image/layer pushes. |
| `pkg/report` | `BuildResult`, structured progress events, and Kubernetes termination-log payloads. |
| `pkg/fsproposal` | Proposing an `EnvSpec` from files modified during an interactive edit session. |
| `pkg/encoding` | Canonical JSON and YAML serialization helpers. |
| `pkg/utils` | Shared internal helpers for `enva` packages. |

## Development

Because `enva` is its own Go module, running `go test ./...` at the repository root does not include it. Run checks either from `enva/` or via the root `Makefile` (which iterates `GO_MODULES`):

```sh
# From the repository root (covers both root module and enva):
make fmt vet test lint

# Or directly inside enva/:
cd enva && go test -race ./...
```

See [Workspace Environments](../docs/content/en/guide/environments/README.md) and the [`EnvSpec` Reference](../docs/content/en/reference/envspec.md) for end-user workflows.
