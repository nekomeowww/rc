---
name: use-rcctl-for-environments
description: Manage rc WorkspaceEnvironments (Home and Prefix), EnvSpec builds, interactive edit/commit workflows, Workspace environment mounting, and in-Workspace enva switching. Use when creating, building, editing, inspecting, or attaching rc environments with rcctl env / rcctl workspace create --env, or switching/stacking mounted Prefix environments with enva. Do not use for general Repository/Worktree/Credential/Workspace lifecycle unrelated to environments (use use-rcctl) or host-local virtualenv/conda/mise management outside rc.
---

# Use rcctl for Environments

Manage reusable rc `WorkspaceEnvironment` resources (control plane via `rcctl env`) and switch or stack mounted Prefix toolchains inside Workspaces (runtime via `enva`).

For kubeconfig routing, access-device selection, storage preflight, and general Workspace/Worktree operations, follow [use-rc](../use-rc/SKILL.md).

## Core model and invariants

- **EnvSpec is the source of truth**: Every build or commit produces a monotonically increasing revision storing its EnvSpec (`<env>-rev-<n>` ConfigMap), activation metadata, volume snapshot/PVC, and optional captured OCI image.
- **Home vs. Prefix (`spec.scope` is immutable at creation)**:
  - **Home** (at most 1 per Workspace): provides the Workspace's runner image and writable home volume; always active; edit sessions write to `~/`.
  - **Prefix** (any number per Workspace): mounts read-only at `/opt/rc/envs/<name>`; activated when default or via `enva`; edit sessions write to `$RC_ENV_PREFIX` (`/opt/rc/envs/<name>`) and discard `~/`. Empty Prefix builds/commits fail (`EmptyPrefix`).
- **Revision pinning**: A Workspace pins the current revision of each attached environment on first use. Later revisions do not mutate existing Workspaces (a Home environment advancing sets `Outdated=True` / `EnvironmentAdvanced`). To upgrade a Workspace to a newer revision, create a new Workspace.
- **Layering, not container isolation**: Environments prepend `PATH` and set variables. Runner-image tools remain visible behind them, all mounted Prefix environments are readable by full path, and processes share home, `/workspace`, and network.
- **Do not commit secrets into inline EnvSpec files**: `userSpace.files` are stored in plain ConfigMaps. Use build secrets or rc process `Credential` objects instead.

## Choose the workflow

### 1. Inspect existing environments

```sh
rcctl -n <ns> env list
rcctl -n <ns> env get <name>
rcctl -n <ns> env show <name>          # print EnvSpec of a revision
rcctl -n <ns> env logs <name> --follow # build Pod logs (kept until next build)
```

### 2. Create and build from an EnvSpec (preferred for reproducible toolchains)

```sh
# Prefix environment (for pixi/proto/mise overlays or isolated toolchains)
rcctl -n <ns> env create <name> --scope Prefix --storage-class <clone-capable-sc>

# Home environment (for dotfiles, shell setup, or captured system packages)
rcctl -n <ns> env create <name> --scope Home --storage-class <clone-capable-sc>

# Build a new revision from an EnvSpec file, or retry the last failed build
rcctl -n <ns> env build <name> --file <name>.envspec.yaml --wait
rcctl -n <ns> env build <name> --retry --wait
```

Omit `--image` when possible so the environment tracks the controller's default runner image for its OS.

- On slow CSI StorageClasses (note that rc requires clone-capable `Immediate` StorageClasses and rejects `WaitForFirstConsumer`), PVC provisioning or cloning can take longer than the default `--wait=true` timeout. Do not delete/recreate in a loop or switch to a non-cloneable StorageClass — pass `--wait=false` and monitor with `rcctl env get`, `rcctl env logs --follow`, and `kubectl get pvc`.

Read [references/envspec.md](references/envspec.md) when writing or debugging `envspec/v1` files, overlays (`pixi`/`proto`/`mise`), `system` capture (`spec.distribution.image`), or failed `Built` / `DraftReady` conditions.

### 3. Capture an interactive setup (edit & commit)

```sh
rcctl -n <ns> env edit <name>                  # open draft shell (Prefix: install into $RC_ENV_PREFIX)
rcctl -n <ns> env exec <name> -- <command>     # non-interactive draft change
rcctl -n <ns> env commit <name> --dry-run      # preview changed files and proposed EnvSpec
rcctl -n <ns> env commit <name> --edit         # refine proposed EnvSpec in $EDITOR and commit
rcctl -n <ns> env stop <name>                  # stop idle editor Pod without discarding draft
```

- Edit sessions snapshot `~/` (and `$RC_ENV_PREFIX` for Prefix); shell history, `~/.cache`, and `~/.rc` are ignored.
- Changed manifests (`pixi.toml`, `.prototools`, `mise.toml`, `.tool-versions`) become declarations; small text files (<= 64 KiB) become `userSpace.files`; binaries and larger files stay in the snapshot only unless you add a `userSpace.setup` step with `--edit`.
- Root filesystem changes (e.g., `apt-get install`) are never tracked by edit sessions; declare them under `system.packages` with `spec.distribution.image` configured.

### 4. Attach environments to a Workspace

```sh
rcctl -n <ns> workspace create <ws> \
  --env <home-env> \
  --env <prefix-a> --env <prefix-b> \
  --default-env <prefix-a> \
  --storage-class <clone-capable-sc>
```

- `--default-env` must be one of the `--env` Prefix environments; new shells and non-interactive `rcctl exec` commands activate the Home environment plus `--default-env` automatically.
- Adding a new environment to an existing Workspace's `spec.environments` takes effect on the next runtime Pod start.
- Pass `--wait=false` if CSI volume binding is slow, and monitor with `rcctl workspace get` rather than deleting and recreating the Workspace.
- An unmounted `/workspace` directory is root-owned; mount a Repository/Worktree with `rcctl workspace mount` or clone/work inside writable `~/`.

### 5. Switch or stack Prefix environments inside a Workspace (`enva`)

Use `rcctl exec` (not bare `kubectl exec`) so rc's activation `PATH` and `RC_ENV_*` state are present:

```sh
rcctl -n <ns> exec <ws> -- enva status --json
rcctl -n <ns> exec <ws> -- enva run <prefix-a>,<prefix-b> -- <command>
```

Read [references/enva.md](references/enva.md) for all `enva` subcommands (`list`, `status`, `run`, `shell`, `env`), stacking precedence, shell formats (`posix`/`fish`/`pwsh`/`--json`), `RC_ENV_*` variables, and `0.35.0+` troubleshooting.
