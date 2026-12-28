<script setup lang="ts">
import VariantTab from '../../../../../.vitepress/components/environments/VariantTab.vue'
import VariantTabs from '../../../../../.vitepress/components/environments/VariantTabs.vue'
</script>

# A PyTorch environment {#example-pytorch}

Goal: a `torch` <RcPrefixEnvironment /> with <TechPython /> and <TechPyTorch />, for
CPU-only <RcWorkspace>Workspaces</RcWorkspace> or for Workspaces with an NVIDIA GPU.

rc installs Python packages through a `pixi` overlay. There is no `uv` or
`pip` overlay kind. The overlay below takes PyTorch from conda-forge, which
also ships the CUDA libraries, so the <RcRunnerImage>runner image</RcRunnerImage> does not need a CUDA
toolkit.

## Prerequisites {#prerequisites}

<Prerequisites check="rcctl -n <namespace> env list
kubectl get storageclass
kubectl get nodes -o custom-columns='NAME:.metadata.name,GPU:.status.allocatable.nvidia\.com/gpu'">
<Prerequisite title="rcctl reaches the namespace" command="rcctl -n <namespace> env list">

`rcctl` is installed and your kubeconfig points at the cluster. See [Command Line Interface](../../cli/README.md#install).

</Prerequisite>
<Prerequisite title="A StorageClass that can clone volumes" command="kubectl get storageclass">

A <KubernetesCSI>CSI driver</KubernetesCSI> must provision it. Pass it with `--storage-class`, or make it the default. Kind's `standard` class cannot clone. See [StorageClass requirements](../../operate/storage-volumes.md#storageclass-requirements).

</Prerequisite>
<Prerequisite title="Build Pods can reach the package sources">

A build downloads what the <RcEnvSpec /> names, such as conda-forge packages or tool releases, from inside the cluster.

</Prerequisite>
<Prerequisite title="A GPU node, for the GPU variant" command="kubectl get nodes -o custom-columns='NAME:.metadata.name,GPU:.status.allocatable.nvidia\.com/gpu'">

At least one <KubernetesNode>node</KubernetesNode> lists allocatable `nvidia.com/gpu`. Skip this for CPU-only Workspaces. See [GPUs](../../deploy/features/gpu.md).

</Prerequisite>
</Prerequisites>

## Steps {#steps}

1. Write the <RcEnvSpec />. Pick the variant you need:

   <VariantTabs :labels="['CPU', 'GPU (CUDA)']" group="torch">
   <VariantTab label="CPU">

   ```yaml
   # torch.envspec.yaml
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
           name = "torch"
           channels = ["conda-forge"]
           platforms = ["linux-64"]

           [dependencies]
           python = "3.12.*"
           pytorch-cpu = "*"
           numpy = "*"
   ```

   </VariantTab>
   <VariantTab label="GPU (CUDA)">

   ```yaml
   # torch-cuda.envspec.yaml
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
           name = "torch-cuda"
           channels = ["conda-forge"]
           platforms = ["linux-64"]

           # The build Pod has no GPU. This tells pixi to resolve
           # the CUDA builds anyway.
           [system-requirements]
           cuda = "12"

           [dependencies]
           python = "3.12.*"
           pytorch-gpu = "*"
           cuda-version = "12.*"
           numpy = "*"
   ```

   </VariantTab>
   </VariantTabs>

2. Create and build the <RcWorkspaceEnvironment>Environment</RcWorkspaceEnvironment>. A CUDA build of <TechPyTorch /> takes several
   GiB, so give the volume room:

   <VariantTabs :labels="['CPU', 'GPU (CUDA)']" group="torch">
   <VariantTab label="CPU">

   ```sh
   rcctl -n development env create torch --scope Prefix \
     --storage-class csi-hostpath-sc --size 20Gi
   rcctl -n development env build torch --file torch.envspec.yaml --wait
   ```

   </VariantTab>
   <VariantTab label="GPU (CUDA)">

   ```sh
   rcctl -n development env create torch-cuda --scope Prefix \
     --storage-class csi-hostpath-sc --size 40Gi
   rcctl -n development env build torch-cuda --file torch-cuda.envspec.yaml --wait
   ```

   </VariantTab>
   </VariantTabs>

   The overlay installs into `/opt/rc/envs/<name>/python`. Its <RcActivation>activation</RcActivation> puts
   the pixi environment's `bin` on `PATH` and sets `CONDA_PREFIX`.

3. Attach it as the default environment. For the GPU variant, ask for a GPU
   with `--gpu` (see [GPUs](../../deploy/features/gpu.md)):

   <VariantTabs :labels="['CPU', 'GPU (CUDA)']" group="torch">
   <VariantTab label="CPU">

   ```sh
   rcctl -n development workspace create notebook \
     --env torch --default-env torch \
     --image ghcr.io/nekomeowww/rc/runner:<version> \
     --storage-class csi-hostpath-sc
   ```

   </VariantTab>
   <VariantTab label="GPU (CUDA)">

   ```sh
   rcctl -n development workspace create train \
     --env torch-cuda --default-env torch-cuda --gpu 1 \
     --image ghcr.io/nekomeowww/rc/runner:<version> \
     --storage-class csi-hostpath-sc
   ```

   </VariantTab>
   </VariantTabs>

4. Check that PyTorch loads and, on a GPU <RcWorkspace />, sees the GPU:

   ```sh
   rcctl -n development exec train -- nvidia-smi
   rcctl -n development exec train -- python -c "import torch; print(torch.__version__, torch.cuda.is_available())"
   ```

   On the GPU Workspace the last line ends with `True`. On a CPU Workspace,
   run the `python` command in `notebook`. It prints `False`.

Caveats:

- **Driver.** The NVIDIA driver on the <KubernetesNode>node</KubernetesNode> must support the CUDA version
  that `cuda-version` pins. The `CUDA Version` in the header of `nvidia-smi`
  is the newest one the driver supports. rc does not check this:
  `platform.cudaDriverMin` is rejected at this revision. If
  `torch.cuda.is_available()` prints `False`, check that the Workspace asked
  for a GPU, that it uses the CUDA variant, and that the driver is new enough.
- **Runtime class.** <TechGvisor /> and <TechKata /> need their own GPU support. See
  [Match the runtime](../../deploy/features/gpu.md#match-the-runtime).
- **Size and downloads.** The <RcEnvironmentRevision>revision</RcEnvironmentRevision> keeps only the installed environment,
  not pixi's download cache, so each build downloads the packages again.
  Every Workspace gets a <KubernetesCSIVolumeClone>clone</KubernetesCSIVolumeClone> of the volume.
- **Repeatable builds.** Without a `pixi.lock`, each build resolves the newest
  versions. Run `pixi lock` locally and add `pixi.lock` under `files`. An
  overlay's files can hold at most 192 KiB, so keep `platforms` to the ones
  you use.
- **Read-only.** The Prefix directory is read-only in Workspaces, so
  `pip install` into it fails. Add packages to `pixi.toml`, or to
  `[pypi-dependencies]` for PyPI packages, and build again. PyTorch's own
  caches, such as downloaded weights in `~/.cache/torch`, go to the writable
  home.

## Next steps {#next-steps}

- [Examples](README.md): the other examples.
- [Attach environments to a Workspace](../use.md#attach-environments-to-a-workspace): how Workspaces use Environments.
- [EnvSpec reference](../../../reference/envspec.md): every field of the file.
