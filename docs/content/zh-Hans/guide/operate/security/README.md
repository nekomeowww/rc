# 安全模型

本页说明什么在保护 <RcWorkspace />、Workspace 能访问什么，以及作为运维人员你必须自己保护哪些部分。

rc 把每个 Workspace 作为一个 <Kubernetes /> <KubernetesPod /> 运行。所以它的大部分安全性来自 Kubernetes：<KubernetesNamespace>命名空间</KubernetesNamespace>、RBAC、容器运行时和 <KubernetesSecret />。rc 在此之上增加了几项：为每个 Workspace 选择运行时、为集群外客户端提供经过认证的 <RcDatad />，以及按进程显式投递凭据。本页逐一说明每道边界，并链接到支撑它的代码或决策记录。

## 信任边界是什么？ {#what-is-the-trust-boundary}

**一个 <RcWorkspace /> 是一道信任边界。** Workspace 中的所有进程以同一个用户运行，共享它的文件、home 卷和进程环境。同一 Workspace 中，一个进程可以读取另一个进程的文件和环境。为某个进程选择 <RcCredential /> 只是一种便利，而不是隔离。彼此不信任的任务应运行在不同的 Workspace 中。来源：[Workspace 运行时设计，“Credentials and Agent homes”](../../../../../design/workspace-runtime.md#credentials-and-agent-homes)。

**一个<KubernetesNamespace>命名空间</KubernetesNamespace>是租户边界。** 默认情况下，Workspace 以所在命名空间的 `rc-workspace` <KubernetesServiceAccount /> 运行。它的 Role 允许进程在该命名空间中创建和修改 rc 资源，并对其中的任何 <KubernetesPod /> 执行 `pods/exec`，包括其他 Workspace。所以，不能互相访问的用户或 Agent 应放在不同的命名空间中。[needy 集成](../../../configuration/components.md#needy-actors)同样以命名空间作为租户边界。

## Workspace 能访问什么？ {#what-can-a-workspace-reach}

| 目标 | 默认 | 如何限制 |
| --- | --- | --- |
| <Kubernetes /> API | 可以，身份为所在<KubernetesNamespace>命名空间</KubernetesNamespace>的 `rc-workspace` <KubernetesServiceAccount /> | 设置 `spec.automountServiceAccountToken: false`（`rcctl workspace create --no-service-account`），或用 `spec.serviceAccountName` 选择另一个 ServiceAccount。 |
| 所在命名空间中的 rc 资源 | 对 <RcWorkspace />、<RcWorkspaceEnvironment />、<RcWorkspaceExec />、<RcRepository />、<RcRepositoryExec />、<RcRepositorySync /> 和 <RcWorktree /> 拥有完全访问权限；对 <RcCredential /> 和 <RcAgentCredential /> 拥有读取权限 | 使用权限更窄的 ServiceAccount。 |
| 所在命名空间中的 <KubernetesPod /> | 完全访问，包括 `pods/exec`、`pods/log` 和 `pods/portforward` | 使用权限更窄的 ServiceAccount，或每个租户一个命名空间。 |
| 所在命名空间中的 <KubernetesSecret /> | 只能创建。默认 Role 不能读取 Secret。 | 注意，对另一个 Pod 执行 `pods/exec` 可以访问该 Pod 挂载的 Secret。 |
| 其他命名空间 | 默认 Role 不提供访问权限 | 保持这样：不要把 ServiceAccount 绑定到集群角色。 |
| Pod 网络 | 取决于你的 CNI 允许什么。rc 不为 Workspace Pod 创建 NetworkPolicy。 | 添加你自己的 NetworkPolicy。 |
| 凭据 | 只有 Workspace 列出的 Credential 和 AgentCredential，并且只通过[凭据](credentials.md)中描述的路径 | 不要列出 Workspace 不需要的 Credential。 |

默认 Role 定义在 [`internal/models/workspaceaccess/workspaceaccess.go`](../../../../../../internal/models/workspaceaccess/workspaceaccess.go) 中。运行时 Pod 设置了 `enableServiceLinks: false`，所以命名空间中的其他 <KubernetesService /> 不会被加入进程环境。不挂载令牌时，`rc-kube` 还会在启动进程前移除 `KUBERNETES_*` 变量。来源：[Workspace 运行时设计，“Kubernetes access from a Workspace”](../../../../../design/workspace-runtime.md#kubernetes-access-from-a-workspace)。

> [!WARNING]
> 选择权限更高的 <KubernetesServiceAccount />，会让 <RcWorkspace /> 中的每个进程都获得该账号的权限。rc 不会在 Kubernetes RBAC 之上再做额外检查。

## Workspace 如何与节点隔离？ {#how-is-a-workspace-isolated-from-the-node}

在 <TechLinux /> 上，运行时容器以 UID `1000` 运行，不允许提权，丢弃所有 capability，并使用 `RuntimeDefault` seccomp 配置（[`internal/k8s/podspec/security_context.go`](../../../../../../internal/k8s/podspec/security_context.go)）。<KubernetesPod /> 与宿主机内核隔离的强度取决于它的 <KubernetesRuntimeClass />：

- `runc` 共享宿主机内核。
- gVisor 在 <RcWorkspace /> 和宿主机之间放置一个用户态内核。
- Kata 在一个拥有独立内核的 microVM 中运行 Pod。

有些功能需要特权容器：某些运行时上的 <TechDocker>Docker-in-Docker</TechDocker>，以及在 Linux 上热挂载 <RcWorktree /> 的辅助 Pod。[隔离](isolation.md)比较了各种运行时，并列出了每个特权组件。

## 集群外的客户端如何认证？ {#how-do-clients-outside-the-cluster-authenticate}

有两个入口。

**`rcctl` 和其他 Kubernetes 客户端**使用你的 kubeconfig。每个操作都是一次普通的 Kubernetes API 调用（创建 <RcWorkspace />、创建 <RcWorkspaceExec />、通过 <KubernetesPod /> exec 连接）。Kubernetes RBAC 决定每个用户能做什么。rc 没有自己的登录机制。请在用户自己的<KubernetesNamespace>命名空间</KubernetesNamespace>中为其授予 Role。

**Sandbox Gateway** 面向不应持有 Kubernetes 凭据的客户端，例如运行在 serverless 函数中的 <TechE2B /> 或 <TechOpenSandbox /> SDK。调用方向网关出示 Workspace 的访问令牌或 <TechSSH>OpenSSH</TechSSH> 密钥，网关再通过 SPIFFE 双向 TLS 连接 Workspace Pod。令牌从不出现在 Pod spec 中，所以运行时从不会看到它。两跳的细节见 [Sandbox Gateway 与 mTLS](sandbox-gateway.md#how-a-request-is-authenticated)。

## 凭据如何到达 Workspace？ {#how-do-credentials-reach-a-workspace}

Credential 或 <RcAgentCredential /> 是对同一<KubernetesNamespace>命名空间</KubernetesNamespace>中某个 <KubernetesSecret /> 的某个键的引用。<RcWorkspace /> 列出它可以使用的凭据。然后：

- 有些类型以只读文件的形式挂载到运行时 <KubernetesPod /> 中。
- 只有当进程选择某个 <RcCredential /> 时，它才会在一个临时路径上获得该 Credential。
- Repository 只在它的检出 <KubernetesJob /> 中使用它的 Credential。

rc 从不把凭据内容复制到持久化的 home 卷中。见[凭据](credentials.md)。

## 你需要负责什么？ {#what-are-you-responsible-for}

rc 不会替你做这些事：

- **命名空间与 RBAC。** 为每个租户分配独立的命名空间。只为用户授予他们需要的 Role。在让不受信任的 Agent 运行之前，审查 `rc-workspace` Role。
- **运行时选择。** 对不受信任的代码使用 <TechGvisor /> 或 <TechKata>Kata</TechKata>。不要在多租户集群中设置 `docker.allowUnsafeDefaultRuntime`。
- **Pod 安全准入。** <TechLinux /> <RcWorktree /> 热挂载会在 <RcWorkspace /> <KubernetesNamespace>命名空间</KubernetesNamespace>中创建带 `hostPath` 卷的特权辅助 <KubernetesPod />。请决定你的 Pod 安全策略是否允许这样做，并了解它会让创建这些 Pod 的主体获得<KubernetesNode>节点</KubernetesNode>级访问权限。
- **网络策略。** rc 不限制 Workspace 的出站或入站流量。请编写 NetworkPolicy，并使用能强制执行它们的 CNI。
- **网关前的 TLS。** 在你的 Ingress、负载均衡器或网关本身（`--tls-cert-file`）上终止 TLS。令牌不能以明文传输。
- **网关自身的访问权限。** chart 为网关创建的 ClusterRole 可以读取所有命名空间中的 Pod 和 Secret。请保护网关 <KubernetesDeployment /> 及其 <KubernetesServiceAccount />。
- **SPIRE。** 安装和运维 SPIRE（或其他 SPIFFE 签发方），并为网关和 Workspace 注册条目。
- **静态存储的 Secret。** 凭据、datad 访问令牌和归档凭据都保存在 <Kubernetes /> <KubernetesSecret /> 中。请在集群中为 Secret 启用静态加密。
- **敏感卷。** 进程输出记录保存在 Workspace 卷上，可能包含进程打印出的机密。请把 home 卷及其归档视为敏感数据。
- **needy 流量。** needy 的监听端口没有 TLS，所以它的令牌以明文穿过 Pod 网络。请用 NetworkPolicy 或服务网格保护它们。

## 下一步 {#next-steps}

<Cards>

<Card icon="i-lucide-shield" title="隔离" link="isolation.md">

runc、gVisor、Kata、Docker-in-Docker 和特权辅助组件。

</Card>

<Card icon="i-lucide-network" title="Sandbox Gateway 与 mTLS" link="sandbox-gateway.md">

配置网关和 SPIFFE。

</Card>

<Card icon="i-lucide-key-round" title="凭据" link="credentials.md">

创建、限定范围、轮换和吊销凭据。

</Card>

<Card icon="i-lucide-terminal" title="命令行界面" link="../../cli/README.md">
</Card>

</Cards>
