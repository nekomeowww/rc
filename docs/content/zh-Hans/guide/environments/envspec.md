# 编写 EnvSpec {#write-an-envspec}

本教程一次一节地编写一份 <RcEnvSpec />。先写每份 EnvSpec 都需要的三个字段，再加入工具、文件、配置步骤，以及 shell 获得的变量。最后构建它，并在使用它的 <RcWorkspace /> 中打开一个 shell。

示例是一个名为 `dev` 的 <RcHomeEnvironment />，用于你自己的 shell：Node.js 和 Go、一份 Git 配置和一个别名。对于许多 Workspace 共用的工具链，请改用 <RcPrefixEnvironment />，参见[用 overlay 添加工具链](#add-a-toolchain-with-an-overlay)。

## 前提条件 {#prerequisites}

<Prerequisites check="rcctl -n <namespace> env list
kubectl get storageclass">
<Prerequisite title="rcctl 能访问命名空间" command="rcctl -n <namespace> env list">

已安装 `rcctl`，并且 kubeconfig 指向集群。参见[命令行工具](../cli/README.md#install)。

</Prerequisite>
<Prerequisite title="一个能克隆卷的 StorageClass" command="kubectl get storageclass">

它必须由 <KubernetesCSI>CSI 驱动</KubernetesCSI>提供。用 `--storage-class` 传入，或把它设为默认。参见 [StorageClass 要求](../operate/storage-volumes.md#storageclass-requirements)。

</Prerequisite>
<Prerequisite title="Build Pod 能访问下载源">

Build 会在集群内下载 EnvSpec 中列出的工具。

</Prerequisite>
</Prerequisites>

示例使用命名空间 `development` 和 StorageClass `csi-hostpath-sc`，请替换为你自己的。

## EnvSpec 的组成 {#the-parts-of-an-envspec}

EnvSpec 是一个 YAML 文件，由几个顶层部分组成，每一部分回答一个不同的问题：

| 部分 | 回答的问题 | 何时运行 |
| --- | --- | --- |
| `schemaVersion`、`platform`、`base` | 哪个 schema、哪种 CPU、哪个镜像 | 每次 Build 都会读取 |
| `userSpace` | 在 home 中配置什么：工具、文件和 shell 步骤 | Build 时，以 Workspace 用户身份 |
| `overlays` | 把哪些工具链安装到各自的目录 | Prefix 环境的 Build 时 |
| `runtime` | 环境激活时 shell 获得什么 | 每个 shell 中，通过 Activation |
| `system` | 向根文件系统添加哪些软件包 | 仅在 Build 捕获镜像时 |

Build 按固定顺序运行 `userSpace`：先 `files`，再 `tools`，再 `setup`，最后是 overlay。[EnvSpec 参考](../../reference/envspec.md)列出了每个字段。

## 第 1 步：写出必需字段 {#step-1-start-with-the-required-fields}

创建 `dev.envspec.yaml`，写入每份 EnvSpec 都需要的三个字段：

```yaml
# dev.envspec.yaml
schemaVersion: envspec/v1
platform:
  arch: amd64
base:
  image: ghcr.io/nekomeowww/rc/runner:<version>
```

- `schemaVersion` 始终是 `envspec/v1`。
- `platform.arch` 是 CPU 架构：`amd64` 或 `arm64`。
- `base.image` 是环境的起点镜像。请使用与 `--image` 相同的 runner 镜像。Build 在环境自己的镜像中运行并忽略 `base`，但[镜像捕获](build.md#add-system-packages)会在它之上构建。

此时还没有安装任何内容，接下来的步骤会加入环境的内容。

## 第 2 步：安装工具 {#step-2-install-tools}

在 `userSpace.tools` 下列出工具和版本。Build 用 `mise` 安装它们，每个 shell 都能在 `PATH` 中找到：

```yaml
userSpace:
  tools:
    node: "22"
    go: "1.23"
```

版本可以是精确版本（`1.23.4`），也可以是前缀（`22`），由 `mise` 在 Build 时解析为最新的匹配版本。在 Home 环境中，工具安装到 `~/.local/share/mise`。你不需要自己设置 `PATH`：rc 在生成 Revision 时从 `mise env` 读取它。

## 第 3 步：写入文件 {#step-3-write-files}

在 `userSpace.files` 下添加要写入 home 的文件：

```yaml
userSpace:
  tools:
    node: "22"
    go: "1.23"
  files:
    - path: ~/.gitconfig
      content: |
        [init]
          defaultBranch = main
        [pull]
          rebase = true
      mode: "0644"
```

- `path` 必须以 `~/`（home）或 `/workspace/` 开头。
- `mode` 是八进制字符串，默认 `"0644"`；只应由你读取的文件用 `"0600"`。
- 已存在的文件会被保留，除非你加上 `overwrite: true`。

## 第 4 步：运行配置步骤 {#step-4-run-setup-steps}

文件和工具列表表达不了的内容，可以在 `userSpace.setup` 下添加 shell 步骤。它们以 Workspace 用户身份按顺序运行，并且在工具安装之后运行，所以可以使用这些工具：

```yaml
userSpace:
  # tools 和 files 同上
  setup:
    - name: global-npm-tools
      run: npm install --global pnpm@9
      timeout: 5m
    - name: go-tools
      run: go install golang.org/x/tools/gopls@latest
```

- `name` 是步骤在 Build 状态和日志中的名称。
- `timeout` 会停止运行过久的步骤，例如 `10m`。
- Build 在第一个失败的步骤处停止。`rcctl env build --wait` 会指出是哪一步，`rcctl env logs dev` 显示它的输出。

## 第 5 步：设置 shell 获得的内容 {#step-5-set-what-shells-get}

`runtime` 部分就是环境的 <RcActivation>Activation</RcActivation>（激活）：环境激活时每个 shell 获得的内容。它不会在 Build 时运行。

```yaml
runtime:
  env:
    EDITOR:
      type: literal
      value: vim
  pathPrepend:
    - /home/agent/go/bin
  shellHook: |
    alias gs='git status'
```

- `env` 设置变量，每个值都是带 `value` 的 `type: literal`。
- `pathPrepend` 把目录放到 `PATH` 前面。路径按原样使用，所以要写完整路径：`/home/agent` 是 rc runner 镜像中的 home，`go install` 会写入 `~/go/bin`。
- `shellHook` 是每个新 shell 都会运行的 shell 代码，例如别名。不经过 shell 启动的进程（例如 `rcctl exec dev -- go version`）不会运行它。

## 完整文件 {#the-complete-file}

```yaml
# dev.envspec.yaml
schemaVersion: envspec/v1
platform:
  arch: amd64
base:
  image: ghcr.io/nekomeowww/rc/runner:<version>
userSpace:
  tools:
    node: "22"
    go: "1.23"
  files:
    - path: ~/.gitconfig
      content: |
        [init]
          defaultBranch = main
        [pull]
          rebase = true
      mode: "0644"
  setup:
    - name: global-npm-tools
      run: npm install --global pnpm@9
      timeout: 5m
    - name: go-tools
      run: go install golang.org/x/tools/gopls@latest
runtime:
  env:
    EDITOR:
      type: literal
      value: vim
  pathPrepend:
    - /home/agent/go/bin
  shellHook: |
    alias gs='git status'
```

## 第 6 步：构建并使用 {#step-6-build-it-and-use-it}

1. 创建环境。Home 是默认作用域：

   ```sh
   rcctl -n development env create dev \
     --image ghcr.io/nekomeowww/rc/runner:<version> \
     --storage-class csi-hostpath-sc
   ```

2. 从文件构建并等待完成：

   ```sh
   rcctl -n development env build dev --file dev.envspec.yaml --wait
   ```

   命令会在每一步完成时打印出来，最后一行类似 `Built revision 2 of dev`。`rcctl env show dev` 打印该 Revision 保存的 EnvSpec，`rcctl env get dev` 显示它的 Activation。

3. 用它创建一个 Workspace 并检查结果：

   ```sh
   rcctl -n development workspace create mine --env dev
   rcctl -n development exec mine -- node --version
   rcctl -n development exec -it mine -- bash
   ```

   在 shell 中，`gs` 和 `$EDITOR` 来自 Activation，`~/.gitconfig` 位于 home 中。

## 修改它 {#change-it}

编辑 `dev.envspec.yaml`，再次运行 `rcctl env build dev --file dev.envspec.yaml --wait`。每次 Build 都会生成一个新的 <RcEnvironmentRevision>Revision</RcEnvironmentRevision>（修订版本）。新的 Workspace 会使用它，已有的 Workspace 保持固定的 Revision，直到你迁移它们。参见[更新环境](use.md#update-an-environment)。

Build 从空白存储开始，所以 EnvSpec 必须描述一切。你在 Workspace 中手动做的修改不会被带过来。要把这类修改转换为 EnvSpec，请使用[交互式配置](capture.md)。

## 在配置步骤中使用 Secret {#use-a-secret-in-a-setup-step}

配置步骤可以读取 Secret（例如私有软件包源的令牌），而不把它保存在 Revision 中。在环境的 `spec.buildSecretRefs` 中指定 Kubernetes Secret，然后用 `type: secret` 按 `id` 引用它：

```yaml
# 在 WorkspaceEnvironment 中
spec:
  buildSecretRefs:
    - id: npm-token
      secretName: npm
      key: token
```

```yaml
# 在 EnvSpec 中
userSpace:
  setup:
    - name: npm-login
      run: npm config set //npm.example.com/:_authToken "$NPM_TOKEN"
      env:
        NPM_TOKEN:
          type: secret
          value: npm-token
```

这个值只在步骤运行时读取。`runtime.env` 不能使用 Secret，因为 Activation 会随 Revision 一起保存。参见[值](../../reference/envspec.md#values)。

## 用 overlay 添加工具链 {#add-a-toolchain-with-an-overlay}

overlay 把一个工具链安装到 `/opt/rc/envs/<env>` 下它自己的目录中，Activation 会把它的 `bin` 放进 `PATH`。overlay 需要 Prefix 环境；Home 环境会以原因 `OverlaysNeedPrefix` 拒绝它们。类型有 `pixi`（conda 软件包）、`proto` 和 `mise`：

```yaml
# node.envspec.yaml，用于：rcctl env create node --scope Prefix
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
```

一个 Workspace 可以在唯一的 Home 环境之外挂载多个 Prefix 环境，`enva shell <name>` 可以按 shell 切换它们。pixi 示例参见[从 EnvSpec 构建环境](build.md#build-an-environment-from-an-envspec)，两者的区别参见 [Home 与 Prefix 环境](README.md#home-and-prefix-environments)。

## 下一步 {#next-steps}

- [EnvSpec 参考](../../reference/envspec.md)：每个字段，以及 Build、捕获和 Commit 各自使用哪些字段。
- [添加系统软件包](build.md#add-system-packages)：`system` 部分，它需要镜像捕获。
- [示例](examples/README.md)：Node.js 与 Python、Go、dotfiles、Dev Container 和 PyTorch 的完整环境。
