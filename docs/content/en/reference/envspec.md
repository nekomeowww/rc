# EnvSpec reference {#envspec-reference}

An <RcEnvSpec /> is a strict YAML or JSON document conforming to `envspec/v1` (unknown fields are rejected; Go definition: `envspec.EnvSpec` in [`enva/pkg/envspec`](../../../../enva/pkg/envspec)).

rc consumes an EnvSpec across three paths, each using a different subset of fields:

- **<RcEnvironmentBuild>Build</RcEnvironmentBuild>:** Triggered by `rcctl env build` or edits to the <KubernetesConfigMap /> named in `spec.envSpec`. A build <KubernetesPod /> executes the EnvSpec on blank storage as the <RcWorkspace /> user in the environment's image. It never runs `system`.
- **Capture:** On a <TechLinux /> environment with `spec.distribution.image`, builds — and commits whose EnvSpec modifies `system` — run `system` as root first and push the resulting OCI image.
- **<RcEnvironmentCommit>Commit</RcEnvironmentCommit>:** Triggered by `rcctl env commit`. Outside capture, nothing executes: the <RcEnvironmentDraft>draft's</RcEnvironmentDraft> volume becomes the <RcEnvironmentRevision>revision</RcEnvironmentRevision> documented by the EnvSpec, and only `runtime` plus installed overlays affect <RcActivation>activation</RcActivation>.

Validation guards enforced before execution on both builds and commits:

- **`UnsupportedEnvSpecFields`:** Any field rc does not apply at this revision.
- **`OverlaysNeedPrefix`:** Overlays declared in a <RcHomeEnvironment />.
- **`UnsupportedRuntime`:** `runtime` settings activation cannot honor.

When a pinned revision of a <RcPrefixEnvironment /> has neither a volume nor an image (uncommon, since builds and commits produce volumes), Workspaces replay the user section directly with `RC_ENV_PREFIX` set, without access to `spec.buildSecretRefs`.

## Summary {#summary}

| Field | Build | Capture | Commit | Activation |
| --- | --- | --- | --- | --- |
| `schemaVersion` | validated | validated | validated | — |
| `platform.os` | ignored; `spec.os` decides | ignored | kept; omitted by a first commit | — |
| `platform.arch` | ignored | image platform | kept; a first commit uses the editor's | — |
| `platform.libc`, `platform.cudaDriverMin` | rejected | rejected | rejected | — |
| `base` | ignored; the environment's image runs | `base.image` is the base of the image | kept; a first commit uses the editor's image | — |
| `system` | not run | run as root, kept in the image | captured with `distribution.image`; never proposed from files | — |
| `overlays` (pixi, proto, mise) in a Prefix environment | installed | not run | pixi and proto declared from changed manifests | derived |
| `overlays` in a Home environment | rejected | rejected | rejected | — |
| `overlays` of kind oci, weights, or nix; `overlays[].default` | rejected | rejected | rejected | — |
| `userSpace.files` | written | not run | proposed from changed text files | — |
| `userSpace.setup` | run | not run | only what you add with `--edit` | — |
| `userSpace.toolManager` (`auto`, `mise`), `userSpace.tools` | installed with `mise` | not run | proposed from tool manager files | derived |
| `userSpace.toolManager: proto` | rejected | rejected | rejected | — |
| `userSpace.dotfiles`, `userSpace.maintenance` | rejected | rejected | rejected | — |
| `runtime.env`, `pathPrepend`, `shellHook` | — | — | — | applied |
| `runtime.workdir`, a secret `runtime.env` value | rejected | rejected | rejected | — |

"Not run" means the field is accepted and ignored on that path.

## A complete example {#a-complete-example}

This example illustrates every section together; in practice, `system` applies only to a <RcHomeEnvironment /> with image capture, while `overlays` require a <RcPrefixEnvironment />.

```yaml
schemaVersion: envspec/v1
platform:
  os: linux
  arch: amd64
base:
  image: ghcr.io/nekomeowww/rc/runner:<version>
system:
  packageManager: apt
  packages:
    - jq
    - ripgrep
  layers:
    - name: github-cli
      feature:
        ref: ghcr.io/devcontainers/features/github-cli:1
        with:
          installDirectlyFromGitHubRelease: true
    - name: company-ca
      run: update-ca-certificates
overlays:
  - name: python
    kind: pixi
    envName: default
    files:
      pixi.toml: |
        [workspace]
        name = "py"
        channels = ["conda-forge"]
        platforms = ["linux-64"]

        [dependencies]
        python = "3.12.*"
userSpace:
  files:
    - path: ~/.config/pip/pip.conf
      content: |
        [global]
        index-url = https://pypi.example.com/simple
      mode: "0644"
  setup:
    - name: install-uv
      run: curl -LsSf https://astral.sh/uv/install.sh | sh
      timeout: 5m
    - name: private-index-token
      run: printf '%s' "$PIP_TOKEN" > ~/.config/pip/token
      env:
        PIP_TOKEN:
          type: secret
          value: pip-token
    - name: windows-only
      os: windows
      run: echo "runs only when the environment is for Windows"
runtime:
  env:
    PIP_CONFIG_FILE:
      type: literal
      value: /home/agent/.config/pip/pip.conf
  pathPrepend:
    - /home/agent/.local/bin
  shellHook: |
    alias ll='ls -l'
```

## `schemaVersion` {#schemaversion}

Required string. Must equal `envspec/v1`.

## `platform` {#platform}

| Field | Type | Meaning |
| --- | --- | --- |
| `os` | `linux`, `windows`, or `darwin`; optional | Target OS; omit for any OS. |
| `arch` | `amd64` or `arm64`; required | CPU architecture. |
| `libc` | string | libc constraint (e.g., `glibc`). Rejected at this revision. |
| `cudaDriverMin` | string | Minimum CUDA driver version. Rejected at this revision. |

- Builds use the <RcWorkspaceEnvironment /> `spec.os` (ignoring `platform.os`) and do not verify `arch` against cluster nodes.
- Capture sets the pushed image's platform from `arch`.
- Setting `libc` or `cudaDriverMin` fails with `UnsupportedEnvSpecFields`.
- A first commit omits `os` and sets `arch` from the editor Pod.

## `base` {#base}

Set exactly one of:

| Field | Type | Meaning |
| --- | --- | --- |
| `image` | string | OCI image reference (e.g., `ghcr.io/nekomeowww/rc/runner:<version>`). |
| `preset` | string | Named base from a preset catalog. |

- Builds execute in the WorkspaceEnvironment's image (`spec.image`, or the controller's <RcRunnerImage>runner image</RcRunnerImage> when empty) and ignore `base`.
- Capture appends its OCI layer onto `base.image` — match it to the environment's image. Because rc has no preset catalog yet, captures specifying `base.preset` fail.
- A first commit without a prior EnvSpec sets `base.image` to the editor Pod's image.

## `system` {#system}

Root-filesystem modifications executed as root.

- **Execution scope:** Skipped by builds (revision volumes do not store `/`). Executed only during capture on <TechLinux /> with `spec.distribution.image`; resulting Workspaces run the captured image. Ignored for <RcPrefixEnvironment>Prefix environments</RcPrefixEnvironment>.
- **Commits:** Edit sessions do not track `/`, so commits never propose `system`; add it via `--edit` or directly in the EnvSpec file.
- **Linux guard:** A Workspace rejects a Home revision whose EnvSpec specifies `packages` or `layers` without a captured image (`SystemReplayUnavailable`); the environment reports `SystemChangesNeedImage=True`.

| Field | Type | Meaning |
| --- | --- | --- |
| `packageManager` | `auto`, `apt`, `apk`, `dnf`, or `pacman`; optional | Linux package manager for `packages`; `auto` (or omitted) selects the first available in the image. |
| `packages` | list of strings | Packages installed before `layers`. |
| `layers` | list of layers | Ordered root steps run after `packages`. |
| `env` | map of [values](#values) | Variables visible to package installation and all layers (not exported to activation). |

Each `layers` entry must set exactly one of `feature` or `run`:

| Field | Type | Meaning |
| --- | --- | --- |
| `name` | string, optional | Step name in build status and logs. |
| `feature.ref` | string, required with `feature` | <TechDevContainer /> Feature OCI reference (e.g., `ghcr.io/devcontainers/features/github-cli:1`). |
| `feature.with` | map of string, boolean, or integer | Feature options; floating-point values are rejected. |
| `run` | string | Shell script. |
| `env` | map of [values](#values) | Layer-scoped variables layered on top of `system.env`. |

### Capture system changes into an image {#capture-system-changes-into-an-image}

`spec.distribution.image` is a <RcWorkspaceEnvironment /> field (not part of the EnvSpec). When set on a Linux environment, every build — and every commit modifying `system` — captures `system` as an OCI layer atop `base.image` and pushes it:

```yaml
spec:
  distribution:
    image:
      repository: registry.example.com/envs/dev
      pushSecretRef:
        name: registry-push   # a kubernetes.io/dockerconfigjson Secret
```

While capture runs, `Committed` reports `CapturingSystem`. Once capture succeeds, the image digest is recorded on the revision, the revision becomes current, and Workspaces using that Home revision run the captured image as their runner image.

## `overlays` {#overlays}

Self-contained toolchains installed into dedicated directories and activated from them.

| Field | Type | Meaning |
| --- | --- | --- |
| `name` | string, required | 1–63 characters (`[a-z0-9._-]`, starting with `[a-z0-9]`), unique within the EnvSpec. |
| `kind` | `pixi`, `proto`, or `mise`; required | Overlay producer. Schema values `nix`, `oci`, and `weights` are rejected at this revision. |
| `files` | map of relative path to content | Inputs for `pixi` (`pixi.toml` required; `pixi.lock` optional), `proto` (`.prototools` required), and `mise` (`mise.toml` and/or `.tool-versions`; at least one required). Maximum 192 KiB per overlay. |
| `lockPath` | string, optional | For `pixi`, lockfile name inside `files` (default `pixi.lock`). |
| `envName` | string, optional | For `pixi`, environment name to install and activate (default `default`). |
| `ref` | string | Image reference for `oci` and `weights` (mutually exclusive with `files`). |
| `mountPath` | absolute path, optional | Install directory; must not be `/`, `/opt`, or inside system paths such as `/usr` or `/home`. |
| `default` | boolean | Rejected at this revision (Workspaces designate their default environment directly). |

Path-specific behavior:

- **Prefix environments only:** Home builds or commits containing overlays fail with `OverlaysNeedPrefix`, as overlays install under `/opt/rc/envs` outside the home volume.
- **Build:** Installs `pixi`, `proto`, and `mise` overlays under `/opt/rc/envs/<env>/<overlay>` (or `mountPath` if inside `/opt/rc/envs/<env>`; paths outside fail with `OverlayOutsidePrefix`). `pixi` runs `pixi install` (`--locked` when the lockfile exists); `proto` runs `proto install` with `PROTO_HOME` set to the overlay directory; `mise` runs `mise install` with `MISE_DATA_DIR` set to the overlay directory. On Linux, these binaries come from the `env-tools` image mounted at `/opt/rc/env-tools`.
- **Capture:** Does not install overlays.
- **Commit:** A modified `pixi.toml` or `.prototools` inside the environment directory is proposed as an overlay named after its directory (`mountPath` = that directory, manifest and `pixi.lock` in `files`), with activation read from the installed contents.
- **Activation:** Derived automatically — `pixi shell-hook` (`PATH` + variables like `CONDA_PREFIX`), `proto` (overlay `bin`, per-tool `bin`, `PROTO_HOME`), and `mise env --json` (installed tool `bin` directories + reported variables).

## `userSpace` {#userspace}

User-level setup executed during builds in strict order: `files` → `tools` → `setup` (with tool activation active) → `overlays`.

| Field | Type | Meaning |
| --- | --- | --- |
| `files` | list of files | Files written before tool installation. |
| `setup` | list of steps | Ordered shell steps. |
| `toolManager` | `auto`, `mise`, or `proto`; optional | Manager for `tools`; `auto` (or omitted) uses `mise`. `proto` is rejected here (use a `proto` overlay). Commits infer it from modified tool-manager files such as `mise.toml`. |
| `tools` | map of tool name to version | Installed with `mise` (`/opt/rc/env-tools/mise` on Linux) before `setup`: under `~/.local/share/mise` (Home) or `<prefix>/.tools` (`/opt/rc/envs/<name>/.tools`, Prefix, with `MISE_DATA_DIR` set in both builds and edit sessions). Activation is derived via `mise env --json`; commits propose entries from changed version/tool files. |
| `dotfiles` | object (`repository`, `ref`, `targetPath`, `installCommand`, `secretRef`) | Rejected at this revision; clone and install dotfiles in a `setup` step instead. |
| `maintenance` | list of steps | Rejected at this revision. |

`files[]` fields:

| Field | Type | Meaning |
| --- | --- | --- |
| `path` | string, required | File under `~/` or `/workspace/` without `..`. |
| `content` | string | File contents. |
| `mode` | octal string, optional | Permissions (e.g., `"0600"`; default `"0644"`). |
| `overwrite` | boolean, optional | Overwrite existing file; defaults to preserving existing files. |

During builds, `~/` maps to the home volume for Home environments and a discarded scratch directory for Prefix environments; `/workspace/` writes to the build Pod's ephemeral `/workspace`. Commit proposals use `~/` or `/workspace/`, `overwrite: true`, and the observed file mode.

`setup[]` fields:

| Field | Type | Meaning |
| --- | --- | --- |
| `run` | string, required | Shell script executed as the Workspace user. |
| `name` | string, optional | Step name in status and logs (default `setup-<index>`). |
| `workdir` | string, optional | `~`, `~/...`, relative path (under home), `/workspace/...`, or absolute path (default: home). |
| `timeout` | duration, optional | Positive Go duration (e.g., `10m`); exceeding it fails the step. |
| `env` | map of [values](#values) | Step-scoped environment variables. |
| `os` | `linux`, `windows`, or `darwin`; optional | Restricts execution to the matching OS; skipped on other OSes. |

Builds halt on the first failing step (`rcctl env build --wait` reports the failure). Commits never propose `setup` steps (they inspect files, not command history); add them with `rcctl env commit --edit` ([Capture an interactive setup](../guide/environments/capture.md)).

## `runtime` {#runtime}

Settings injected into shell <RcActivation>activation</RcActivation> after overlay values and before the environment's `spec.pathPrepend` and `spec.shellHooks`.

| Field | Type | Meaning |
| --- | --- | --- |
| `env` | map of [values](#values) | Literal variables set verbatim without expansion; `secret` values are rejected. |
| `pathPrepend` | list of strings | Directories prepended to `PATH` in order, verbatim without variable expansion. |
| `shellHook` | string | POSIX shell source executed on shell activation (registered as hook `envspec`); non-shell processes do not run it. |
| `workdir` | absolute path | Rejected: Workspace processes choose their own working directory. |

Setting `runtime.workdir` or a `secret` value in `runtime.env` fails builds with `UnsupportedRuntime` and rejects commits with `InvalidPendingCommit`.

## Values {#values}

Used by `system.env`, `system.layers[].env`, `userSpace.setup[].env`, and `runtime.env`. Variable names must start with a letter or `_` and contain only letters, digits, and `_`.

| Field | Type | Meaning |
| --- | --- | --- |
| `type` | `literal` or `secret`; required | Value source. |
| `value` | string, required | Raw value (`literal`), or an `id` matching `spec.buildSecretRefs` (`secret`). |
| `label` | string, optional | Display label; ignored by builds. |

A `secret` value is read from the referenced <KubernetesSecret /> only during step execution and never persisted into a revision:

```yaml
spec:
  buildSecretRefs:
    - id: pip-token
      secretName: pip
      key: token
```

Referencing an `id` absent from `spec.buildSecretRefs` fails the step with `missing required build secret`.

## WorkspaceEnvironment fields used by environments {#workspaceenvironment-fields-used-by-environments}

Environment-related fields on <RcWorkspaceEnvironment /> (alongside `storage` and other fields in [Custom Resources](crds/README.md)):

| Field | Meaning |
| --- | --- |
| `image` | Runner image for editor and build Pods, copied to new Workspaces. Optional; empty selects the controller's runner image for `spec.os`. |
| `scope` | `Home` (default) or `Prefix`; immutable. |
| `envSpec.configMapRef` | ConfigMap key holding the EnvSpec; content changes trigger a build. Maintained by `rcctl env build` and `rcctl env commit`. |
| `distribution.image` | Captures `system` into `repository` on Linux ([above](#capture-system-changes-into-an-image)). |
| `buildSecretRefs` | Secrets available to build steps ([Values](#values)). |
| `pathPrepend` | Additional `PATH` entries applied after derived activation. |
| `shellHooks` | Inline scripts (`name`, `script`) sourced on activation after derived activation. |

A <RcWorkspace /> attaches environments via `spec.environments` (`name`, plus optional `default: true` on one Prefix environment), populated by `rcctl workspace create --env NAME --default-env NAME`.

## Next steps {#next-steps}

- [Build an environment from an EnvSpec](../guide/environments/build.md#build-an-environment-from-an-envspec): run an EnvSpec build.
- [How a commit proposes an EnvSpec](../guide/environments/capture.md#how-a-commit-proposes-an-envspec): commit proposal mechanics.
- [WorkspaceEnvironment](crds/workspaces/workspace-environment.md): complete CRD schema.
- [EnvSpec design notes](../../../ai/references/envspec/INDEX.md): schema design rationale.
