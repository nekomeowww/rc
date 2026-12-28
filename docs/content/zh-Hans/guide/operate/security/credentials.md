# 凭据

rc 从不在自定义资源中保存凭据明文。真实密钥始终保存在 <Kubernetes /> <KubernetesSecret /> 中，由同<KubernetesNamespace>命名空间</KubernetesNamespace>的轻量 <KubernetesCRD>CRD</KubernetesCRD>（`configs.rc.ayaka.io/v1alpha1`）指向具体 Secret 键并声明投递方式：

- **<RcCredential />：** 通用远端凭据（<TechGit /> 令牌、<TechSSH /> 私钥或进程配置文件），由 `spec.type` 指定投递格式。
- **<RcAgentCredential />：** 编码 Agent 凭据文件（如 Codex 的 `auth.json`），由 Agent Type 决定格式与挂载路径。

术语定义见[术语与概念](../../../../../TERMS_AND_CONCEPTS.md#remote-credentials)。

## 凭据类型 {#credential-types}

| `spec.type` | 字段 | 引用内容 | 使用方 |
| --- | --- | --- | --- |
| `SSHPrivateKey` | `sshPrivateKey` | `privateKeyRef`、`knownHostsRef`，以及可选的非机密 <TechSSH>OpenSSH</TechSSH> `config` 片段 | <RcRepository />、<RcWorkspace />、进程 |
| `HTTPBasicAuth` | `httpBasicAuth` | 字面量 `username` + `passwordRef` | Repository、进程 |
| `HTTPBearerToken` | `httpBearerToken` | `tokenRef` | Repository、进程 |
| `HTTPHeaders` | `httpHeaders` | 一个或多个 `headers`（`name` + `valueRef`） | Repository、进程 |
| `Process` | `process` | `files`（`dataRef` + 绝对路径 `mountPath`）与 `envs`（字面量非机密 `name` + `value`） | Workspace、进程 |

必须且仅能填写与 `spec.type` 匹配的字段，其余组合会被 <KubernetesCRD /> 校验拒绝。所有 `*Ref` 均为同<KubernetesNamespace>命名空间</KubernetesNamespace>内的 Secret Key Reference（`name` 与 `key`）。源码：[`credential_types.go`](../../../../../../apis/kubernetes/configs/v1alpha1/credential_types.go)、[`agentcredential_types.go`](../../../../../../apis/kubernetes/configs/v1alpha1/agentcredential_types.go)（当前仅支持 Agent Type `codex`）。

## 用 rcctl 创建凭据 {#create-credentials-with-rcctl}

`rcctl credentials import` 在当前<KubernetesNamespace>命名空间</KubernetesNamespace>创建或更新 <RcCredential /> / <RcAgentCredential /> 及其关联 <KubernetesSecret />。

| 命令 | 创建内容 |
| --- | --- |
| `rcctl credentials import --type github [--hostname github.com] [--name NAME]` | `HTTPBasicAuth` Credential（`username: git`）与 Secret `<name>-auth`（键 `password`，值取自 `gh auth token`）；名称默认取主机名（如 `github-com`）。 |
| `rcctl credentials import --type agent --agent codex --file PATH` | AgentCredential `codex` 与保存该文件内容的 Secret `codex-auth`（键 `auth.json`）。 |
| `rcctl credentials import --type process --name NAME --file PATH --mount-path PATH [--env NAME=value ...]` | `Process` Credential 与挂载至 `--mount-path` 的 Secret `<name>-file`（键 `data`）；每个 `--env` 追加一个字面量环境变量。 |

```sh
rcctl -n example-team credentials import --type github
rcctl -n example-team credentials import --type agent --agent codex --file "$HOME/.codex/auth.json"
rcctl -n example-team credentials import --type process --name tool-config \
  --file ./credentials.json \
  --mount-path /home/agent/.tool/credentials.json
```

通过 `rcctl` 创建的 Secret 归属对应 Credential，删除 Credential 时会由 Kubernetes 垃圾回收一并清理（[`internal/rcctl/client/credentials/`](../../../../../../internal/rcctl/client/credentials/)）。

> [!WARNING]
> `--env` 取值明文存放在 Credential spec 中，不进入 Secret。切勿将机密写入 `--env` 或 `process.envs`，应始终通过文件注入。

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

更多示例见 [`configs_v1alpha1_credential.yaml`](../../../../../../config/samples/configs_v1alpha1_credential.yaml) 与 [`configs_v1alpha1_agentcredential.yaml`](../../../../../../config/samples/configs_v1alpha1_agentcredential.yaml)。

## 检查凭据是否就绪 {#check-that-a-credential-is-ready}

控制器为 <RcCredential /> 与 <RcAgentCredential /> 报告两项条件：

| 条件 | 原因 | 含义 |
| --- | --- | --- |
| `SecretsReady` | `SecretsFound`、`SecretNotFound`、`SecretKeyNotFound`、`SecretNotLabeled`、`SecretLabeled` | 所有引用的 <KubernetesSecret /> 均存在、包含目标键且带有缓存标签。 |
| `Ready` | `Ready` | 由 `SecretsReady` 派生。 |

manager 仅缓存带有 `rc.ayaka.io/secret-consumer` 标签的 Secret。控制器会自动为所有被引用的 Secret 打上该标签且永不移除，无需手工干预（[`internal/controllers/configs/secretsready/phase.go`](../../../../../../internal/controllers/configs/secretsready/phase.go)、[标签与注解](../../../reference/labels-and-annotations.md)）。

```sh
kubectl -n example-team get credentials.configs.rc.ayaka.io git-example \
  -o jsonpath='{.status.conditions[?(@.type=="Ready")].status}'
```

## 凭据如何到达使用方 {#how-a-credential-reaches-its-consumer}

三类使用方的凭据投递机制各有不同：

### Repository {#a-repository}

通过 `Repository.spec.remote.credentialRef`（`rcctl repo clone URL --credential-ref NAME`）绑定。创建检出 <KubernetesJob /> 时，控制器仅将被引用的 <KubernetesSecret /> 键以只读（模式 `0400`）挂载至 `/run/rc/credentials/`，并通过 Job 环境变量而非 Git 配置文件传给 <TechGit />：

- `HTTPBasicAuth`：Git credential helper
- `HTTPBearerToken`、`HTTPHeaders`：`http.extraHeader`
- `SSHPrivateKey`：`GIT_SSH_COMMAND`

Repository 不支持 `Process` Credential（[`internal/objects/repositories/repository_checkout.go`](../../../../../../internal/objects/repositories/repository_checkout.go)）。

### Workspace {#a-workspace}

通过 `Workspace.spec.credentialRefs` 与 `spec.agentCredentialRefs`（`rcctl workspace create --credential NAME --agent-credential NAME`）声明 <RcWorkspace /> 可使用的凭据。以下类型会在 Pod 级别对所有进程生效（[`internal/objects/workspaces/credentials_resolve.go`](../../../../../../internal/objects/workspaces/credentials_resolve.go)）：

| 引用类别 | Pod 级投射结果 |
| --- | --- |
| <RcAgentCredential /> | 每种 Agent Type 的首个凭据挂载至原生路径（Codex 为 `<home>/.codex/auth.json`）；同类型后续凭据不在 Pod 级挂载。 |
| `Process` Credential | 文件挂载至对应 `mountPath`；字面量 `envs` 注入容器环境。 |
| `SSHPrivateKey` Credential | 私钥位于 `<home>/.ssh/<credential name>`，known hosts 位于 `<home>/.ssh/<credential name>.known_hosts`。 |
| `HTTPBasicAuth`、`HTTPBearerToken`、`HTTPHeaders` | Pod 级不挂载，仅在进程显式选择时注入。 |

上述文件均以只读 <KubernetesSecret /> 卷（模式 `0600`）叠加挂载到 home 路径上，从不复制到持久 home 卷。路径冲突或 `Process` 环境变量值冲突会触发 `CredentialConflict` 阻塞；引用缺失则分别报告 `CredentialNotFound`、`AgentCredentialNotFound`、`SecretNotFound` 或 `SecretKeyNotFound`。

### 进程 {#a-process}

通过 <RcWorkspaceExec /> 的 `spec.credentialRefs` 与 `spec.agentCredentialRef`（对应 `rcctl exec --credential NAME`、`rcctl run --credential NAME`）按进程选用凭据，不提供一次性暴露全部凭据的通配标志。

进程只能选择所属 <RcWorkspace /> 声明清单中的凭据，否则启动失败（[`internal/controllers/workspaces/exec/process_credentials.go`](../../../../../../internal/controllers/workspaces/exec/process_credentials.go)）。

进程启动时，控制器读取 <KubernetesSecret /> 并交由 `rc-kube` 写入 `/run/rc/credentials/<credential name>/`（<TechLinux /> 下为内存卷），同时注入 `RC_CREDENTIALS_DIR=/run/rc/credentials`：

| 类型 | `/run/rc/credentials/<name>/` 下的文件 |
| --- | --- |
| `SSHPrivateKey` | `id`、`known_hosts`；`config` 片段渲染至 `~/.ssh/config.d/rc-<name>.conf`（替换 `${identityFile}` 与 `${knownHostsFile}`），并由 `~/.ssh/config` 引入。 |
| `HTTPBasicAuth` | `username`、`password` |
| `HTTPBearerToken` | `token` |
| `HTTPHeaders` | 按请求头名分别生成独立文件 |
| `Process` | 文件暴露至 `mountPath`；环境变量合入进程环境（进程显式设置的变量优先）。 |

选中的 AgentCredential 会挂载至独立 Agent home（Codex 为每个 AgentCredential 分配独立 `CODEX_HOME`）。渲染生成的 <TechSSH /> 配置片段、私钥与 `known_hosts` 仅在至少有一个进程使用该凭据期间存在（[Workspace 运行时设计，“Credentials and Agent homes”](../../../../../design/workspace-runtime.md#credentials-and-agent-homes)）。

> [!IMPORTANT]
> 按进程选择仅限制默认文件可见性，不构成安全隔离（[信任边界是什么？](README.md#what-is-the-trust-boundary)）。

## 范围 {#scope}

- **<KubernetesNamespace>命名空间</KubernetesNamespace>：** 凭据只能引用同命名空间 <KubernetesSecret />，也仅能被同命名空间资源引用。
- **Workspace：** 每个 <RcWorkspace /> 仅能使用 spec 中显式列出的 Credential 与 <RcAgentCredential />。
- **进程：** 仅获取其从 Workspace 允许列表中显式选用的凭据。
- **环境：** 在 <RcWorkspaceEnvironment /> <RcEnvironmentDraft /> 中执行的进程可使用凭据；`rcctl env commit` 不会复制挂载的凭据文件，但 rc 不扫描提交内容，若命令主动将令牌拷贝至 home 目录，该令牌会被持久化进提交的环境。
- **Kubernetes RBAC：** 默认 `rc-workspace` Role 仅允许 `get`/`list` Credential 与 AgentCredential 及 `create` Secret（不可读取 Secret），但具备 `pods/exec` 权限的进程仍可读取同命名空间其他 Pod 挂载的 Secret（[安全模型](README.md#what-can-a-workspace-reach)）。

## 轮换凭据 {#rotate-a-credential}

直接更新底层 <KubernetesSecret /> 即可，新值生效时机取决于使用方：

| 使用方 | 新值生效时机 |
| --- | --- |
| <RcRepository /> | 下一次检出或同步 <KubernetesJob />。 |
| 按进程选用的 <RcCredential /> | 下一次进程启动（运行中进程保持启动时的旧值）。 |
| <RcWorkspace /> 级挂载 | 下一个运行时 <KubernetesPod />——由于采用 `subPath` 挂载，<Kubernetes /> 不会热更新（[Kubernetes Secret 文档](https://kubernetes.io/docs/concepts/configuration/secret/)），需挂起并重启 Workspace 生效。 |
| <RcDatad /> 访问令牌 | 立即生效（网关每次请求均读取令牌 Secret）。 |

如需将凭据切换至另一个 Secret，修改对应的 `*Ref` 字段，控制器会自动校验并为新 Secret 添加缓存标签。

## 吊销凭据 {#revoke-a-credential}

rc 无法在远端服务吊销令牌，撤销访问需完成以下三步：

1. **在签发方吊销或轮换令牌**（如 <TechGit /> 托管平台）——这是唯一能使已泄露副本失效的步骤。
2. **从各 <RcWorkspace /> 移除引用**（`spec.credentialRefs` / `spec.agentCredentialRefs`）。变更投射源会改变 <KubernetesPod /> 拓扑并触发运行时 Pod 替换（[Workspace 运行时设计](../../../../../design/workspace-runtime.md)）。
3. **删除 <RcCredential /> 与 <KubernetesSecret />。** 仍引用该凭据的 Workspace 会阻塞并报告 `CredentialNotFound`，选用该凭据的新进程将无法启动。

### needy runner 凭据 {#needy-runner-credentials}

[needy Actor](../../../configuration/components.md#needy-actors) 的凭据由 rc 自动签发与回收：

- **Actor runner：** manager 为每个 <RcActor /> runner 签发有效期为 `maxRunDuration` 加启动宽限期的凭据；runner <KubernetesPod /> 退出后，manager 通过<KubernetesNamespace>命名空间</KubernetesNamespace>内的 needy 守护进程吊销该凭据，并在 Actor 上写入 `workspaces.rc.ayaka.io/needy-credential-revoked: "true"`。删除 Actor 时先终止运行再吊销（[`internal/controllers/needy/actor/finalizer.go`](../../../../../../internal/controllers/needy/actor/finalizer.go)）。
- **执行器 Workspace：** 对 `spec.needy.executor` <RcWorkspace />，manager 将 runner 凭据写入归属该 Workspace 的 <KubernetesSecret />，仅向守护进程提供哈希值。
- **守护进程管理客户端：** manager 将静态管理令牌存放在仅自身可读的 Secret 中，同样仅向守护进程提供哈希值。

## 另请参阅 {#see-also}

- [安全模型](README.md)
- [命令行界面](../../cli/README.md)
- [自定义资源：Credential](../../../reference/crds/configs/credential.md) 与 [AgentCredential](../../../reference/crds/configs/agent-credential.md)
- [Sandbox Gateway 与 mTLS](sandbox-gateway.md)：datad 访问令牌机制。
