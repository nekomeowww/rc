# `rcctl repo` {#mirror-and-sync-a-repository}

Mirror a <TechGit /> remote onto a cluster <KubernetesPVC /> with a <RcRepository />, inspect it, and keep it fresh before branching <RcWorktree>Worktrees</RcWorktree>.

```sh
rcctl -n development repo clone https://github.com/nekomeowww/rc.git \
  --name rc \
  --storage-class csi-hostpath-sc

rcctl -n development repo list
rcctl -n development repo exec rc -- git status --short
```

- Track a specific branch, tag, or commit with `--ref` (full <RcGitRef /> or commit SHA), and customize volume size with `--size` (default `20Gi`).
- Include submodules with `--with-submodules`, `--recursive-submodules`, and `--continue-on-submodule-failure`.

## Sync the mirror {#sync-the-mirror}

Refresh the mirror before branching a new <RcWorktree /> from recent upstream commits:

```sh
rcctl -n development repo sync rc
```

- **Mirror update**: reuses the Repository's <RcCredential>credential</RcCredential> and submodule policy, removes untracked files from the parent volume, and prints the resolved commit.
- **Worktree isolation**: existing Worktrees keep their own commits and local edits untouched.
- **Submodule failures**: a failed submodule update fails the sync by default. To keep the parent ready and report the failing path on the `SubmodulesReady` condition, set `spec.submodules.failurePolicy: Continue` or clone with `--continue-on-submodule-failure`.
- **Sync retention and waiting**: completed <RcRepositorySync /> requests expire after 3 days by default (`spec.ttlSecondsAfterFinished`). Pass `--wait=false` to return immediately.
- **Concurrency control**: sync waits for other parent writers, pending clones, and direct Repository mounts ([Repository sync](../../../../design/repository-sync.md)).

## Next steps {#next-steps}

- [`rcctl repo` reference](../../reference/cli/rcctl.md#rcctl-repo): every subcommand and flag.
- [`rcctl worktree`](worktree.md): check out an independent branch from the mirror.
- [`rcctl credentials`](credentials.md): import <RcCredential>credentials</RcCredential> for private repositories.
