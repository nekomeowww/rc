# Create and Build Environments

Create an <RcWorkspaceEnvironment>Environment</RcWorkspaceEnvironment> with `rcctl env create`, then fill it from an <RcEnvSpec />
file with `rcctl env build`. This page also shows how builds behave and how to
keep system packages.

## Prerequisites {#prerequisites}

<Prerequisites check="kubectl get crd workspaceenvironments.workspaces.rc.ayaka.io
rcctl -n <namespace> env list
kubectl get storageclass
kubectl -n <namespace> auth can-i create workspaceenvironments.workspaces.rc.ayaka.io">
<Prerequisite title="rc is installed" command="kubectl get crd workspaceenvironments.workspaces.rc.ayaka.io">

The <RcWorkspaceEnvironment>Environment</RcWorkspaceEnvironment> <KubernetesCRD /> comes with rc. See [Installation](../deploy/installation.md).

</Prerequisite>
<Prerequisite title="rcctl reaches the namespace" command="rcctl -n <namespace> env list">

`rcctl` is installed and your kubeconfig points at the cluster. See [Command Line Interface](../cli/README.md#install).

</Prerequisite>
<Prerequisite title="A StorageClass that can clone volumes" command="kubectl get storageclass">

A <KubernetesCSI>CSI driver</KubernetesCSI> must provision it. Pass it with `--storage-class`, or make it the default. Kind's `standard` class cannot clone. See [StorageClass requirements](../operate/storage-volumes.md#storageclass-requirements).

</Prerequisite>
<Prerequisite title="You may create Environments" command="kubectl -n <namespace> auth can-i create workspaceenvironments.workspaces.rc.ayaka.io">

The command prints `yes`.

</Prerequisite>
<Prerequisite title="Build Pods can reach the package sources">

A build downloads what the EnvSpec names, such as conda-forge packages or tool releases, from inside the cluster.

</Prerequisite>
</Prerequisites>

## Create an environment {#create-an-environment}

`rcctl env create` makes an environment with a blank <RcEnvironmentRevision>revision</RcEnvironmentRevision> 1.
Without an <RcEnvSpec />, you fill it with `rcctl env edit` or `rcctl env build`.

```sh
# A Home environment
rcctl -n development env create dev \
  --image ghcr.io/nekomeowww/rc/runner:<version> \
  --storage-class csi-hostpath-sc

# A Prefix environment
rcctl -n development env create py --scope Prefix
```

`env create` defaults what it can:

| Flag | Default | Meaning |
| --- | --- | --- |
| `--scope` | `Home` | `Home` or `Prefix`. A <RcPrefixEnvironment /> keeps its writes under `/opt/rc/envs/NAME`. |
| `--image` | the controller's <RcRunnerImage>runner image</RcRunnerImage> for the environment's OS | The runner image of the editor and build <KubernetesPod>Pods</KubernetesPod>, which new <RcWorkspace>Workspaces</RcWorkspace> copy |
| `--storage-class` | the cluster's default <KubernetesStorageClass />, when a <KubernetesCSI>CSI driver</KubernetesCSI> provisions it | Must be able to clone volumes. Without a usable default, the command fails and names the StorageClasses a CSI driver provisions. |
| `--size` | `20Gi` | Size of the environment's volume |
| `--os` | `linux` | `linux`, `windows`, or `darwin` |
| `--volume-mode` | the cluster policy | `Filesystem` or `Block` |
| `--editor-idle-timeout` | `10m` | Suspend an idle editor Pod after this time. Zero disables it. |
| `--path-prepend` | none | A directory to put in front of `PATH` on <RcActivation>activation</RcActivation>. Repeatable. |
| `--shell-hook NAME=FILE` | none | A shell script, read from `FILE`, that activation sources. Repeatable. |

`--path-prepend` and `--shell-hook` add to the activation of each new revision:

```sh
rcctl -n development env create py --scope Prefix \
  --path-prepend /opt/rc/envs/py/bin \
  --shell-hook greet=./greet.sh
```

You can also create an environment from a manifest, for example with GitOps:

```yaml
apiVersion: workspaces.rc.ayaka.io/v1alpha1
kind: WorkspaceEnvironment
metadata:
  name: py
  namespace: development
spec:
  scope: Prefix
  image: ghcr.io/nekomeowww/rc/runner:<version>
  storage:
    storageClassName: csi-hostpath-sc
    size: 10Gi
```

## Build an environment from an EnvSpec {#build-an-environment-from-an-envspec}

Goal: an environment with <TechPython /> 3.12, NumPy, and pandas that any <RcWorkspace />
can use, defined by a file you can keep in <TechGit />.

The environment uses a pixi overlay. An overlay is installed under
`/opt/rc/envs`, so this environment must be a <RcPrefixEnvironment />.
A <RcHomeEnvironment /> rejects overlays with reason `OverlaysNeedPrefix` (see
[overlays](../../reference/envspec.md#overlays)).

1. Create the Prefix environment:

   ```sh
   rcctl -n development env create py --scope Prefix \
     --image ghcr.io/nekomeowww/rc/runner:<version> \
     --storage-class csi-hostpath-sc \
     --size 10Gi
   ```

2. Write the <RcEnvSpec />:

   ```yaml
   # py.envspec.yaml
   schemaVersion: envspec/v1
   platform:
     arch: amd64
   base:
     image: ghcr.io/nekomeowww/rc/runner:<version>
   overlays:
     - name: python
       kind: pixi
       files:
         pixi.toml: |
           [workspace]
           name = "py"
           channels = ["conda-forge"]
           platforms = ["linux-64", "linux-aarch64"]

           [dependencies]
           python = "3.12.*"
           numpy = "*"
           pandas = "*"
   ```

   This file has no `pixi.lock`, so every build resolves the newest matching
   versions. For builds that always give the same versions, run `pixi lock`
   locally and add the lockfile under `files` as `pixi.lock`. Builds then
   install with `--locked`.

3. Build it and wait:

   ```sh
   rcctl -n development env build py --file py.envspec.yaml --wait
   ```

   `env build` stores the file in the <KubernetesConfigMap /> `py-envspec`, points
   `spec.envSpec` at it, and prints each step as it finishes, ending with a
   line such as `Built revision 2 of py`. With `--wait`, the command fails
   when the build fails. The build installs the overlay at
   `/opt/rc/envs/py/python` and records its <RcActivation>activation</RcActivation>: the pixi
   environment's `bin` directory on `PATH`, plus variables such as
   `CONDA_PREFIX`.

4. Use it in a Workspace as the default environment:

   ```sh
   rcctl -n development workspace create ds \
     --env py --default-env py \
     --image ghcr.io/nekomeowww/rc/runner:<version> \
     --storage-class csi-hostpath-sc

   rcctl -n development exec ds -- python -c 'import sys, numpy, pandas; print(sys.version)'
   ```

### How builds behave {#how-builds-behave}

- **Ready waits for the first build.** Once `spec.envSpec` is set, the
  environment is not `Ready` until its first build succeeds. An environment
  defined by an EnvSpec shows `Ready` `False` with reason `AwaitingBuild`
  while it runs, or the reason the build failed, so no <RcWorkspace /> can use the
  blank <RcEnvironmentRevision>revision</RcEnvironmentRevision> by mistake.
- **Only new content is built.** An EnvSpec the current revision already has
  is not built again. To change the environment, edit `py.envspec.yaml` and
  run `env build` again.
- **A failed rebuild keeps the last good revision.** If a rebuild fails, the
  previous revision stays current and the environment stays `Ready`, so new
  Workspaces keep getting it. Only the `Built` condition reports the failure.
  Existing Workspaces, such as `ds`, stay on the revision they pinned.
- **Retries.** After a failed build, `env build` with the same file builds it
  again, and `rcctl env build py --retry` does so without the file. A failure
  that looks transient, such as a broken download, a reset connection, or a
  name that did not resolve, is retried automatically, up to three attempts,
  30 seconds and then 2 minutes apart. The `Built` condition says when.
- **Logs.** The build <KubernetesPod /> is kept until the next build. Read its logs, or
  follow a running build:

  ```sh
  rcctl -n development env logs py
  rcctl -n development env logs py --follow
  ```

- **Blank storage.** A build replays into blank storage, so files that only a
  committed <RcEnvironmentDraft>draft</RcEnvironmentDraft> holds are not carried over. The `Built` condition says so.

You can also make the same environment by hand. In `rcctl env edit py`, run
`pixi init` and `pixi add python=3.12 numpy pandas` in `$RC_ENV_PREFIX`, with
a pixi you installed. The commit then declares a pixi overlay from the
`pixi.toml` and `pixi.lock` you made.

## Add system packages {#add-system-packages}

Packages installed into the root filesystem, for example with
`sudo apt-get install -y jq`, are not tracked, so a <RcEnvironmentCommit>commit</RcEnvironmentCommit> does not propose
them. A volume does not hold the root filesystem either. To keep system
packages in a <RcHomeEnvironment /> on <TechLinux />:

1. Set `spec.distribution.image` on the environment, so rc can capture the
   system part into an image (see
   [Capture system changes into an image](../../reference/envspec.md#capture-system-changes-into-an-image)).
2. Add the packages to `system.packages`, with `rcctl env commit --edit` or in
   an <RcEnvSpec /> file that you build:

   ```yaml
   system:
       packageManager: apt
       packages:
           - jq
   ```

A commit or build whose EnvSpec changes the system then captures the system
part into an image first, and the new <RcEnvironmentRevision>revision</RcEnvironmentRevision> records the image.

> [!IMPORTANT]
> Without `spec.distribution.image`, the review warns, the environment's
> `SystemChangesNeedImage` condition is `True`, and Linux <RcWorkspace>Workspaces</RcWorkspace> refuse
> the revision with reason `SystemReplayUnavailable`. A <RcPrefixEnvironment />
> never applies a `system` part.

## Next steps {#next-steps}

- [Interactive Setup](capture.md): make a revision by hand instead of from a file.
- [Attach environments to a Workspace](use.md#attach-environments-to-a-workspace): use the Environment.
- [Examples](examples/README.md): complete EnvSpecs to start from.
- [EnvSpec reference](../../reference/envspec.md): every field of the file.
- [`rcctl env build`](../../reference/cli/rcctl.md#rcctl-env-build) and [`rcctl env create`](../../reference/cli/rcctl.md#rcctl-env-create): every flag.
