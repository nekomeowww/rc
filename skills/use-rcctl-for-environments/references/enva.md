# In-Workspace `enva` CLI Reference

`enva` is installed as a multi-call symlink next to `rc-kube` (also invocable as `rc-kube enva`) starting in rc `0.35.0`. It reads `$RC_ENV_DIR/activation.json` (defaults to `/run/rc/env` on Linux; override with `--dir`) and computes clean environment transitions for mounted Prefix environments.

## Subcommands

### Inspect mounted and active environments

Always inspect before guessing environment names:

```sh
enva status          # Active, Default, and Mounted environments with prefix paths
enva status --json   # Structured JSON for scripts and agents
enva list            # Mounted Prefix names (* marks active)
enva list --json
```

### Run a single command (preferred for agents, scripts, and `rcctl exec`)

```sh
enva run NAME[,NAME...] [--] COMMAND [ARG...]
rcctl -n <ns> exec <ws> -- enva run py,node -- pytest
```

- Leaves the caller's shell unchanged and returns the child command's exit code.
- Always prefer `enva run` over spawning an interactive subshell for automated or single-command work.

### Start an interactive subshell

```sh
enva shell                        # activate the Workspace's default Prefix environment
enva shell node                   # start a subshell with node active (exit or Ctrl-D to leave)
enva shell py,node -- zsh -l      # pass an explicit shell and arguments after --
```

### Activate in-place in the current shell

```sh
eval "$(enva env node)"                        # POSIX sh/bash/zsh (default --shell posix)
enva env node --shell fish | source            # fish
enva env node --shell pwsh | Invoke-Expression # PowerShell
enva env py,node --json                        # JSON diff: {"set": {...}, "unset": [...]}
```

Omitting `NAME` in `enva env` or `enva shell` targets the Workspace's default Prefix environment and fails if no default is configured.

## Stacking and deactivation semantics

- **Order**: Comma-separated specs (`A,B`) apply left to right — **later names layer on top of earlier ones** (winning variable conflicts and prepending ahead on `PATH`). `RC_ENV_PREFIX` points to the last environment's prefix.
- **Clean switching**: Before applying new environments, `enva` deactivates all previously active Prefix environments listed in `RC_ENV_ACTIVE`, restoring original values from `RC_ENV_SAVED_*` so repeated switches never accumulate stale variables or duplicate `PATH` entries.
- **Read-only mounts**: Prefix directories (`/opt/rc/envs/<name>`) are mounted read-only inside Workspaces. Do not attempt to install packages into `$RC_ENV_PREFIX` from a Workspace.

## State variables and troubleshooting

- `RC_ENV_ACTIVE`: comma-separated active Prefix environment names.
- `RC_ENV_PREFIX`: mount directory of the active (or last stacked) Prefix environment.
- `RC_ENV_DIR`: overrides the directory containing `activation.json`.
- **`enva: not found` or missing `activation.json`**:
  1. Ensure the command runs through `rcctl exec` rather than bare `kubectl exec` (bare `kubectl exec` often omits rc's `PATH`). You can also test `rc-kube enva status`.
  2. Inspect `/run/rc/env/` and `rc-kube --help`. If `activation.json` is absent and `rc-kube` lacks the `enva` subcommand, the Workspace Pod is running a pre-`0.35.0` `rc-kube` image (which only provided the POSIX `rc-env` shell function in `/run/rc/env/profile.sh`); recreate the Pod after upgrading the controller/rc-kube image to `0.35.0+`.
- **Unknown environment or missing default**: Check `enva status` to verify what is mounted. Adding a Prefix environment requires updating the Workspace's `spec.environments` and restarting its runtime Pod.
