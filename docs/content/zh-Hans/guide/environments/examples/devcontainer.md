# 从 Dev Container 配置 Workspace {#example-devcontainer}

将现有项目的 `.devcontainer/devcontainer.json`（基础镜像、<TechDevContainer>Dev Container Features</TechDevContainer>、`remoteEnv` 和 `postCreateCommand`）复用为可共享的 <RcHomeEnvironment>Home 环境</RcHomeEnvironment>。Feature 与系统软件包一样以 `root` 身份写入根文件系统，`rc` 通过捕获镜像来保存这些改动，因此同样需要可推送的 OCI 镜像仓库（配置方法见[系统软件包和 dotfiles](system-packages-and-dotfiles.md)）。

> [!NOTE]
> `rcctl env build` 目前只接受 <RcEnvSpec />，还不能直接读取 `devcontainer.json`。<RcEnva /> 库已内置转换函数（[`enva/pkg/envspec`](../../../../../../enva/pkg/envspec/devcontainer.go) 中的 `envspec.NewFromDevcontainer`），但 `rcctl` 和 `rc-kube` 尚未接入。请按第 2 步的对照表手动转换，表中规则与该转换函数一致。

## 前提条件 {#prerequisites}

<Prerequisites check="rcctl -n <namespace> env list
kubectl get storageclass
kubectl -n <namespace> get secret registry-push -o jsonpath='{.type}'">
<Prerequisite title="rcctl 能访问命名空间" command="rcctl -n <namespace> env list">

确认已安装 <Rcctl />，且 kubeconfig 指向目标集群（安装见[命令行界面](../../cli/README.md#install)）。

</Prerequisite>
<Prerequisite title="支持克隆卷的 StorageClass" command="kubectl get storageclass">

需选用底层 <KubernetesCSI>CSI 驱动</KubernetesCSI>支持<KubernetesCSIVolumeClone>卷克隆</KubernetesCSIVolumeClone>的 <KubernetesStorageClass />，通过 `--storage-class` 指定或设为默认类（Kind 的 `standard` 不支持克隆，详见[StorageClass 要求](../../operate/storage-volumes.md#storageclass-requirements)）。

</Prerequisite>
<Prerequisite title="可推送的 OCI 镜像仓库">

捕获的系统层会作为镜像推送到该仓库（例如 `registry.example.com/envs/<name>`），需准备具备推送权限的用户名与令牌。

</Prerequisite>
<Prerequisite title="镜像仓库的推送 Secret" command="kubectl -n <namespace> get secret registry-push -o jsonpath='{.type}'">

正常应输出 `kubernetes.io/dockerconfigjson`，创建步骤见[系统软件包和 dotfiles](system-packages-and-dotfiles.md)。

</Prerequisite>
<Prerequisite title="Build Pod 能访问软件包来源">

每次<RcEnvironmentBuild>环境构建</RcEnvironmentBuild>都会在集群内拉取声明的 Feature 和软件包源。

</Prerequisite>
</Prerequisites>

## 步骤 {#steps}

1. 以项目中的 `devcontainer.json` 为起点：

   ```jsonc
   // .devcontainer/devcontainer.json
   {
     "name": "webapp",
     "image": "ghcr.io/nekomeowww/rc/runner:<version>",
     "features": {
       "ghcr.io/devcontainers/features/github-cli:1": {
         "installDirectlyFromGitHubRelease": true
       }
     },
     "remoteEnv": {
       "EDITOR": "vim"
     },
     "postCreateCommand": {
       "git-defaults": "git config --global init.defaultBranch main",
       "projects": "mkdir -p ~/projects"
     },
     "workspaceFolder": "/workspace",
     "forwardPorts": [3000],
     "customizations": {
       "vscode": {
         "extensions": ["dbaeumer.vscode-eslint"]
       }
     }
   }
   ```

2. 按下表将支持的键转换为 <RcEnvSpec />：

   | `devcontainer.json` | EnvSpec | 说明 |
   | --- | --- | --- |
   | `image` | `base.image`，以及<RcWorkspaceEnvironment>环境</RcWorkspaceEnvironment>的 `--image` | 两者必须指向同一镜像，因为捕获层会叠加在构建 <KubernetesPod /> 所运行的镜像之上。 |
   | `features` | `system.layers[].feature`（`ref`、`with`） | 每个 Feature 对应一层；字符串值（如 `"22"`）等价于 `{"version": "22"}`，选项支持字符串、布尔值或整数。 |
   | `remoteEnv` | `runtime.env`，每项设为 `type: literal` | 值为空的变量直接省略。 |
   | `postCreateCommand` | `userSpace.setup` | 字符串转为单个步骤；数组转为单条带引号转义的命令行；对象按每个键拆分为同名步骤。 |
   | `workspaceFolder` | 省略 | 会映射到 `runtime.workdir`，构建会以 `UnsupportedRuntime` 拒绝。 |
   | `build.dockerfile`、`dockerFile`、`dockerComposeFile` | 不支持 | EnvSpec 基于已有镜像构建，请先构建并推送镜像，再在 `image` 中引用。 |
   | 其他字段（`forwardPorts`、`customizations`、`mounts`、`runArgs`、`containerEnv`、`remoteUser`、`onCreateCommand`、`postStartCommand` 等） | 省略 | 转换器会忽略这些字段，且 EnvSpec 校验会拒绝未知字段。 |

   转换后的结果如下：

   ```yaml
   # webapp.envspec.yaml
   schemaVersion: envspec/v1
   platform:
     arch: amd64
   base:
     image: ghcr.io/nekomeowww/rc/runner:<version>
   system:
     layers:
       - name: github-cli
         feature:
           ref: ghcr.io/devcontainers/features/github-cli:1
           with:
             installDirectlyFromGitHubRelease: true
   userSpace:
     setup:
       - name: git-defaults
         run: git config --global init.defaultBranch main
       - name: projects
         run: mkdir -p ~/projects
   runtime:
     env:
       EDITOR:
         type: literal
         value: vim
   ```

3. 使用相同 `--image` 创建 <RcHomeEnvironment>Home 环境</RcHomeEnvironment>，并配置 `spec.distribution.image`（复用[系统软件包和 dotfiles](system-packages-and-dotfiles.md)中创建的推送 <KubernetesSecret />）：

   ```sh
   rcctl -n development env create webapp \
     --image ghcr.io/nekomeowww/rc/runner:<version> \
     --storage-class csi-hostpath-sc

   kubectl -n development patch workspaceenvironment webapp --type merge -p '{
     "spec": {"distribution": {"image": {
       "repository": "registry.example.com/envs/webapp",
       "pushSecretRef": {"name": "registry-push"}
     }}}
   }'
   ```

4. 执行构建。捕获阶段会拉取各 Feature、以 `root` 执行其 `install.sh` 并推送镜像，随后在 home 卷中运行 `userSpace.setup`：

   ```sh
   rcctl -n development env build webapp --file webapp.envspec.yaml --wait
   rcctl -n development env get webapp     # Revision 会列出它的镜像
   ```

5. 基于 `webapp` 创建 <RcWorkspace />，验证 CLI、Git 配置与环境变量：

   ```sh
   rcctl -n development workspace create web --env webapp
   rcctl -n development exec web -- gh --version
   rcctl -n development exec web -- git config --global init.defaultBranch   # main
   rcctl -n development exec web -- sh -c 'echo "$EDITOR"'                    # vim
   ```

`rc` 运行 Feature 的机制：

- **安装顺序：**Feature 在 `system.packages` 之后安装，优先按元数据中的 `installsAfter` 和 `dependsOn` 排序，其余保持 `system.layers` 中的声明顺序。`dependsOn` 中引用的 Feature 不会自动拉取，需一并写入 `system.layers`。
- **用户身份：**安装脚本以 `agent`（home 为 `/home/agent`）同时作为远程用户和容器用户，与 `rc` <RcRunnerImage>runner 镜像</RcRunnerImage>保持一致。
- **环境变量：**Feature 声明的 `containerEnv` 会传递给后续步骤并写入捕获镜像。
- **被拒绝的选项：**如果 Feature 元数据声明了 `privileged`、`capAdd`、`securityOpt`、`mounts` 或 `entrypoint`，构建会失败并报错 `dev container feature "ID" is disallowed: forbidden fields [...]`（可通过 `rcctl env build --wait` 或 `rcctl env logs` 查看）。如需在 Workspace 中使用 <TechDocker />，请启用 `rc` 内置的 [Docker 功能](../../deploy/features/docker.md)，不要使用 Docker-in-Docker Feature。

与标准 <TechDevContainer /> 的主要差异：

- `userSpace.setup` 仅在构建阶段针对 home 卷运行一次，此时没有挂载代码仓库。依赖代码检出的命令（如 `npm install`）应在 Workspace 中运行，而非写进 EnvSpec。
- 若 `image` 使用其他基础镜像（例如通用 Dev Container 镜像），需满足[自定义 Linux 镜像的要求](../../operate/README.md#build-a-custom-linux-image)，且包含供 Feature 使用的 `agent` 用户。
- Feature 仅适用于配置了 `spec.distribution.image` 的 <TechLinux /> Home 环境；<RcPrefixEnvironment>Prefix 环境</RcPrefixEnvironment>不会应用 `system` 部分。

## 下一步 {#next-steps}

- [示例](README.md)：浏览其他环境示例。
- [把环境挂接到 Workspace](../use.md#attach-environments-to-a-workspace)：了解 Workspace 挂载与激活环境的机制。
- [EnvSpec 参考](../../../reference/envspec.md)：查看完整字段说明。
