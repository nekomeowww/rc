# Using `rcctl`

`rcctl` is the day-to-day CLI for managing `rc` credentials, Git repositories, Worktrees, Workspace Environments, Workspaces, and supervised processes.

## Command groups

| Command | Purpose |
| --- | --- |
| `rcctl credentials` | Import Git, agent, and process credentials |
| `rcctl repo` | Clone, sync, inspect, execute commands in, and delete `Repository` mirrors |
| `rcctl worktree` | Create, inspect, execute in, and delete independent Git checkouts |
| `rcctl env` | Prepare, inspect, edit, and commit reusable `WorkspaceEnvironment` templates |
| `rcctl workspace` | Create persistent development Workspaces, start/stop them, and manage mounts |
| `rcctl run` / `rcctl exec` | Run commands in a new (`run`) or existing (`exec`) Workspace |
| `rcctl ps` / `attach` / `logs` / `stop` / `inspect` / `rm` | List and manage supervised processes |
| `rcctl cp` | Copy files and directories to and from a running Workspace |
| `rcctl doctor` | Read-only audit of storage, runtime failures, references, deletion blockers, and RuntimeDefinitions (ties, conflicts, stacking) before an upgrade |

List commands render compact, width-aware tables. Pass `-o wide` for secondary columns, or `-o json` / `-o yaml` for complete resources. `inspect`, `workspace get`, `env get`, `repo get`, and `worktree get` show untruncated detail views.

## Import credentials

Public repositories require no Git credential. All credentials are stored as namespaced `rc` resources backed by Kubernetes Secrets.

### GitHub credential (for Repository clone/sync)

```sh
gh auth login
rcctl -n development credentials import --type github
```

This creates a `Credential` named `github-com`. Pass `--credential-ref github-com` when cloning a private repository:

```sh
# rcctl -n development repo clone https://github.com/OWNER/REPOSITORY.git \
#   --name repository \
#   --storage-class csi-hostpath-sc \
#   --credential-ref github-com
```

### Agent credential (for coding agents)

```sh
rcctl -n development credentials import --type agent --agent codex --file "$HOME/.codex/auth.json"
```

This creates an `AgentCredential` named `codex` in the target namespace.

### Generic process credential

Project an arbitrary credential file into explicitly selected executions:

```sh
# rcctl -n development credentials import \
#   --type process \
#   --name tool-auth \
#   --file ./credentials.json \
#   --mount-path /home/agent/.tool/credentials.json \
#   --env TOOL_HOME=/home/agent/.tool
```

## Repositories and Worktrees

A `Repository` is an authoritative mirror of a Git remote. A `Worktree` is an independent CSI volume clone of that `Repository` PVC with the requested branch initialized directly in the clone root.

### Clone and sync a Repository

```sh
rcctl -n development repo clone https://github.com/nekomeowww/rc.git \
  --name rc \
  --storage-class csi-hostpath-sc

rcctl -n development repo list
rcctl -n development repo exec rc -- git status --short
```

Before creating a new Worktree from recent upstream commits, sync the parent mirror:

```sh
rcctl -n development repo sync rc
```

- `sync` uses the Repository's credential and submodule policy, removes untracked files from the parent, and prints the resolved commit.
- Existing Worktrees keep their commits and local changes.
- Submodule update failures fail the sync by default; set `spec.submodules.failurePolicy: Continue` (or clone with `--continue-on-submodule-failure`) to keep the parent ready and report the failing path on `SubmodulesReady`.
- Completed `RepositorySync` requests expire after 3 days by default (`spec.ttlSecondsAfterFinished`). Pass `--wait=false` to return immediately.
- Sync waits for other parent writers, pending clones, and direct Repository mounts. See [Repository sync](../../design/repository-sync.md).

### Create and use a Worktree

```sh
rcctl -n development worktree add --repo rc --name rc-docs --branch docs/readme
rcctl -n development worktree list
rcctl -n development worktree exec rc-docs -- git status --short
```

- `worktree add` supports `--ref`, `--detach`, `--orphan`, `--no-checkout`, `--lock`, and `--reason`.
- `repo clone`, `worktree add`, `env create`, and `workspace create` accept `--label key=value` (or `-l`, repeatable) to set labels on the created object. Keys under `rc.ayaka.io` are reserved.
- `worktree exec` runs short commands in a standalone Job using the base runner image without allocating a Workspace home PVC. Use `rcctl run --rm --worktree <name> -- <cmd>` when you need Environment state, caches, credentials, persistence, or an interactive terminal.
- New Worktrees inherit their source PVC's `StorageClass` and access modes, and default to covering both the source's requested and reported capacity. See [Worktree storage planning](../../design/worktree-storage.md).
- Delete an unmounted Worktree and its owned PVC with `rcctl -n development worktree rm rc-docs`.

## Workspaces and Environments

### Runner images

The examples use `ghcr.io/nekomeowww/rc/runner:<version>`. Use the runner image of the rc release that your controller runs. On Linux, the controller injects `rc-kube` and `tini` into every Workspace and Environment Pod, so most images work as runner images. See [custom Linux images](../operations/README.md#custom-linux-images--rc-kube-injection) for the requirements.

What Workspace Environments need from the image:

- Edit sessions do not depend on the image: the editor's rc-kube snapshots the files of the session, whatever shell you use. `rcctl env edit` starts `/bin/bash` unless you name another shell, as in `rcctl env edit dev -- /bin/sh`.
- In a Workspace, processes get the Home and default environments without a shell, and `enva` is injected alongside `rc-kube` on `PATH`. For shell hooks and login-shell `PATH` recovery in interactive `bash` or `zsh`, the image's startup files, or your own, should source `/run/rc/env/profile.sh` (the rc runner image does this in `/etc/profile.d/zz-rc-env.sh` and `/etc/bash.bashrc`).

### Temporary isolated run (`rcctl run`)

`rcctl run` always creates a new Workspace:

```sh
rcctl -n development run -it --rm \
  --repo rc \
  --image ghcr.io/nekomeowww/rc/runner:<version> \
  --storage-class csi-hostpath-sc \
  --agent-credential codex \
  --cwd /workspace/rc -- codex
```

### Persistent named Workspace (`rcctl workspace` + `rcctl exec`)

```sh
rcctl -n development workspace create dev \
  --image ghcr.io/nekomeowww/rc/runner:<version> \
  --storage-class csi-hostpath-sc \
  --agent-credential codex

rcctl -n development workspace mount worktree rc-docs --workspace dev --path rc
rcctl -n development workspace default dev

rcctl -n development exec -it --agent-credential codex --cwd /workspace/rc dev -- codex
```

- `workspace create` sets runtime container requests with `--cpu` and `--memory`, and limits with `--cpu-limit` and `--memory-limit`. Unset values are left to the cluster's defaults.
- `workspace mount worktree` accepts several Worktrees in one call and applies them in a single Workspace update. Give each one a path with `WORKTREE=PATH`; without it the Worktree is mounted at its own name. `--name` and `--path` apply only when one Worktree is given:

```sh
rcctl -n development workspace mount worktree rc-docs=rc rc-api=api --workspace dev
```

### Hot-mounting Worktrees on Linux

On Linux, ready Worktree PVCs can be mounted into a running Workspace without restarting its Pod:

```sh
rcctl -n development env create prepared \
  --image ghcr.io/nekomeowww/rc/runner:<version> \
  --storage-class csi-hostpath-sc

rcctl -n development workspace create dev-hot --env prepared
rcctl -n development workspace mount worktree rc-docs --workspace dev-hot --path rc
```

The Workspace keeps its home directory, caches, and running processes when a Worktree is added. Stop active processes before unmounting a Worktree. Windows Workspaces replace the runtime Pod for mount changes.

### Editing and committing an Environment

See [Workspace Environments](../environments.md) for the concepts, three end-to-end walkthroughs, and the EnvSpec reference.

`rcctl env edit` opens a shell in the Environment draft. The editor Pod snapshots the files of the session when it starts: the home for a Home environment, and the prefix for a Prefix environment. `rcctl env commit` reviews what changed since then and promotes the draft with the EnvSpec it proposes from the files, not from the commands that changed them:

```sh
rcctl -n development env edit py
rcctl -n development env commit py --dry-run   # print the review and the proposed EnvSpec
rcctl -n development env commit py --edit      # adjust the EnvSpec in $EDITOR, then confirm
```

The review lists the manifests that changed and what each declares, such as a `pixi.toml` and `pixi.lock` that become a pixi overlay, or a `mise.toml` that declares mise and its tools. The files such a declaration installs, like `.pixi/`, are rebuilt by the replay. Other changed text files up to 64 KiB are kept as `userSpace.files`. Binary files, larger files, deleted files, and changes outside the tracked roots, such as packages installed to the root filesystem, are listed as only in the snapshot or image: a build that replays the EnvSpec does not bring them back. Without a terminal, `commit` needs `--yes`.

An Environment can also be defined by an EnvSpec file alone. The controller replays it into a new revision:

```sh
rcctl -n development env build py --file envspec.yaml --wait   # print each step, fail when the build fails
rcctl -n development env logs py --follow                      # the build Pod stays until the next build
```

An EnvSpec the current revision already has is not built again. After a failed build, `env build` with the same file builds it again, and `rcctl env build py --retry` does so without the file. A failure that looks transient, such as a broken download, a reset connection, or a name that did not resolve, is retried automatically up to three attempts, 30 seconds and then 2 minutes apart; the Built condition says when.

Workspaces cannot use system changes (`system.packages` or `system.layers`, added through `rcctl env commit --edit` or an EnvSpec file) without an image that carries them. With `spec.distribution.image`, a commit whose EnvSpec changes the system first captures the system part into an image, which the new revision records; without it, the review warns, and the Environment's `SystemChangesNeedImage` condition says Workspaces refuse the revision. Overlays install under `/opt/rc/envs`, so only a Prefix environment can keep them; `env commit` refuses them for a Home environment. Fields that nothing applies yet, such as `userSpace.dotfiles` or `platform.libc`, are rejected with the `UnsupportedEnvSpecFields` reason.

A commit writes the accepted EnvSpec back to the ConfigMap that `spec.envSpec` names, creating `NAME-envspec` when it names none, so a later build never replays an older EnvSpec. A build replays into blank storage, so files that only a committed draft holds are not carried over; the Built condition says so. `rcctl env delete` asks first, or needs `--yes` without a terminal.

### Creating and inspecting an Environment

`rcctl env create` defaults what it can. Without `--image`, the controller's runner image for the Environment's OS is used. Without `--storage-class`, it uses the cluster's default StorageClass when a CSI driver provisions it, and otherwise fails naming the StorageClasses that a CSI driver provisions. `--scope Prefix` keeps the Environment's writes under `/opt/rc/envs/NAME`. `--path-prepend` and `--shell-hook NAME=FILE` add to the activation of each new revision; a hook's script is read from `FILE`:

```sh
rcctl -n development env create py --scope Prefix \
  --path-prepend /opt/rc/envs/py/bin \
  --shell-hook greet=./greet.sh
```

`env list` shows each Environment's scope, current revision, readiness, and latest build. An Environment defined by an EnvSpec is `False (AwaitingBuild)` until its first build replaces the blank revision. `env get` adds the image, the revisions with their EnvSpec digests, volumes, and images, the activation of the current revision, the latest build with the step and message that failed it, and the conditions. When Workspaces pin an older revision, it says how many; new Workspaces get the current one. `env show` prints the EnvSpec that a revision stores:

```sh
rcctl -n development env list
rcctl -n development env get py
rcctl -n development env show py              # the current revision
rcctl -n development env show py --revision 2
```

A Workspace mounts at most one Home environment and any number of Prefix environments. `--default-env` names the Prefix environment new shells activate:

```sh
rcctl -n development workspace create dev --env ubuntu-dev --env py --env node --default-env py
```

## Lifetimes and auto-suspension

| Creation path | Default retention | Notes |
| --- | --- | --- |
| `rcctl run` (unnamed) | Temporary (`DeleteAfterProcessesExit`) | Deleted 5 minutes after all processes exit; pass `--retain` (or `--rm=false`) to keep |
| `rcctl run --name <name>` | Retained | Pass `--rm` to make temporary |
| `rcctl workspace create` | Retained | Opt into automatic cleanup with `--idle-timeout` / `--delete-after-suspended` |

- Worktrees generated via `run --repo` are owned by the new Workspace and deleted with it. Existing Worktrees selected with `--worktree` are never deleted by Workspace cleanup.
- Long-lived Workspaces can set `--idle-timeout=1h --delete-after-suspended=168h` (suspend compute when idle, then delete owned storage after a suspended grace period) and `--max-run-duration=8h` (hard cap per start, even while busy).
- Resident services inside a Workspace can report activity with `rc-kube process touch` so idle suspension waits for them.
- See [ADR 0007: Workspace lifetimes](../../adr/0007-workspace-lifetimes.md) for the complete behavior matrix.

## Processes, I/O, and file transfer

Put `rcctl` flags before the Workspace name in `exec`; everything after the Workspace name is the command argv.

- Both `run` and `exec` wait for completion and return the command's exit code by default.
- Use `-it` for an interactive terminal, `-d` to detach, or `-i` to pipe stdin (e.g. `tar c dir | rcctl exec -i dev -- tar x`).
- Foreground output is streamed losslessly; if more than 64 MiB is written before `rcctl` attaches, it fails fast (use `rcctl cp` for file transfers).
- Each command creates a `WorkspaceExec` resource that expires 10 minutes after completion. The Workspace's `rc-kube` supervisor retains execution history (90 days and 15,000 entries by default, configurable via `spec.executionRetention`).

```sh
rcctl -n development ps                    # Running processes in this namespace
rcctl -n development ps -a                 # Include finished processes
rcctl -n development ps --workspace dev    # Query one Workspace

# Replace PROCESS_ID with an ID from `rcctl ps`:
# rcctl -n development inspect PROCESS_ID
# rcctl -n development logs PROCESS_ID
# rcctl -n development attach PROCESS_ID
# rcctl -n development stop PROCESS_ID

# Copy files to/from a running Workspace:
# rcctl -n development cp ./local.txt dev:/workspace/rc/local.txt
# rcctl -n development cp dev:/workspace/rc/artifacts ./artifacts
```

## Caching npm packages

Point `--npm-registry` at an in-cluster npm registry or caching proxy (such as Verdaccio) on `workspace create`, `run`, or `exec`:

```sh
rcctl workspace create rc-dev \
  --npm-registry http://verdaccio.rc-system.svc.cluster.local:4873
```

This sets `NPM_CONFIG_REGISTRY` (with a trailing slash) and `COREPACK_NPM_REGISTRY` (without a trailing slash). On `exec`, it scopes the override to that execution only. It conflicts with setting either variable explicitly via `--env` / `--env-file` and does not configure registry authentication.
