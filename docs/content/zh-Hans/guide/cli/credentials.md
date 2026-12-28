# `rcctl credentials` {#import-credentials}

将 <TechGit /> 访问令牌、编码 Agent 认证文件或自定义进程密钥导入集群<KubernetesNamespace>命名空间</KubernetesNamespace>。公开仓库无需凭据；导入的每份<RcCredential>凭据</RcCredential>都由底层 <Kubernetes /> <KubernetesSecret /> 承载，只会被投射到显式引用它的进程中。

| 类型 | 创建的资源 | 配合使用 |
| --- | --- | --- |
| `--type github` | 以主机名命名的 Credential（例如 `github-com`） | `repo clone --credential-ref` |
| `--type agent` | <RcAgentCredential />（`codex`） | `workspace create`、`run` 和 `exec` 的 `--agent-credential` |
| `--type process` | 投射文件与环境变量的 Credential | `workspace create`、`run` 和 `exec` 的 `--credential` |

## GitHub 凭据 {#github-credential}

`rcctl` 会直接从 GitHub CLI（`gh auth token`）读取令牌。先登录再导入；如使用 GitHub Enterprise，额外传入 `--hostname`：

```sh
gh auth login
rcctl -n development credentials import --type github
```

导入后会在命名空间中生成名为 `github-com` 的 <RcCredential />，克隆私有仓库时直接引用即可：

```sh
rcctl -n development repo clone https://github.com/OWNER/REPOSITORY.git \
  --name repository \
  --storage-class csi-hostpath-sc \
  --credential-ref github-com
```

## Agent 凭据 {#agent-credential}

导入编码 Agent 的认证文件，在命名空间内创建同名的 <RcAgentCredential />（目前支持 `codex`）：

```sh
rcctl -n development credentials import --type agent --agent codex --file "$HOME/.codex/auth.json"
```

## 进程凭据 {#process-credential}

将任意凭据文件与可选环境变量注册为进程凭据，仅对通过 `--credential` 选中的进程可见：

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
- [凭据](../operate/security/credentials.md)：了解凭据如何投射到进程中。
- [`rcctl repo`](repo.md)：使用已导入的凭据克隆私有仓库。
