# `rcctl env` {#rcctl-env}

A <RcWorkspaceEnvironment /> is a reusable, versioned volume of tools
that <RcWorkspace>Workspaces</RcWorkspace> mount ([reference](../../reference/cli/rcctl.md#rcctl-env)):

```sh
rcctl -n development env create prepared \
  --image ghcr.io/nekomeowww/rc/runner:<version> \
  --storage-class csi-hostpath-sc

rcctl -n development env edit prepared     # interactive shell against the draft
rcctl -n development env commit prepared   # review the changes and promote the draft
```

`env build` builds an Environment from an <RcEnvSpec /> file. `env get`, `env show`,
and `env logs` show its <RcEnvironmentRevision>revisions</RcEnvironmentRevision>, EnvSpec, and latest build.

## Next steps {#next-steps}

- [`rcctl env` reference](../../reference/cli/rcctl.md#rcctl-env): every subcommand and flag.
- [Environments](../environments/README.md): the full workflow.
- [`rcctl workspace`](workspace.md): attach <RcWorkspaceEnvironment>Environments</RcWorkspaceEnvironment> with `--env`.
