# 安全模型

每个 <RcWorkspace /> 均作为 <Kubernetes /> <KubernetesPod /> 运行，核心安全保障继承自 Kubernetes 原语（<KubernetesNamespace>命名空间</KubernetesNamespace>、RBAC、容器运行时与 <KubernetesSecret />）。在此基础上，rc 叠加了按 Workspace 选择运行时、面向集群外调用方的认证数据平面（<RcDatad />），以及按进程显式投递凭据。

## 信任边界是什么？ {#what-is-the-trust-boundary}

- **一个 <RcWorkspace /> = 一道信任边界：** 同一 Workspace 内的所有进程以相同用户运行，共享文件系统、home 卷与进程环境，进程间可互相读取文件与环境变量。为单个进程指定 <RcCredential /> 仅用于便捷缩窄可见范围，而非安全隔离；互不信任的任务必须放入不同 Workspace（[Workspace 运行时设计，“Credentials and Agent homes”](../../../../../design/workspace-runtime.md#credentials-and-agent-homes)）。
- **一个<KubernetesNamespace>命名空间</KubernetesNamespace> = 一道租户边界：** 默认情况下，Workspace 以所在命名空间的 `rc-workspace` <KubernetesServiceAccount /> 运行，其 Role 允许管理同命名空间内全部 rc 资源并对任意 <KubernetesPod /> 执行 `pods/exec`（含其他 Workspace）。必须隔离的租户或 Agent 应分配独立命名空间；[needy 集成](../../../configuration/components.md#needy-actors)同样以命名空间作为租户边界。

## Workspace 能访问什么？ {#what-can-a-workspace-reach}

| 目标 | 默认权限 | 限制方式 |
| --- | --- | --- |
| <Kubernetes /> API | 允许，使用所在<KubernetesNamespace>命名空间</KubernetesNamespace>的 `rc-workspace` <KubernetesServiceAccount /> | 设置 `spec.automountServiceAccountToken: false`（`rcctl workspace create --no-service-account`），或通过 `spec.serviceAccountName` 指定更窄的 ServiceAccount。 |
| 同命名空间内的 rc 资源 | 对 <RcWorkspace />、<RcWorkspaceEnvironment />、<RcWorkspaceExec />、<RcRepository />、<RcRepositoryExec />、<RcRepositorySync /> 与 <RcWorktree /> 具备完全权限；对 <RcCredential /> 与 <RcAgentCredential /> 具备读取权限 | 绑定权限更窄的 ServiceAccount。 |
| 同命名空间内的 <KubernetesPod /> | 完全权限，包括 `pods/exec`、`pods/log` 与 `pods/portforward` | 绑定权限更窄的 ServiceAccount，或按租户拆分命名空间。 |
| 同命名空间内的 <KubernetesSecret /> | 仅允许创建（默认 Role 不可读取 Secret） | 注意：对其他 Pod 执行 `pods/exec` 可间接访问该 Pod 挂载的 Secret。 |
| 其他命名空间 | 默认 Role 无权限 | 切勿将该 ServiceAccount 绑定至 ClusterRole。 |
| Pod 网络 | 取决于 CNI 放行规则（rc 不为 Workspace Pod 创建 NetworkPolicy） | 自行配置 NetworkPolicy。 |
| 凭据 | 仅限 Workspace 显式列出的 Credential 与 AgentCredential，且仅通过[凭据](credentials.md)所述路径注入 | 不在 Workspace 上声明多余凭据。 |

默认 Role 定义见 [`internal/models/workspaceaccess/workspaceaccess.go`](../../../../../../internal/models/workspaceaccess/workspaceaccess.go)。运行时 Pod 默认设置 `enableServiceLinks: false`，避免同命名空间 <KubernetesService /> 向进程注入环境变量；当未挂载 ServiceAccount 令牌时，`rc-kube` 还会在拉起进程前清除 `KUBERNETES_*` 环境变量（[Workspace 运行时设计，“Kubernetes access from a Workspace”](../../../../../design/workspace-runtime.md#kubernetes-access-from-a-workspace)）。

> [!WARNING]
> 为 <RcWorkspace /> 指定更高权限的 <KubernetesServiceAccount /> 后，容器内每个进程都会继承该账号的全部权限。rc 不会在 Kubernetes RBAC 之上增加额外校验。

## Workspace 如何与节点隔离？ {#how-is-a-workspace-isolated-from-the-node}

在 <TechLinux /> 上，运行时容器固定以 UID `1000` 运行，禁用提权（`allowPrivilegeEscalation: false`），丢弃全部 Linux capability，并启用 `RuntimeDefault` seccomp 配置（[`internal/k8s/podspec/security_context.go`](../../../../../../internal/k8s/podspec/security_context.go)）。与<KubernetesNode>节点</KubernetesNode>内核的隔离强度取决于 <KubernetesRuntimeClass />：

- **<TechRunc />：** 共享宿主机内核。
- **<TechGvisor />：** 在 <RcWorkspace /> 与宿主机之间插入用户态内核（Sentry）。
- **<TechKata>Kata</TechKata>：** 每个 <KubernetesPod /> 运行于拥有独立客户机内核的硬件虚拟化 microVM 内。

部分能力需要特权容器，例如特定运行时上的 <TechDocker>Docker-in-Docker</TechDocker>。Linux <RcWorktree /> 热挂载的特权部分位于 Workspace 命名空间之外的 <RcNode /> DaemonSet。完整对比与特权组件清单见[隔离](isolation.md)。

## 集群外的客户端如何认证？ {#how-do-clients-outside-the-cluster-authenticate}

外部调用方通过两个入口接入：

- **`rcctl` 与 Kubernetes 客户端：** 通过 kubeconfig 认证。所有操作均为标准 Kubernetes API 调用（创建 <RcWorkspace />、<RcWorkspaceExec /> 或通过 <KubernetesPod /> exec 接入），完全受 Kubernetes RBAC 管控；rc 不设独立登录体系，请按<KubernetesNamespace>命名空间</KubernetesNamespace>为用户授予 Role。
- **<RcSandboxGateway />：** 面向不应持有 Kubernetes 凭据的外部客户端（如运行在 serverless 环境中的 <TechE2B /> 或 <TechOpenSandbox /> SDK）。调用方向网关出示每 Workspace 独立的访问令牌或 <TechSSH>OpenSSH</TechSSH> 密钥，网关再通过 SPIFFE 双向 TLS 连接 Workspace Pod。访问令牌从不写入 Pod spec，运行时无从获取（[请求如何认证](sandbox-gateway.md#how-a-request-is-authenticated)）。

## 凭据如何到达 Workspace？ {#how-do-credentials-reach-a-workspace}

一个 <RcCredential /> 或 <RcAgentCredential /> 指向同一<KubernetesNamespace>命名空间</KubernetesNamespace>内某个 <KubernetesSecret /> 的特定键，<RcWorkspace /> 需显式声明可使用的凭据引用：

- 部分凭据类型以只读文件挂载至运行时 <KubernetesPod />。
- 按进程选用的凭据仅在目标进程启动时写入临时内存路径。
- 仓库（<RcRepository />）凭据仅注入其检出 <KubernetesJob />。

rc 从不将凭据内容写入持久 home 卷（[凭据](credentials.md)）。

## 你需要负责什么？ {#what-are-you-responsible-for}

以下安全职责需由集群运维方自行落实：

- **命名空间与 RBAC：** 按租户隔离命名空间，遵循最小权限原则授出 Role，在运行不受信任的 Agent 前审查默认 `rc-workspace` Role。
- **运行时选型：** 运行不受信任代码时选用 <TechGvisor /> 或 <TechKata>Kata</TechKata>；多租户集群严禁开启 `docker.allowUnsafeDefaultRuntime: true`。
- **Pod 安全准入：** <TechLinux /> <RcWorktree /> 热挂载只会在 <RcWorkspace /> <KubernetesNamespace>命名空间</KubernetesNamespace>内创建 `restricted` 级别的 carrier <KubernetesPod />；特权的 <RcNode /> DaemonSet 运行在 rc 系统命名空间。LXCFS 以及部分运行时上的 Docker 等功能仍需要 `hostPath` 卷或特权容器，请评估 Pod 安全策略是否允许（[隔离](isolation.md#hot-mount-node-plugin)）。
- **网络策略：** rc 不限制 Workspace Pod 的出入站流量，需自行编写 NetworkPolicy 并配合支持强制执行的 CNI。
- **网关前端 TLS：** 在 Ingress、负载均衡器或网关自身（`--tls-cert-file`）终止 TLS，杜绝访问令牌明文传输。
- **网关权限防护：** Chart 为网关绑定的 ClusterRole 可读取全集群命名空间的 Pod 与 Secret，须严格管控网关 <KubernetesDeployment /> 的变更权限，且勿复用其 <KubernetesServiceAccount />。
- **SPIRE 运维：** 部署与维护 SPIRE（或其他 SPIFFE 签发器），确保网关与 Workspace 身份条目准确注册。
- **Secret 静态加密：** 凭据、datad 访问令牌与归档凭据均存放于 <Kubernetes /> <KubernetesSecret />，请在集群开启 etcd 静态加密。
- **敏感卷保护：** 进程输出记录写入 Workspace 卷，可能包含打印到标准输出的密钥；应将 home 卷及其归档按敏感数据管理。
- **needy 流量保护：** needy 监听端口未启用 TLS，令牌以明文在 Pod 网络传输，需结合 NetworkPolicy 或服务网格加以隔离。

## 下一步 {#next-steps}

<Cards>

<Card icon="i-lucide-shield" title="隔离" link="isolation.md">

runc、gVisor、Kata、Docker-in-Docker 与特权辅助组件。

</Card>

<Card icon="i-lucide-network" title="Sandbox Gateway 与 mTLS" link="sandbox-gateway.md">

部署网关与 SPIFFE 双向 TLS。

</Card>

<Card icon="i-lucide-key-round" title="凭据" link="credentials.md">

创建、限定范围、轮换与吊销凭据。

</Card>

<Card icon="i-lucide-terminal" title="命令行界面" link="../../cli/README.md">
</Card>

</Cards>
