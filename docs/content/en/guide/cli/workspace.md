# `rcctl workspace` {#create-a-persistent-workspace}

Spin up a persistent <RcWorkspace /> with its own home volume, attach <RcWorktree>Worktrees</RcWorktree>, and control its lifecycle from the terminal.

```sh
rcctl -n development workspace create dev \
  --image ghcr.io/nekomeowww/rc/runner:<version> \
  --storage-class csi-hostpath-sc \
  --agent-credential codex

rcctl -n development workspace mount worktree rc-docs --workspace dev --path rc
rcctl -n development workspace default dev

rcctl -n development exec -it --agent-credential codex --cwd /workspace/rc dev -- codex
```

Common `workspace create` flags:

| Flag | Meaning |
| --- | --- |
| `--image`, `--storage-class`, `--size` | <RcRunnerImage>Runner image</RcRunnerImage>, <KubernetesStorageClass />, and home volume size (default `20Gi`) when not starting from a <RcHomeEnvironment /> |
| `--env`, `--default-env` | <RcWorkspaceEnvironment>WorkspaceEnvironments</RcWorkspaceEnvironment> to mount, and the <RcPrefixEnvironment /> new shells activate ([Environments](../environments/README.md)) |
| `--cpu`, `--memory` | Resource requests for the runtime container |
| `--cpu-limit`, `--memory-limit` | Resource limits for the runtime container; unset values defer to cluster defaults |
| `--gpu`, `--gpu-vram`, `--gpu-cores` | GPU count, memory per GPU, and compute share ([GPUs](../deploy/features/gpu.md)) |
| `--os`, `--runtime-class` | Target OS (`linux`, `windows`, or `darwin`) and <KubernetesRuntimeClass /> ([Devices & Runtimes](../deploy/targets/devices.md)) |
| `--idle-timeout`, `--max-run-duration`, `--delete-after-suspended` | Automatic suspension and cleanup ([Lifetimes and auto-suspension](#lifetimes-and-auto-suspension)) |
| `--warm-pool` | <RcWorkspaceWarmPool /> to claim a pre-started <KubernetesPod /> from ([Warm pools](../operate/warm-pools.md)) |
| `--docker` | Isolated <TechDocker /> daemon inside the Workspace ([Docker (DinD)](../deploy/features/docker.md)) |
| `--npm-registry` | npm registry applied to every process ([Cache npm packages](run-and-exec.md#cache-npm-packages)) |

Day-to-day lifecycle commands:

```sh
rcctl -n development workspace list
rcctl -n development workspace get dev
rcctl -n development workspace stop dev     # suspend compute, keep storage
rcctl -n development workspace start dev
rcctl -n development workspace port-forward dev 8080:8080
rcctl -n development workspace delete dev
```

## Choose a runner image {#choose-a-runner-image}

The <RcRunnerImage>runner image</RcRunnerImage> supplies the container filesystem for the <RcWorkspacePod />. Match it to the `rc` release running on your <RcManager>controller</RcManager>:

- On <TechLinux />, the controller injects <RcKube>rc-kube</RcKube> and `tini` into every Workspace and environment Pod, so most standard Linux images work out of the box ([custom Linux image requirements](../operate/README.md)).
- For interactive `bash` or `zsh` shells, source `/run/rc/env/profile.sh` in the image's or user's shell startup files—the official `rc` runner image already includes this ([activate environments in a shell](../environments/use.md#activate-environments-in-a-shell)).

## Mount Worktrees {#mount-worktrees}

Mount one or more <RcWorktree>Worktrees</RcWorktree> in a single <RcWorkspace /> update using `WORKTREE=PATH` to set each mount path under `/workspace` (omitting `=PATH` mounts at the Worktree's own name; `--name` and `--path` apply only when mounting a single Worktree):

```sh
rcctl -n development workspace mount worktree rc-docs=rc rc-api=api --workspace dev
```

- Use `workspace mount repo REPOSITORY` to create and mount a new writable Worktree in one step, or add `--read-only` to mount the <RcRepository />'s parent <KubernetesPVC /> directly without creating a Worktree.
- Remove a mount with `workspace unmount WORKSPACE MOUNT`.

On <TechLinux />, ready Worktrees hot-mount into a running Workspace without restarting its <KubernetesPod />—preserving your home directory, caches, and active processes:

```sh
rcctl -n development workspace create dev-hot --env prepared
rcctl -n development workspace mount worktree rc-docs --workspace dev-hot --path rc
```

Stop active processes before unmounting a Worktree, or pass `--force` to stop them automatically. On <TechWindows />, every mount change replaces the <RcWorkspacePod />.

## Lifetimes and auto-suspension {#lifetimes-and-auto-suspension}

| Creation path | Default retention | Notes |
| --- | --- | --- |
| `rcctl run` (unnamed) | <RcTemporaryWorkspace>Temporary</RcTemporaryWorkspace> (`DeleteAfterProcessesExit`) | Deleted 5 minutes after all processes exit. Pass `--retain` (or `--rm=false`) to keep it. |
| `rcctl run --name <name>` | Retained | Pass `--rm` to make it temporary. |
| `rcctl workspace create` | Retained | Opt into automatic cleanup with `--idle-timeout` and `--delete-after-suspended`. |

- **Worktree ownership**: Worktrees created by `run --repo` belong to the new <RcWorkspace /> and are deleted alongside it. Existing <RcWorktree>Worktrees</RcWorktree> mounted via `--worktree` are never removed by Workspace cleanup.
- **Idle suspension and run caps**: combine `--idle-timeout=1h --delete-after-suspended=168h` to suspend idle compute and clean up owned storage after a grace period, and add `--max-run-duration=8h` as a hard per-start cap that applies even while active.
- **Activity reporting**: resident services inside a Workspace can call `rc-kube process touch` to report activity and postpone idle suspension.

## Next steps {#next-steps}

- [`rcctl workspace` reference](../../reference/cli/rcctl.md#rcctl-workspace): every subcommand and flag.
- [`rcctl run` and `rcctl exec`](run-and-exec.md): run one-off or interactive commands in <RcWorkspace>Workspaces</RcWorkspace>.
- [Attach environments to a Workspace](../environments/use.md#attach-environments-to-a-workspace): combine Home and Prefix environments.
