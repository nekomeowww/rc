# 快速开始

本页帮助你用 `rcctl` 创建第一个 <RcWorkspace />，并在其中运行一条命令。

你会把一个 <TechGit /> 仓库镜像到集群中，从中分出一个 <RcWorktree />，把这个 Worktree 挂载到持久化 Workspace 中，然后打开一个 shell。在已经运行 rc 的集群上，整个过程只需几分钟。

## 前提条件 {#prerequisites}

这些检查都是只读的。它们假定 rc 安装在<KubernetesNamespace>命名空间</KubernetesNamespace> `rc-system` 中，与[安装](../deploy/installation.md)一致。

<Prerequisites check="kubectl cluster-info
kubectl get crd workspaces.workspaces.rc.ayaka.io repositories.repositories.rc.ayaka.io worktrees.repositories.rc.ayaka.io
kubectl -n rc-system get deploy rc-controller-manager
kubectl get storageclass csi-hostpath-sc -o jsonpath='{.volumeBindingMode}'
kubectl get namespace development">
<Prerequisite title="一个能访问该集群的 kubeconfig" command="kubectl cluster-info">

`rcctl` 读取 kubeconfig 的方式与 `kubectl` 相同。

</Prerequisite>
<Prerequisite title="rc 已安装" command="kubectl get crd workspaces.workspaces.rc.ayaka.io repositories.repositories.rc.ayaka.io worktrees.repositories.rc.ayaka.io
kubectl -n rc-system get deploy rc-controller-manager">

见[安装](../deploy/installation.md)。如果想在自己的机器上试用 rc，可以按该页 Kind 一节的说明，使用一个用完即弃的 Kind 集群。

</Prerequisite>
<Prerequisite title="一个支持 CSI 卷克隆和 Immediate 绑定的 StorageClass" command="kubectl get storageclass csi-hostpath-sc -o jsonpath='{.volumeBindingMode}'">

命令输出 `Immediate`。示例使用 `csi-hostpath-sc`，它由 Kind 环境创建。请替换成你自己的 StorageClass。<KubernetesCSI>CSI 驱动</KubernetesCSI>能否克隆卷，见它的文档。

</Prerequisite>
<Prerequisite title="一个用于存放 Workspace 的命名空间" command="kubectl get namespace development">

示例使用 `development`。

</Prerequisite>
</Prerequisites>

## 安装 rcctl {#install-rcctl}

在 <TechMacOS /> 或 <TechLinux /> 上用 Homebrew 安装 `rcctl`：

```sh
brew install --cask nekomeowww/rc/rcctl
```

如需发布版二进制文件或使用 `go install`，见[安装](../deploy/installation.md)。

每条命令都接受 `--kubeconfig`、`--context` 和 `--namespace`（`-n`）。示例中都传入 `-n development`。

## 镜像仓库 {#mirror-a-repository}

Repository 是一个 <TechGit /> 远端的镜像，存放在集群中的 <KubernetesPVC /> 上。创建一个：

```sh
rcctl -n development repo clone https://github.com/nekomeowww/rc.git \
  --name rc \
  --storage-class csi-hostpath-sc
```

该命令会等待镜像就绪。公开仓库不需要凭据。对于私有仓库，请先按[导入凭据](../cli/credentials.md)中的说明导入一个<RcCredential>凭据</RcCredential>。

## 分出 Worktree {#branch-a-worktree}

Worktree 是一份独立的检出，通过克隆 <RcRepository /> 的 <KubernetesPVC /> 生成。它有自己的分支、文件和 <TechGit /> 历史，所以一个 <RcWorktree /> 中的修改不会影响其他 Worktree。

```sh
rcctl -n development worktree add --repo rc --name rc-dev --branch feat/demo
```

## 创建 Workspace {#create-a-workspace}

Workspace 是一台持久化的开发机，带有自己的 home 卷。创建一个，并把 <RcWorktree /> 挂载到 `/workspace/rc`：

```sh
rcctl -n development workspace create dev \
  --image ghcr.io/nekomeowww/rc/runner:<version> \
  --storage-class csi-hostpath-sc

rcctl -n development workspace mount worktree rc-dev --workspace dev --path rc
```

把 `<version>` 替换为你的<RcManager>控制器</RcManager>所运行的 rc 版本。不指定 `--image` 时，会使用控制器的默认 <RcRunnerImage>runner 镜像</RcRunnerImage>。

## 运行命令 {#run-a-command}

在 <RcWorktree /> 中打开一个交互式 shell：

```sh
rcctl -n development exec -it --cwd /workspace/rc dev -- sh
```

`rcctl` 的参数要放在 <RcWorkspace /> 名称之前。`--` 之后的所有内容都是要运行的命令。命令在 <RcWorkspacePod /> 内的托管程序 `rc-kube` 下运行，所以即使终端断开，它也会继续运行。

## 日常命令 {#day-2-commands}

```sh
rcctl -n development ps                    # 列出正在运行的进程
rcctl -n development logs <process-id>     # 读取进程输出记录
rcctl -n development attach <process-id>   # 重新连接到正在运行的终端
rcctl -n development cp ./file dev:/workspace/rc/file   # 把文件复制到 Workspace
rcctl -n development workspace stop dev    # 暂停计算，保留存储
rcctl -n development workspace start dev   # 重新启动
rcctl -n development doctor                # 只读的健康与存储检查
```

## 清理 {#clean-up}

先删除 <RcWorkspace />，再删除 <RcWorktree /> 和 <RcRepository />：

```sh
rcctl -n development workspace delete dev
rcctl -n development worktree delete rc-dev
rcctl -n development repo delete rc
```

用 `worktree add` 添加的 Worktree 有自己独立的生命周期，所以删除 Workspace 不会删除它。

## 下一步 {#next-steps}

- [概念](concepts.md)：你刚才用到的资源，以及它们之间的关系。
- [命令行界面](../cli/README.md)：凭据、`repo sync`、临时运行、生命周期和进程。
- [Workspace 环境](../environments/README.md)：让每个新 <RcWorkspace /> 都带有相同的工具。
- [协议与 SDK](../connect/README.md)：通过 <TechE2B /> 或 <TechOpenSandbox /> SDK 使用 Workspace。
