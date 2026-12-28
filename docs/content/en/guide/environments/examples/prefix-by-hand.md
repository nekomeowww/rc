# Fill a Prefix environment by hand {#fill-a-prefix-environment-by-hand}

When a toolchain ships only as a prebuilt archive—outside `proto`, `mise`, or `pixi`—you can unpack it directly into a <RcPrefixEnvironment /> inside an interactive edit session and register its `PATH` manually.

## Prerequisites {#prerequisites}

<Prerequisites check="rcctl -n <namespace> env list
kubectl -n <namespace> get workspaceenvironments
kubectl -n <namespace> auth can-i patch workspaceenvironments.workspaces.rc.ayaka.io">
<Prerequisite title="rcctl reaches the namespace" command="rcctl -n <namespace> env list">

Ensure <Rcctl /> is installed and your kubeconfig points at the target cluster. See [Command Line Interface](../../cli/README.md#install).

</Prerequisite>
<Prerequisite title="A Prefix environment to fill" command="kubectl -n <namespace> get workspaceenvironments">

Confirm `Scope` is `Prefix`. Create one with `rcctl env create NAME --scope Prefix` as shown in [Create and Build Environments](../../environments/build.md#create-an-environment).

</Prerequisite>
<Prerequisite title="You may edit Environments" command="kubectl -n <namespace> auth can-i patch workspaceenvironments.workspaces.rc.ayaka.io">

Expect `yes`—the final step patches `spec.pathPrepend`.

</Prerequisite>
</Prerequisites>

## Steps {#steps}

1. Create a <RcPrefixEnvironment /> (for example `node-manual`), open its <RcEnvironmentDraft>draft</RcEnvironmentDraft> with `rcctl env edit node-manual`, and unpack the archive into `$RC_ENV_PREFIX`:

   ```sh
   curl -fsSL https://nodejs.org/dist/v22.12.0/node-v22.12.0-linux-x64.tar.xz | tar -xJ -C "$RC_ENV_PREFIX" --strip-components=1
   ```

2. Commit the draft with `rcctl env commit node-manual`, then register its `bin` directory in `spec.pathPrepend`:

   ```sh
   kubectl -n development patch workspaceenvironment node-manual --type merge \
     -p '{"spec":{"pathPrepend":["/opt/rc/envs/node-manual/bin"]}}'
   ```

   - Because no manifest declares these unpacked files, `rcctl env commit` marks them as snapshot-only: <RcWorkspace>Workspaces</RcWorkspace> receive the files from the <RcEnvironmentRevision>revision</RcEnvironmentRevision>'s volume, but <RcActivation>activation</RcActivation> adds nothing to `PATH` automatically.
   - Patching `spec.pathPrepend` creates a new revision that reuses the same volume with updated activation.
   - By contrast, manifest files written into `$RC_ENV_PREFIX` (such as `.prototools` or a pixi project) are detected and proposed as overlays instead (see [How a commit proposes an EnvSpec](../capture.md#how-a-commit-proposes-an-envspec)).

## Next steps {#next-steps}

- [Examples](README.md): the other environment recipes.
- [Attach environments to a Workspace](../use.md#attach-environments-to-a-workspace): how Workspaces mount and activate Environments.
- [EnvSpec reference](../../../reference/envspec.md): full schema for every field.
