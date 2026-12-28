# 快速开始

几分钟内从零跑通一台 <RcWorkspace />，体验 <Rcctl /> 的核心流程：

1. *（可选）* 在本地拉起临时 Kind 集群并安装 `rc`；
2. 将 <TechGit /> 仓库镜像到集群一次；
3. 从镜像秒级克隆出独立的 <RcWorktree />；
4. 挂进持久化 <RcWorkspace /> 并打开 shell。

## 准备本地 Kind 集群（可选） {#setup-kind}

如果手头已经有装好 `rc` 的 <Kubernetes /> 集群，可以直接跳到[前提条件](#prerequisites)。

想在本地（<TechMacOS /> 或 <TechLinux />）快速试用，需先备好 <TechDocker />、[Kind](https://kind.sigs.k8s.io/)、<KubernetesKubectl /> 和 <TechHelm />：

```sh
git clone https://github.com/nekomeowww/rc.git
cd rc

make setup-kind KIND_CLUSTER=rc-dev
kubectl config use-context kind-rc-dev
kubectl create namespace development --dry-run=client -o yaml | kubectl apply -f -
```

`make setup-kind` 会创建 Kind 集群并自动装好 `csi-driver-host-path` 与 `csi-hostpath-sc` <KubernetesStorageClass />（Kind 自带的 `standard` 存储类不支持卷克隆）。

接着用 Kind 预设安装 `rc`，等待控制器就绪：

```sh
helm upgrade --install rc oci://ghcr.io/nekomeowww/rc/charts/rc \
  --namespace rc-system --create-namespace \
  -f charts/rc/examples/values-kind.yaml

kubectl rollout status deployment/rc-controller-manager -n rc-system
```

> [!NOTE]
> Kind 集群的卷数据存放在本地节点容器内，且卷克隆会执行完整文件拷贝，仅适合临时试用；正式集群部署见[安装指南](../deploy/installation.md)。

## 前提条件 {#prerequisites}

以下只读检查用来确认集群已就绪，默认 `rc` 在 `rc-system` <KubernetesNamespace>命名空间</KubernetesNamespace>、Workspace 在 `development`、<KubernetesStorageClass /> 为 `csi-hostpath-sc`（与上面的 Kind 步骤一致）。

<Prerequisites check="kubectl cluster-info
kubectl get crd workspaces.workspaces.rc.ayaka.io repositories.repositories.rc.ayaka.io worktrees.repositories.rc.ayaka.io
kubectl -n rc-system get deploy rc-controller-manager
kubectl get storageclass csi-hostpath-sc -o jsonpath='{.volumeBindingMode}'
kubectl get namespace development">
<Prerequisite title="可用的 kubeconfig" command="kubectl cluster-info">

`rcctl` 沿用 <KubernetesKubectl /> 的 kubeconfig 规则，能连通集群即可。

</Prerequisite>
<Prerequisite title="集群已安装 rc" command="kubectl get crd workspaces.workspaces.rc.ayaka.io repositories.repositories.rc.ayaka.io worktrees.repositories.rc.ayaka.io
kubectl -n rc-system get deploy rc-controller-manager">

尚未安装可按上面的[准备本地 Kind 集群](#setup-kind)快速拉起，或在已有集群上参考[安装指南](../deploy/installation.md)。

</Prerequisite>
<Prerequisite title="支持 CSI 卷克隆与 Immediate 绑定的 StorageClass" command="kubectl get storageclass csi-hostpath-sc -o jsonpath='{.volumeBindingMode}'">

正常应输出 `Immediate`。非 Kind 集群请换成底层 <KubernetesCSI>CSI 驱动</KubernetesCSI>支持<KubernetesCSIVolumeClone>卷克隆</KubernetesCSIVolumeClone>的 StorageClass。

</Prerequisite>
<Prerequisite title="用于运行 Workspace 的命名空间" command="kubectl get namespace development">

未创建则新建 `development`，或用 `-n` 换成已有命名空间。

</Prerequisite>
</Prerequisites>

## 安装 rcctl {#install-rcctl}

在 <TechMacOS /> 或 <TechLinux /> 上用 Homebrew 安装（预编译二进制和 `go install` 见[安装指南](../deploy/installation.md)）：

```sh
brew install --cask nekomeowww/rc/rcctl
```

所有命令都支持 `--kubeconfig`、`--context` 和 `--namespace`（`-n`），下文统一用 `-n development`。

## 1. 镜像仓库 {#mirror-a-repository}

通过 <RcRepository /> 在 PVC 上维护一份持久化的 Git 镜像，供后续 Worktree 本地克隆：

```sh
rcctl -n development repo clone https://github.com/nekomeowww/rc.git \
  --name rc \
  --storage-class csi-hostpath-sc
```

- 命令会等待首次镜像同步完成。
- 公开仓库无需凭据；私有仓库需先导入 <RcCredential />（见[导入凭据](../cli/credentials.md)）。

## 2. 分出 Worktree {#branch-a-worktree}

基于 Repository 镜像，通过 <KubernetesCSIVolumeClone>CSI 卷克隆</KubernetesCSIVolumeClone>秒级分出一份独立的 <RcWorktree />（各自拥有分支、工作区和 Git 历史）：

```sh
rcctl -n development worktree add --repo rc --name rc-dev --branch feat/demo
```

## 3. 创建 Workspace 并挂载 Worktree {#create-a-workspace}

在 `rc` 中，<RcWorkspace /> 可以看作一台持久化开发机，自带独立的 home 卷。创建后挂载 Worktree：

```sh
rcctl -n development workspace create dev \
  --image ghcr.io/nekomeowww/rc/runner:<version> \
  --storage-class csi-hostpath-sc

rcctl -n development workspace mount worktree rc-dev --workspace dev --path rc
```

- 将 `<version>` 替换为<RcManager>控制器</RcManager>运行的 `rc` 版本；省略 `--image` 则使用默认 <RcRunnerImage>runner 镜像</RcRunnerImage>。
- 挂载后的 Worktree 位于 `/workspace/<path>`。

## 4. 打开 shell {#run-a-command}

在挂载好的 Worktree 中启动交互式 shell：

```sh
rcctl -n development exec -it --cwd /workspace/rc dev -- sh
```

- `rcctl` 参数写在 Workspace 名称之前，`--` 之后是在容器内执行的命令。
- 进程由 <RcWorkspacePod /> 内的 <RcKube /> 托管，关闭本地终端也不会中断。

## 常用日常命令 {#day-2-commands}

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

试用完毕后，依次清理上面创建的资源：

```sh
rcctl -n development workspace delete dev
rcctl -n development worktree delete rc-dev
rcctl -n development repo delete rc
```

`worktree add` 创建的 Worktree 生命周期独立，删除 Workspace 只会解除挂载，不会删掉代码。

如果前面拉起了临时 Kind 集群，也可以一并删掉：

```sh
make cleanup-kind KIND_CLUSTER=rc-dev
```

## 下一步 {#next-steps}

- [概念](concepts.md)：了解 Repository、Worktree 和 Workspace 的关系。
- [命令行界面](../cli/README.md)：凭据、`repo sync`、临时运行、生命周期与进程管理。
- [Workspace 环境](../environments/README.md)：用 <RcWorkspaceEnvironment /> 跨 Workspace 复用统一工具链。
- [协议与 SDK](../connect/README.md)：通过 <TechSSH />、<TechE2B /> 或 <TechOpenSandbox /> SDK 连接。
