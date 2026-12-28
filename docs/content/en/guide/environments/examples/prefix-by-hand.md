# Fill a Prefix environment by hand {#fill-a-prefix-environment-by-hand}

## Prerequisites {#prerequisites}

<Prerequisites check="rcctl -n <namespace> env list
kubectl -n <namespace> get workspaceenvironments
kubectl -n <namespace> auth can-i patch workspaceenvironments.workspaces.rc.ayaka.io">
<Prerequisite title="rcctl reaches the namespace" command="rcctl -n <namespace> env list">

`rcctl` is installed and your kubeconfig points at the cluster. See [Command Line Interface](../../cli/README.md#install).

</Prerequisite>
<Prerequisite title="A Prefix environment to fill" command="kubectl -n <namespace> get workspaceenvironments">

The `Scope` column is `Prefix`. Create one with `rcctl env create NAME --scope Prefix`, as in [Create and Build Environments](../../environments/build.md#create-an-environment).

</Prerequisite>
<Prerequisite title="You may edit Environments" command="kubectl -n <namespace> auth can-i patch workspaceenvironments.workspaces.rc.ayaka.io">

The command prints `yes`. The last step patches `spec.pathPrepend`.

</Prerequisite>
</Prerequisites>

## Steps {#steps}

You can also install files into a <RcPrefixEnvironment /> yourself. Create another
Prefix environment, say `node-manual`, open `rcctl env edit node-manual`, and
install into `$RC_ENV_PREFIX`:

```sh
curl -fsSL https://nodejs.org/dist/v22.12.0/node-v22.12.0-linux-x64.tar.xz | tar -xJ -C "$RC_ENV_PREFIX" --strip-components=1
```

No manifest declares these files, so `rcctl env commit node-manual` lists them
as only in the snapshot. <RcWorkspace>Workspaces</RcWorkspace> get them from the <RcEnvironmentRevision>revision</RcEnvironmentRevision>'s volume, but
they add nothing to <RcActivation>activation</RcActivation>. Add their directory yourself:

```sh
kubectl -n development patch workspaceenvironment node-manual --type merge \
  -p '{"spec":{"pathPrepend":["/opt/rc/envs/node-manual/bin"]}}'
```

This makes a new revision with the same volume and new activation. A manifest
written into `$RC_ENV_PREFIX`, such as a `.prototools` or a pixi project, is
declared as an overlay instead (see
[How a commit proposes an EnvSpec](../capture.md#how-a-commit-proposes-an-envspec)).

## Next steps {#next-steps}

- [Examples](README.md): the other examples.
- [Attach environments to a Workspace](../use.md#attach-environments-to-a-workspace): how Workspaces use Environments.
- [EnvSpec reference](../../../reference/envspec.md): every field of the file.
