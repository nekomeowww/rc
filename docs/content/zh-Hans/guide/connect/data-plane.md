# datad 前提条件 {#data-plane-prerequisites}

SSH、<TechE2B /> SDK（`envd`）和 <TechOpenSandbox /> SDK（`execd`）都通过 <RcDatad /> 访问 <RcWorkspace />。datad 是 rc 专用的沙箱数据平面，由 <RcSandboxGateway /> 和 `rc-kube` 在每个 Workspace Pod 中运行的服务器组成，见[概念：datad](../get-started/concepts.md#datad)。按你的客户端页面操作之前，先检查下面的清单。本页其余部分说明 datad 如何工作、集群运维人员要准备什么、如何在 Workspace 上开启它，以及如何读取访问令牌。

`rcctl` 不需要这些配置，它通过 <Kubernetes /> API 访问 Workspace。选择客户端见[协议与 SDK](README.md)。

## 检查清单 {#prerequisites}

这些命令都是只读的。它们假定 <TechHelm /> release 名为 `rc`、安装在<KubernetesNamespace>命名空间</KubernetesNamespace> `rc-system` 中，与[安装](../deploy/installation.md)一致。把 `<namespace>` 和 `<workspace>` 换成你自己的值。

<Prerequisites check="kubectl -n rc-system get deploy rc-controller-manager rc-data-plane-gateway
kubectl -n rc-system get svc rc-data-plane-gateway
kubectl -n rc-system get configmap rc-manager-config -o yaml | grep gatewaySPIFFEID
curl -fsS https://dataplane.example.com/healthz
kubectl -n <namespace> get workspace <workspace> -o jsonpath='{.spec.dataPlane}'
kubectl -n <namespace> auth can-i patch workspaces.workspaces.rc.ayaka.io
kubectl -n <namespace> auth can-i get secrets">
<Prerequisite title="rc 已安装" command="kubectl -n rc-system get deploy rc-controller-manager">

controller manager 处于 Available 状态。见[安装](../deploy/installation.md)。

</Prerequisite>
<Prerequisite title="Sandbox Gateway 正在运行" command="kubectl -n rc-system get deploy rc-data-plane-gateway">

Chart 在 `dataPlaneGateway.enabled: true` 时部署它。见[开启网关](#turn-on-the-gateway)。

</Prerequisite>
<Prerequisite title="manager 知道网关的 SPIFFE ID" command="kubectl -n rc-system get configmap rc-manager-config -o yaml | grep gatewaySPIFFEID">

已设置 `managerConfig.config.dataPlane.gatewaySPIFFEID`。它为空时，开启了 datad 的 <RcWorkspace /> 会失败。

</Prerequisite>
<Prerequisite title="SPIFFE 身份已注册" command="kubectl get clusterspiffeids">

使用 SPIRE 时有两个 `ClusterSPIFFEID` 对象：一个给网关，一个给开启了 datad 的 <RcWorkspacePod />。见[Sandbox Gateway 与 mTLS](../operate/security/sandbox-gateway.md#set-up-the-gateway)。

</Prerequisite>
<Prerequisite title="你能访问网关" command="curl -fsS https://dataplane.example.com/healthz">

使用运维人员提供的 HTTPS 地址。使用 <TechSSH /> 时，网关 <KubernetesService /> 必须列出 `ssh` 或 `unified-tls` 端口：`kubectl -n rc-system get svc rc-data-plane-gateway`。

</Prerequisite>
<Prerequisite title="Workspace 已开启 datad" command="kubectl -n <namespace> get workspace <workspace> -o jsonpath='{.spec.dataPlane}'">

输出为空表示未开启。见[在 Workspace 上开启 datad](#enable-the-data-plane-on-a-workspace)。

</Prerequisite>
<Prerequisite title="你能编辑 Workspace 并读取其 Secret" command="kubectl -n <namespace> auth can-i patch workspaces.workspaces.rc.ayaka.io
kubectl -n <namespace> auth can-i get secrets">

两条命令都输出 `yes`。只有 `envd` 和 `execd` 的访问令牌需要读取 <KubernetesSecret />。

</Prerequisite>
</Prerequisites>

## datad 如何工作 {#how-the-data-plane-works}

一个 datad 请求经过三部分：

| 部分 | 运行位置 | 作用 |
| --- | --- | --- |
| Pod 内服务器 | `rc-kube`，即每个 <RcWorkspacePod /> 内的进程监管器 | 在端口 `44772` 提供 `execd`，在端口 `49983` 提供 `envd`，在端口 `2222` 提供 <TechSSH />。代码在 [`internal/datad`](../../../../../internal/datad/) 中。不会添加 sidecar，<RcRunnerImage>runner 镜像</RcRunnerImage>也无需修改。 |
| <RcSandboxGateway /> | `rc-data-plane-gateway`，集群中的一个 <KubernetesDeployment /> | 客户端的唯一入口。它检查调用方（访问令牌或 SSH 密钥），找到 Workspace Pod，然后转发请求。 |
| SPIFFE mTLS | 网关与每个 Workspace Pod 之间 | 双方都用短期有效的 SPIFFE X.509 证书（SVID）证明身份。Pod 只接受网关的 SPIFFE ID，网关只接受该 Workspace 的 ID：`spiffe://<trust-domain>/ns/<namespace>/ws/<name>`。 |

```mermaid
flowchart LR
  client["客户端<br/>(ssh、E2B SDK、OpenSandbox SDK)"]
  gw["rc-data-plane-gateway<br/>检查令牌或 SSH 密钥"]
  subgraph pod["Workspace Pod"]
    kube["rc-kube<br/>execd :44772<br/>envd :49983<br/>SSH :2222"]
  end
  client -- "HTTPS 或 SSH" --> gw
  gw -- "TLS 1.3 mTLS<br/>(SPIFFE SVID)" --> kube
  class client client
  class gw gateway
  class kube workspace
```

每个请求经过两跳：客户端向网关证明自己可以使用这个 Workspace（访问令牌或 SSH 公钥），网关和 Pod 再通过 SPIFFE mTLS 互相证明身份。访问令牌从不进入 Pod spec。两项检查的细节见[请求如何认证](../operate/security/sandbox-gateway.md#how-a-request-is-authenticated)。

## 开启网关（集群运维人员） {#turn-on-the-gateway}

这一步由集群运维人员在每个集群上做一次。完整流程（包括安装 SPIRE 和排查问题）见[Sandbox Gateway 与 mTLS](../operate/security/sandbox-gateway.md#set-up-the-gateway)。简单来说，<TechHelm /> values 如下：

```yaml
managerConfig:
  config:
    dataPlane:
      gatewaySPIFFEID: spiffe://cluster.example.com/ns/rc-system/sa/rc-data-plane-gateway

dataPlaneGateway:
  enabled: true
  listen: ":8080"            # envd 和 execd 的 HTTP 监听地址（默认值）
  sshListen: ":2222"         # 可选：单独的 SSH 监听地址
  # unifiedTlsListen: ":443" # 可选：在一个 TLS 端口上同时提供 SSH 和 HTTPS
  spiffe:
    mode: csi                # 或 podCertificate，Kata CLH 必须用它
    trustDomain: cluster.example.com
```

每个值及其默认值见 [Helm Chart 参考](../../configuration/helm.md#data-plane-gateway)。然后把网关放在一个 HTTPS 端点后面，例如 `https://dataplane.example.com`。

## 在 Workspace 上开启 datad {#enable-the-data-plane-on-a-workspace}

三种协议在每个 <RcWorkspace /> 上共用同一个开关。`rcctl workspace create` 没有 datad 参数，所以要在 Workspace 资源上设置该字段：

```sh
kubectl -n development patch workspace sandbox-1 --type merge \
  -p '{"spec":{"dataPlane":{"enabled":true}}}'
```

或者在清单中设置：

```yaml
apiVersion: workspaces.rc.ayaka.io/v1alpha1
kind: Workspace
metadata:
  name: sandbox-1
  namespace: development
spec:
  image: ghcr.io/nekomeowww/rc/runner:<version>
  storage:
    size: 20Gi
  dataPlane:
    enabled: true
    # Optional: SSH. See the SSH page.
    ssh:
      authorizedKeys:
        - ssh-ed25519 AAAA... user@example.com
```

| 字段 | 默认值 | 含义 |
| --- | --- | --- |
| `spec.dataPlane.enabled` | 设置了 `dataPlane` 时为 `true` | 在 Pod 中开启 `envd` 和 `execd`，并在网关中开启路由。 |
| `spec.dataPlane.accessTokenSecretRef` | 无 | 你自己的 <KubernetesSecret /> 键，其中的令牌至少 32 字节。不设置时，控制器会生成一个。 |
| `spec.dataPlane.ssh.enabled` | 设置了 `ssh` 时为 `true` | 开启 Pod 内的 SSH 监听器和网关中的 SSH 路由。 |
| `spec.dataPlane.ssh.authorizedKeys` | 无 | <TechSSH>OpenSSH</TechSSH> 公钥，最多 64 个。 |
| `spec.dataPlane.ssh.authorizedKeysSecretRefs` | 无 | 保存 `authorized_keys` 行的 Secret 键。键名默认为 `authorized_keys`。 |

这些字段的来源是 [`workspace_types.go`](../../../../../apis/kubernetes/workspaces/v1alpha1/workspace_types.go)（`WorkspaceDataPlaneSpec`）。

::: warning 预热池
开启了 datad 的 <RcWorkspace /> 永远不会从 <RcWorkspaceWarmPool /> 中认领。它会冷启动，因为它的 SPIFFE ID 取决于它的名称。见[预热池](../operate/warm-pools.md)。
:::

## 读取访问令牌 {#read-the-access-token}

HTTP 协议（`envd` 和 `execd`）使用访问令牌，<TechSSH /> 不使用。

默认情况下，控制器把令牌生成到一个由 <RcWorkspace /> 拥有的 <KubernetesSecret /> 中，键为 `token`，并把该 Secret 的名称发布在 `status.dataPlane.accessTokenSecretName` 中。等待 Workspace 变为 `Ready`，然后读取令牌：

```sh
SECRET_NAME=$(kubectl -n development get workspace sandbox-1 \
  -o jsonpath='{.status.dataPlane.accessTokenSecretName}')
export WORKSPACE_ACCESS_TOKEN=$(kubectl -n development get secret "$SECRET_NAME" \
  -o jsonpath='{.data.token}' | base64 -d)
```

如果要使用你自己的令牌，把 `spec.dataPlane.accessTokenSecretRef` 指向一个 Secret 键：

```yaml
spec:
  dataPlane:
    enabled: true
    accessTokenSecretRef:
      name: sandbox-1-token
      key: token
```

网关在每次请求时从 Secret 读取令牌。轮换后的令牌立即生效，无需重启 <RcWorkspacePod />。Secret 缺失、键缺失或令牌短于 32 字节时，Workspace 会被阻塞。

## datad 的行为 {#how-the-data-plane-behaves}

| 主题 | 行为 |
| --- | --- |
| 共享文件系统和监管器 | 所有客户端共享同一个文件系统和同一个 `rc-kube` 监管器。通过 `envd` 写入的文件，立即可以通过 `execd`、<TechSSH /> 和 `rcctl` 看到。通过 datad 启动的命令会出现在 `rcctl ps` 中，并带有记录。 |
| 活动 | 进行中的请求和运行中的 datad 进程都算作 <RcWorkspace /> 活动，所以会推迟空闲挂起。它们不是 <RcWorkspaceExec /> 资源：不会阻止 `maxRunDuration`、<KubernetesPod /> 替换或删除。 |
| 已挂起的 Workspace | 网关从不启动已挂起的 Workspace。请先用 `rcctl workspace start` 启动它。 |
| HTTP `503` | Workspace 已挂起、正在启动或未 Ready。响应带有 `Retry-After: 5`。 |
| HTTP `404` | Workspace 不存在，或其 datad 已关闭。 |
| HTTP `401` | 令牌缺失或错误。 |

## 验证 {#verify}

```sh
kubectl -n development wait workspace/sandbox-1 --for=condition=Ready --timeout=5m
curl -fsS https://dataplane.example.com/healthz
curl -i https://dataplane.example.com/namespaces/development/workspaces/sandbox-1/envd/health
```

`envd` 健康检查不需要令牌，返回 `204`。然后按你所用客户端的页面继续。

## 下一步 {#next-steps}

- [通过 SSH 连接](ssh.md)
- [通过 E2B SDK 连接](e2b.md)
- [通过 OpenSandbox SDK 连接](opensandbox.md)
- [Sandbox Gateway 与 mTLS](../operate/security/sandbox-gateway.md)：部署网关并排查问题。
