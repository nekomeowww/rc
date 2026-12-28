# 使用 proto 和 mise 的 Go 工具链 {#example-go-toolchain}

目标：一个 `go` <RcPrefixEnvironment>Prefix 环境</RcPrefixEnvironment>，通过 `proto` overlay 提供固定的 <TechGo /> 版本，并通过 `mise` overlay 提供 `golangci-lint` 和 `buf`，使每个 Go <RcWorkspace /> 都用相同的版本构建和检查代码。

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

1. 编写 <RcEnvSpec />。每个 overlay 安装到 `/opt/rc/envs/go` 下各自的目录中，<RcActivation>Activation</RcActivation>（激活）把它们的 `bin` 目录加入 `PATH`：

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

   - `GOTOOLCHAIN=local` 阻止 `go` 在 `go.mod` 要求更新版本时下载另一套工具链，从而确保运行的是固定版本。
   - Prefix 目录在 <RcWorkspace /> 中是只读的。`go install` 写入 `GOPATH`，其默认值是可写 home 中的 `~/go`，所以要把 `/home/agent/go/bin` 加入 `PATH`。

2. 创建并构建<RcWorkspaceEnvironment>环境</RcWorkspaceEnvironment>：

   ```sh
   rcctl -n development env create go --scope Prefix --storage-class csi-hostpath-sc
   rcctl -n development env build go --file go.envspec.yaml --wait
   ```

3. 把它挂接为默认环境并检查版本：

   ```sh
   rcctl -n development workspace create api \
     --env go --default-env go \
     --image ghcr.io/nekomeowww/rc/runner:<version> \
     --storage-class csi-hostpath-sc

   rcctl -n development exec api -- go version
   rcctl -n development exec api -- golangci-lint --version
   rcctl -n development exec api -- buf --version
   ```

要升级 Go，修改 `.prototools`，再次运行 `env build`，然后从新 <RcEnvironmentRevision>Revision</RcEnvironmentRevision>（修订版本）创建新的 Workspace。除了 `mise` overlay，你也可以把这些工具列在 `userSpace.tools` 下（配合 `toolManager: mise`）。在 <RcPrefixEnvironment>Prefix 环境</RcPrefixEnvironment>中，它们安装到 `/opt/rc/envs/go/.tools`。

## 下一步 {#next-steps}

- [示例](README.md)：其他示例。
- [把环境挂接到 Workspace](../use.md#attach-environments-to-a-workspace)：Workspace 如何使用环境。
- [EnvSpec 参考](../../../reference/envspec.md)：文件的每个字段。
