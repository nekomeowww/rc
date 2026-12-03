# enva

enva builds an EnvSpec environment in place and pushes it as one OCI layer on its base image. It runs as the stages of a Kubernetes `WorkspaceSetupJob` Pod managed by rc:

| Stage | Command | Runs in | Sees registry credentials |
| --- | --- | --- | --- |
| prepare | `enva prepare` | enva image, non-root | yes |
| run | `enva run` | the EnvSpec base image, root, under a sandboxing RuntimeClass | no |
| publish | `enva publish` | enva image, non-root | yes |

`enva install DIR` copies the binary for the run stage, whose base image has no enva.

This directory is its own Go module (`github.com/nekomeowww/rc/enva`) and imports nothing from rc, so it can move to its own repository. See `docs/ai/references/envspec/2026-12-02-in-sandbox-setup-capture-design.md` in the repository root for the design and evidence.

## Layout

| Path | Responsibility |
| --- | --- |
| `cmd/enva` | The binary |
| `internal/cli` | Stage commands and the files they hand over |
| `pkg/envspec` | EnvSpec schema, validation, build keys, construction from devcontainer.json and detection results |
| `pkg/devcontainer` | devcontainer.json and devcontainer-feature.json models (Config, Feature, FeatureMetadata), option resolution, install ordering |
| `pkg/detect` | Detector interface and Registry that runs every detector and groups results |
| `pkg/toolchains` | Registered toolchain detectors, one package each |
| `pkg/fslayer` | Root filesystem snapshot, diff, and OCI layer writer |
| `pkg/encoding/jcs` | RFC 8785 JSON canonicalization for build keys |
| `pkg/builder` | The three stages, step planning, building and publishing overlays |
| `pkg/builder/step` | The shell step the builder runs |
| `pkg/builder/syspkg` | System package installers (apt, apk, dnf, pacman) and the auto mode |
| `pkg/builder/overlays` | Overlay Builder interface and Registry, with one builder per kind (`pixi`, `proto`) |
| `pkg/feature` | Dev Container Feature fetching and extraction |
| `pkg/registry` | Registry client and appending a layer to a base image |
| `pkg/report` | BuildResult, progress events, and the termination log |
| `pkg/utils` | Copying files and redacting secrets from output |

## Development

From the repository root, `make fmt vet test lint` covers this module too. Inside this directory, `go test ./...` runs its tests alone.
