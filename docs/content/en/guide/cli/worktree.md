# `rcctl worktree` {#create-and-use-a-worktree}

Fork an isolated <TechGit /> checkout—a <RcWorktree />—directly from a <RcRepository /> mirror's <KubernetesPVC /> in seconds via <KubernetesCSIVolumeClone />.

```sh
rcctl -n development worktree add --repo rc --name rc-docs --branch docs/readme
rcctl -n development worktree list
rcctl -n development worktree exec rc-docs -- git status --short
```

- **Checkout options**: `worktree add` also supports `--ref`, `--detach`, `--orphan`, `--no-checkout`, `--lock`, and `--reason`.
- **Labels**: `repo clone`, `worktree add`, `env create`, and `workspace create` accept repeatable `--label key=value` (`-l`) flags. Keys under `rc.ayaka.io` are reserved.
- **One-off commands**: `worktree exec` runs short commands in a standalone <KubernetesJob /> using the base <RcRunnerImage>runner image</RcRunnerImage> without a <RcWorkspace /> home PVC. For environment state, caches, credentials, persistence, or an interactive terminal, use `rcctl run --rm --worktree <name> -- <cmd>` instead.
- **Storage inheritance**: a new Worktree inherits its source PVC's <KubernetesStorageClass /> and access modes, with a default size large enough to cover both the requested and reported capacity of the source ([Worktree storage planning](../../../../design/worktree-storage.md)).
- **Ownership and cleanup**: use `worktree adopt` and `worktree detach` to tie a Worktree's lifetime to a Workspace or release it again. Remove an unmounted Worktree and its PVC with `rcctl -n development worktree rm rc-docs`.

## Next steps {#next-steps}

- [`rcctl worktree` reference](../../reference/cli/rcctl.md#rcctl-worktree): every subcommand and flag.
- [Mount Worktrees](workspace.md#mount-worktrees): attach a <RcWorktree /> to a <RcWorkspace />.
