# 凭据

本页说明 rc 如何存储凭据、凭据如何到达 <RcWorkspace /> 或进程、如何限定它们的范围，以及如何轮换和吊销它们。

rc 自己从不持有凭据内容。凭据是一个 <Kubernetes /> <KubernetesSecret />，rc 维护一个小型<KubernetesCRD>自定义资源</KubernetesCRD>，指向该 Secret 的一个键，并说明如何出示它。凭据分为两类：

- **<RcCredential />** 是通用凭据，例如 <TechGit /> 令牌、<TechSSH /> 密钥或某个工具读取的文件。它的 **Credential Type**（凭据类型）说明使用方如何把它出示给远端系统。
- **<RcAgentCredential />** 是某个编码 Agent 的凭据文件，例如 Codex 的 `auth.json`。它的 **Agent Type**（Agent 类型）决定文件格式和存放位置。

两者都属于 `configs.rc.ayaka.io/v1alpha1` API 组，都是命名空间作用域的，并且只能引用它们所在<KubernetesNamespace>命名空间</KubernetesNamespace>中的 Secret。这些术语定义在[术语与概念](../../../../../TERMS_AND_CONCEPTS.md#remote-credentials)中。

## 凭据类型 {#credential-types}

| `spec.type` | 字段 | 引用的内容 | 使用方 |
| --- | --- | --- | --- |
| `SSHPrivateKey` | `sshPrivateKey` | `privateKeyRef`、`knownHostsRef`，以及一个可选的非机密 <TechSSH>OpenSSH</TechSSH> `config` 片段 | <RcRepository />、<RcWorkspace />、进程 |
| `HTTPBasicAuth` | `httpBasicAuth` | 一个字面量 `username` 和一个 `passwordRef` | Repository、进程 |
| `HTTPBearerToken` | `httpBearerToken` | 一个 `tokenRef` | Repository、进程 |
| `HTTPHeaders` | `httpHeaders` | 一个或多个 `headers`，每个包含 `name` 和 `valueRef` | Repository、进程 |
| `Process` | `process` | `files`（一个 `dataRef` 和一个绝对路径 `mountPath`）和 `envs`（字面量、非机密的 `name` 和 `value`） | Workspace、进程 |

必须恰好设置与 `type` 对应的那个字段，<KubernetesCRD /> 会拒绝其他情况。每个 `...Ref` 都是一个 Secret Key Reference：同一<KubernetesNamespace>命名空间</KubernetesNamespace>中某个 <KubernetesSecret /> 的 `name` 和 `key`。来源：[`apis/kubernetes/configs/v1alpha1/credential_types.go`](../../../../../../apis/kubernetes/configs/v1alpha1/credential_types.go)。

目前唯一的 Agent Type 是 `codex`。来源：[`agentcredential_types.go`](../../../../../../apis/kubernetes/configs/v1alpha1/agentcredential_types.go)。

## 用 rcctl 创建凭据 {#create-credentials-with-rcctl}

`rcctl credentials import` 在当前<KubernetesNamespace>命名空间</KubernetesNamespace>中创建或更新一个 <RcCredential /> 或 <RcAgentCredential /> 及其 <KubernetesSecret />。

| 命令 | 创建的内容 |
| --- | --- |
| `rcctl credentials import --type github [--hostname github.com] [--name NAME]` | 一个用户名为 `git` 的 `HTTPBasicAuth` Credential，以及一个保存 `gh auth token` 所得令牌的 Secret `<name>-auth`（键 `password`）。名称默认取主机名，例如 `github-com`。 |
| `rcctl credentials import --type agent --agent codex --file PATH` | 一个 AgentCredential `codex`，以及一个保存该文件内容的 Secret `codex-auth`（键 `auth.json`）。 |
| `rcctl credentials import --type process --name NAME --file PATH --mount-path PATH [--env NAME=value ...]` | 一个 `Process` Credential 和一个 Secret `<name>-file`（键 `data`）。文件暴露在 `--mount-path`。每个 `--env` 添加一个字面量变量。 |

```sh
rcctl -n example-team credentials import --type github
rcctl -n example-team credentials import --type agent --agent codex --file "$HOME/.codex/auth.json"
rcctl -n example-team credentials import --type process --name tool-config \
  --file ./credentials.json \
  --mount-path /home/agent/.tool/credentials.json
```

`rcctl` 创建的 Secret 归对应的 Credential 所有，所以删除 Credential 也会删除 Secret。来源：[`internal/rcctl/client/credentials/`](../../../../../../internal/rcctl/client/credentials/)。

> [!WARNING]
> `--env` 的值保存在 Credential spec 中，而不是 Secret 中。永远不要把机密放进 `--env` 或 `process.envs`。请把机密值放进文件。

## 用 YAML 创建凭据 {#create-credentials-with-yaml}

```yaml
apiVersion: v1
kind: Secret
metadata:
  name: deploy-key
  namespace: example-team
type: Opaque
stringData:
  id_ed25519: |
    -----BEGIN OPENSSH PRIVATE KEY-----
    ...
  known_hosts: |
    git.example.com ssh-ed25519 AAAA...
---
apiVersion: configs.rc.ayaka.io/v1alpha1
kind: Credential
metadata:
  name: git-example
  namespace: example-team
spec:
  type: SSHPrivateKey
  sshPrivateKey:
    privateKeyRef:
      name: deploy-key
      key: id_ed25519
    knownHostsRef:
      name: deploy-key
      key: known_hosts
```

另见 [`config/samples/configs_v1alpha1_credential.yaml`](../../../../../../config/samples/configs_v1alpha1_credential.yaml) 和 [`configs_v1alpha1_agentcredential.yaml`](../../../../../../config/samples/configs_v1alpha1_agentcredential.yaml)。

## 检查凭据是否就绪 {#check-that-a-credential-is-ready}

Credential 和 AgentCredential 控制器报告两个条件：

| 条件 | 原因 | 含义 |
| --- | --- | --- |
| `SecretsReady` | `SecretsFound`、`SecretNotFound`、`SecretKeyNotFound`、`SecretNotLabeled`、`SecretLabeled` | 每个被引用的 <KubernetesSecret /> 都存在、包含对应的键，并带有缓存标签。 |
| `Ready` | `Ready` | 由 `SecretsReady` 派生。 |

manager 只缓存带有标签 `rc.ayaka.io/secret-consumer` 的 Secret。控制器会为 <RcCredential /> 引用的每个 Secret 添加这个标签，所以你不需要自己设置。它从不移除该标签。来源：[`internal/controllers/configs/secretsready/phase.go`](../../../../../../internal/controllers/configs/secretsready/phase.go) 和[标签与注解](../../../reference/labels-and-annotations.md)。

```sh
kubectl -n example-team get credentials.configs.rc.ayaka.io git-example \
  -o jsonpath='{.status.conditions[?(@.type=="Ready")].status}'
```

## 凭据如何到达使用方 {#how-a-credential-reaches-its-consumer}

有三类使用方，每一类获得凭据的方式都不同。

### Repository {#a-repository}

`Repository.spec.remote.credentialRef` 指定一个 <RcCredential />。`rcctl repo clone URL --credential-ref NAME` 会设置它。控制器在创建检出 <KubernetesJob /> 时读取该 Credential，并只把被引用的 <KubernetesSecret /> 键以只读、模式 `0400` 挂载到该 Job 的 `/run/rc/credentials/` 下。<TechGit /> 通过凭据助手（`HTTPBasicAuth`）、`http.extraHeader`（`HTTPBearerToken`、`HTTPHeaders`）或 `GIT_SSH_COMMAND`（`SSHPrivateKey`）获取它们，这些都通过 Job 的环境变量设置，而不是通过 Git 配置文件。Repository 不支持 `Process` Credential。来源：[`internal/objects/repositories/repository_checkout.go`](../../../../../../internal/objects/repositories/repository_checkout.go)。

### Workspace {#a-workspace}

`Workspace.spec.credentialRefs` 和 `spec.agentCredentialRefs` 列出 <RcWorkspace /> 可以使用的凭据。`rcctl workspace create --credential NAME --agent-credential NAME` 会设置它们。其中一些还会为所有进程挂载到运行时 <KubernetesPod /> 中（[`internal/objects/workspaces/credentials_resolve.go`](../../../../../../internal/objects/workspaces/credentials_resolve.go)）：

| 被引用的类别 | Pod 获得的内容 |
| --- | --- |
| <RcAgentCredential /> | 每种 Agent Type 的第一个，挂载在该 Agent 的原生路径上（对 Codex 是 `<home>/.codex/auth.json`）。同一类型的后续凭据不会被挂载。 |
| `Process` Credential | 每个文件挂载在其 `mountPath`，每个字面量环境变量加入容器环境。 |
| `SSHPrivateKey` Credential | 密钥位于 `<home>/.ssh/<credential name>`，known hosts 位于 `<home>/.ssh/<credential name>.known_hosts`。 |
| `HTTPBasicAuth`、`HTTPBearerToken`、`HTTPHeaders` | Pod 级别不获得任何内容。只有进程选择它们时，进程才会获得。 |

这些文件是模式为 `0600` 的只读 <KubernetesSecret /> 卷挂载。它们挂载在 home 路径之上，而不是复制到 home 卷中。如果两个 Credential 占用同一路径，或两个 `Process` Credential 把同一个变量设为不同的值，Workspace 会被阻塞，原因为 `CredentialConflict`。缺少 Credential、AgentCredential、Secret 或键时，Workspace 会被阻塞，原因分别为 `CredentialNotFound`、`AgentCredentialNotFound`、`SecretNotFound` 或 `SecretKeyNotFound`。

### 进程 {#a-process}

WorkspaceExec 用 `spec.credentialRefs` 为一个进程选择 <RcCredential />，用 `spec.agentCredentialRef` 选择一个 <RcAgentCredential />。`rcctl exec --credential NAME` 和 `rcctl run --credential NAME` 会设置它们。没有能暴露所有 Credential 的标志。

进程只能选择它所在 <RcWorkspace /> 列出的 Credential 或 AgentCredential，否则无法启动。来源：[`internal/controllers/workspaces/exec/process_credentials.go`](../../../../../../internal/controllers/workspaces/exec/process_credentials.go)。

进程启动时，控制器读取 <KubernetesSecret /> 的值并交给 `rc-kube`。`rc-kube` 把它们写到 `/run/rc/credentials/<credential name>/` 下（在 <TechLinux /> 上这是一个内存型卷），并在进程环境中设置 `RC_CREDENTIALS_DIR=/run/rc/credentials`：

| 类型 | `/run/rc/credentials/<name>/` 下的文件 |
| --- | --- |
| `SSHPrivateKey` | `id`、`known_hosts`。`config` 片段会被渲染到 `~/.ssh/config.d/rc-<name>.conf`，其中的 `${identityFile}` 和 `${knownHostsFile}` 会替换为这些路径，并由 `~/.ssh/config` 引入。 |
| `HTTPBasicAuth` | `username`、`password` |
| `HTTPBearerToken` | `token` |
| `HTTPHeaders` | 每个请求头一个文件，以请求头命名 |
| `Process` | 每个文件暴露在其 `mountPath`。每个环境变量加入进程环境；进程显式设置的变量优先。 |

所选的 AgentCredential 暴露在该 Agent 的 home 中，对 Codex 来说，每个 AgentCredential 使用一个独立的 `CODEX_HOME`。渲染出的 <TechSSH /> 片段、密钥和 known hosts 文件只在至少有一个进程使用该 Credential 时存在。来源：[Workspace 运行时设计，“Credentials and Agent homes”](../../../../../design/workspace-runtime.md#credentials-and-agent-homes)。

> [!IMPORTANT]
> 按进程选择只限制了进程默认能看到哪些文件，它不是隔离：见[信任边界是什么？](README.md#what-is-the-trust-boundary)

## 范围 {#scope}

- **<KubernetesNamespace>命名空间</KubernetesNamespace>。** <RcCredential /> 只能引用它所在命名空间中的 <KubernetesSecret />，也只有同一命名空间中的对象能引用它。
- **Workspace。** <RcWorkspace /> 只使用它列出的 Credential 和 <RcAgentCredential />。
- **进程。** 进程只获得它从 Workspace 的列表中选择的凭据。
- **环境。** <RcWorkspaceEnvironment /> <RcEnvironmentDraft>Draft</RcEnvironmentDraft>（草稿）中的进程可以在该操作中使用 Credential，但 `rcctl env commit` 不会把凭据文件复制到环境中。rc 不扫描提交的文件，所以把令牌复制到 home 目录的命令会让它成为环境的一部分。
- **Kubernetes 访问。** 默认的 `rc-workspace` Role 可以 `get` 和 `list` Credential 与 AgentCredential，可以 `create` Secret，但不能读取 Secret。拥有 <KubernetesPod /> exec 权限的进程仍然可以访问命名空间中其他 Pod 挂载的 Secret。见[安全模型](README.md#what-can-a-workspace-reach)。

## 轮换凭据 {#rotate-a-credential}

更新 <KubernetesSecret /> 中的值。何时生效取决于使用方：

| 使用方 | 何时使用新值 |
| --- | --- |
| <RcRepository /> | 下一次检出或同步 <KubernetesJob />。 |
| 选择该 <RcCredential /> 的进程 | 下一次进程启动时。正在运行的进程保留启动时的值。 |
| <RcWorkspace /> 级挂载 | 下一个运行时 <KubernetesPod />。这些文件是 `subPath` 挂载，而 <Kubernetes /> 不会在 Secret 变化时更新 `subPath` 挂载（[Kubernetes Secret 文档](https://kubernetes.io/docs/concepts/configuration/secret/)）。请暂停并重新启动 Workspace，以使用新值。 |
| <RcDatad /> 访问令牌 | 立即生效。网关在每次请求时读取令牌 Secret。 |

要让 Credential 指向另一个 Secret，请编辑它的 `...Ref` 字段。控制器会检查新的 Secret 并为它打标签。

## 吊销凭据 {#revoke-a-credential}

rc 无法在远端系统上吊销令牌。要撤销访问权限：

1. 在令牌的签发方吊销或轮换令牌，例如在你的 <TechGit /> 托管服务中。只有这一步能让已经泄露的副本失效。
2. 从每个 <RcWorkspace /> 中移除引用（`spec.credentialRefs` 或 `spec.agentCredentialRefs`）。添加或移除投射来源会改变 <KubernetesPod /> 拓扑，所以运行时 Pod 会被替换，与其他拓扑变更一样（[Workspace 运行时设计](../../../../../design/workspace-runtime.md)）。
3. 删除 <RcCredential /> 及其 <KubernetesSecret />。仍引用它的 Workspace 会被阻塞，原因为 `CredentialNotFound`。选择它的新进程无法启动。

### needy runner 凭据 {#needy-runner-credentials}

rc 自己签发和吊销 [needy Actor](../../../configuration/components.md#needy-actors) 的凭据：

- **Actor runner。** manager 为每个 <RcActor /> 的 runner 签发一个凭据，有效期为 `maxRunDuration` 加上一段启动宽限期。runner <KubernetesPod /> 结束后，manager 通过该<KubernetesNamespace>命名空间</KubernetesNamespace>的 needy 守护进程吊销凭据，并在 Actor 上记录 `workspaces.rc.ayaka.io/needy-credential-revoked: "true"`。删除 Actor 时会先停止它的运行，再吊销凭据。来源：[`internal/controllers/needy/actor/finalizer.go`](../../../../../../internal/controllers/needy/actor/finalizer.go)。
- **执行器 Workspace。** manager 把 `spec.needy.executor` <RcWorkspace /> 的 runner 凭据生成到一个归该 Workspace 所有的 <KubernetesSecret /> 中，只把它的哈希交给守护进程。
- **守护进程管理客户端。** manager 把守护进程的静态管理令牌保存在一个只有它自己读取的 Secret 中。守护进程只获得哈希。

## 另请参阅 {#see-also}

- [安全模型](README.md)
- [命令行界面](../../cli/README.md)
- [自定义资源：Credential](../../../reference/crds/configs/credential.md) 和 [AgentCredential](../../../reference/crds/configs/agent-credential.md)
- [Sandbox Gateway 与 mTLS](sandbox-gateway.md)：datad 访问令牌。
