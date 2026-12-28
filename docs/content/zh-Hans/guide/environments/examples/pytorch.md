<script setup lang="ts">
import VariantTab from '../../../../../.vitepress/components/environments/VariantTab.vue'
import VariantTabs from '../../../../../.vitepress/components/environments/VariantTabs.vue'
</script>

# PyTorch 环境 {#example-pytorch}

为纯 CPU 实验环境或 NVIDIA GPU 训练 <RcWorkspace /> 构建共享的 <TechPython /> + <TechPyTorch /> <RcPrefixEnvironment>Prefix 环境</RcPrefixEnvironment>；`rc` 通过 `pixi` overlay 安装 Python 依赖（暂不提供 `uv` 或 `pip` 类型的 overlay），从 conda-forge 拉取 PyTorch 时会一并携带 CUDA 库，因此 <RcRunnerImage>runner 镜像</RcRunnerImage>无需预装 CUDA 工具包。

## 前提条件 {#prerequisites}

<Prerequisites check="rcctl -n <namespace> env list
kubectl get storageclass
kubectl get nodes -o custom-columns='NAME:.metadata.name,GPU:.status.allocatable.nvidia\.com/gpu'">
<Prerequisite title="rcctl 能访问命名空间" command="rcctl -n <namespace> env list">

确认已安装 <Rcctl />，且 kubeconfig 指向目标集群（安装见[命令行界面](../../cli/README.md#install)）。

</Prerequisite>
<Prerequisite title="支持克隆卷的 StorageClass" command="kubectl get storageclass">

需选用底层 <KubernetesCSI>CSI 驱动</KubernetesCSI>支持<KubernetesCSIVolumeClone>卷克隆</KubernetesCSIVolumeClone>的 <KubernetesStorageClass />，通过 `--storage-class` 指定或设为默认类（Kind 的 `standard` 不支持克隆，详见[StorageClass 要求](../../operate/storage-volumes.md#storageclass-requirements)）。

</Prerequisite>
<Prerequisite title="Build Pod 能访问软件包来源">

每次<RcEnvironmentBuild>环境构建</RcEnvironmentBuild>都会在集群内拉取 <RcEnvSpec /> 声明的 conda-forge 软件包。

</Prerequisite>
<Prerequisite title="GPU 节点（仅 GPU 版本需要）" command="kubectl get nodes -o custom-columns='NAME:.metadata.name,GPU:.status.allocatable.nvidia\.com/gpu'">

至少有一个<KubernetesNode>节点</KubernetesNode>报告可分配的 `nvidia.com/gpu`（纯 CPU 场景可跳过，详见 [GPU](../../deploy/features/gpu.md)）。

</Prerequisite>
</Prerequisites>

## 步骤 {#steps}

1. 按目标硬件编写 <RcEnvSpec />：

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

2. 创建并构建<RcWorkspaceEnvironment>环境</RcWorkspaceEnvironment>（CUDA 版 <TechPyTorch /> 占用数 GiB，需给卷留足空间）：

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

   该 overlay 会安装到 `/opt/rc/envs/<name>/python`，并由 <RcActivation>Activation</RcActivation> 将 pixi 环境的 `bin` 目录加入 `PATH`，同时设置 `CONDA_PREFIX`。

3. 将环境挂接为默认环境（GPU 版本通过 `--gpu` 申请 GPU，详见 [GPU](../../deploy/features/gpu.md)）：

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

4. 验证 PyTorch 能否正常导入，并在 GPU <RcWorkspace /> 中确认 CUDA 可用：

   ```sh
   rcctl -n development exec train -- nvidia-smi
   rcctl -n development exec train -- python -c "import torch; print(torch.__version__, torch.cuda.is_available())"
   ```

   在 `train` 上最后一行应输出 `True`；纯 CPU 场景改为在 `notebook` 中运行该 `python` 命令，预期输出 `False`。

注意事项：

- **驱动兼容性：**<KubernetesNode>节点</KubernetesNode>上的 NVIDIA 驱动必须支持 `cuda-version` 指定的 CUDA 版本（以 `nvidia-smi` 顶部的 `CUDA Version` 为准）。当前版本的 `rc` 尚未自动校验驱动版本，会拒绝 `platform.cudaDriverMin`。若 `torch.cuda.is_available()` 返回 `False`，请依次确认 Workspace 申请了 `--gpu`、挂接了 `torch-cuda` 且节点驱动满足要求。
- **运行时类：**<TechGvisor /> 和 <TechKata /> 需要各自启用 GPU 支持，详见[匹配运行时](../../deploy/features/gpu.md#match-the-runtime)。
- **容量与重复下载：**每个 <RcEnvironmentRevision>Revision</RcEnvironmentRevision> 只保留安装后的环境，不保留 pixi 下载缓存，因此重新构建时会重新下载软件包；每个 Workspace 都会挂载该卷的一份<KubernetesCSIVolumeClone>克隆</KubernetesCSIVolumeClone>。
- **可复现构建：**缺少 `pixi.lock` 时，每次构建都会解析最新匹配版本。可在本地运行 `pixi lock` 并将 `pixi.lock` 放入 `files`；单个 overlay 的 `files` 上限为 192 KiB，建议只保留实际使用的 `platforms`。
- **只读目录：**Prefix 目录在 Workspace 中为只读，直接 `pip install` 会失败。新增依赖请写入 `pixi.toml`（PyPI 依赖写入 `[pypi-dependencies]`）后重新构建；PyTorch 自身缓存（如 `~/.cache/torch` 下的模型权重）仍会写入可写的 home 卷。

## 下一步 {#next-steps}

- [示例](README.md)：浏览其他环境示例。
- [把环境挂接到 Workspace](../use.md#attach-environments-to-a-workspace)：了解 Workspace 挂载与激活环境的机制。
- [EnvSpec 参考](../../../reference/envspec.md)：查看完整字段说明。
