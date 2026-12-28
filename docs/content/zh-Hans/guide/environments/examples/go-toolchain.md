# 使用 proto 和 mise 的 Go 工具链 {#example-go-toolchain}

在共享的 `go` <RcPrefixEnvironment>Prefix 环境</RcPrefixEnvironment>中固定 <TechGo /> 版本并搭配统一版本的 `golangci-lint` 和 `buf`，让每个 Go <RcWorkspace /> 的构建与 lint 行为完全一致。本方案组合使用 `proto` 和 `mise` 两种 overlay。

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

1. 编写 <RcEnvSpec />。每个 overlay 会安装到 `/opt/rc/envs/go` 下各自的目录，并由 <RcActivation>Activation</RcActivation> 将它们的 `bin` 目录加入 `PATH`：

   ```yaml
   # go.envspec.yaml
   schemaVersion: envspec/v1
   platform:
     arch: amd64
   base:
     image: ghcr.io/nekomeowww/rc/runner:<version>
   overlays:
     - name: go
       kind: proto
       files:
         .prototools: |
           go = "1.23.4"
     - name: lint
       kind: mise
       files:
         mise.toml: |
           [tools]
           golangci-lint = "1.62.2"
           buf = "1.47.2"
   runtime:
     env:
       GOTOOLCHAIN:
         type: literal
         value: local
     pathPrepend:
       - /home/agent/go/bin
   ```

   - `GOTOOLCHAIN=local` 会禁止 `go` 在 `go.mod` 声明更高版本时自动下载新工具链，确保始终使用固定版本。
   - Prefix 目录在 <RcWorkspace /> 中只读；`go install` 默认写入可写 home 下的 `GOPATH`（`~/go`），因此需要把 `/home/agent/go/bin` 加到 `PATH` 前面。

2. 创建并构建<RcWorkspaceEnvironment>环境</RcWorkspaceEnvironment>：

   ```sh
   rcctl -n development env create go --scope Prefix --storage-class csi-hostpath-sc
   rcctl -n development env build go --file go.envspec.yaml --wait
   ```

3. 将 `go` 挂接为默认环境并核对工具版本：

   ```sh
   rcctl -n development workspace create api \
     --env go --default-env go \
     --image ghcr.io/nekomeowww/rc/runner:<version> \
     --storage-class csi-hostpath-sc

   rcctl -n development exec api -- go version
   rcctl -n development exec api -- golangci-lint --version
   rcctl -n development exec api -- buf --version
   ```

- **升级 Go 版本：**修改 `.prototools` 后重新运行 `env build`，再基于新生成的 <RcEnvironmentRevision>Revision</RcEnvironmentRevision> 创建 Workspace。
- **不使用 `mise` overlay：**也可以将工具直接列在 `userSpace.tools` 下（配合 `toolManager: mise`）；在 <RcPrefixEnvironment>Prefix 环境</RcPrefixEnvironment>中，它们会安装到 `/opt/rc/envs/go/.tools`。

## 下一步 {#next-steps}

- [示例](README.md)：浏览其他环境示例。
- [把环境挂接到 Workspace](../use.md#attach-environments-to-a-workspace)：了解 Workspace 挂载与激活环境的机制。
- [EnvSpec 参考](../../../reference/envspec.md)：查看完整字段说明。
