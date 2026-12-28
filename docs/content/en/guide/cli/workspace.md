# `rcctl workspace` {#create-a-persistent-workspace}

A <RcWorkspace /> is a persistent development machine. Create one, mount
a <RcWorktree />, and run a command in it
([reference](../../reference/cli/rcctl.md#rcctl-workspace)):

```sh
rcctl -n development workspace create dev \
  --image ghcr.io/nekomeowww/rc/runner:<version> \
  --storage-class csi-hostpath-sc \
  --agent-credential codex

rcctl -n development workspace mount worktree rc-docs --workspace dev --path rc
rcctl -n development workspace default dev

rcctl -n development exec -it --agent-credential codex --cwd /workspace/rc dev -- codex
```

Useful `workspace create` flags:

| Flag | Meaning |
| --- | --- |
| `--image`, `--storage-class`, `--size` | <RcRunnerImage>Runner image</RcRunnerImage>, <KubernetesStorageClass />, and home volume size (default `20Gi`) of a Workspace without a <RcHomeEnvironment /> |
| `--env`, `--default-env` | <RcWorkspaceEnvironment>WorkspaceEnvironments</RcWorkspaceEnvironment> to mount, and the <RcPrefixEnvironment /> new shells activate. See [Environments](../environments/README.md). |
| `--cpu`, `--memory` | Requests of the runtime container |
| `--cpu-limit`, `--memory-limit` | Limits of the runtime container. Unset values are left to the cluster's defaults. |
| `--gpu`, `--gpu-vram`, `--gpu-cores` | GPU count, memory per GPU, and compute share. See [GPUs](../deploy/features/gpu.md). |
| `--os`, `--runtime-class` | Runtime OS (`linux`, `windows`, or `darwin`) and <KubernetesRuntimeClass />. See [Devices & Runtimes](../deploy/targets/devices.md). |
| `--idle-timeout`, `--max-run-duration`, `--delete-after-suspended` | Automatic suspension and deletion. See [Lifetimes and auto-suspension](#lifetimes-and-auto-suspension). |
| `--warm-pool` | A <RcWorkspaceWarmPool /> to claim a pre-started <KubernetesPod /> from. See [Warm pools](../operate/warm-pools.md). |
| `--docker` | An isolated <TechDocker /> daemon in the Workspace. See [Docker (DinD)](../deploy/features/docker.md). |
| `--npm-registry` | An npm registry for every process. See [Cache npm packages](run-and-exec.md#cache-npm-packages). |

Day-to-day Workspace commands:

```sh
rcctl -n development workspace list
rcctl -n development workspace get dev
rcctl -n development workspace stop dev     # suspend compute, keep storage
rcctl -n development workspace start dev
rcctl -n development workspace port-forward dev 8080:8080
rcctl -n development workspace delete dev
```

## Choose a runner image {#choose-a-runner-image}

The <RcRunnerImage>runner image</RcRunnerImage> is the container image of the <RcWorkspacePod />. Use the runner
image of the rc release that your controller runs. On <TechLinux />, the controller
injects `rc-kube` and `tini` into every Workspace and environment Pod, so most
images work as runner images. See [Operations](../operate/README.md) for the
requirements of a custom Linux image.

For interactive `bash` or `zsh`, the image's startup files, or your own,
should source `/run/rc/env/profile.sh`. The rc runner image does this. See
[Activate environments in a shell](../environments/use.md#activate-environments-in-a-shell).

## Mount Worktrees {#mount-worktrees}

`workspace mount worktree` mounts one or more <RcWorktree>Worktrees</RcWorktree> in a single <RcWorkspace />
update. Give each one a path below `/workspace` with `WORKTREE=PATH`. Without a
path, the Worktree is mounted at its own name. `--name` and `--path` apply only
when you give one Worktree:

```sh
rcctl -n development workspace mount worktree rc-docs=rc rc-api=api --workspace dev
```

`workspace mount repo REPOSITORY` creates a new writable Worktree and mounts
it. With `--read-only`, it mounts the <RcRepository />'s parent <KubernetesPVC /> itself, without
a Worktree. `workspace unmount WORKSPACE MOUNT` removes a mount.

On <TechLinux />, rc mounts a ready Worktree into a running Workspace without
restarting its <KubernetesPod />:

```sh
rcctl -n development workspace create dev-hot --env prepared
rcctl -n development workspace mount worktree rc-docs --workspace dev-hot --path rc
```

The Workspace keeps its home directory, caches, and running processes when you
add a Worktree. Stop active processes before you unmount a Worktree, or pass
`--force` to stop them. <TechWindows /> Workspaces replace the <RcWorkspacePod /> for every
mount change.

## Lifetimes and auto-suspension {#lifetimes-and-auto-suspension}

| Creation path | Default retention | Notes |
| --- | --- | --- |
| `rcctl run` (unnamed) | <RcTemporaryWorkspace>Temporary</RcTemporaryWorkspace> (`DeleteAfterProcessesExit`) | Deleted 5 minutes after all processes exit. Pass `--retain` (or `--rm=false`) to keep it. |
| `rcctl run --name <name>` | Retained | Pass `--rm` to make it temporary. |
| `rcctl workspace create` | Retained | Opt into automatic cleanup with `--idle-timeout` and `--delete-after-suspended`. |

- Worktrees created by `run --repo` are owned by the new <RcWorkspace /> and are
  deleted with it. Existing <RcWorktree>Worktrees</RcWorktree> selected with `--worktree` are never
  deleted by Workspace cleanup.
- A long-lived Workspace can set `--idle-timeout=1h
  --delete-after-suspended=168h` to suspend compute when idle and then delete
  its owned storage after a grace period, and `--max-run-duration=8h` as a
  hard cap on each start, even while busy.
- A resident service inside a Workspace can report activity with
  `rc-kube process touch`, so idle suspension waits for it.

## Next steps {#next-steps}

- [`rcctl workspace` reference](../../reference/cli/rcctl.md#rcctl-workspace): every subcommand and flag.
- [`rcctl run` and `rcctl exec`](run-and-exec.md): run commands in <RcWorkspace>Workspaces</RcWorkspace>.
- [Attach environments to a Workspace](../environments/use.md#attach-environments-to-a-workspace): Home and Prefix environments.
