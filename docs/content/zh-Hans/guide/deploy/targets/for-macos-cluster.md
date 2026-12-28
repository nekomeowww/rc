# macOS（Virtual Kubelet）

本页帮助你在由 [`agoda-com/macOS-vz-kubelet`](https://github.com/agoda-com/macOS-vz-kubelet) 这个 Virtual Kubelet provider 提供的<KubernetesNode>节点</KubernetesNode>上，以虚拟机形式运行 <TechMacOS />（Darwin）<RcWorkspace />。[支持矩阵](../support-matrix.md)把 macOS 列为 Beta。

macOS-vz-kubelet 是一个 Virtual Kubelet provider：它的每个 <KubernetesPod /> 都是 Mac 主机上的一台 macOS 虚拟机。`rc` manager 仍然运行在 <TechLinux /> 上。设置了 `spec.os: darwin` 的 Workspace 会被调度到 macOS 虚拟 kubelet 节点，使用 macOS 路径，并通过 Pod exec 与客户机中的 `rc-kube` 通信。需要 Xcode、iOS Simulator 或其他仅限 macOS 的工具时，使用这种方式。

`rc` 把该 provider 当作虚拟机，而不是 Darwin 容器运行时：

- 第一个容器镜像是一个 macOS VM OCI 制品。
- Workspace 的持久化 home 数据是节点本地的主机目录，通过 VirtioFS 共享到客户机中。
- 一个 `postStart` hook 启动客户机中的 `rc-kube` supervisor。
- Pod 省略 `spec.os`（该字段只接受 Linux 和 Windows），改为通过 `kubernetes.io/os: darwin` 调度。

## 前提条件 {#prerequisites}

- 一台运行 macOS-vz-kubelet 并已注册为<KubernetesNode>节点</KubernetesNode>的 Mac 主机。该 provider 必须支持 exec `postStart` hook 和精确的 <Kubernetes /> argv。
- 一个 macOS VM 镜像，其中 `/usr/local/bin/rc-kube` 处有 arm64 的 `rc-kube` 二进制文件。
- 客户机的 <TechSSH /> 用户可以运行该文件，并能写入位于 `/Volumes/My Shared Files/home` 的 VirtioFS 共享目录。

## 把 `rc-kube` 构建进 VM 镜像 {#build-rc-kube-into-the-vm-image}

在源码检出目录中构建 macOS 二进制文件：

```sh
make build-darwin
```

把 `bin/darwin-arm64/rc-kube` 安装到 VM 镜像的 `/usr/local/bin/rc-kube`，并设为可执行。

`rc` 会在 VM 容器中设置 `MACOS_VZ_KUBERNETES_EXEC_ARGV=1`。这会在 provider 中开启精确 argv，同时让其他 <KubernetesPod /> 保留 provider 原有的按行解析的 hook 行为。

## 配置 manager {#configure-the-manager}

设置两个值：默认的 macOS VM 镜像，以及存放 <RcWorkspace /> home 的主机目录。

使用 <TechHelm />：

```yaml
managerConfig:
  config:
    runtime:
      darwinRunnerImage: registry.example.com/team/macos-xcode:26.3
      darwinWorkspaceRoot: /Users/user/.local/share/rc/workspaces
```

使用 Kustomize 清单时，在 manager 容器上设置环境变量：

```yaml
env:
  - name: RC_DARWIN_RUNNER_IMAGE
    value: registry.example.com/team/macos-xcode:26.3
  - name: RC_DARWIN_WORKSPACE_ROOT
    value: /Users/user/.local/share/rc/workspaces
```

这个根目录是 macOS-vz-kubelet 主机上的路径，不在 manager <KubernetesPod /> 中。每个 Workspace 使用 `<root>/<namespace>/<workspace>`，以 `DirectoryOrCreate` 方式创建。

> [!IMPORTANT]
> 让 Darwin Workspace 固定在拥有该目录的<KubernetesNode>节点</KubernetesNode>上。home 数据只存在于那台主机上。

## 创建并使用 Workspace {#create-and-use-a-workspace}

对于带有默认 macOS-vz-kubelet taint 的<KubernetesNode>节点</KubernetesNode>：

```sh
rcctl -n rc-dev workspace create xcode \
  --os darwin \
  --image registry.example.com/team/macos-xcode:26.3 \
  --node-selector kubernetes.io/hostname=<macos-node> \
  --toleration virtual-kubelet.io/provider=macos-vz:NoSchedule

rcctl -n rc-dev exec xcode -- xcodebuild -version
rcctl -n rc-dev exec --detach xcode -- your-gui-process
```

Darwin 默认不挂载 ServiceAccount token。<RcAgentCredential /> 和 <RcCredential /> 数据仍然通过 `rc` 进程协议传给进程，不需要 <Kubernetes /> 卷投射。

## 限制 {#limits}

| 方面 | 行为 |
| --- | --- |
| 不支持 | Darwin <RcWorkspaceEnvironment /> 克隆、<RcRepository /> 和 <RcWorktree /> <KubernetesPVC /> 挂载、<KubernetesConfigMap /> 挂载、<KubernetesSecret /> 挂载，以及 `rcctl workspace port-forward`。请求其中任何一项时，controller 会在创建 <KubernetesPod /> 之前报告一个 condition。 |
| 存储大小 | 由 macOS 主机的文件系统决定。`--size` 和 `--storage-class` 不适用。 |
| 挂起与恢复 | 删除并重建 VM Pod，保留共享的 <RcWorkspace /> home。VM 根文件系统会丢失，因此请把系统级工具以及 Xcode 和 Simulator 运行时装进基础 VM 镜像。 |
| 删除 | 不删除主机目录。管理员可以在 macOS 主机上归档或删除它。 |
| 日志 | Workspace 运行时，`rcctl logs` 使用 Pod exec。VM Pod 挂起后，`rc` 无法启动读取 transcript 的容器，因此请先恢复 Workspace 再读取日志。 |

## 下一步 {#next-steps}

- [支持矩阵](../support-matrix.md)：macOS Workspace 支持哪些功能。
- [运行 GUI 应用](../../../use-cases/run-gui-apps.md)：在 Workspace 中操作桌面应用。
- [命令行界面](../../cli/README.md)：exec、日志和进程。
