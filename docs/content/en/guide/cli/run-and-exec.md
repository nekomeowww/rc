# `rcctl run` and `rcctl exec` {#run-a-temporary-command}

Run a command inside a fresh <RcWorkspace /> with `rcctl run`, or execute inside an existing one with `rcctl exec`.

Without `--name`, `rcctl run` creates a <RcTemporaryWorkspace>temporary Workspace</RcTemporaryWorkspace> that is removed automatically once its processes exit:

```sh
rcctl -n development run -it --rm \
  --repo rc \
  --image ghcr.io/nekomeowww/rc/runner:<version> \
  --storage-class csi-hostpath-sc \
  --agent-credential codex \
  --cwd /workspace/rc -- codex
```

Pass `--repo` to fork a fresh writable <RcWorktree /> from a <RcRepository /> for this run, or `--worktree` to mount an existing Worktree instead.

For an existing Workspace, use `rcctl exec`—place all `rcctl` flags before the Workspace name; everything after it runs inside the Workspace:

| Flag | Effect |
| --- | --- |
| (none) | Wait for the command and return its exit code |
| `-it` | Interactive terminal |
| `-d` | Start detached |
| `-i` | Pipe standard input, as in `tar c dir \| rcctl exec -i dev -- tar x` |
| `--cwd` | Working directory |
| `--env`, `--env-file` | Set variables for the command |

- Both `run` and `exec` wait for completion and mirror the command's exit code by default, streaming foreground output losslessly.
- If a command emits more than 64 MiB before `rcctl` attaches, `rcctl` fails immediately—use `rcctl cp` for file transfers instead.

## Cache npm packages {#cache-npm-packages}

Pass `--npm-registry` on `workspace create`, `run`, or `exec` to route package installs through an in-cluster npm registry or caching proxy such as Verdaccio:

```sh
rcctl -n development workspace create rc-dev \
  --npm-registry http://verdaccio.rc-system.svc.cluster.local:4873
```

- Sets `NPM_CONFIG_REGISTRY` (with a trailing slash) and `COREPACK_NPM_REGISTRY` (without one).
- On `exec`, the override applies only to that command.
- Conflicts with setting either variable via `--env` or `--env-file`, and does not configure registry authentication.

## Next steps {#next-steps}

- [`rcctl run` reference](../../reference/cli/rcctl.md#rcctl-run) and [`rcctl exec` reference](../../reference/cli/rcctl.md#rcctl-exec): every flag.
- [`rcctl ps`](ps.md#manage-processes): inspect, attach to, and stop running processes.
- [Lifetimes and auto-suspension](workspace.md#lifetimes-and-auto-suspension): when a <RcTemporaryWorkspace>temporary Workspace</RcTemporaryWorkspace> is deleted.
