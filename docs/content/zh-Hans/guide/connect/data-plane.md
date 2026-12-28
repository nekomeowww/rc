# datad 前提条件 {#data-plane-prerequisites}

通过 <TechSSH />、<TechE2B /> SDK（`envd`）或 <TechOpenSandbox /> SDK（`execd`）接入 <RcWorkspace /> 时，流量都会经过 <RcDatad />（rc 的沙箱数据平面）。它由集群级的 <RcSandboxGateway /> 和每个 <RcWorkspacePod /> 中由 <RcKube /> 托管的服务共同组成。

配置具体客户端前，请先核对下方清单。如果只使用 <Rcctl />，无需做任何数据平面配置——它直接通过 <Kubernetes /> API 访问 Workspace（详见[协议与 SDK](README.md)）。

## 检查清单 {#prerequisites}

以下命令均为只读检查，默认 <TechHelm /> release 名称为 `rc`、部署在 `rc-system` <KubernetesNamespace>命名空间</KubernetesNamespace>中（与[安装](../deploy/installation.md)一致）。执行前请将 `<namespace>` 和 `<workspace>` 替换为你的实际值。

<Prerequisites check="kubectl -n rc-system get deploy rc-controller-manager rc-data-plane-gateway
kubectl -n rc-system get svc rc-data-plane-gateway
kubectl -n rc-system get configmap rc-manager-config -o yaml | grep gatewaySPIFFEID
curl -fsS https://dataplane.example.com/healthz
kubectl -n <namespace> get workspace <workspace> -o jsonpath='{.spec.dataPlane}'
kubectl -n <namespace> auth can-i patch workspaces.workspaces.rc.ayaka.io
kubectl -n <namespace> auth can-i get secrets">
<Prerequisite title="rc 已安装" command="kubectl -n rc-system get deploy rc-controller-manager">

controller manager 的 Deployment 处于 `Available` 状态。尚未部署请先参考[安装](../deploy/installation.md)。

</Prerequisite>
<Prerequisite title="Sandbox Gateway 正在运行" command="kubectl -n rc-system get deploy rc-data-plane-gateway">

在 Chart 中启用 `dataPlaneGateway.enabled: true` 时自动部署（见[开启网关](#turn-on-the-gateway)）。

</Prerequisite>
<Prerequisite title="manager 已配置网关的 SPIFFE ID" command="kubectl -n rc-system get configmap rc-manager-config -o yaml | grep gatewaySPIFFEID">

必须配置 `managerConfig.config.dataPlane.gatewaySPIFFEID`，为空时开启了 datad 的 <RcWorkspace /> 会调度失败。

</Prerequisite>
<Prerequisite title="SPIFFE 身份已注册" command="kubectl get clusterspiffeids">

使用 SPIRE 时需注册两个 `ClusterSPIFFEID`：分别对应网关和开启 datad 的 <RcWorkspacePod />（见 [Sandbox Gateway 与 mTLS](../operate/security/sandbox-gateway.md#set-up-the-gateway)）。

</Prerequisite>
<Prerequisite title="可以访问网关地址" command="curl -fsS https://dataplane.example.com/healthz">

使用集群运维提供的 HTTPS 地址。若要使用 <TechSSH />，确认网关 <KubernetesService /> 已暴露 `ssh` 或 `unified-tls` 端口（`kubectl -n rc-system get svc rc-data-plane-gateway`）。

</Prerequisite>
<Prerequisite title="Workspace 已开启 datad" command="kubectl -n <namespace> get workspace <workspace> -o jsonpath='{.spec.dataPlane}'">

输出为空说明尚未开启（见[在 Workspace 上开启 datad](#enable-the-data-plane-on-a-workspace)）。

</Prerequisite>
<Prerequisite title="具备编辑 Workspace 与读取 Secret 的权限" command="kubectl -n <namespace> auth can-i patch workspaces.workspaces.rc.ayaka.io
kubectl -n <namespace> auth can-i get secrets">

两条命令都应输出 `yes`。仅在使用 `envd` 和 `execd` 访问令牌时需要读取 <KubernetesSecret />。

</Prerequisite>
</Prerequisites>

## datad 如何工作 {#how-the-data-plane-works}

每一条 datad 请求都会依次经过三个部分：

| 组成部分 | 运行位置 | 职责 |
| --- | --- | --- |
| Pod 内服务 | 每个 <RcWorkspacePod /> 中的 <RcKube /> | 在端口 `44772` 提供 `execd`，端口 `49983` 提供 `envd`，端口 `2222` 提供 <TechSSH />（实现见 [`internal/datad`](../../../../../internal/datad/)）。不额外注入 sidecar，也无需改动 <RcRunnerImage>runner 镜像</RcRunnerImage>。 |
| <RcSandboxGateway /> | 集群中的 `rc-data-plane-gateway` <KubernetesDeployment /> | 面向客户端的统一入口：校验访问令牌或 SSH 公钥，定位目标 Workspace Pod 并转发流量。 |
| SPIFFE mTLS | 网关与各 Workspace Pod 之间 | 基于短期 SPIFFE X.509 证书（SVID）的 TLS 1.3 双向认证。Pod 仅信任网关的 SPIFFE ID，网关仅信任 `spiffe://<trust-domain>/ns/<namespace>/ws/<name>`。 |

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

认证分为彼此独立的两跳（完整流程见[请求如何认证](../operate/security/sandbox-gateway.md#how-a-request-is-authenticated)）：

- **客户端 → 网关**：校验访问令牌（`envd`、`execd`）或 OpenSSH 公钥（`SSH`）。访问令牌不会注入 Pod spec。
- **网关 ↔ Workspace Pod**：每次连接都通过 SPIFFE mTLS 双向校验身份。

## 开启网关（集群运维人员） {#turn-on-the-gateway}

每个集群只需配置一次。最小可用的 <TechHelm /> values 如下：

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

更新发布后还需要完成以下检查：

- 将网关暴露在统一的 HTTPS 地址后（例如 `https://dataplane.example.com`）。
- 完整的 SPIRE 安装与故障排查步骤见 [Sandbox Gateway 与 mTLS](../operate/security/sandbox-gateway.md#set-up-the-gateway)。
- 全部参数与默认值见 [Helm Chart 参考](../../configuration/helm.md#data-plane-gateway)。

## 在 Workspace 上开启 datad {#enable-the-data-plane-on-a-workspace}

三种协议共用 <RcWorkspace /> 上的 `spec.dataPlane` 配置块。由于 `rcctl workspace create` 暂不提供 datad 参数，可以直接 patch 已有资源或在 YAML 清单中声明：

```sh
kubectl -n development patch workspace sandbox-1 --type merge \
  -p '{"spec":{"dataPlane":{"enabled":true}}}'
```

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

| 字段 | 默认值 | 说明 |
| --- | --- | --- |
| `spec.dataPlane.enabled` | 配置 `dataPlane` 时默认为 `true` | 在 Pod 内启动 `envd` 与 `execd`，并在网关侧开启路由。 |
| `spec.dataPlane.accessTokenSecretRef` | 无 | 引用自定义的 <KubernetesSecret /> 键（令牌长度不少于 32 字节）；未设置时由控制器自动生成。 |
| `spec.dataPlane.ssh.enabled` | 配置 `ssh` 时默认为 `true` | 启动 Pod 内 SSH 服务并在网关侧开启 SSH 路由。 |
| `spec.dataPlane.ssh.authorizedKeys` | 无 | 内联 <TechSSH>OpenSSH</TechSSH> 公钥，最多 64 个。 |
| `spec.dataPlane.ssh.authorizedKeysSecretRefs` | 无 | 保存 `authorized_keys` 行的 Secret 键，键名默认为 `authorized_keys`。 |

字段定义见 [`workspace_types.go`](../../../../../apis/kubernetes/workspaces/v1alpha1/workspace_types.go)（`WorkspaceDataPlaneSpec`）。

::: warning 预热池
开启了 datad 的 <RcWorkspace /> 不会从 <RcWorkspaceWarmPool /> 中认领。由于 SPIFFE ID 绑定了 Workspace 名称，这类实例始终采用冷启动（详见[预热池](../operate/warm-pools.md)）。
:::

## 读取访问令牌 {#read-the-access-token}

HTTP 协议（`envd` 与 `execd`）通过访问令牌鉴权，<TechSSH /> 不使用此令牌。

- **使用自动生成的令牌（默认）**：控制器会创建一个归属于 <RcWorkspace /> 的 <KubernetesSecret />（键名 `token`），并将 Secret 名称写入 `status.dataPlane.accessTokenSecretName`。待 Workspace 就绪后按如下方式导出：

  ```sh
  SECRET_NAME=$(kubectl -n development get workspace sandbox-1 \
    -o jsonpath='{.status.dataPlane.accessTokenSecretName}')
  export WORKSPACE_ACCESS_TOKEN=$(kubectl -n development get secret "$SECRET_NAME" \
    -o jsonpath='{.data.token}' | base64 -d)
  ```

- **使用自定义令牌**：通过 `spec.dataPlane.accessTokenSecretRef` 指定已有的 Secret 键（令牌不少于 32 字节）：

  ```yaml
  spec:
    dataPlane:
      enabled: true
      accessTokenSecretRef:
        name: sandbox-1-token
        key: token
  ```

- **热轮换与校验**：网关在每次请求时实时读取 Secret，轮换令牌后立即生效，无需重启 <RcWorkspacePod />。若 Secret 缺失、键不存在或令牌不足 32 字节，Workspace 将进入阻塞状态。

## datad 的行为 {#how-the-data-plane-behaves}

| 主题 | 行为 |
| --- | --- |
| 共享文件系统与监管器 | 所有客户端共享同一套文件系统与 `rc-kube` 监管器。经 `envd` 写入的文件会立刻对 `execd`、<TechSSH /> 和 `rcctl` 可见；通过 datad 启动的命令也会附带输出记录显示在 `rcctl ps` 中。 |
| 活跃度统计 | 进行中的请求与运行中的 datad 进程均计为 <RcWorkspace /> 活动，从而推迟空闲挂起。它们不会创建 <RcWorkspaceExec /> 资源，也不会阻塞 `maxRunDuration`、<KubernetesPod /> 重建或删除。 |
| 已挂起的 Workspace | 网关不会自动唤醒已挂起的 Workspace，请先通过 `rcctl workspace start` 启动。 |
| HTTP `503` | Workspace 处于挂起、启动中或未就绪状态，响应附带 `Retry-After: 5`。 |
| HTTP `404` | Workspace 不存在，或未开启 datad。 |
| HTTP `401` | 访问令牌缺失或无效。 |

## 验证 {#verify}

等待 Workspace 进入 `Ready` 状态，确认网关存活，并探测无需鉴权的 `envd` 健康检查接口：

```sh
kubectl -n development wait workspace/sandbox-1 --for=condition=Ready --timeout=5m
curl -fsS https://dataplane.example.com/healthz
curl -i https://dataplane.example.com/namespaces/development/workspaces/sandbox-1/envd/health
```

预期结果：

- `kubectl wait` 输出 `condition met`。
- `/healthz` 返回 HTTP `200`。
- `/envd/health` 无需令牌，返回 HTTP `204`。

## 下一步 {#next-steps}

- [通过 SSH 连接](ssh.md)
- [通过 E2B SDK 连接](e2b.md)
- [通过 OpenSandbox SDK 连接](opensandbox.md)
- [Sandbox Gateway 与 mTLS](../operate/security/sandbox-gateway.md)：部署网关与排查问题。
- [datad 概念](../get-started/concepts.md#datad)：架构原理总览。
