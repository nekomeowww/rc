# Home 环境中的系统软件包和 dotfiles {#example-system-packages-and-dotfiles}

在 <RcRunnerImage>runner 镜像</RcRunnerImage>之上预装常用命令行工具（`jq`、`ripgrep`、`tmux`），并把个人 dotfiles 预置进 <RcHomeEnvironment>Home 环境</RcHomeEnvironment>，让每个新 <RcWorkspace /> 启动即就绪。由于 `apt` 会改动卷之外的根文件系统，`rc` 需要把系统层捕获为新镜像并推送到 OCI 镜像仓库，因此需要准备一个有推送权限的仓库。

## 前提条件 {#prerequisites}

<Prerequisites check="rcctl -n <namespace> env list
kubectl get storageclass">
<Prerequisite title="rcctl 能访问命名空间" command="rcctl -n <namespace> env list">

确认已安装 <Rcctl />，且 kubeconfig 指向目标集群（安装见[命令行界面](../../cli/README.md#install)）。

</Prerequisite>
<Prerequisite title="支持克隆卷的 StorageClass" command="kubectl get storageclass">

需选用底层 <KubernetesCSI>CSI 驱动</KubernetesCSI>支持<KubernetesCSIVolumeClone>卷克隆</KubernetesCSIVolumeClone>的 <KubernetesStorageClass />，通过 `--storage-class` 指定或设为默认类（Kind 的 `standard` 不支持克隆，详见[StorageClass 要求](../../operate/storage-volumes.md#storageclass-requirements)）。

</Prerequisite>
<Prerequisite title="可推送的 OCI 镜像仓库">

捕获的系统层会作为镜像推送到该仓库（例如 `registry.example.com/envs/<name>`），需准备具备推送权限的用户名与令牌。

</Prerequisite>
<Prerequisite title="Build Pod 能访问软件包来源">

每次<RcEnvironmentBuild>环境构建</RcEnvironmentBuild>都会在集群内拉取 <RcEnvSpec /> 声明的软件源（如 apt 软件包或 dotfiles 仓库）。

</Prerequisite>
</Prerequisites>

## 步骤 {#steps}

1. 创建推送凭据 <KubernetesSecret /> 和 <RcHomeEnvironment>Home 环境</RcHomeEnvironment>，再通过 patch 配置 `spec.distribution.image`（`rcctl env create` 暂未提供镜像分发参数）：

   ```sh
   kubectl -n development create secret docker-registry registry-push \
     --docker-server=registry.example.com \
     --docker-username=USER --docker-password=TOKEN

   rcctl -n development env create devbox \
     --image ghcr.io/nekomeowww/rc/runner:<version> \
     --storage-class csi-hostpath-sc

   kubectl -n development patch workspaceenvironment devbox --type merge -p '{
     "spec": {"distribution": {"image": {
       "repository": "registry.example.com/envs/devbox",
       "pushSecretRef": {"name": "registry-push"}
     }}}
   }'
   ```

2. 编写 <RcEnvSpec />。`base.image` 必须与<RcWorkspaceEnvironment>环境</RcWorkspaceEnvironment>的 `--image` 保持一致，因为镜像捕获会在其之上叠加新层：

   ```yaml
   # devbox.envspec.yaml
   schemaVersion: envspec/v1
   platform:
     arch: amd64
   base:
     image: ghcr.io/nekomeowww/rc/runner:<version>
   system:
     packageManager: apt
     packages:
       - jq
       - ripgrep
       - tmux
   userSpace:
     files:
       - path: ~/.tmux.conf
         content: |
           set -g mouse on
           set -g history-limit 50000
     setup:
       - name: dotfiles
         run: |
           git clone --depth 1 https://github.com/example/dotfiles ~/.dotfiles
           ~/.dotfiles/install.sh
         timeout: 5m
   runtime:
     env:
       EDITOR:
         type: literal
         value: vim
   ```

3. 执行构建。构建流程会先把 `system` 捕获并推送为 OCI 镜像，再在 home 卷中执行 `userSpace`：

   ```sh
   rcctl -n development env build devbox --file devbox.envspec.yaml --wait
   rcctl -n development env get devbox     # the revision lists its image
   ```

4. 基于 `devbox` 创建 <RcWorkspace />，确认系统软件包与 dotfiles 均已就位：

   ```sh
   rcctl -n development workspace create mine --env devbox
   rcctl -n development exec mine -- sh -c 'jq --version && rg --version && ls -a ~/.dotfiles'
   ```

新建的 Workspace 会运行捕获后的镜像，并从该环境的 home 卷<KubernetesCSIVolumeClone>克隆</KubernetesCSIVolumeClone>出独立副本。若 dotfiles 位于私有仓库，可在 setup 步骤中通过 secret 值注入凭据（详见[值](../../../reference/envspec.md#values)）。

## 下一步 {#next-steps}

- [示例](README.md)：浏览其他环境示例。
- [把环境挂接到 Workspace](../use.md#attach-environments-to-a-workspace)：了解 Workspace 挂载与激活环境的机制。
- [EnvSpec 参考](../../../reference/envspec.md)：查看完整字段说明。
