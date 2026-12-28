# Node.js and Python in one Workspace {#example-nodejs-and-python}

Goal: one <RcWorkspace /> with a <TechPython /> environment and a <TechNodejs /> environment.
Shells start with Python, and you switch to Node.js when you need it.

## Prerequisites {#prerequisites}

<Prerequisites check="rcctl -n <namespace> env list
kubectl get storageclass">
<Prerequisite title="rcctl reaches the namespace" command="rcctl -n <namespace> env list">

`rcctl` is installed and your kubeconfig points at the cluster. See [Command Line Interface](../../cli/README.md#install).

</Prerequisite>
<Prerequisite title="A StorageClass that can clone volumes" command="kubectl get storageclass">

A <KubernetesCSI>CSI driver</KubernetesCSI> must provision it. Pass it with `--storage-class`, or make it the default. Kind's `standard` class cannot clone. See [StorageClass requirements](../../operate/storage-volumes.md#storageclass-requirements).

</Prerequisite>
<Prerequisite title="Build Pods can reach the package sources">

A build downloads what the <RcEnvSpec /> names, such as conda-forge packages or tool releases, from inside the cluster.

</Prerequisite>
</Prerequisites>

## Steps {#steps}

1. Create the `py` environment from
   [Build an environment from an EnvSpec](../build.md#build-an-environment-from-an-envspec).

2. Create a `node` <RcPrefixEnvironment /> and build it from a proto overlay:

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

   The overlay installs <TechNodejs /> under `/opt/rc/envs/node/node`. The <RcActivation>activation</RcActivation>
   puts its `bin` directories on `PATH` and sets `PROTO_HOME` and `NODE_ENV`.

3. Create a <RcWorkspace /> with both, <TechPython /> as the default. You can
   add your <RcHomeEnvironment /> from [Interactive Setup](../capture.md)
   with another `--env dev`:

   ```sh
   rcctl -n development workspace create polyglot \
     --env py --env node --default-env py \
     --image ghcr.io/nekomeowww/rc/runner:<version> \
     --storage-class csi-hostpath-sc
   ```

4. Switch in a shell:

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

   A command started without a shell runs with `py` active. To run one with
   `node`, use `enva run`:

   ```sh
   rcctl -n development exec polyglot -- enva run node -- npm --version
   ```

## Next steps {#next-steps}

- [Examples](README.md): the other examples.
- [Attach environments to a Workspace](../use.md#attach-environments-to-a-workspace): how Workspaces use Environments.
- [EnvSpec reference](../../../reference/envspec.md): every field of the file.
