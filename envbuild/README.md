# envbuild

envbuild builds an EnvSpec environment in place and pushes it as one OCI layer on its base image. It runs as the stages of a Kubernetes `WorkspaceSetupJob` Pod managed by rc:

| Stage | Command | Runs in | Sees registry credentials |
| --- | --- | --- | --- |
| prepare | `envbuild prepare` | envbuild image, non-root | yes |
| run | `envbuild run` | the EnvSpec base image, root, under a sandboxing RuntimeClass | no |
| publish | `envbuild publish` | envbuild image, non-root | yes |

`envbuild install DIR` copies the binary for the run stage, whose base image has no envbuild.

This directory is its own Go module (`github.com/nekomeowww/rc/envbuild`) and imports nothing from rc, so it can move to its own repository. See `docs/ai/references/envspec/2026-12-02-in-sandbox-setup-capture-design.md` in the repository root for the design and evidence.

## Layout

| Path | Responsibility |
| --- | --- |
| `cmd/envbuild` | The binary |
| `internal/cli` | Stage commands and the files they hand over |
| `pkg/envspec` | EnvSpec schema, validation, build keys |
| `pkg/devcontainer` | devcontainer.json and devcontainer-feature.json models (Config, Feature, FeatureMetadata), option resolution, install ordering, conversion to an EnvSpec |
| `pkg/detect` | Detector interface and Registry that runs every detector and groups results |
| `pkg/toolchains` | Registered toolchain detectors (one package each: pixi, proto, mise, node, golang, python) and repository detection into an EnvSpec |
| `pkg/fslayer` | Root filesystem snapshot, diff, and OCI layer writer |
| `pkg/builder` | The three stages, step planning, overlays, secret redaction |
| `pkg/feature` | Dev Container Feature fetching and extraction |
| `pkg/registry` | Registry client and appending a layer to a base image |
| `pkg/report` | BuildResult, progress events, and the termination log |

## Development

From the repository root, `make fmt vet test lint` covers this module too. Inside this directory, `go test ./...` runs its tests alone.
