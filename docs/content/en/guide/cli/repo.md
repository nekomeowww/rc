# `rcctl repo` {#mirror-and-sync-a-repository}

A <RcRepository /> is a mirror of a <TechGit /> remote on a <KubernetesPVC />. Clone one, list it, and run
a command in it ([reference](../../reference/cli/rcctl.md#rcctl-repo)):

```sh
rcctl -n development repo clone https://github.com/nekomeowww/rc.git \
  --name rc \
  --storage-class csi-hostpath-sc

rcctl -n development repo list
rcctl -n development repo exec rc -- git status --short
```

`repo clone` also accepts `--ref` (a full <RcGitRef /> or commit to track),
`--size` (default `20Gi`), `--with-submodules`, `--recursive-submodules`, and
`--continue-on-submodule-failure`.

Before you create a <RcWorktree /> from recent upstream commits, sync the mirror:

```sh
rcctl -n development repo sync rc
```

What sync does:

- It uses the Repository's <RcCredential>credential</RcCredential> and submodule policy, removes untracked
  files from the parent, and prints the resolved commit.
- Existing Worktrees keep their commits and local changes.
- A failed submodule update fails the sync by default. To keep the parent
  ready and report the failing path on the `SubmodulesReady` condition, set
  `spec.submodules.failurePolicy: Continue`, or clone with
  `--continue-on-submodule-failure`.
- A completed <RcRepositorySync /> request expires after 3 days by default
  (`spec.ttlSecondsAfterFinished`). Pass `--wait=false` to return at once.
- Sync waits for other writers of the parent, pending clones, and direct
  Repository mounts. See [Repository sync](../../../../design/repository-sync.md).

## Next steps {#next-steps}

- [`rcctl repo` reference](../../reference/cli/rcctl.md#rcctl-repo): every subcommand and flag.
- [`rcctl worktree`](worktree.md): check out a branch from the mirror.
- [`rcctl credentials`](credentials.md): <RcCredential>credentials</RcCredential> for private repositories.
