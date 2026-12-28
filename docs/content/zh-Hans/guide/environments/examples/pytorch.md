<script setup lang="ts">
import VariantTab from '../../../../../.vitepress/components/environments/VariantTab.vue'
import VariantTabs from '../../../../../.vitepress/components/environments/VariantTabs.vue'
</script>

# PyTorch 环境 {#example-pytorch}

目标：一个包含 <TechPython /> 和 <TechPyTorch /> 的 `torch` <RcPrefixEnvironment>Prefix 环境</RcPrefixEnvironment>，供只用 CPU 的 <RcWorkspace /> 或带 NVIDIA GPU 的 Workspace 使用。

rc 通过 `pixi` overlay 安装 Python 软件包，没有 `uv` 或 `pip` 类型的 overlay。下面的 overlay 从 conda-forge 获取 PyTorch，conda-forge 同时提供 CUDA 库，所以 <RcRunnerImage>runner 镜像</RcRunnerImage>不需要 CUDA 工具包。

## 前提条件 {#prerequisites}

<Prerequisites check="rcctl -n <namespace> env list
kubectl get storageclass
kubectl get nodes -o custom-columns='NAME:.metadata.name,GPU:.status.allocatable.nvidia\.com/gpu'">
<Prerequisite title="rcctl 能访问命名空间" command="rcctl -n <namespace> env list">

已安装 `rcctl`，且 kubeconfig 指向该集群。见[命令行界面](../../cli/README.md#install)。

</Prerequisite>
<Prerequisite title="能克隆卷的 StorageClass" command="kubectl get storageclass">

它必须由 <KubernetesCSI>CSI 驱动</KubernetesCSI>提供。用 `--storage-class` 指定，或把它设为默认。Kind 的 `standard` 类不能克隆卷。见[StorageClass 要求](../../operate/storage-volumes.md#storageclass-requirements)。

</Prerequisite>
<Prerequisite title="Build Pod 能访问软件包来源">

Build（构建）会在集群内下载 <RcEnvSpec /> 中列出的内容，例如 conda-forge 软件包或工具发行版。

</Prerequisite>
<Prerequisite title="GPU 节点（仅 GPU 版本需要）" command="kubectl get nodes -o custom-columns='NAME:.metadata.name,GPU:.status.allocatable.nvidia\.com/gpu'">

至少一个<KubernetesNode>节点</KubernetesNode>列出可分配的 `nvidia.com/gpu`。只用 CPU 的 Workspace 可以跳过。见 [GPU](../../deploy/features/gpu.md)。

</Prerequisite>
</Prerequisites>

## 步骤 {#steps}

1. 编写 <RcEnvSpec />。选择你需要的版本：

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

2. 创建并构建<RcWorkspaceEnvironment>环境</RcWorkspaceEnvironment>。CUDA 版 <TechPyTorch /> 会占用数 GiB，所以给卷留出空间：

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

   overlay 安装到 `/opt/rc/envs/<name>/python`。它的 <RcActivation>Activation</RcActivation>（激活）会把 pixi 环境的 `bin` 放到 `PATH` 中，并设置 `CONDA_PREFIX`。

3. 把它挂接为默认环境。对于 GPU 版本，用 `--gpu` 申请 GPU（参见 [GPU](../../deploy/features/gpu.md)）：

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

4. 检查 PyTorch 能否加载，以及在 GPU <RcWorkspace /> 中能否看到 GPU：

   ```sh
   rcctl -n development exec train -- nvidia-smi
   rcctl -n development exec train -- python -c "import torch; print(torch.__version__, torch.cuda.is_available())"
   ```

   在 GPU Workspace 中，最后一行以 `True` 结尾。在 CPU Workspace 中，请在 `notebook` 里运行这条 `python` 命令，它会输出 `False`。

注意事项：

- **驱动。** <KubernetesNode>节点</KubernetesNode>上的 NVIDIA 驱动必须支持 `cuda-version` 固定的 CUDA 版本。`nvidia-smi` 输出头部的 `CUDA Version` 是驱动支持的最高版本。rc 不检查这一点：当前修订版本会拒绝 `platform.cudaDriverMin`。如果 `torch.cuda.is_available()` 输出 `False`，请检查 Workspace 是否申请了 GPU、是否使用了 CUDA 版本，以及驱动是否足够新。
- **运行时类。** <TechGvisor /> 和 <TechKata /> 需要各自的 GPU 支持。参见[匹配运行时](../../deploy/features/gpu.md#match-the-runtime)。
- **大小和下载。** <RcEnvironmentRevision>Revision</RcEnvironmentRevision>（修订版本）只保留安装好的环境，不保留 pixi 的下载缓存，所以每次 Build（构建）都会重新下载软件包。每个 Workspace 都会得到卷的一个<KubernetesCSIVolumeClone>克隆</KubernetesCSIVolumeClone>。
- **可重复的 Build。** 没有 `pixi.lock` 时，每次 Build 都会解析出最新版本。请在本地运行 `pixi lock`，并把 `pixi.lock` 加到 `files` 下。一个 overlay 的文件最多 192 KiB，所以 `platforms` 只保留你用到的平台。
- **只读。** Prefix 目录在 Workspace 中是只读的，所以向它 `pip install` 会失败。请把软件包加到 `pixi.toml` 中（PyPI 软件包加到 `[pypi-dependencies]`），然后重新构建。PyTorch 自己的缓存（例如下载到 `~/.cache/torch` 的权重）写入可写的 home。

## 下一步 {#next-steps}

- [示例](README.md)：其他示例。
- [把环境挂接到 Workspace](../use.md#attach-environments-to-a-workspace)：Workspace 如何使用环境。
- [EnvSpec 参考](../../../reference/envspec.md)：文件的每个字段。
