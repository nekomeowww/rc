# Windows 11

本页帮助你在 <TechWindows /> <KubernetesNode>节点</KubernetesNode>上的 Windows 容器中运行 <RcWorkspace /> 和 <RcWorkspaceEnvironment>Environment</RcWorkspaceEnvironment>。

::: warning 实验性，无桌面
Windows 容器 Workspace 是实验性的（见[支持矩阵](../support-matrix.md)）。它没有桌面：进程运行在 Windows 容器中，没有交互式桌面会话。如果需要桌面（DWM/DXGI 捕获、GUI 自动化或 Hyper-V GPU 分区），请使用 [Windows（Virtual Kubelet）](for-windows-hyperv-cluster.md)。
:::

`rc` manager 仍然运行在 <TechLinux /> 上。在 Workspace 上设置 `spec.os: windows` 后，`rc` 会选择 Windows 节点，使用 Windows 路径和 PowerShell 生命周期脚本，并通过本地命名管道与 <RcKube>supervisor</RcKube> 通信。API 默认仍然是 Linux。构建或测试 Windows 软件时，使用这种方式。如果需要完整的交互式桌面会话（DWM/DXGI）或 Hyper-V GPU Partitioning，请改用 [Windows（Virtual Kubelet）](for-windows-hyperv-cluster.md)。

## 前提条件 {#prerequisites}

- 集群中有一个 <TechWindows /> <KubernetesNode>节点</KubernetesNode>。要为开发接入一台 Windows 11 机器，见 [Windows 11 节点配置](for-windows-11-worker.md)。
- 一个 Windows runner 镜像。见[构建 Windows 镜像](#build-a-windows-image)。
- 一个支持 Windows 和所选节点的存储驱动。见[存储与初始化](#storage-and-initialization)。

## 运行时约定 {#runtime-contract}

| 行为 | Windows 实现 |
| --- | --- |
| 运行时镜像 | `PATH` 上有原生的 `rc-kube.exe` 和 `rcctl.exe`；entrypoint 运行给定的 argv |
| home 与 transcript | 位于 `C:\home\agent` 的持久卷 |
| 开发检出 | 位于 `C:\workspace\<mount>` 的 <RcWorktree /> <KubernetesPVC />；未挂载的路径保留在容器本地 |
| 临时凭据 | `C:\run\rc`；所属进程退出时删除 |
| <RcKube>supervisor</RcKube> 连接 | 仅所有者可访问的 `\\.\pipe\rc-kube` |
| 交互式进程 | ConPTY，支持 attach 和调整大小 |
| 进程清理 | 每个进程树一个嵌套 Job Object；进程在运行前就被分配进去 |
| 就绪检查 | 生命周期初始化成功后执行 `rc-kube.exe health` |

## 构建 Windows 镜像 {#build-a-windows-image}

[Windows Dockerfile](../../../../../../docker/images/runner-windows/Dockerfile) 有一个 `runner` target 和一个派生的 `codex` target。见它的[构建说明](../../../../../../docker/images/runner-windows/README.md)。请与 <TechLinux /> 镜像分开，在能构建 <TechWindows /> 镜像的运行时上构建这些镜像。它们使用容器本地的管理员账户来安装开发工具和创建凭据符号链接，不请求 HostProcess 权限。

## 配置默认镜像 {#configure-the-default-image}

在每个 <RcWorkspace /> 上设置 <TechWindows /> 镜像，或在 manager 中设置默认值：

| 安装方式 | 设置项 |
| --- | --- |
| <TechHelm /> | `managerConfig.config.runtime.windowsRunnerImage` |
| Kustomize 或命令行参数 | `RC_WINDOWS_RUNNER_IMAGE` 或 `--windows-runner-image` |

如果没有 Windows 默认镜像，Workspace 也没有设置镜像，Workspace 会报告 `ImageRequired`。`rc` 从不回退到 <TechLinux /> runner。OS 与 <KubernetesNode>node</KubernetesNode> selector 冲突时会报告 `OSPlacementConflict`。OS 不可修改，<RcWorkspaceEnvironment>Environment</RcWorkspaceEnvironment> 克隆必须与其来源使用相同的 OS。

> [!NOTE]
> 运行时镜像要与 manager 一起升级。生成的运行时 <KubernetesPod /> 使用 `rc-kube health` 做就绪检查，Linux Pod 也一样。运行时模板变更可能会替换现有的 <RcWorkspacePod />，因此在发布 manager 之前，请保存临时检出中的改动。

## 存储与初始化 {#storage-and-initialization}

使用支持 <TechWindows /> 和所选<KubernetesNode>节点</KubernetesNode>的存储驱动。<RcWorkspaceEnvironment>Environment</RcWorkspaceEnvironment> 的 current 与 draft 提升以及 <RcWorkspace /> 克隆还需要 <KubernetesPVC /> 克隆。一个现在可用的 <TechLinux /> NFS 或 local-path <KubernetesStorageClass /> 并不能证明它支持 Windows。`rc` 不会安装 Windows 存储驱动。

> [!WARNING]
> 早期的容器栈在 `hostPath` 和 `emptyDir` 挂载上重命名目录会失败。之后，基于 NTFS 的 Windows 原生 SMB 已通过目录符号链接和最小 pnpm workspace 测试。这并不能证明它与 Samba 服务器或所有 <KubernetesCSI>CSI 驱动</KubernetesCSI>兼容。依赖它之前，请在你的存储上测试克隆、subpath 挂载、链接和重命名。

Windows 的 `lifecycle.initialize` 动作在 supervisor 容器接受请求之前于该容器中运行。这样它们创建的文件会留在容器的可写层中；单独的 init 容器无法填充这一层。脚本在 PowerShell 中以终止性错误处理方式运行，并返回最后一条原生命令的退出码。在包含多条原生命令的脚本中，请自行检查每条命令的退出码。精确的 `command` argv 会跳过 shell。

Pod 替换和挂起会丢弃本地检出和缓存。每次启动时从 <RcRepository /> 或保留的 home 快照初始化，并在挂起前保存你想保留的改动。`rc` 不会把本地改动复制回存储。<RcWorktree /> PVC 的内容在 Pod 替换后仍然保留；容器本地缓存则不会。

## Repository 与 Worktree 挂载 {#repository-and-worktree-mounts}

Windows <RcWorkspace /> 接受与 <TechLinux /> 相同的 <RcRepository /> 和 <RcWorktree /> 挂载 API。

- 挂载路径保持相对路径并以斜杠分隔（例如 `source`），渲染为 `C:\workspace\source`。
- Repository 挂载保持只读。可写 Worktree 保持与 Linux 相同的独占写访问。
- Repository 同步和显式的 Worktree bootstrap <KubernetesJob /> 仍然在 Linux 上运行。请为父卷和子卷使用同时支持 Linux 和 Windows 挂载以及 <KubernetesCSI /> <KubernetesPVC /> 克隆的 <KubernetesStorageClass />。更改子卷的 StorageClass 并不会把现有的 ext4 父卷转换成 Windows 可用的文件系统。
- 关联的 Worktree 卷还会挂载到 `C:\mnt\rc\worktrees\<name>`，这样 Git for Windows 可以在 C 盘上解析它们现有的 `/mnt/rc/worktrees/...` 元数据。`rc` 不会重写这些元数据，也不会在每次启动时重置检出。
- 生成的根检出在主运行时容器中用 PowerShell 设置分支。Worktree 在运行时初始化成功后才就绪。

把可重建的存储放在挂载的源码目录之外，并为每个 Worktree 使用单独的虚拟 store。运行时被替换后，容器本地的目标消失，持久化的 `node_modules` 链接可能会失效；复用之前请重新安装并检查依赖解析。CSI 克隆不是即时快照，`rc` 也不会为每个 PVC 设置 SMB 目录配额。

## 创建 Windows Workspace {#create-a-windows-workspace}

在 [Windows 示例](../../../../../../config/samples/workspaces_v1alpha1_workspace_windows.yaml)中修改镜像和 <KubernetesStorageClass />。然后在 POSIX shell 中，从仓库根目录运行以下命令：

```sh
kubectl apply -f config/samples/workspaces_v1alpha1_workspace_windows.yaml
kubectl wait workspace/windows --for=condition=Ready --timeout=180s
rcctl exec windows -- powershell.exe -NoProfile -Command '$PSVersionTable.PSVersion'
```

该示例创建一个通用运行时，默认工作目录为 `C:\workspace`。应用源码、依赖、开发命令和截图工具属于应用自己的仓库。例如，一个 Electron 应用会安装它自己的 Electron 版本，并自带捕获工具。

## 使用 `rcctl` 和 agent 镜像 {#use-rcctl-and-agent-images}

`rcctl workspace create` 和 `rcctl run` 接受 `--os windows`、`--node-selector key=value` 以及可重复的 `--toleration os=windows:NoSchedule`。从 <RcWorkspaceEnvironment>Environment</RcWorkspaceEnvironment> 创建的 <RcWorkspace /> 在省略这些参数时会继承 Environment 的 OS 和放置规则。临时运行继承相同的默认值。进程生命周期、保留的 transcript、环境投射和 agent 凭据选择都与 <TechLinux /> 上一致。

Codex 镜像把它的原生可执行文件和配套工具放在 `PATH` 上，因此 `rcctl exec <name> -- codex ...` 会运行精确的 argv。`.cmd` 和 `.bat` 脚本需要显式的 shell，例如 `cmd.exe /d /s /c ...`，或者使用 PowerShell 生命周期脚本。不经过 shell 创建进程时无法运行批处理 shim。

## 故障排查 {#troubleshooting}

### Git SSH 认证失败 {#git-ssh-authentication-fails}

1. 在 <RcWorkspace /> 上允许 <TechSSH /> Private Key <RcCredential />，并在进程上选中它。
2. 使用 SSH 远端，并用 `git ls-remote <remote> HEAD` 检查访问权限。
3. Git for Windows 自带的 SSH 解析 home 路径和带盘符的 `Include` 路径的方式可能与原生 SSH 不同。`rc` 通过 `GIT_SSH_COMMAND` 提供一份包含所选 SSH 片段的临时配置，并在退出时删除。
4. 显式设置或继承的 `GIT_SSH_COMMAND` 或 `GIT_SSH` 优先。如果认证仍然失败，请检查这些覆盖项以及所有自定义的 `Include` 路径。

### 命令在输出之前就失败 {#a-command-fails-before-it-writes-output}

检查客户端、controller 和 runner 的版本是否兼容。然后读取进程的终止原因和 transcript。

| 退出码 | 含义 |
| --- | --- |
| `125` | transcript 打开后准备阶段失败。 |
| `127` | 命令不存在。 |
| `126` | 命令无法运行。 |

修正配置后创建一个新进程：用相同的标识重试会返回它保留的失败结果。如果在启动前取消，则会回滚准备阶段。

## 测试覆盖范围 {#what-is-tested}

测试覆盖 <TechWindows /> Job Object 子进程清理、命名管道请求、ConPTY 的启动、调整大小和停止、凭据生命周期、PowerShell 的 Unicode 与失败处理、感知 OS 的 <KubernetesPod /> 生成，以及 <KubernetesCRD /> 的 OS 不可变性。原生运行时测试在 Windows 上运行。controller 测试使用 envtest 和 fake <Kubernetes /> 客户端。隔离的 Kind e2e 测试套件不包含 Windows <KubernetesNode>节点</KubernetesNode>。见[历史渲染实验](../../../../../research/windows-electron-experiment.md)。

应用集成测试用例应放在单独的仓库中，并使用真实的 <RcWorkspace /> <RcRepository /> 和 <RcWorktree /> 挂载：检出布局、依赖安装、文件系统操作、源码重载、构建产物，以及跨挂起或 Pod 替换的进程清理。把 demo 复制到容器的可写层并不能测试这条路径。早期的 Electron 实验只证明了原生渲染和进程监管，没有覆盖 Repository 和 Worktree 挂载路径。

## 下一步 {#next-steps}

- [Windows 11 节点配置](for-windows-11-worker.md)：为开发接入一个 Windows 11 节点。
- [Windows（Virtual Kubelet）](for-windows-hyperv-cluster.md)：完整的桌面会话。
- [支持矩阵](../support-matrix.md)：Windows Workspace 支持哪些功能。
