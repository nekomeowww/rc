# Create and Build Environments

Once you have an <RcEnvSpec /> checked into <TechGit />, turning it into a
shared <RcWorkspaceEnvironment>Environment</RcWorkspaceEnvironment> takes two
commands: create the resource with `rcctl env create`, then build a
ready-to-clone <RcEnvironmentRevision>revision</RcEnvironmentRevision> with
`rcctl env build`.

Below, we create an Environment, build a shared <TechPython /> data-science
toolchain from an EnvSpec, look at how rebuilds and retries behave, and show how
to capture OS-level packages when a volume alone is not enough.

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

`rcctl env create` initializes an Environment with a blank <RcEnvironmentRevision>revision</RcEnvironmentRevision> 1,
ready to populate with either `rcctl env build` or `rcctl env edit`:

```sh
# A Home environment
rcctl -n development env create dev \
  --image ghcr.io/nekomeowww/rc/runner:<version> \
  --storage-class csi-hostpath-sc

# A Prefix environment
rcctl -n development env create py --scope Prefix
```

Any flag you omit falls back to a sensible default:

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

Pass `--path-prepend` and `--shell-hook` to attach extra activation entries to
every future revision:

```sh
rcctl -n development env create py --scope Prefix \
  --path-prepend /opt/rc/envs/py/bin \
  --shell-hook greet=./greet.sh
```

For GitOps workflows, you can declare the same resource as a YAML manifest:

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

Suppose you want a shared <TechPython /> 3.12 toolchain with NumPy and pandas
that any <RcWorkspace /> can mount, tracked declaratively in <TechGit />.
Because overlays install under `/opt/rc/envs`, this must be a <RcPrefixEnvironment />—a <RcHomeEnvironment />
rejects overlays with `OverlaysNeedPrefix` (see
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

   Without a `pixi.lock`, each build resolves the newest matching versions. For
   bit-for-bit reproducible builds, run `pixi lock` locally and include the
   lockfile under `files` as `pixi.lock` so builds install with `--locked`.

3. Build it and wait for completion:

   ```sh
   rcctl -n development env build py --file py.envspec.yaml --wait
   ```

   - `env build` saves the file into the <KubernetesConfigMap /> `py-envspec`,
     points `spec.envSpec` at it, and streams step progress until
     `Built revision 2 of py` (with `--wait`, a build error exits non-zero).
   - The overlay installs into `/opt/rc/envs/py/python`, and its <RcActivation>activation</RcActivation>
     automatically puts the pixi `bin` directory on `PATH` along with variables
     like `CONDA_PREFIX`.

4. Attach it to a Workspace as the default environment and test it:

   ```sh
   rcctl -n development workspace create ds \
     --env py --default-env py \
     --image ghcr.io/nekomeowww/rc/runner:<version> \
     --storage-class csi-hostpath-sc

   rcctl -n development exec ds -- python -c 'import sys, numpy, pandas; print(sys.version)'
   ```

### How builds behave {#how-builds-behave}

- **`Ready` waits for the first build.** Once `spec.envSpec` is set, the
  environment stays `Ready: False` (`AwaitingBuild` while running, or the build
  failure reason) until the first build succeeds, preventing any <RcWorkspace />
  from accidentally cloning the blank <RcEnvironmentRevision>revision</RcEnvironmentRevision>.
- **Only changed EnvSpecs trigger a build.** Re-submitting the EnvSpec that the
  current revision already built is a no-op; edit `py.envspec.yaml` first to
  start a new build.
- **Failed rebuilds preserve the last good revision.** If a later build fails,
  the previous revision stays active and `Ready` remains `True` so new
  Workspaces keep working. Only the `Built` condition reports the failure, and
  existing Workspaces like `ds` remain on their pinned revision.
- **Automatic and manual retries.** Transient failures (broken downloads, reset
  connections, DNS glitches) retry automatically up to three attempts, spaced
  30 seconds and then 2 minutes apart (reported in `Built`). You can also retry
  manually by re-running `env build` with the same file or running
  `rcctl env build py --retry`.
- **Logs stay available until the next build.** Inspect or stream the build <KubernetesPod />
  logs:

  ```sh
  rcctl -n development env logs py
  rcctl -n development env logs py --follow
  ```

- **Every build starts from blank storage.** Files that only existed in a
  committed <RcEnvironmentDraft>draft</RcEnvironmentDraft> are not carried over
  (noted in the `Built` condition).

You can also build the exact same pixi overlay interactively: run
`rcctl env edit py`, install pixi if needed, and run `pixi init` and
`pixi add python=3.12 numpy pandas` inside `$RC_ENV_PREFIX`. Committing detects
the `pixi.toml` and `pixi.lock` and declares the overlay for you.

## Add system packages {#add-system-packages}

Packages installed into the root filesystem (for example via
`sudo apt-get install -y jq`) are neither tracked by interactive commits nor
stored in the home volume. To keep OS-level packages in a <TechLinux /> <RcHomeEnvironment />:

1. Configure `spec.distribution.image` on the Environment so `rc` has a target
   image to capture system changes into (see
   [Capture system changes into an image](../../reference/envspec.md#capture-system-changes-into-an-image)).
2. Declare the packages under `system.packages`—either in your <RcEnvSpec />
   file or during `rcctl env commit --edit`:

   ```yaml
   system:
       packageManager: apt
       packages:
           - jq
   ```

When a <RcEnvironmentCommit>commit</RcEnvironmentCommit> or <RcEnvironmentBuild>build</RcEnvironmentBuild>
changes `system`, `rc` captures the root filesystem updates into a new image
first and records that image on the resulting <RcEnvironmentRevision>revision</RcEnvironmentRevision>.

> [!IMPORTANT]
> Without `spec.distribution.image`, the commit review warns, the Environment's
> `SystemChangesNeedImage` condition flips to `True`, and Linux
> Existing and new <RcWorkspace>Workspaces</RcWorkspace> refuse the revision with
> `SystemReplayUnavailable`. A <RcPrefixEnvironment /> never applies a `system`
> section.

## Next steps {#next-steps}

- [Interactive Setup](capture.md): make a revision by hand instead of from a file.
- [Attach environments to a Workspace](use.md#attach-environments-to-a-workspace): use the Environment.
- [Examples](examples/README.md): complete EnvSpecs to start from.
- [EnvSpec reference](../../reference/envspec.md): every field of the file.
- [`rcctl env build`](../../reference/cli/rcctl.md#rcctl-env-build) and [`rcctl env create`](../../reference/cli/rcctl.md#rcctl-env-create): every flag.
