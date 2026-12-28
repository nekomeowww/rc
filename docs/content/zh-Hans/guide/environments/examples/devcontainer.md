# 从 Dev Container 配置 Workspace {#example-devcontainer}

目标：把项目的 `.devcontainer/devcontainer.json`，包括其中的镜像、<TechDevContainer>Dev Container Features</TechDevContainer>、变量和 `postCreateCommand`，复用为一个 <RcHomeEnvironment>Home 环境</RcHomeEnvironment>。

> [!NOTE]
> rc 目前还没有读取 `devcontainer.json` 的命令。`rcctl env build` 只接受 <RcEnvSpec />。<RcEnva /> 库中有一个转换器（[`enva/pkg/envspec`](../../../../../../enva/pkg/envspec/devcontainer.go) 中的 `envspec.NewFromDevcontainer`），但 `rcctl` 和 `rc-kube` 都不调用它。请按第 2 步的表格手动转换。这张表遵循转换器的规则。

Feature 以 root 身份安装到根文件系统中，和系统软件包一样。rc 通过捕获镜像来保留它们，所以这个<RcWorkspaceEnvironment>环境</RcWorkspaceEnvironment>需要一个你可以推送的 OCI 镜像仓库，与[系统软件包和 dotfiles](system-packages-and-dotfiles.md) 相同。

## 前提条件 {#prerequisites}

<Prerequisites check="rcctl -n <namespace> env list
kubectl get storageclass
kubectl -n <namespace> get secret registry-push -o jsonpath='{.type}'">
<Prerequisite title="rcctl 能访问命名空间" command="rcctl -n <namespace> env list">

已安装 `rcctl`，且 kubeconfig 指向该集群。见[命令行界面](../../cli/README.md#install)。

</Prerequisite>
<Prerequisite title="能克隆卷的 StorageClass" command="kubectl get storageclass">

它必须由 <KubernetesCSI>CSI 驱动</KubernetesCSI>提供。用 `--storage-class` 指定，或把它设为默认。Kind 的 `standard` 类不能克隆卷。见[StorageClass 要求](../../operate/storage-volumes.md#storageclass-requirements)。

</Prerequisite>
<Prerequisite title="一个你可以推送的 OCI 镜像仓库">

rc 把系统部分捕获为镜像推送到这里，例如 `registry.example.com/envs/<name>`。你需要具有推送权限的用户名和令牌。

</Prerequisite>
<Prerequisite title="镜像仓库的推送 Secret" command="kubectl -n <namespace> get secret registry-push -o jsonpath='{.type}'">

命令输出 `kubernetes.io/dockerconfigjson`。按[系统软件包和 dotfiles](system-packages-and-dotfiles.md)中的步骤创建。

</Prerequisite>
<Prerequisite title="Build Pod 能访问软件包来源">

Build（构建）会在集群内下载 <RcEnvSpec /> 中列出的内容，例如 conda-forge 软件包或工具发行版。

</Prerequisite>
</Prerequisites>

## 步骤 {#steps}

1. 从 `devcontainer.json` 开始：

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

2. 把每个键映射到 <RcEnvSpec />：

   | `devcontainer.json` | EnvSpec | 说明 |
   | --- | --- | --- |
   | `image` | `base.image`，以及<RcWorkspaceEnvironment>环境</RcWorkspaceEnvironment>的 `--image` | 两者必须是同一个镜像，因为捕获会把它的层加在 Build（构建）<KubernetesPod /> 所运行的镜像之上。 |
   | `features` | `system.layers[].feature`（`ref`、`with`） | 每个 Feature 一层。字符串值（例如 `"22"`）是 `{"version": "22"}` 的简写。选项可以是字符串、布尔值或整数。 |
   | `remoteEnv` | `runtime.env`，每项使用 `type: literal` | 省略值为空的变量。 |
   | `postCreateCommand` | `userSpace.setup` | 字符串成为一个步骤。数组成为一条经过引号转义的命令行。对象的每个键成为一个以该键命名的步骤。 |
   | `workspaceFolder` | 省略 | 它对应 `runtime.workdir`，Build 会以原因 `UnsupportedRuntime` 拒绝它。 |
   | `build.dockerfile`、`dockerFile`、`dockerComposeFile` | 不支持 | EnvSpec 基于镜像构建，没有 Dockerfile 或 Compose 来源。请先构建镜像，再在 `image` 中写上它。 |
   | 其他所有键，例如 `forwardPorts`、`customizations`、`mounts`、`runArgs`、`containerEnv`、`remoteUser`、`onCreateCommand` 或 `postStartCommand` | 省略 | 转换器会忽略这些键。EnvSpec 拒绝未知字段，所以不要把它们抄进去。 |

   结果如下：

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

3. 用同一个镜像创建 <RcHomeEnvironment>Home 环境</RcHomeEnvironment>，并让 `spec.distribution.image` 指向一个仓库。推送用的 <KubernetesSecret /> 就是[系统软件包和 dotfiles](system-packages-and-dotfiles.md) 中的那个：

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

4. 构建它。捕获会拉取每个 Feature，以 root 身份运行它的 `install.sh`，然后推送镜像。之后 setup 步骤在 home 中运行：

   ```sh
   rcctl -n development env build webapp --file webapp.envspec.yaml --wait
   rcctl -n development env get webapp     # Revision 会列出它的镜像
   ```

5. 从它创建 <RcWorkspace /> 并检查：

   ```sh
   rcctl -n development workspace create web --env webapp
   rcctl -n development exec web -- gh --version
   rcctl -n development exec web -- git config --global init.defaultBranch   # main
   rcctl -n development exec web -- sh -c 'echo "$EDITOR"'                    # vim
   ```

rc 如何运行 Feature：

- **顺序。** rc 在 `system.packages` 之后安装 Feature。Feature 按照其元数据中的 `installsAfter` 和 `dependsOn` 排序，其余情况下保持 `system.layers` 中的顺序。`dependsOn` 列出的 Feature 不会被自动拉取，请也把它写进 EnvSpec。
- **用户。** 安装脚本运行时，远程用户和容器用户都是 `agent`（home 为 `/home/agent`）。rc <RcRunnerImage>runner 镜像</RcRunnerImage>中有这个用户。
- **变量。** Feature 的 `containerEnv` 会作用于后续步骤和捕获的镜像。
- **被拒绝的 Feature。** 如果 Feature 的元数据要求 `privileged`、`capAdd`、`securityOpt`、`mounts` 或 `entrypoint`，Build 会失败，并报告 `dev container feature "ID" is disallowed: forbidden fields [...]`。用 `rcctl env build --wait` 或 `rcctl env logs` 查看这条消息。如果要在 Workspace 中使用 <TechDocker />，请用 rc 的 [Docker 功能](../../deploy/features/docker.md)，而不是 Docker-in-Docker Feature。

与 <TechDevContainer /> 的不同之处：

- setup 步骤只在 Build 时于 home 中运行一次，看不到你的仓库。需要代码检出的命令（例如 `npm install`）应该在 Workspace 中运行，而不是放进 EnvSpec。
- 如果 `image` 是其他镜像（例如某个 Dev Container 基础镜像），它必须满足[自定义 Linux 镜像的要求](../../operate/README.md#build-a-custom-linux-image)，而且使用远程用户的 Feature 需要镜像中存在 `agent` 用户。
- Feature 需要设置了 `spec.distribution.image` 的 <TechLinux /> Home 环境。<RcPrefixEnvironment>Prefix 环境</RcPrefixEnvironment>从不应用 `system` 部分。

## 下一步 {#next-steps}

- [示例](README.md)：其他示例。
- [把环境挂接到 Workspace](../use.md#attach-environments-to-a-workspace)：Workspace 如何使用环境。
- [EnvSpec 参考](../../../reference/envspec.md)：文件的每个字段。
