# 在一个 Workspace 中使用 Node.js 和 Python {#example-nodejs-and-python}

当项目同时用到 <TechPython /> 后端与 <TechNodejs /> 前端工具链时，可以把它们作为两个独立的 <RcPrefixEnvironment>Prefix 环境</RcPrefixEnvironment>挂载到同一个 <RcWorkspace />。shell 默认激活 Python，需要时用 <RcEnva /> 切换到 Node.js 即可。

## 前提条件 {#prerequisites}

<Prerequisites check="rcctl -n <namespace> env list
kubectl get storageclass">
<Prerequisite title="rcctl 能访问命名空间" command="rcctl -n <namespace> env list">

确认已安装 <Rcctl />，且 kubeconfig 指向目标集群（安装见[命令行界面](../../cli/README.md#install)）。

</Prerequisite>
<Prerequisite title="支持克隆卷的 StorageClass" command="kubectl get storageclass">

需选用底层 <KubernetesCSI>CSI 驱动</KubernetesCSI>支持<KubernetesCSIVolumeClone>卷克隆</KubernetesCSIVolumeClone>的 <KubernetesStorageClass />，通过 `--storage-class` 指定或设为默认类（Kind 的 `standard` 不支持克隆，详见[StorageClass 要求](../../operate/storage-volumes.md#storageclass-requirements)）。

</Prerequisite>
<Prerequisite title="Build Pod 能访问软件包来源">

每次<RcEnvironmentBuild>环境构建</RcEnvironmentBuild>都会在集群内拉取 <RcEnvSpec /> 声明的软件源（如 conda-forge 软件包或工具发行版）。

</Prerequisite>
</Prerequisites>

## 步骤 {#steps}

1. 先按照[从 EnvSpec 构建环境](../build.md#build-an-environment-from-an-envspec)创建并构建 `py` 环境。

2. 创建 `node` <RcPrefixEnvironment>Prefix 环境</RcPrefixEnvironment>，通过 `proto` overlay 构建：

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

   该 overlay 会将 <TechNodejs /> 安装到 `/opt/rc/envs/node/node`，并通过 <RcActivation>Activation</RcActivation> 将其 `bin` 目录加入 `PATH`，同时导出 `PROTO_HOME` 和 `NODE_ENV`。

3. 创建同时挂载这两个环境的 <RcWorkspace />，并以 `py` 为默认环境（若还想叠加[交互式配置](../capture.md)中的 <RcHomeEnvironment>Home 环境</RcHomeEnvironment>，再加一个 `--env dev` 即可）：

   ```sh
   rcctl -n development workspace create polyglot \
     --env py --env node --default-env py \
     --image ghcr.io/nekomeowww/rc/runner:<version> \
     --storage-class csi-hostpath-sc
   ```

4. 打开 shell，用 <RcEnva /> 在两个环境之间切换：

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

   不启动交互式 shell 直接执行的命令默认运行在 `py` 环境下；单次命令需要切换到 `node` 时，用 `enva run` 包装即可：

   ```sh
   rcctl -n development exec polyglot -- enva run node -- npm --version
   ```

## 下一步 {#next-steps}

- [示例](README.md)：浏览其他环境示例。
- [把环境挂接到 Workspace](../use.md#attach-environments-to-a-workspace)：了解 Workspace 挂载与激活环境的机制。
- [EnvSpec 参考](../../../reference/envspec.md)：查看完整字段说明。
