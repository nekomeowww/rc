# Node.js and Python in one Workspace {#example-nodejs-and-python}

When a project mixes a <TechPython /> backend with <TechNodejs /> frontend tooling, mount both as separate <RcPrefixEnvironment>Prefix environments</RcPrefixEnvironment> in a single <RcWorkspace />. Shells activate Python by default, and <RcEnva /> switches to Node.js whenever you need it.

## Prerequisites {#prerequisites}

<Prerequisites check="rcctl -n <namespace> env list
kubectl get storageclass">
<Prerequisite title="rcctl reaches the namespace" command="rcctl -n <namespace> env list">

Ensure <Rcctl /> is installed and your kubeconfig points at the target cluster. See [Command Line Interface](../../cli/README.md#install).

</Prerequisite>
<Prerequisite title="A StorageClass that can clone volumes" command="kubectl get storageclass">

Use a <KubernetesStorageClass /> backed by a <KubernetesCSI>CSI driver</KubernetesCSI> that supports <KubernetesCSIVolumeClone>volume cloning</KubernetesCSIVolumeClone> (pass it via `--storage-class` or set it as default; Kind's `standard` class cannot clone). See [StorageClass requirements](../../operate/storage-volumes.md#storageclass-requirements).

</Prerequisite>
<Prerequisite title="Build Pods can reach the package sources">

Each <RcEnvironmentBuild>environment build</RcEnvironmentBuild> downloads what the <RcEnvSpec /> declares (such as conda-forge packages or tool releases) from inside the cluster.

</Prerequisite>
</Prerequisites>

## Steps {#steps}

1. Build the `py` environment first by following [Build an environment from an EnvSpec](../build.md#build-an-environment-from-an-envspec).

2. Create a `node` <RcPrefixEnvironment /> and build it from a `proto` overlay:

   ```yaml
   # node.envspec.yaml
   schemaVersion: envspec/v1
   platform:
     arch: amd64
   base:
     image: ghcr.io/nekomeowww/rc/runner:<version>
   overlays:
     - name: node
       kind: proto
       files:
         .prototools: |
           node = "22.12.0"
   runtime:
     env:
       NODE_ENV:
         type: literal
         value: development
   ```

   ```sh
   rcctl -n development env create node --scope Prefix
   rcctl -n development env build node --file node.envspec.yaml --wait
   ```

   The overlay installs <TechNodejs /> under `/opt/rc/envs/node/node`, and <RcActivation>activation</RcActivation> adds its `bin` directories to `PATH` while exporting `PROTO_HOME` and `NODE_ENV`.

3. Create a <RcWorkspace /> attaching both environments with `py` as the default (append `--env dev` if you also want the <RcHomeEnvironment /> from [Interactive Setup](../capture.md)):

   ```sh
   rcctl -n development workspace create polyglot \
     --env py --env node --default-env py \
     --image ghcr.io/nekomeowww/rc/runner:<version> \
     --storage-class csi-hostpath-sc
   ```

4. Open a shell and switch between environments with <RcEnva />:

   ```sh
   rcctl -n development exec -it polyglot -- bash
   ```

   ```sh
   enva list              # "* py" and "  node"
   python --version       # Python 3.12.x from py
   enva shell node        # enter a subshell with node active
   node --version         # v22.12.0 from node
   echo "$RC_ENV_PREFIX"  # /opt/rc/envs/node
   exit                   # leave the node subshell, back to py
   ```

   Commands started without an interactive shell run with `py` active. Wrap a one-off command with `enva run` to execute it under `node`:

   ```sh
   rcctl -n development exec polyglot -- enva run node -- npm --version
   ```

## Next steps {#next-steps}

- [Examples](README.md): the other environment recipes.
- [Attach environments to a Workspace](../use.md#attach-environments-to-a-workspace): how Workspaces mount and activate Environments.
- [EnvSpec reference](../../../reference/envspec.md): full schema for every field.
