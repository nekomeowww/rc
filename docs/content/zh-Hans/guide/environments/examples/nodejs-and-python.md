# 在一个 Workspace 中使用 Node.js 和 Python {#example-nodejs-and-python}

目标：一个同时具有 <TechPython /> 环境和 <TechNodejs /> 环境的 <RcWorkspace />。shell 默认使用 Python，需要时再切换到 Node.js。

## 前提条件 {#prerequisites}

<Prerequisites check="rcctl -n <namespace> env list
kubectl get storageclass">
<Prerequisite title="rcctl 能访问命名空间" command="rcctl -n <namespace> env list">

已安装 `rcctl`，且 kubeconfig 指向该集群。见[命令行界面](../../cli/README.md#install)。

</Prerequisite>
<Prerequisite title="能克隆卷的 StorageClass" command="kubectl get storageclass">

它必须由 <KubernetesCSI>CSI 驱动</KubernetesCSI>提供。用 `--storage-class` 指定，或把它设为默认。Kind 的 `standard` 类不能克隆卷。见[StorageClass 要求](../../operate/storage-volumes.md#storageclass-requirements)。

</Prerequisite>
<Prerequisite title="Build Pod 能访问软件包来源">

Build（构建）会在集群内下载 <RcEnvSpec /> 中列出的内容，例如 conda-forge 软件包或工具发行版。

</Prerequisite>
</Prerequisites>

## 步骤 {#steps}

1. 按照[从 EnvSpec 构建环境](../build.md#build-an-environment-from-an-envspec)创建 `py` 环境。

2. 创建一个 `node` <RcPrefixEnvironment>Prefix 环境</RcPrefixEnvironment>，并从 proto overlay 构建它：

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

   该 overlay 把 <TechNodejs /> 安装到 `/opt/rc/envs/node/node` 下。<RcActivation>Activation</RcActivation>（激活）把它的 `bin` 目录加入 `PATH`，并设置 `PROTO_HOME` 和 `NODE_ENV`。

3. 创建同时包含两者、以 <TechPython /> 为默认的 <RcWorkspace />。你可以再加一个 `--env dev`，加入[交互式配置](../capture.md)中的 <RcHomeEnvironment>Home 环境</RcHomeEnvironment>：

   ```sh
   rcctl -n development workspace create polyglot \
     --env py --env node --default-env py \
     --image ghcr.io/nekomeowww/rc/runner:<version> \
     --storage-class csi-hostpath-sc
   ```

4. 在 shell 中切换：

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

   不经 shell 启动的命令在 `py` 激活的情况下运行。要在 `node` 下运行，使用 `enva run`：

   ```sh
   rcctl -n development exec polyglot -- enva run node -- npm --version
   ```

## 下一步 {#next-steps}

- [示例](README.md)：其他示例。
- [把环境挂接到 Workspace](../use.md#attach-environments-to-a-workspace)：Workspace 如何使用环境。
- [EnvSpec 参考](../../../reference/envspec.md)：文件的每个字段。
