# Home 环境中的系统软件包和 dotfiles {#example-system-packages-and-dotfiles}

目标：一个 <RcHomeEnvironment>Home 环境</RcHomeEnvironment>，在 <RcRunnerImage>runner 镜像</RcRunnerImage>之上添加 `jq`、`ripgrep` 和 `tmux`，并配置你的 dotfiles，使由它创建的每个 <RcWorkspace /> 一启动就可以开始工作。

系统软件包会修改根文件系统，而卷不包含根文件系统。rc 通过捕获镜像来保留它们，所以这个<RcWorkspaceEnvironment>环境</RcWorkspaceEnvironment>需要一个你可以推送的 OCI 镜像仓库。

## 前提条件 {#prerequisites}

<Prerequisites check="rcctl -n <namespace> env list
kubectl get storageclass">
<Prerequisite title="rcctl 能访问命名空间" command="rcctl -n <namespace> env list">

已安装 `rcctl`，且 kubeconfig 指向该集群。见[命令行界面](../../cli/README.md#install)。

</Prerequisite>
<Prerequisite title="能克隆卷的 StorageClass" command="kubectl get storageclass">

它必须由 <KubernetesCSI>CSI 驱动</KubernetesCSI>提供。用 `--storage-class` 指定，或把它设为默认。Kind 的 `standard` 类不能克隆卷。见[StorageClass 要求](../../operate/storage-volumes.md#storageclass-requirements)。

</Prerequisite>
<Prerequisite title="一个你可以推送的 OCI 镜像仓库">

rc 把系统部分捕获为镜像推送到这里，例如 `registry.example.com/envs/<name>`。你需要具有推送权限的用户名和令牌。

</Prerequisite>
<Prerequisite title="Build Pod 能访问软件包来源">

Build（构建）会在集群内下载 <RcEnvSpec /> 中列出的内容，例如 conda-forge 软件包或工具发行版。

</Prerequisite>
</Prerequisites>

## 步骤 {#steps}

1. 创建推送用的 <KubernetesSecret /> 和 <RcHomeEnvironment>Home 环境</RcHomeEnvironment>，然后让 `spec.distribution.image` 指向一个仓库。`rcctl env create` 没有对应的标志：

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

2. 编写 <RcEnvSpec />。`base.image` 必须是<RcWorkspaceEnvironment>环境</RcWorkspaceEnvironment>的镜像，因为捕获会在它之上添加一层：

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

3. 构建。Build 会先把 `system` 捕获到镜像中，然后在 home 卷上运行 `userSpace`：

   ```sh
   rcctl -n development env build devbox --file devbox.envspec.yaml --wait
   rcctl -n development env get devbox     # the revision lists its image
   ```

4. 从它创建 <RcWorkspace /> 并检查：

   ```sh
   rcctl -n development workspace create mine --env devbox
   rcctl -n development exec mine -- sh -c 'jq --version && rg --version && ls -a ~/.dotfiles'
   ```

该 Workspace 运行捕获的镜像，并从环境 home 的<KubernetesCSIVolumeClone>克隆</KubernetesCSIVolumeClone>开始。私有 dotfiles 仓库需要凭据：在 setup 步骤中从 secret 值读取它（参见[值](../../../reference/envspec.md#values)）。

## 下一步 {#next-steps}

- [示例](README.md)：其他示例。
- [把环境挂接到 Workspace](../use.md#attach-environments-to-a-workspace)：Workspace 如何使用环境。
- [EnvSpec 参考](../../../reference/envspec.md)：文件的每个字段。
