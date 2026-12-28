# macOS（Virtual Kubelet）

在通过 [`agoda-com/macOS-vz-kubelet`](https://github.com/agoda-com/macOS-vz-kubelet) 注册为 <KubernetesNode>节点</KubernetesNode>的 Mac 主机上，<TechMacOS />（Darwin）<RcWorkspace /> 以独立虚拟机运行（[支持矩阵](../support-matrix.md)中为 Beta）。`rc` <RcManager>manager</RcManager> 仍部署于 <TechLinux />；声明 `spec.os: darwin` 的 Workspace 会调度至该 Virtual Kubelet 节点，采用 macOS 路径并通过 Pod exec 与客户机内的 <RcKube>rc-kube</RcKube> 通信。适用于 Xcode、iOS Simulator 等仅限 macOS 的工具链。

`rc` 将 `macOS-vz-kubelet` 视为虚拟机提供方而非 Darwin 容器运行时：

- **VM 镜像：** 首容器镜像为 macOS VM OCI 制品。
- **持久化 home：** Workspace home 数据位于节点本地目录，经 VirtioFS 共享至客户机。
- **Supervisor 启动：** 通过 `postStart` hook 拉起客户机内的 `rc-kube` supervisor。
- **调度方式：** <KubernetesPod /> 省略 `spec.os`（Kubernetes 仅接受 `linux` 与 `windows`），改由 `kubernetes.io/os: darwin` 选择节点。

## 前提条件 {#prerequisites}

- 一台运行 `macOS-vz-kubelet` 且已注册为 <KubernetesNode>节点</KubernetesNode>的 Mac 主机，provider 需支持 exec `postStart` hook 与精确 <Kubernetes /> argv。
- 包含 `/usr/local/bin/rc-kube`（`arm64` 二进制）的 macOS VM 镜像。
- 客户机 <TechSSH /> 用户对 `/usr/local/bin/rc-kube` 具备执行权限，且对 VirtioFS 共享目录 `/Volumes/My Shared Files/home` 具备写权限。

## 把 `rc-kube` 构建进 VM 镜像 {#build-rc-kube-into-the-vm-image}

在仓库中构建 macOS 二进制，并将 `bin/darwin-arm64/rc-kube` 安装至 VM 镜像的 `/usr/local/bin/rc-kube`（赋予可执行权限）：

```sh
make build-darwin
```

`rc` 会向 VM 容器注入 `MACOS_VZ_KUBERNETES_EXEC_ARGV=1`，为该 Pod 开启精确 argv 解析，同时不影响 provider 对其他 <KubernetesPod /> 的默认按行 hook 行为。

## 配置 manager {#configure-the-manager}

配置默认 macOS VM 镜像以及存放 <RcWorkspace /> home 数据的宿主机根目录。

使用 <TechHelm />：

```yaml
managerConfig:
  config:
    runtime:
      darwinRunnerImage: registry.example.com/team/macos-xcode:26.3
      darwinWorkspaceRoot: /Users/user/.local/share/rc/workspaces
```

使用 Kustomize 清单（在 manager 容器设置 `env`）：

```yaml
env:
  - name: RC_DARWIN_RUNNER_IMAGE
    value: registry.example.com/team/macos-xcode:26.3
  - name: RC_DARWIN_WORKSPACE_ROOT
    value: /Users/user/.local/share/rc/workspaces
```

`darwinWorkspaceRoot` 是 `macOS-vz-kubelet` 宿主机路径，而非 manager <KubernetesPod /> 内路径。每个 Workspace 按 `DirectoryOrCreate` 挂载 `<root>/<namespace>/<workspace>`。

> [!IMPORTANT]
> 必须将 Darwin Workspace 固定在持有该目录的<KubernetesNode>节点</KubernetesNode>上，home 数据仅存于该宿主机本地。

## 创建并使用 Workspace {#create-and-use-a-workspace}

针对带有默认 `macOS-vz-kubelet` 污点的<KubernetesNode>节点</KubernetesNode>：

```sh
rcctl -n rc-dev workspace create xcode \
  --os darwin \
  --image registry.example.com/team/macos-xcode:26.3 \
  --node-selector kubernetes.io/hostname=<macos-node> \
  --toleration virtual-kubelet.io/provider=macos-vz:NoSchedule

rcctl -n rc-dev exec xcode -- xcodebuild -version
rcctl -n rc-dev exec --detach xcode -- your-gui-process
```

Darwin 默认关闭 <KubernetesServiceAccount /> token 挂载。<RcAgentCredential /> 与 <RcCredential /> 通过 `rc` 进程协议传递，不依赖 <Kubernetes /> 卷投射。

## 限制 {#limits}

| 方面 | 行为 |
| --- | --- |
| 不支持 | Darwin <RcWorkspaceEnvironment /> 克隆、<RcRepository /> 与 <RcWorktree /> <KubernetesPVC /> 挂载、<KubernetesConfigMap /> 挂载、<KubernetesSecret /> 挂载以及 `rcctl workspace port-forward`。请求任一项时，控制器在创建 <KubernetesPod /> 前即在状态条件中报错。 |
| 存储大小 | 取决于 macOS 宿主机文件系统；`--size` 与 `--storage-class` 不生效。 |
| 挂起与恢复 | 删除并重建 VM Pod，保留共享的 <RcWorkspace /> home 目录；VM 根文件系统会丢失，系统级工具及 Xcode、Simulator 运行时需预装在基础 VM 镜像中。 |
| 删除 | 不自动删除宿主机目录，由管理员在 macOS 主机上归档或清理。 |
| 日志 | Workspace 运行期间，`rcctl logs` 通过 Pod exec 读取日志。VM Pod 挂起后无法启动 transcript 读取容器，需先恢复 Workspace 再查看日志。 |

## 下一步 {#next-steps}

- [支持矩阵](../support-matrix.md)：macOS Workspace 支持范围。
- [运行 GUI 应用](../../../use-cases/run-gui-apps.md)：在 Workspace 中操控桌面应用。
- [命令行界面](../../cli/README.md)：exec、日志与进程管理。
