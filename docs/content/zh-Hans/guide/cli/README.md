# 命令行界面

用 <Rcctl /> 在本地终端直接管理 `rc` 资源并连接运行中的 <RcWorkspace />。它沿用本机 kubeconfig 访问 <Kubernetes /> API——只要 <KubernetesKubectl /> 能连上集群，无需额外服务端就能使用，并通过 <KubernetesPod /> exec 接入运行中的 Workspace。

初次接触 `rc` 可以先看[快速开始](../get-started/quick-start.md)和[核心概念](../get-started/concepts.md)；所有子命令与参数详情见 [`rcctl` 参考](../../reference/cli/rcctl.md)。

## 安装 {#install}

在 <TechMacOS /> 或 <TechLinux /> 上通过 Homebrew 安装（写全 cask 名称会自动添加 `nekomeowww/rc` tap，并随每个稳定版本更新）：

```sh
brew install --cask nekomeowww/rc/rcctl
```

也可以从 [GitHub Releases](https://github.com/nekomeowww/rc/releases) 下载 macOS、Linux 或 <TechWindows /> 的已签名发布包，或直接从源码构建：

```sh
go install github.com/nekomeowww/rc/cmd/rcctl@latest
```

建议保持 `rcctl` 与集群中的 `rc` 版本一致。在集群上部署 `rc` 本身请参考[安装](../deploy/installation.md)。

## 用法 {#usage}

```text
rcctl [command] [flags]
```

- 运行 `rcctl help COMMAND` 或 `rcctl COMMAND --help` 查看单条命令的用法。
- 运行 `rcctl completion bash|zsh|fish|powershell` 生成 shell 补全脚本（[`rcctl completion`](../../reference/cli/rcctl.md#rcctl-completion)）。
- 本节示例统一使用<KubernetesNamespace>命名空间</KubernetesNamespace> `development`、<KubernetesStorageClass /> `csi-hostpath-sc` 和 <RcRunnerImage>runner 镜像</RcRunnerImage> `ghcr.io/nekomeowww/rc/runner:<version>`，实际使用时替换为你的集群配置。

## 选择集群和命名空间 {#choose-the-cluster-and-namespace}

所有命令均支持以下全局参数（[全局参数参考](../../reference/cli/rcctl.md#rcctl-global-flags)）：

| 参数 | 含义 |
| --- | --- |
| `--kubeconfig` | kubeconfig 文件路径 |
| `--context` | kubeconfig 上下文名称 |
| `--namespace`、`-n` | 请求所用的<KubernetesNamespace>命名空间</KubernetesNamespace> |

`rcctl` 按以下顺序加载 <Kubernetes /> 配置（[`internal/rcctl/kubeconfig/flags.go`](../../../../../internal/rcctl/kubeconfig/flags.go)）：

1. **集群内运行**：位于 <KubernetesPod /> 中且未指定 `--kubeconfig` 和 `--context` 时，使用 Pod 的 <KubernetesServiceAccount />；命名空间优先取 `-n`，否则取 Pod 所在命名空间。
2. **kubeconfig 解析**：其余情况依次查找 `--kubeconfig`、`KUBECONFIG` 和 `~/.kube/config`，规则与 `kubectl` 一致。显式指定的 `--kubeconfig` 若加载失败会直接报错，不会回退到其他集群。
3. **命名空间回退**：优先取 `-n`，其次取当前 kubeconfig 上下文的命名空间，最后回退到 `default`。

```sh
rcctl --context kind-rc-dev -n development repo list
```

### 保存的默认值 {#saved-defaults}

可以为当前上下文和命名空间保存默认的 <RcWorkspace /> 或<RcWorkspaceEnvironment>环境</RcWorkspaceEnvironment>，省去在 `workspace mount` 等命令中反复传入 `--workspace`：

- `rcctl workspace default NAME`
- `rcctl env default NAME`

默认值保存在用户配置目录下的 `rc/config.yaml`（对应 <TechGo /> 的 `os.UserConfigDir`，Linux 上通常为 `$XDG_CONFIG_HOME`）。

## 输出 {#output}

- 列表命令默认输出适配终端宽度的紧凑表格。
- 传入 `-o wide` 可查看更多列，传入 `-o json` 或 `-o yaml` 可输出完整资源清单。
- 使用 `inspect`、`workspace get`、`env get`、`repo get` 和 `worktree get` 查看完整详情。

## 命令 {#commands}

命令按资源与工作流分组，与 `rcctl --help` 保持一致：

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
