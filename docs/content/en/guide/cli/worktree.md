# `rcctl worktree` {#create-and-use-a-worktree}

A <RcWorktree /> is an independent checkout, cloned from the <RcRepository />'s <KubernetesPVC />
([reference](../../reference/cli/rcctl.md#rcctl-worktree)):

```sh
rcctl -n development worktree add --repo rc --name rc-docs --branch docs/readme
rcctl -n development worktree list
rcctl -n development worktree exec rc-docs -- git status --short
```

- `worktree add` also supports `--ref`, `--detach`, `--orphan`,
  `--no-checkout`, `--lock`, and `--reason`.
- `repo clone`, `worktree add`, `env create`, and `workspace create` accept
  `--label key=value` (or `-l`, repeatable) to label the created object. Keys
  under `rc.ayaka.io` are reserved.
- `worktree exec` runs a short command in a standalone <KubernetesJob /> with
  the base <RcRunnerImage>runner image</RcRunnerImage>, without a <RcWorkspace /> home PVC. When you need environment
  state, caches, credentials, persistence, or an interactive terminal, use
  `rcctl run --rm --worktree <name> -- <cmd>` instead.
- A new Worktree inherits its source PVC's <KubernetesStorageClass /> and access modes. Its
  size defaults to cover both the requested and the reported capacity of the
  source. See [Worktree storage planning](../../../../design/worktree-storage.md).
- `worktree adopt` and `worktree detach` move a Worktree's ownership to or
  from a Workspace, so it is deleted with that Workspace or kept after it.
- To delete an unmounted Worktree and its PVC, run
  `rcctl -n development worktree rm rc-docs`.

## Next steps {#next-steps}

- [`rcctl worktree` reference](../../reference/cli/rcctl.md#rcctl-worktree): every subcommand and flag.
- [Mount Worktrees](workspace.md#mount-worktrees): use a <RcWorktree /> in a <RcWorkspace />.
