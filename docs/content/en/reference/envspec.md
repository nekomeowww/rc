# EnvSpec reference {#envspec-reference}

An EnvSpec is YAML or JSON. Unknown fields are rejected. This reference
describes the `envspec/v1` schema, defined by the `envspec.EnvSpec` type in
[`enva/pkg/envspec`](../../../../enva/pkg/envspec).

rc uses an EnvSpec in three ways. Not every field is used by each of them:

- **Build**: `rcctl env build`, or any change to the ConfigMap that
  `spec.envSpec` names. A build Pod runs the EnvSpec on blank storage, as the
  Workspace user, in the environment's image. It never runs `system`.
- **Capture**: on a Linux environment with `spec.distribution.image`, a build,
  and a commit whose EnvSpec changes the system, first run `system` as root
  and push the result as an image.
- **Commit**: `rcctl env commit`. Apart from a capture, nothing is run. The
  draft's volume becomes the revision, and the EnvSpec documents it. Only
  `runtime` and the installed overlays affect the revision, through
  activation.

Builds and commits both reject an EnvSpec that sets a field rc does not
apply, with reason `UnsupportedEnvSpecFields`, before anything runs. They also
reject overlays in a Home environment (`OverlaysNeedPrefix`) and runtime
values that activation cannot honor (`UnsupportedRuntime`).

Workspaces also run the user part of a Prefix environment's EnvSpec when the
pinned revision has neither a volume nor an image. Revisions made by builds
and commits have a volume, so this is rare. Such a run sets `RC_ENV_PREFIX`,
but cannot read `spec.buildSecretRefs`.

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

"Not run" means the field is accepted and has no effect on that path.

## A complete example {#a-complete-example}

This example shows every section, but no single environment can use all of
them: the `system` part applies only to a Home environment with capture, and
overlays need a Prefix environment, as the sections below explain.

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

String, required. Must be `envspec/v1`.

## `platform` {#platform}

| Field | Type | Meaning |
| --- | --- | --- |
| `os` | `linux`, `windows`, or `darwin`; optional | The OS the EnvSpec is for. Omit it to mean any OS. |
| `arch` | `amd64` or `arm64`; required | The CPU architecture. |
| `libc` | string | A libc constraint, such as `glibc`. Rejected at this revision. |
| `cudaDriverMin` | string | The lowest CUDA driver version required. Rejected at this revision. |

Builds use the WorkspaceEnvironment's `spec.os`, not `platform.os`, and do not
check `arch` against the nodes. Capture uses `arch` as the platform of the
image it pushes. Nothing checks `libc` or `cudaDriverMin` yet, so an EnvSpec
that sets either is rejected with reason `UnsupportedEnvSpecFields`. A first
commit omits `os` and sets `arch` to the editor Pod's architecture.

## `base` {#base}

Exactly one of:

| Field | Type | Meaning |
| --- | --- | --- |
| `image` | string | An OCI image reference, such as `ghcr.io/nekomeowww/rc/runner:<version>`. |
| `preset` | string | A named base from a preset catalog. |

Builds run in the WorkspaceEnvironment's image (`spec.image`, or the
controller's runner image when it is empty) and ignore `base`. Capture
appends its layer to `base.image`, so set it to the same image. rc has no
preset catalog yet, so a capture with `base.preset` fails. A commit without
an earlier EnvSpec sets `base.image` to the editor's image.

## `system` {#system}

Changes to the root filesystem, run as root. Builds never run them, because
the volume of a revision does not hold the root filesystem. Only capture runs
them, on Linux with `spec.distribution.image`, and Workspaces then use the
captured image as their runner image. A Prefix environment's `system` part is
not applied anywhere. Edit sessions do not track the root filesystem, so a
commit never proposes a `system` part: add one with `--edit` or in an EnvSpec
file.

| Field | Type | Meaning |
| --- | --- | --- |
| `packageManager` | `auto`, `apt`, `apk`, `dnf`, or `pacman`; optional | The package manager for `packages`. `auto` (or omitted) uses the first one found in the image. All of them are Linux package managers. |
| `packages` | list of strings | Packages to install, before the layers. |
| `layers` | list of layers | Ordered root steps, after the packages. |
| `env` | map of [values](#values) | Variables for the package install and every layer. They are not part of activation. |

Each entry of `layers` sets exactly one of `feature` and `run`:

| Field | Type | Meaning |
| --- | --- | --- |
| `name` | string, optional | The step name in build status and logs. |
| `feature.ref` | string, required with `feature` | A Dev Container Feature in an OCI registry, such as `ghcr.io/devcontainers/features/github-cli:1`. |
| `feature.with` | map of string, boolean, or integer | The Feature's options. Floating-point numbers are rejected. |
| `run` | string | A shell script. |
| `env` | map of [values](#values) | Variables for this layer, on top of `system.env`. |

On Linux, a Workspace refuses a Home revision whose EnvSpec has `packages` or
`layers` but no captured image (reason `SystemReplayUnavailable`). The
environment's `SystemChangesNeedImage` condition is `True` for such a
revision.

### Capture system changes into an image {#capture-system-changes-into-an-image}

`spec.distribution.image` is a WorkspaceEnvironment field, not an EnvSpec
field. With it set on a Linux environment, every build also captures the
EnvSpec's `system` part as an OCI layer on top of `base.image`, and pushes it.
So does a commit whose EnvSpec changes the system:

```yaml
spec:
  distribution:
    image:
      repository: registry.example.com/envs/dev
      pushSecretRef:
        name: registry-push   # a kubernetes.io/dockerconfigjson Secret
```

The commit's revision becomes current once its capture succeeds.
`Committed` reports `CapturingSystem` while it runs. The image's digest is
recorded in the revision. A Workspace with that Home revision uses the image
as its runner image.

## `overlays` {#overlays}

Toolchains that are installed into their own directory and activated from
there. Each entry:

| Field | Type | Meaning |
| --- | --- | --- |
| `name` | string, required | 1 to 63 characters: lowercase letters, digits, `.`, `_`, `-`, starting with a letter or digit. Unique within the EnvSpec. |
| `kind` | `pixi`, `proto`, or `mise`; required | How the overlay is produced. The schema also has `nix`, `oci`, and `weights`, which are rejected at this revision. |
| `files` | map of relative path to content | The inputs of `pixi` (`pixi.toml`, required; `pixi.lock`, optional), `proto` (`.prototools`, required), and `mise` (`mise.toml`, `.tool-versions`, or both; at least one required). At most 192 KiB per overlay. |
| `lockPath` | string, optional | For `pixi`, the name of the lockfile among `files`, `pixi.lock` by default. |
| `envName` | string, optional | For `pixi`, the pixi environment to install and activate, `default` by default. |
| `ref` | string | For `oci` and `weights`, the image to mount. Required for those kinds, and not allowed with `files`. |
| `mountPath` | absolute path, optional | Where the overlay is installed. It must not be `/`, `/opt`, or inside a system directory such as `/usr` or `/home`. |
| `default` | boolean | Rejected at this revision: a Workspace names its default environment instead. |

How each path uses overlays:

- **Prefix environments only.** A build or commit of a Home environment with
  overlays is rejected with reason `OverlaysNeedPrefix`: overlays install
  under `/opt/rc/envs`, outside the home volume.
- **Build:** `pixi`, `proto`, and `mise` overlays are installed under
  `/opt/rc/envs/<env>/<overlay>`, or at `mountPath` when it is inside
  `/opt/rc/envs/<env>`. A `mountPath` outside it fails with reason
  `OverlayOutsidePrefix`. `pixi` runs `pixi install`, with `--locked` when the
  lockfile is present. `proto` runs `proto install` with `PROTO_HOME` set to
  the overlay's directory. `mise` runs `mise install` from the overlay's
  `mise.toml` and `.tool-versions` with `MISE_DATA_DIR` set to the overlay's
  directory. On Linux, the tools come from the `env-tools` image mounted at
  `/opt/rc/env-tools`.
- **Capture** does not install overlays.
- **Commit:** a changed `pixi.toml` or `.prototools` inside the environment's
  directory becomes an overlay named after its directory, with `mountPath`
  set to that directory and the manifest (and `pixi.lock`) as `files`. Its
  activation is read from what the session installed there.
- **Activation:** derived from each installed overlay. `pixi` uses
  `pixi shell-hook` (the environment's `bin` on `PATH` and variables such as
  `CONDA_PREFIX`). `proto` puts the overlay's `bin` and each tool's `bin` on
  `PATH` and sets `PROTO_HOME`. `mise` uses `mise env --json` (each installed
  tool's `bin` on `PATH` and the variables `mise env` reports).

## `userSpace` {#userspace}

What the Workspace user sets up in the home. A build runs it in this order:
`files`, then `tools`, then `setup` (with the tools' activation applied), then
the overlays.

| Field | Type | Meaning |
| --- | --- | --- |
| `files` | list of files | Files to write. |
| `setup` | list of steps | Shell steps to run, in order. |
| `toolManager` | `auto`, `mise`, or `proto`; optional | Tool manager for `tools`. `auto` (or omitted) uses `mise`. `proto` is rejected at this revision (use a `proto` overlay instead). A commit sets it from a changed tool manager file such as `mise.toml`. |
| `tools` | map of tool name to version | Tools installed with `mise` (from `/opt/rc/env-tools/mise` on Linux) before `setup` runs: into `~/.local/share/mise` in a Home environment, or into `<prefix>/.tools` (`/opt/rc/envs/<name>/.tools`) in a Prefix environment (both builds and edit sessions set `MISE_DATA_DIR` there). Activation is derived automatically with `mise env --json`. A commit proposes them from changed tool manager or version files. |
| `dotfiles` | object: `repository`, `ref`, `targetPath`, `installCommand`, `secretRef` | Rejected at this revision. Use a setup step that clones and installs your dotfiles. |
| `maintenance` | list of steps | Rejected at this revision. |

Each entry of `files`:

| Field | Type | Meaning |
| --- | --- | --- |
| `path` | string, required | A file under `~/` or `/workspace/`, without `..`. |
| `content` | string | The file's content. |
| `mode` | octal string, optional | The file mode, such as `"0600"`. Default `"0644"`. |
| `overwrite` | boolean, optional | Replace an existing file. Without it, an existing file is kept. |

`~/` is the home of the build: the home volume for a Home environment, and a
scratch directory, which is discarded, for a Prefix environment. A
`/workspace/` path is written into the build Pod's `/workspace`, which no
revision keeps. Files a commit proposes use `~/` or `/workspace/`,
`overwrite: true`, and the file's mode.

Each entry of `setup`:

| Field | Type | Meaning |
| --- | --- | --- |
| `run` | string, required | A shell script, run as the Workspace user. |
| `name` | string, optional | The step name in build status and logs. Default `setup-<index>`. |
| `workdir` | string, optional | The working directory: `~`, `~/...`, a relative path (under the home), `/workspace/...`, or another absolute path. Default: the home. |
| `timeout` | duration, optional | A positive Go duration, such as `10m`. The step fails when it runs longer. |
| `env` | map of [values](#values) | Variables for this step. |
| `os` | `linux`, `windows`, or `darwin`; optional | Run the step only on this OS. It is skipped elsewhere. |

A build stops at the first step that fails, and `rcctl env build --wait`
reports it. A commit never proposes setup steps, because it sees files, not
commands. Add steps with `rcctl env commit --edit`, as in
[Capture an interactive setup](../guide/environments/capture.md).

## `runtime` {#runtime}

What shells get when the environment is active. A revision made by a build or
by a commit adds these to its activation after the overlays' values and before
the environment's `spec.pathPrepend` and `spec.shellHooks`.

| Field | Type | Meaning |
| --- | --- | --- |
| `env` | map of [values](#values) | Variables to set, as written, without expansion. Only `literal` values are allowed. A `secret` value is rejected. |
| `pathPrepend` | list of strings | Directories to put in front of `PATH`, in order. They are used as written, without variable expansion. |
| `shellHook` | string | POSIX shell source that shells run on activation. It appears in the activation as the hook `envspec`. Processes started without a shell do not run it. |
| `workdir` | absolute path | Rejected: Workspace processes choose their own working directory. |

A build whose EnvSpec sets `runtime.workdir` or a secret `runtime.env` value
fails with reason `UnsupportedRuntime`. A commit with one is refused with
reason `InvalidPendingCommit`.

## Values {#values}

`system.env`, `system.layers[].env`, `userSpace.setup[].env`, and
`runtime.env` map variable names to values. A name must start with a letter
or `_` and contain only letters, digits, and `_`. Each value:

| Field | Type | Meaning |
| --- | --- | --- |
| `type` | `literal` or `secret`; required | |
| `value` | string, required | For `literal`, the value itself. For `secret`, the `id` of an entry in the environment's `spec.buildSecretRefs`. |
| `label` | string, optional | A display label. It is not used by builds. |

A `secret` value is read from the Secret that `spec.buildSecretRefs` names,
only while the step runs, and is never stored in a revision:

```yaml
spec:
  buildSecretRefs:
    - id: pip-token
      secretName: pip
      key: token
```

A step whose secret `id` is not in `spec.buildSecretRefs` fails with
`missing required build secret`.

## WorkspaceEnvironment fields used by environments {#workspaceenvironment-fields-used-by-environments}

These fields are on the WorkspaceEnvironment, next to `storage` and the other
fields listed in [Custom resources](crds/README.md):

| Field | Meaning |
| --- | --- |
| `image` | The runner image of the editor and build Pods, which new Workspaces copy. Optional: empty selects the controller's runner image for the environment's OS. |
| `scope` | `Home` (default) or `Prefix`. Cannot be changed. |
| `envSpec.configMapRef` | The ConfigMap key holding the EnvSpec. A change of its content starts a build. `rcctl env build` and `rcctl env commit` keep it up to date. |
| `distribution.image` | Capture into `repository` on Linux; see [above](#capture-system-changes-into-an-image). |
| `buildSecretRefs` | Secrets that steps can read; see [Values](#values). |
| `pathPrepend` | Extra `PATH` entries, after the derived activation. |
| `shellHooks` | Inline scripts (`name`, `script`) that shells source on activation, after the derived activation. |

A Workspace lists its environments in `spec.environments`, each with a
`name` and an optional `default: true` for one Prefix environment.
`rcctl workspace create --env NAME --default-env NAME` fills it in.

## Next steps {#next-steps}

- [Build an environment from an EnvSpec](../guide/environments/build.md#build-an-environment-from-an-envspec): run an EnvSpec.
- [How a commit proposes an EnvSpec](../guide/environments/capture.md#how-a-commit-proposes-an-envspec): where a committed EnvSpec comes from.
- [WorkspaceEnvironment](crds/workspaces/workspace-environment.md): every field of the resource.
- [EnvSpec design notes](../../../ai/references/envspec/INDEX.md): why the EnvSpec looks the way it does.
