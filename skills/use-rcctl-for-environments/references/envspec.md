# EnvSpec (`envspec/v1`) and Build/Commit Reference

An EnvSpec is YAML or JSON with `schemaVersion: envspec/v1`. Unknown fields and unsupported fields are rejected before any build or commit runs.

## How rc uses each section

| Section / Field | Build (`rcctl env build`) | Capture (`distribution.image`) | Commit (`rcctl env commit`) | Activation |
| --- | --- | --- | --- | --- |
| `schemaVersion` | required (`envspec/v1`) | required | required | — |
| `platform.arch` (`amd64`/`arm64`) | required; ignored for scheduling | image target platform | kept (first commit uses editor arch) | — |
| `platform.os` (`linux`/`windows`/`darwin`) | optional; `spec.os` decides | ignored | kept | — |
| `platform.libc`, `platform.cudaDriverMin` | rejected | rejected | rejected | — |
| `base.image` / `base.preset` | ignored (`spec.image` or default runs) | `base.image` is parent layer (`preset` unsupported) | kept | — |
| `system` (`packageManager`, `packages`, `layers`, `env`) | not run | run as root, pushed as OCI layer | captured if `distribution.image` set; never proposed from files | — |
| `overlays` (`pixi`, `proto`, `mise`) in Prefix | installed under `/opt/rc/envs/<name>` | not run | `pixi`/`proto` declared from changed manifests | derived automatically |
| `overlays` in Home, or `oci`/`weights`/`nix` | rejected (`OverlaysNeedPrefix` / `UnsupportedEnvSpecFields`) | rejected | rejected | — |
| `userSpace.files` | written | not run | proposed from changed text files (<= 64 KiB) | — |
| `userSpace.setup` | run as Workspace user | not run | only what you add via `--edit` | — |
| `userSpace.toolManager` (`auto`/`mise`) + `userSpace.tools` | installed with `mise` | not run | proposed from `mise.toml`/`.tool-versions` | derived automatically |
| `userSpace.toolManager: proto`, `dotfiles`, `maintenance` | rejected | rejected | rejected | — |
| `runtime.env` (literal), `pathPrepend`, `shellHook` | — | — | — | applied |
| `runtime.workdir`, secret `runtime.env` | rejected (`UnsupportedRuntime`) | rejected | rejected | — |

## Common EnvSpec patterns

### Prefix environment with a `pixi` or `proto` overlay

```yaml
schemaVersion: envspec/v1
platform:
  arch: amd64
base:
  image: ghcr.io/nekomeowww/rc/runner:0.35.0
overlays:
  - name: python
    kind: pixi
    files:
      pixi.toml: |
        [workspace]
        name = "py"
        channels = ["conda-forge"]
        platforms = ["linux-64", "linux-aarch64"]

        [dependencies]
        python = "3.12.*"
```

- Supported overlay `kind` values: `pixi` (`pixi.toml`, optional `pixi.lock` for `--locked`), `proto` (`.prototools`), `mise` (`mise.toml` and/or `.tool-versions`). Each overlay `files` map is limited to 192 KiB.
- Overlays require `spec.scope: Prefix`.

### Home environment with `system` packages (Linux capture)

System packages live in the root filesystem, not the home PVC. To persist them:

1. Configure `spec.distribution.image` on the `WorkspaceEnvironment`:
   ```yaml
   spec:
     distribution:
       image:
         repository: registry.example.com/envs/dev
         pushSecretRef:
           name: registry-push # kubernetes.io/dockerconfigjson Secret
   ```
2. Declare `system.packageManager` (`auto`, `apt`, `apk`, `dnf`, `pacman`), `system.packages`, and/or `system.layers` (`feature` or `run`) in the EnvSpec.
3. Without `spec.distribution.image`, Linux Home revisions with `system` changes set `SystemChangesNeedImage=True` and Workspaces refuse them (`SystemReplayUnavailable`). Prefix environments never apply `system`.

### Activation precedence

Activation combines sources in this order:
1. `userSpace.tools` (`mise`) and `overlays` (`pixi`, `proto`, `mise`) derived env/PATH.
2. EnvSpec `runtime.env`, `runtime.pathPrepend`, and `runtime.shellHook`.
3. `WorkspaceEnvironment` `spec.pathPrepend` and `spec.shellHooks` (changing only these creates a new revision reusing the existing volume without rebuilding).

## Inspecting conditions when builds or commits fail

Check `rcctl -n <ns> env get <name>` and `rcctl -n <ns> env logs <name>`:

- `Ready`: usable by Workspaces. Once `spec.envSpec` is set, stays `False` (`AwaitingBuild` or error reason) until the first build succeeds; later failed rebuilds keep `Ready=True` on the last good revision.
- `Built`: status of the latest build (`Building`, `BuildFailed`, `InvalidEnvSpec`, `EnvSpecNotFound`, `UnsupportedEnvSpecFields`, `UnsupportedRuntime`, `OverlaysNeedPrefix`, `OverlayOutsidePrefix`, `EmptyPrefix`).
- `Committed`: status of the latest commit (`NoDraft`, `ActiveProcesses`, `DraftMissing`, `InvalidPendingCommit`, `UnsupportedEnvSpecFields`, `UnsupportedRuntime`, `OverlaysNeedPrefix`, `EnvSpecConflict`, `CapturingSystem`, `CaptureFailed`).
- `DraftReady`: status of the draft volume and the editor Pod.
- `SystemChangesNeedImage`: Linux Home revision has `system` changes without a captured image.
