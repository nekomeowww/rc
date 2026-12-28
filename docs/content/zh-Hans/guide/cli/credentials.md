# `rcctl credentials` {#import-credentials}

公开仓库不需要 <TechGit /> 凭据。每个<RcCredential>凭据</RcCredential>都是一个带命名空间的 rc 资源，背后是一个 <Kubernetes /> <KubernetesSecret />。只有在你选择某个凭据时，进程才会拿到它。（[参考](../../reference/cli/rcctl.md#rcctl-credentials-import)）

| 类型 | 创建的资源 | 配合使用 |
| --- | --- | --- |
| `--type github` | 一个 Credential（以主机命名，例如 `github-com`） | `repo clone --credential-ref` |
| `--type agent` | 一个 <RcAgentCredential />（`codex`） | `workspace create`、`run` 和 `exec` 的 `--agent-credential` |
| `--type process` | 一个投射文件和变量的 Credential | `workspace create`、`run` 和 `exec` 的 `--credential` |

## GitHub 凭据 {#github-credential}

`rcctl` 从 GitHub CLI（`gh auth token`）读取 token。请先登录：

```sh
gh auth login
rcctl -n development credentials import --type github
```

这会创建一个名为 `github-com` 的 <RcCredential />。对于 GitHub Enterprise，请传入 `--hostname`。克隆私有仓库时使用该凭据：

```sh
rcctl -n development repo clone https://github.com/OWNER/REPOSITORY.git \
  --name repository \
  --storage-class csi-hostpath-sc \
  --credential-ref github-com
```

## Agent 凭据 {#agent-credential}

导入编码 Agent 的凭据文件。目前支持的 Agent 是 `codex`：

```sh
rcctl -n development credentials import --type agent --agent codex --file "$HOME/.codex/auth.json"
```

这会在<KubernetesNamespace>命名空间</KubernetesNamespace>中创建一个名为 `codex` 的 <RcAgentCredential />。

## 进程凭据 {#process-credential}

把任意凭据文件以及可选的变量投射到选择它的进程中：

```sh
rcctl -n development credentials import \
  --type process \
  --name tool-auth \
  --file ./credentials.json \
  --mount-path /home/agent/.tool/credentials.json \
  --env TOOL_HOME=/home/agent/.tool
```

## 下一步 {#next-steps}

- [`rcctl credentials import` 参考](../../reference/cli/rcctl.md#rcctl-credentials-import)：所有子命令和参数。
- [凭据](../operate/security/credentials.md)：凭据如何到达进程。
- [`rcctl repo`](repo.md)：用凭据克隆私有仓库。
