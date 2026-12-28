# `rcctl env` {#rcctl-env}

Create, edit, and version reusable tool volumes—<RcWorkspaceEnvironment>WorkspaceEnvironments</RcWorkspaceEnvironment>—that multiple <RcWorkspace>Workspaces</RcWorkspace> can mount out of the box.

```sh
rcctl -n development env create prepared \
  --image ghcr.io/nekomeowww/rc/runner:<version> \
  --storage-class csi-hostpath-sc

rcctl -n development env edit prepared     # interactive shell against the draft
rcctl -n development env commit prepared   # review the changes and promote the draft
```

- Build declaratively from an <RcEnvSpec /> file with `env build`.
- Inspect <RcEnvironmentRevision>revisions</RcEnvironmentRevision>, the current EnvSpec, and the latest <RcEnvironmentBuild>build</RcEnvironmentBuild> logs with `env get`, `env show`, and `env logs`.

## Next steps {#next-steps}

- [`rcctl env` reference](../../reference/cli/rcctl.md#rcctl-env): every subcommand and flag.
- [Environments](../environments/README.md): end-to-end guide to building and activating environments.
- [`rcctl workspace`](workspace.md): attach <RcWorkspaceEnvironment>Environments</RcWorkspaceEnvironment> with `--env`.
