# 命令行界面

`rcctl` 是 rc 的命令行客户端。本页介绍如何安装它，它如何选择集群和命名空间，以及每个命令分组的用途。所有命令的所有参数见 [`rcctl` 参考](../../reference/cli/rcctl.md)。

`rcctl` 运行在你的机器上。它通过你的 kubeconfig 访问 <Kubernetes /> API，所以只要 `kubectl` 能用的地方，它就能用，不需要额外的服务器。它创建和读取 rc 资源（<RcRepository />、<RcWorktree />、<RcWorkspace /> 等），并通过 <KubernetesPod /> exec 访问运行中的 Workspace。如果你刚接触 rc，请先阅读 [快速开始](../get-started/quick-start.md) 和 [核心概念](../get-started/concepts.md)。

## 安装 {#install}

在 <TechMacOS /> 或 <TechLinux /> 上用 Homebrew 安装：

```sh
brew install --cask nekomeowww/rc/rcctl
```

给出完整的 cask 名称时，Homebrew 会自动添加 `nekomeowww/rc` tap。每个稳定版本都会更新该 cask。

也可以从 [GitHub Releases](https://github.com/nekomeowww/rc/releases) 下载适用于 macOS、Linux 或 <TechWindows /> 的已签名发布包，或者从源码构建：

```sh
go install github.com/nekomeowww/rc/cmd/rcctl@latest
```

请使用与集群中 rc 版本一致的 `rcctl`。要在集群上安装 rc 本身，见[安装](../deploy/installation.md)。

## 用法 {#usage}

```text
rcctl [command] [flags]
```

- `rcctl help COMMAND` 或 `rcctl COMMAND --help` 输出某个命令的用法。
- `rcctl completion bash|zsh|fish|powershell` 输出 shell 补全脚本。见 [`rcctl completion`](../../reference/cli/rcctl.md#rcctl-completion)。
- 本节各页的示例使用<KubernetesNamespace>命名空间</KubernetesNamespace> `development`、<KubernetesStorageClass /> `csi-hostpath-sc` 和 <RcRunnerImage>runner 镜像</RcRunnerImage> `ghcr.io/nekomeowww/rc/runner:<version>`。请替换为你自己的值。

## 选择集群和命名空间 {#choose-the-cluster-and-namespace}

每个命令都接受以下全局参数（[参考](../../reference/cli/rcctl.md#rcctl-global-flags)）：

| 参数 | 含义 |
| --- | --- |
| `--kubeconfig` | kubeconfig 文件路径 |
| `--context` | kubeconfig 上下文名称 |
| `--namespace`、`-n` | 请求所用的<KubernetesNamespace>命名空间</KubernetesNamespace> |

`rcctl` 按以下顺序加载 <Kubernetes /> 配置（[`internal/rcctl/kubeconfig/flags.go`](../../../../../internal/rcctl/kubeconfig/flags.go)）：

1. 没有传 `--kubeconfig` 和 `--context`，并且运行在 <KubernetesPod /> 内时：使用集群内的 <KubernetesServiceAccount />。命名空间取 `-n`，否则取 Pod 自己的命名空间。
2. 其他情况：依次使用 `--kubeconfig`、`KUBECONFIG`、`~/.kube/config`，规则与 `kubectl` 相同。显式传入的 `--kubeconfig` 加载失败时直接报错，`rcctl` 不会退回到另一个集群。
3. 命名空间取 `-n`，否则取 kubeconfig 上下文的命名空间，再否则为 `default`。

```sh
rcctl --context kind-rc-dev -n development repo list
```

### 保存的默认值 {#saved-defaults}

`rcctl workspace default NAME` 和 `rcctl env default NAME` 为当前上下文和命名空间保存默认的 <RcWorkspace /> 或<RcWorkspaceEnvironment>环境</RcWorkspaceEnvironment>。之后 `workspace mount` 等命令无需再传 `--workspace`。默认值保存在用户配置目录下的 `rc/config.yaml` 中（<TechGo /> 的 `os.UserConfigDir`，例如 Linux 上的 `$XDG_CONFIG_HOME`）。

## 输出 {#output}

列表命令会输出适配终端宽度的紧凑表格。传入 `-o wide` 显示更多列，传入 `-o json` / `-o yaml` 输出完整资源。`inspect`、`workspace get`、`env get`、`repo get` 和 `worktree get` 显示完整的详情视图。

## 命令 {#commands}

`rcctl --help` 按分组列出命令。下面每一页介绍一个分组：

<Cards min="15rem">

<Card icon="i-lucide-key-round" title="rcctl credentials" link="credentials.md" kind="Credential">

导入 GitHub、Agent 和进程凭据。

</Card>

<Card icon="i-lucide-git-branch" title="rcctl repo" link="repo.md" kind="Repository">

克隆、同步 Repository 镜像，并在其中运行命令。

</Card>

<Card icon="i-lucide-git-fork" title="rcctl worktree" link="worktree.md" kind="Worktree">

从 Repository 创建独立的 Git 检出。

</Card>

<Card icon="i-lucide-layers" title="rcctl env" link="env.md" kind="Environment">

创建、构建、编辑和提交可复用的环境。

</Card>

<Card icon="i-lucide-box" title="rcctl workspace" link="workspace.md" kind="Workspace">

创建持久化 Workspace，挂载 Worktree，设置生命周期。

</Card>

<Card icon="i-lucide-play" title="rcctl run & exec" link="run-and-exec.md" kind="Execution">

在新的或已有的 Workspace 中运行命令。

</Card>

<Card icon="i-lucide-list-tree" title="rcctl ps" link="ps.md" kind="Execution">

列出、连接和停止受托管的进程，以及复制文件。

</Card>

<Card icon="i-lucide-smartphone" title="rcctl devices" link="devices.md" kind="Device">

创建和控制模拟器、仿真器及其他 Device。

</Card>

<Card icon="i-lucide-stethoscope" title="rcctl doctor" link="doctor.md" kind="其他">

在升级之前审计命名空间或集群。

</Card>

</Cards>

`rcctl completion` 和 `rcctl help` 见[用法](#usage)。

## 下一步 {#next-steps}

- [协议与 SDK](../connect/README.md)：不经过 <Kubernetes /> API 访问 <RcWorkspace />。
