# Windows 11

声明 `spec.os: windows` 的 <RcWorkspace /> 与 <RcWorkspaceEnvironment /> 可作为原生 <TechWindows /> 容器运行在 Windows <KubernetesNode>节点</KubernetesNode>上。

::: warning 实验性，无桌面
Windows 容器 Workspace 处于实验阶段（见[支持矩阵](../support-matrix.md)）且无交互式桌面会话。如需桌面环境（DWM/DXGI 捕获、GUI 自动化或 Hyper-V GPU 分区），请改用 [Windows（Virtual Kubelet）](for-windows-hyperv-cluster.md)。
:::

`rc` <RcManager>manager</RcManager> 仍部署于 <TechLinux />（API 默认 OS 仍为 Linux）。设置 `spec.os: windows` 后，`rc` 自动调度至 Windows 节点，使用 Windows 路径与 PowerShell 生命周期脚本，并通过本地命名管道与 <RcKube>supervisor</RcKube> 通信。适用于无桌面的 Windows 软件构建与测试。

## 前提条件 {#prerequisites}

- 集群内具备可用的 <TechWindows /> <KubernetesNode>节点</KubernetesNode>（开发期接入 Windows 11 主机见 [Windows 11 节点配置](for-windows-11-worker.md)）。
- 可用的 Windows <RcRunnerImage>runner 镜像</RcRunnerImage>（见[构建 Windows 镜像](#build-a-windows-image)）。
- 支持 Windows 及目标节点的存储驱动（见[存储与初始化](#storage-and-initialization)）。

## 运行时约定 {#runtime-contract}

| 行为 | Windows 实现 |
| --- | --- |
| 运行时镜像 | `PATH` 中包含原生 `rc-kube.exe` 与 `rcctl.exe`；entrypoint 执行传入的 argv |
| home 与 transcript | 位于 `C:\home\agent` 的持久卷 |
| 开发检出 | 位于 `C:\workspace\<mount>` 的 <RcWorktree /> <KubernetesPVC />；未挂载路径保留在容器本地 |
| 临时凭据 | `C:\run\rc`；所属进程退出时删除 |
| <RcKube>supervisor</RcKube> 连接 | 仅所有者可访问的 `\\.\pipe\rc-kube` |
| 交互式进程 | ConPTY，支持 attach 与窗口尺寸调整 |
| 进程清理 | 每个进程树绑定独立嵌套 Job Object，进程运行前即加入 |
| 就绪检查 | 生命周期初始化完成后执行 `rc-kube.exe health` |

## 构建 Windows 镜像 {#build-a-windows-image}

[Windows Dockerfile](../../../../../../docker/images/runner-windows/Dockerfile) 提供 `runner` 目标及派生的 `codex` 目标（详见[构建说明](../../../../../../docker/images/runner-windows/README.md)）：

- 需在支持构建 <TechWindows /> 镜像的运行时上与 <TechLinux /> 镜像分开构建。
- 容器内使用本地管理员账户执行开发工具安装与凭据符号链接创建，不申请 HostProcess 权限。

## 配置默认镜像 {#configure-the-default-image}

可在单个 <RcWorkspace /> 上指定 <TechWindows /> 镜像，或在 manager 中配置集群默认值：

| 安装方式 | 配置项 |
| --- | --- |
| <TechHelm /> | `managerConfig.config.runtime.windowsRunnerImage` |
| Kustomize 或命令行参数 | `RC_WINDOWS_RUNNER_IMAGE` 或 `--windows-runner-image` |

校验与不可变规则：

- **不回退至 Linux：** 未配置 Windows 默认镜像且未设置 `spec.image` 时，Workspace 报告 `ImageRequired`；`rc` 不会回退到 <TechLinux /> runner。
- **调度冲突：** OS 与 <KubernetesNode>节点</KubernetesNode>选择器冲突时报告 `OSPlacementConflict`。
- **OS 不可变：** 创建后不可修改 `spec.os`，且 <RcWorkspaceEnvironment /> 克隆必须与源环境 OS 一致。

> [!NOTE]
> 请将运行时镜像与 manager 同步升级。生成的运行时 <KubernetesPod />（含 Linux Pod）均依赖 `rc-kube health` 做就绪检查；运行时模板变更会触发重建现有 <RcWorkspacePod />，发布 manager 前请保存临时检出中的改动。

## 存储与初始化 {#storage-and-initialization}

- **存储驱动：** 需选用同时支持 <TechWindows /> 与目标<KubernetesNode>节点</KubernetesNode>的存储驱动；<RcWorkspaceEnvironment /> 的 current/draft 提升与 <RcWorkspace /> 克隆还要求支持 <KubernetesPVC /> 克隆。已有的 <TechLinux /> NFS 或 local-path <KubernetesStorageClass /> 不代表兼容 Windows，`rc` 不负责安装 Windows 存储驱动。
- **生命周期脚本：** Windows `lifecycle.initialize` 在 supervisor 容器开始接受请求前直接运行于该容器内，确保产出文件落在容器可写层（独立 init 容器无法写入该层）。脚本在 PowerShell 中以终止性错误处理执行，返回最后一条原生命令的退出码；含多条原生命令时需显式检查各步退出码。精确 `command` argv 会跳过 shell。
- **持久化边界：** Pod 替换与挂起会丢弃容器本地检出与缓存，`rc` 不会将本地改动回写到存储。每次启动需从 <RcRepository /> 或保留的 home 快照初始化，挂起前先保存改动。<RcWorktree /> PVC 数据跨 Pod 替换保留，容器本地缓存则不保留。

> [!WARNING]
> 早期容器栈在 `hostPath` 与 `emptyDir` 挂载上存在目录重命名失败问题。基于 NTFS 的 Windows 原生 SMB 已通过目录符号链接与最小 pnpm workspace 验证，但这不保证兼容 Samba 服务器或所有 <KubernetesCSI>CSI 驱动</KubernetesCSI>。投入使用前请在目标存储上实测克隆、subpath 挂载、符号链接与重命名。

## Repository 与 Worktree 挂载 {#repository-and-worktree-mounts}

Windows <RcWorkspace /> 复用与 <TechLinux /> 一致的 <RcRepository /> 与 <RcWorktree /> 挂载 API：

- **路径渲染：** 挂载路径保持相对斜杠写法（如 `source`），在容器内渲染为 `C:\workspace\source`。
- **访问权限：** Repository 挂载保持只读；可写 Worktree 保持与 Linux 一致的独占写锁。
- **跨 OS Job 与 StorageClass：** Repository 同步及显式 Worktree bootstrap <KubernetesJob /> 仍在 Linux 上运行。父卷与子卷必须使用同时支持 Linux/Windows 挂载与 <KubernetesCSI /> <KubernetesPVC /> 克隆的 <KubernetesStorageClass />；仅修改子卷 StorageClass 不会将既有 ext4 父卷转换为 Windows 可读文件系统。
- **关联 Worktree 元数据：** 关联 Worktree 卷同时挂载在 `C:\mnt\rc\worktrees\<name>`，便于 Git for Windows 在 C 盘解析原有 `/mnt/rc/worktrees/...` 元数据；`rc` 不会重写元数据或每次启动重置检出。
- **根检出初始化：** 生成的根检出在主运行时容器内通过 PowerShell 配置分支，Worktree 在运行时初始化成功后进入就绪。
- **缓存与符号链接：** 将可重建的依赖存储放在挂载源码目录之外，并为每个 Worktree 分配独立虚拟 store。运行时替换后容器本地目标消失，持久化 `node_modules` 链接可能失效，复用前需重装并检查依赖解析。CSI 克隆并非即时快照，`rc` 也不设置单 PVC 的 SMB 目录配额。

## 创建 Windows Workspace {#create-a-windows-workspace}

编辑 [Windows 示例](../../../../../../config/samples/workspaces_v1alpha1_workspace_windows.yaml) 中的镜像与 <KubernetesStorageClass />，然后在 POSIX shell 中于仓库根目录执行：

```sh
kubectl apply -f config/samples/workspaces_v1alpha1_workspace_windows.yaml
kubectl wait workspace/windows --for=condition=Ready --timeout=180s
rcctl exec windows -- powershell.exe -NoProfile -Command '$PSVersionTable.PSVersion'
```

示例创建默认工作目录为 `C:\workspace` 的通用运行时。应用源码、依赖、构建脚本与截图工具均归属应用仓库自身（例如 Electron 应用自行安装对应版本与捕获工具）。

## 使用 `rcctl` 和 agent 镜像 {#use-rcctl-and-agent-images}

- **CLI 参数与继承：** `rcctl workspace create` 与 `rcctl run` 支持 `--os windows`、`--node-selector key=value` 与可重复的 `--toleration os=windows:NoSchedule`。从 <RcWorkspaceEnvironment /> 创建的 Workspace（及临时运行）在省略上述参数时继承环境的 OS 与调度配置。进程生命周期、保留的 transcript、环境投射与 agent 凭据选择与 <TechLinux /> 一致。
- **可执行文件与批处理 shim：** Codex 镜像将原生可执行文件与配套工具置于 `PATH`，`rcctl exec <name> -- codex ...` 按精确 argv 执行。`.cmd` 与 `.bat` 脚本需显式调用 shell（如 `cmd.exe /d /s /c ...`）或使用 PowerShell 生命周期脚本，不经 shell 创建进程无法运行批处理 shim。

## 故障排查 {#troubleshooting}

### Git SSH 认证失败 {#git-ssh-authentication-fails}

1. 在 <RcWorkspace /> 上放行 <TechSSH /> Private Key <RcCredential />，并在进程上选中该凭据。
2. 使用 SSH 远端并通过 `git ls-remote <remote> HEAD` 校验连通性。
3. Git for Windows 内置 SSH 对 home 路径与带盘符 `Include` 路径的解析可能与原生 SSH 不同。`rc` 通过 `GIT_SSH_COMMAND` 注入含所选 SSH 片段的临时配置，并在进程退出时清理。
4. 显式设置或继承的 `GIT_SSH_COMMAND`、`GIT_SSH` 优先级更高；若认证仍失败，请排查上述覆盖项与自定义 `Include` 路径。

### 命令在输出之前就失败 {#a-command-fails-before-it-writes-output}

核对客户端、控制器与 runner 的版本兼容性，随后检查进程终止原因与 transcript：

| 退出码 | 含义 |
| --- | --- |
| `125` | transcript 打开后准备阶段失败。 |
| `127` | 命令不存在。 |
| `126` | 命令无法执行。 |

修正配置后需创建新进程：复用同一进程标识只会返回缓存的失败结果；若在启动前取消，则会回滚准备阶段。

## 测试覆盖范围 {#what-is-tested}

- **自动化覆盖：** 原生 Windows 测试覆盖 <TechWindows /> Job Object 子进程清理、命名管道请求、ConPTY 启动/尺寸调整/停止、凭据生命周期以及 PowerShell Unicode 与错误处理；控制器测试（envtest 与 fake <Kubernetes /> 客户端）覆盖按 OS 生成 <KubernetesPod /> 及 <KubernetesCRD /> 的 OS 不可变性。隔离 Kind e2e 套件不含 Windows <KubernetesNode>节点</KubernetesNode>（另见[历史渲染实验](../../../../../research/windows-electron-experiment.md)）。
- **应用集成用例：** 集成测试应放在独立仓库并使用真实的 <RcWorkspace /> <RcRepository /> 与 <RcWorktree /> 挂载，覆盖检出布局、依赖安装、文件系统操作、源码重载、产物及跨挂起/Pod 替换的进程清理。将 demo 复制到容器可写层无法验证挂载路径；早期 Electron 实验仅验证了原生渲染与进程监管。

## 下一步 {#next-steps}

- [Windows 11 节点配置](for-windows-11-worker.md)：为开发接入 Windows 11 节点。
- [Windows（Virtual Kubelet）](for-windows-hyperv-cluster.md)：通过 Hyper-V 提供完整交互式桌面。
- [支持矩阵](../support-matrix.md)：Windows Workspace 支持范围。
