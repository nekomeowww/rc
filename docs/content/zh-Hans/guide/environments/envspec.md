# 编写 EnvSpec {#write-an-envspec}

想把开发环境写进代码仓库、在 PR 里审阅，并能随时从零重建，就需要一份 <RcEnvSpec />。下面我们从零组装一个名为 `dev` 的 <RcHomeEnvironment />——包含 <TechNodejs />、<TechGo />、<TechGit /> 配置和常用 shell 别名——然后构建它并拉起一台 <RcWorkspace /> 验证效果。

如果你想把某套独立工具链共享给多个 Workspace，改用 <RcPrefixEnvironment /> 更合适，参见[用 overlay 添加工具链](#add-a-toolchain-with-an-overlay)。

## 前提条件 {#prerequisites}

<Prerequisites check="rcctl -n <namespace> env list
kubectl get storageclass">
<Prerequisite title="rcctl 能访问命名空间" command="rcctl -n <namespace> env list">

已安装 `rcctl`，并且 kubeconfig 指向集群。参见[命令行工具](../cli/README.md#install)。

</Prerequisite>
<Prerequisite title="支持卷克隆的 StorageClass" command="kubectl get storageclass">

必须由 <KubernetesCSI>CSI 驱动</KubernetesCSI>提供。用 `--storage-class` 传入，或设为默认 StorageClass。参见 [StorageClass 要求](../operate/storage-volumes.md#storageclass-requirements)。

</Prerequisite>
<Prerequisite title="Build Pod 能访问下载源">

Build 会在集群内下载 EnvSpec 中列出的工具。

</Prerequisite>
</Prerequisites>

下面的示例使用<KubernetesNamespace>命名空间</KubernetesNamespace> `development` 和 <KubernetesStorageClass /> `csi-hostpath-sc`，请替换为你集群中的实际值。

## EnvSpec 的组成 {#the-parts-of-an-envspec}

EnvSpec 是一份按职责分段的 YAML 文件，每个顶层区块对应一件事：

| 部分 | 回答的问题 | 何时运行 |
| --- | --- | --- |
| `schemaVersion`、`platform`、`base` | 哪个 schema、哪种 CPU、哪个镜像 | 每次 Build 都会读取 |
| `userSpace` | 在 home 中配置什么：工具、文件和 shell 步骤 | Build 时，以 Workspace 用户身份 |
| `overlays` | 把哪些工具链安装到各自目录 | Prefix 环境的 Build 时 |
| `runtime` | 环境激活时 shell 获得什么 | 每个 shell 中，通过 Activation |
| `system` | 向根文件系统添加哪些软件包 | 仅在 Build 捕获镜像时 |

Build 按固定顺序执行：先 `userSpace.files`，再 `userSpace.tools`，接着 `userSpace.setup`，最后是 `overlays`。完整字段说明见[EnvSpec 参考](../../reference/envspec.md)。

## 第 1 步：写出必需字段 {#step-1-start-with-the-required-fields}

新建 `dev.envspec.yaml`，填好每份 EnvSpec 必需的三个头部字段：

```yaml
# dev.envspec.yaml
schemaVersion: envspec/v1
platform:
  arch: amd64
base:
  image: ghcr.io/nekomeowww/rc/runner:<version>
```

- `platform.arch` 支持 `amd64` 或 `arm64`。
- `base.image` 建议与创建环境时 `--image` 指定的 <RcRunnerImage>runner 镜像</RcRunnerImage>保持一致。普通的卷 Build 会直接在环境自身的镜像中运行并忽略 `base`，但[镜像捕获](build.md#add-system-packages)会基于 `base.image` 构建。

## 第 2 步：安装工具 {#step-2-install-tools}

在 `userSpace.tools` 下列出所需语言与工具。Build 会用 `mise` 安装它们，并自动加入每个 shell 的 `PATH`：

```yaml
userSpace:
  tools:
    node: "22"
    go: "1.23"
```

- 版本既可以精确锁定（`1.23.4`），也可以写前缀（`22`），由 `mise` 在 Build 时解析为最新匹配版本。
- 在 Home 环境中，工具会装到 `~/.local/share/mise`。你无需手动拼接 `PATH`：`rc` 在生成 <RcEnvironmentRevision>Revision</RcEnvironmentRevision> 时会自动从 `mise env` 读取。

## 第 3 步：写入文件 {#step-3-write-files}

需要预置到 home 的配置文件写在 `userSpace.files` 下：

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
- `mode` 为八进制字符串，默认 `"0644"`；私密配置文件建议使用 `"0600"`。
- 目标路径若已有文件，默认保留原文件；需要覆盖时加上 `overwrite: true`。

## 第 4 步：运行配置步骤 {#step-4-run-setup-steps}

工具列表和静态文件表达不了的动作，可以写成 `userSpace.setup` 下的 shell 步骤。它们以 Workspace 用户身份按顺序执行，且排在 `tools` 之后，因此可以直接调用刚装好的 `npm`、`go` 等命令：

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

- `name` 用于在 Build 状态和日志中标识步骤，`timeout` 用于限制最长耗时（如 `10m`）。
- 任一步骤失败都会立即中止 Build：`rcctl env build --wait` 会报出失败步骤名，用 `rcctl env logs dev` 可查看具体输出。

## 第 5 步：设置 shell 获得的内容 {#step-5-set-what-shells-get}

`runtime` 区块定义环境的 <RcActivation />——即环境激活时每个 shell 拿到的运行时配置，在 Build 期间不会执行：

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

- `pathPrepend` 按原样拼进 `PATH`，不做 `~` 展开，需要写绝对路径（官方 runner 镜像的 home 为 `/home/agent`，`go install` 默认输出到 `~/go/bin`）。
- `shellHook` 会在每次启动新 shell 时执行，适合放别名等设置；直接通过 `rcctl exec dev -- go version` 启动的非 shell 进程不会运行它。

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

1. 创建环境（默认作用域为 `Home`）：

   ```sh
   rcctl -n development env create dev \
     --image ghcr.io/nekomeowww/rc/runner:<version> \
     --storage-class csi-hostpath-sc
   ```

2. 从文件触发 Build 并等待完成：

   ```sh
   rcctl -n development env build dev --file dev.envspec.yaml --wait
   ```

   命令会实时打印各步骤进度，结束时输出类似 `Built revision 2 of dev`。之后可以用 `rcctl env show dev` 查看该 Revision 保存的 EnvSpec，用 `rcctl env get dev` 查看计算出的 Activation。

3. 拉起一台 Workspace 验证效果：

   ```sh
   rcctl -n development workspace create mine --env dev
   rcctl -n development exec mine -- node --version
   rcctl -n development exec -it mine -- bash
   ```

   进入 shell 后，`gs` 和 `$EDITOR` 均来自 Activation，`~/.gitconfig` 也已就位。

## 修改它 {#change-it}

修改 `dev.envspec.yaml` 后再次执行 `rcctl env build dev --file dev.envspec.yaml --wait`，即可生成一个新的 <RcEnvironmentRevision>Revision</RcEnvironmentRevision>。新建 Workspace 会自动使用最新版本，已有 Workspace 则保持原有固定版本，直到你主动迁移（参见[更新环境](use.md#update-an-environment)）。

每次 Build 都基于空白存储重放，因此所有需要保留的内容都应写入 EnvSpec——你在 Workspace 里临时做的手工改动不会被带过去。如果想把交互式改动转成 EnvSpec，参见[交互式配置](capture.md)。

## 在配置步骤中使用 Secret {#use-a-secret-in-a-setup-step}

如果配置步骤需要访问私有软件包源等凭据，可以在不把令牌写进 Revision 的前提下安全读取 <KubernetesSecret />：先在 <RcWorkspaceEnvironment /> 的 `spec.buildSecretRefs` 中声明 Secret，再在步骤里用 `type: secret` 按 `id` 引用：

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

该值仅在当前步骤执行期间注入。由于 Activation 会随 Revision 明文保存，`runtime.env` 不能使用 Secret。参见[值](../../reference/envspec.md#values)。

## 用 overlay 添加工具链 {#add-a-toolchain-with-an-overlay}

overlay 会把独立工具链安装到 `/opt/rc/envs/<env>` 下的专属目录，并通过 Activation 将其 `bin` 自动加入 `PATH`。overlay 只能用于 <RcPrefixEnvironment />（Home 环境会以 `OverlaysNeedPrefix` 拒绝），支持 `pixi`（conda 软件包）、`proto` 和 `mise` 三种类型：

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

一台 Workspace 可以在唯一的 Home 环境之外同时挂载多个 Prefix 环境，并通过 <RcEnva /> 按 shell 切换（`enva shell <name>`）。pixi 示例见[从 EnvSpec 构建环境](build.md#build-an-environment-from-an-envspec)，两类作用域对比见 [Home 与 Prefix 环境](README.md#home-and-prefix-environments)。

## 下一步 {#next-steps}

- [EnvSpec 参考](../../reference/envspec.md)：每个字段，以及 Build、捕获和 Commit 各自使用哪些字段。
- [添加系统软件包](build.md#add-system-packages)：`system` 部分，它需要镜像捕获。
- [示例](examples/README.md)：Node.js 与 Python、Go、dotfiles、Dev Container 和 PyTorch 的完整环境。
