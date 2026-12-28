<script setup lang="ts">
import VariantTab from '../../../../../.vitepress/components/environments/VariantTab.vue'
import VariantTabs from '../../../../../.vitepress/components/environments/VariantTabs.vue'
</script>

# A PyTorch environment {#example-pytorch}

Build a shared <TechPython /> and <TechPyTorch /> <RcPrefixEnvironment /> for either CPU-only notebooks or NVIDIA GPU training <RcWorkspace>Workspaces</RcWorkspace>. Python packages in `rc` install through a `pixi` overlay (there is no `uv` or `pip` overlay kind); pulling PyTorch from conda-forge bundles the CUDA libraries directly, so the <RcRunnerImage>runner image</RcRunnerImage> needs no pre-installed CUDA toolkit.

## Prerequisites {#prerequisites}

<Prerequisites check="rcctl -n <namespace> env list
kubectl get storageclass
kubectl get nodes -o custom-columns='NAME:.metadata.name,GPU:.status.allocatable.nvidia\.com/gpu'">
<Prerequisite title="rcctl reaches the namespace" command="rcctl -n <namespace> env list">

Ensure <Rcctl /> is installed and your kubeconfig points at the target cluster. See [Command Line Interface](../../cli/README.md#install).

</Prerequisite>
<Prerequisite title="A StorageClass that can clone volumes" command="kubectl get storageclass">

Use a <KubernetesStorageClass /> backed by a <KubernetesCSI>CSI driver</KubernetesCSI> that supports <KubernetesCSIVolumeClone>volume cloning</KubernetesCSIVolumeClone> (pass it via `--storage-class` or set it as default; Kind's `standard` class cannot clone). See [StorageClass requirements](../../operate/storage-volumes.md#storageclass-requirements).

</Prerequisite>
<Prerequisite title="Build Pods can reach the package sources">

Each <RcEnvironmentBuild>environment build</RcEnvironmentBuild> downloads conda-forge packages declared in the <RcEnvSpec /> from inside the cluster.

</Prerequisite>
<Prerequisite title="A GPU node, for the GPU variant" command="kubectl get nodes -o custom-columns='NAME:.metadata.name,GPU:.status.allocatable.nvidia\.com/gpu'">

At least one <KubernetesNode>node</KubernetesNode> must advertise allocatable `nvidia.com/gpu` (skip this for CPU-only Workspaces). See [GPUs](../../deploy/features/gpu.md).

</Prerequisite>
</Prerequisites>

## Steps {#steps}

1. Write the <RcEnvSpec /> for your target hardware:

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

2. Create and build the <RcWorkspaceEnvironment>Environment</RcWorkspaceEnvironment> (size the volume generously for CUDA builds of <TechPyTorch />, which span several GiB):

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

   The overlay installs into `/opt/rc/envs/<name>/python`, and <RcActivation>activation</RcActivation> puts the pixi environment's `bin` directory on `PATH` while exporting `CONDA_PREFIX`.

3. Attach the environment as default (pass `--gpu` for the CUDA variant; see [GPUs](../../deploy/features/gpu.md)):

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

4. Verify that PyTorch imports cleanly and—on a GPU <RcWorkspace />—detects CUDA:

   ```sh
   rcctl -n development exec train -- nvidia-smi
   rcctl -n development exec train -- python -c "import torch; print(torch.__version__, torch.cuda.is_available())"
   ```

   Expect `True` on `train`. For the CPU variant, run the `python` check in `notebook` and expect `False`.

Caveats:

- **Driver compatibility:** The NVIDIA driver on the <KubernetesNode>node</KubernetesNode> must support the CUDA version pinned by `cuda-version` (check `CUDA Version` in the `nvidia-smi` header). `rc` does not enforce this yet (`platform.cudaDriverMin` is rejected in the current release). If `torch.cuda.is_available()` returns `False`, confirm the Workspace requested `--gpu`, uses `torch-cuda`, and lands on a node with a compatible driver.
- **Runtime class:** <TechGvisor /> and <TechKata /> require their own GPU configuration. See [Match the runtime](../../deploy/features/gpu.md#match-the-runtime).
- **Storage and rebuilds:** Each <RcEnvironmentRevision>revision</RcEnvironmentRevision> retains only the installed environment—not pixi's download cache—so rebuilds re-download packages. Each Workspace mounts a <KubernetesCSIVolumeClone>volume clone</KubernetesCSIVolumeClone> of that revision.
- **Reproducible builds:** Without `pixi.lock`, every build resolves the latest matching versions. Run `pixi lock` locally and include `pixi.lock` under `files`; keep `platforms` minimal because an overlay's `files` are capped at 192 KiB.
- **Read-only Prefix:** Prefix directories are read-only in Workspaces, so `pip install` into the environment fails. Add new dependencies to `pixi.toml` (or `[pypi-dependencies]` for PyPI packages) and rebuild. Runtime caches such as `~/.cache/torch` write to the writable home volume.

## Next steps {#next-steps}

- [Examples](README.md): the other environment recipes.
- [Attach environments to a Workspace](../use.md#attach-environments-to-a-workspace): how Workspaces mount and activate Environments.
- [EnvSpec reference](../../../reference/envspec.md): full schema for every field.
