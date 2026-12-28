# `rcctl run` and `rcctl exec` {#run-a-temporary-command}

`rcctl run` always creates a new <RcWorkspace />. Without `--name`, the Workspace is
temporary and is deleted after its processes exit
([reference](../../reference/cli/rcctl.md#rcctl-run)):

```sh
rcctl -n development run -it --rm \
  --repo rc \
  --image ghcr.io/nekomeowww/rc/runner:<version> \
  --storage-class csi-hostpath-sc \
  --agent-credential codex \
  --cwd /workspace/rc -- codex
```

`--repo` creates a new writable <RcWorktree /> of the <RcRepository /> for this
Workspace. `--worktree` mounts an existing Worktree instead.

`rcctl exec` runs a command in an existing Workspace
([reference](../../reference/cli/rcctl.md#rcctl-exec)). Put `rcctl` flags before
the Workspace name. Everything after the Workspace name is the command.

| Flag | Effect |
| --- | --- |
| (none) | Wait for the command and return its exit code |
| `-it` | Interactive terminal |
| `-d` | Start detached |
| `-i` | Pipe standard input, as in `tar c dir \| rcctl exec -i dev -- tar x` |
| `--cwd` | Working directory |
| `--env`, `--env-file` | Set variables for the command |

Both `run` and `exec` wait for completion and return the command's exit code
by default. Foreground output is streamed without loss. If a command writes
more than 64 MiB before `rcctl` attaches, `rcctl` fails at once; use
`rcctl cp` for file transfers.

## Cache npm packages {#cache-npm-packages}

Point `--npm-registry` at an in-cluster npm registry or caching proxy, such as
Verdaccio, on `workspace create`, `run`, or `exec`:

```sh
rcctl -n development workspace create rc-dev \
  --npm-registry http://verdaccio.rc-system.svc.cluster.local:4873
```

This sets `NPM_CONFIG_REGISTRY` (with a trailing slash) and
`COREPACK_NPM_REGISTRY` (without one). On `exec`, the override applies to that
command only. It conflicts with setting either variable with `--env` or
`--env-file`, and it does not configure registry authentication.

## Next steps {#next-steps}

- [`rcctl run` reference](../../reference/cli/rcctl.md#rcctl-run) and [`rcctl exec` reference](../../reference/cli/rcctl.md#rcctl-exec): every flag.
- [`rcctl ps`](ps.md#manage-processes): manage the processes these commands start.
- [Lifetimes and auto-suspension](workspace.md#lifetimes-and-auto-suspension): when a <RcTemporaryWorkspace>temporary Workspace</RcTemporaryWorkspace> is deleted.
