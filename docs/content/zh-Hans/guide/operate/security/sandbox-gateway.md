# Sandbox Gateway 与 SPIFFE mTLS

作为 rc 的沙箱数据平面，<RcDatad /> 允许集群外调用方在无需 <Kubernetes /> 凭据或 <KubernetesPod /> exec 的前提下读写 <RcWorkspace /> 文件、运行进程并打开 <TechSSH /> 会话。<RcSandboxGateway />（`rc-data-plane-gateway`）是面向 <TechE2B /> SDK（`envd`）、<TechOpenSandbox /> SDK（`execd`）、OpenSSH 客户端及外部编排系统的统一公开入口。

若仅通过 [`rcctl`](../../cli/README.md) 操作集群，则无需部署网关（`rcctl` 直接访问受 RBAC 保护的 Kubernetes API）。客户端接入见 [SSH](../../connect/ssh.md)、[E2B SDK](../../connect/e2b.md) 与 [OpenSandbox SDK](../../connect/opensandbox.md)。

## 请求如何认证 {#how-a-request-is-authenticated}

每个请求经过两段独立认证的通信跳：

| 通信跳 | 认证内容 | 机制 |
| --- | --- | --- |
| 调用方 → 网关 | 调用方具备访问该 <RcWorkspace /> 的权限。 | 每 Workspace 独立访问令牌、<TechE2B /> 签名文件 URL 或 <TechSSH>OpenSSH</TechSSH> 公钥（可选外部 gRPC 认证服务）。 |
| 网关 → <RcWorkspacePod /> | 双向工作负载身份校验。 | 基于 SPIFFE X.509 SVID 的 TLS 1.3 双向 TLS。 |

```mermaid
sequenceDiagram
  participant C as 客户端（SDK 或 SSH）
  participant G as Sandbox Gateway
  participant K as Kubernetes API
  participant W as Workspace Pod（rc-kube）
  C->>G: 携带访问令牌或 SSH 公钥的请求
  G->>K: 读取令牌 Secret 或授权公钥
  G->>G: 以常数时间比较
  G->>W: 使用 SPIFFE SVID 的 TLS 1.3 双向 TLS
  Note over G,W: 双方互相校验对方的 SPIFFE ID
  W-->>G: 响应
  G-->>C: 响应
```

**调用方到网关：** 每个 Workspace 在其令牌 <KubernetesSecret /> 中持有至少 32 字节的访问令牌。网关在每次请求时读取该 Secret 并以常数时间比对（[`internal/datad/gateway/gateway.go`](../../../../../../internal/datad/gateway/gateway.go)）：

- **`envd`：** 请求头 `X-Access-Token`，或携带 `signature` 与 `signature_expiration` 查询参数的 E2B 签名 `/files` URL。
- **`execd`：** 请求头 `X-EXECD-ACCESS-TOKEN` 或 `Authorization: Bearer <token>`。
- **SSH：** 配置在 `spec.dataPlane.ssh.authorizedKeys` 或 `authorizedKeysSecretRefs` 中的公钥；除非网关传入 `--ssh-allow-password-auth`，否则禁用使用访问令牌的密码登录。

由于网关逐请求读取 Secret，令牌轮换后立即生效；令牌从不写入 Pod spec，Workspace 运行时无从获取。

**网关到 Workspace：** 开启 datad 的 Workspace 在 <KubernetesPod /> IP 上仅接受出示 `dataPlane.gatewaySPIFFEID`（见 [rc-manager-config](../../../reference/manager-config.md#dataplane)）的 TLS 1.3 客户端；网关同时严格校验对端证书身份为目标 Workspace 的 `spiffe://<trust-domain>/ns/<namespace>/ws/<name>`（[`pkg/pki/zerotrust/providerspiffe/tls.go`](../../../../../../pkg/pki/zerotrust/providerspiffe/tls.go)）。<Kubernetes /> Secret 中不存放任何 CA 或 TLS 私钥，短期 SVID 由 SPIRE（或其他 SPIFFE 签发器）直接下发至各 Pod。

## 端点与端口 {#endpoints-and-ports}

在 <RcWorkspacePod /> 内，<RcKube /> 原生提供全部数据平面协议，<TechLinux /> 下无需额外 sidecar 或修改 <RcRunnerImage>runner 镜像</RcRunnerImage>。

| 协议 | 网关路由 | Pod 端口 | 启用条件 |
| --- | --- | --- | --- |
| <TechOpenSandbox /> `execd` | `/namespaces/<namespace>/workspaces/<name>/execd` | `44772` | `spec.dataPlane.enabled: true` |
| <TechE2B /> `envd` | `/namespaces/<namespace>/workspaces/<name>/envd`，以及 `/namespaces/<namespace>/workspaces/<name>/` 下的其他路径 | `49983` | `spec.dataPlane.enabled: true` |
| <TechSSH /> | 网关 SSH 监听端口；用户名格式 `<workspace>.<namespace>` 或 `<user>@<workspace>.<namespace>` | `2222` | `spec.dataPlane.ssh.enabled: true` + 授权公钥 |

网关同时提供 `/healthz` 与 `/readyz`。端口常量定义见 [`pkg/execd/types.go`](../../../../../../pkg/execd/types.go)、[`pkg/envd/types.go`](../../../../../../pkg/envd/types.go)、[`pkg/sshproto/sshproto.go`](../../../../../../pkg/sshproto/sshproto.go)。

## 网关如何对待 Workspace 状态 {#how-the-gateway-treats-workspace-state}

各 <RcWorkspace /> 状态对应的 HTTP 状态码及空闲挂起计时规则见 [datad 的行为](../../connect/data-plane.md#how-the-data-plane-behaves)。运维需注意两点：

- **不自动唤醒：** 网关从不启动已挂起的 Workspace。若需等待正在启动的 Workspace，可配置 `--ssh-wait-ready-timeout`（如 `30s`），挂起连接直至 <KubernetesPod /> 进入 `Ready`。
- **临时进程：** 通过 datad 启动的进程不属于 <RcWorkspaceExec />，运行时 Pod 替换后不会保留。

## 选择 SPIFFE 投递模式 {#choose-a-spiffe-delivery-mode}

网关与每个 <RcWorkspacePod /> 均需获取 X.509 SVID，支持两种投递方式：

| 模式 | 机制 | `runc` | <TechGvisor /> | <TechKata>Kata</TechKata> | 依赖条件 |
| --- | --- | :---: | :---: | :---: | --- |
| Pod 证书 | kubelet 通过 `PodCertificateRequest` 申请证书并以文件投射进 Pod。 | 是 | 是 | 是 | <Kubernetes /> `>= 1.37`（或启用 `PodCertificateRequest` 与 `ClusterTrustBundle` 特性门控）及签发器（如 `spiffe.io/spire`） |
| <KubernetesCSI /> socket | `csi.spiffe.io` 驱动将 SPIRE agent Workload API socket 挂载进 Pod。 | 是 | 是 | 否 | SPIRE 与 `csi.spiffe.io` CSI 驱动 |

凡包含 Kata 节点的集群必须采用 Pod 证书模式：宿主机 Unix socket 无法跨越 `virtio-fs` 进入 Kata microVM，Kata 内置预设也仅允许 Pod 证书模式。

manager 根据 `dataPlane.podCertificateSigner` 决定 Workspace 投递模式：非空时投射 Pod 证书，为空时挂载 CSI socket。

## 配置网关 {#set-up-the-gateway}

### 1. 安装 SPIRE 并注册身份 {#_1-install-spire-and-register-identities}

需注册两条 `ClusterSPIFFEID` 规则：

- **网关：** `spiffe://<trust-domain>/ns/<namespace>/sa/<service account>`
- **开启 datad 的 <RcWorkspacePod />**（带标签 `workspaces.rc.ayaka.io/data-plane: "true"`）：`spiffe://<trust-domain>/ns/<namespace>/ws/<pod name>`

开启 `spire.enabled: true` 与 `dataPlaneGateway.enabled: true` 后，rc Helm chart 会自动部署 SPIRE 并渲染上述两个 `ClusterSPIFFEID` 对象（[`templates/spire-clusterspiffeids.yaml`](../../../../../../charts/rc/templates/spire-clusterspiffeids.yaml)）。使用 <TechKata>Kata</TechKata> 时再启用 `dataPlaneGateway.spiffe.pcrSigner.enabled: true` 部署 SPIRE `PodCertificateRequest` 签发器（完整示例见 [`values-baremetal-full-stack.yaml`](../../../../../../charts/rc/examples/values-baremetal-full-stack.yaml)）。

<details>
<summary>自行安装 SPIRE 与注册条目</summary>

```sh
helm upgrade --install --create-namespace -n spire-system spire-crds spire-crds \
  --repo https://spiffe.github.io/helm-charts-hardened/
helm upgrade --install -n spire-system spire spire \
  --repo https://spiffe.github.io/helm-charts-hardened/ \
  --set global.spire.clusterName=example-cluster \
  --set global.spire.trustDomain=cluster.example.com
```

```yaml
apiVersion: spire.spiffe.io/v1alpha1
kind: ClusterSPIFFEID
metadata:
  name: rc-data-plane-gateway
spec:
  spiffeIDTemplate: "spiffe://{{ .TrustDomain }}/ns/{{ .PodMeta.Namespace }}/sa/{{ .PodSpec.ServiceAccountName }}"
  namespaceSelector:
    matchLabels:
      kubernetes.io/metadata.name: rc-system
  podSelector:
    matchLabels:
      app.kubernetes.io/component: data-plane-gateway
---
apiVersion: spire.spiffe.io/v1alpha1
kind: ClusterSPIFFEID
metadata:
  name: rc-workspace-data-plane
spec:
  spiffeIDTemplate: "spiffe://{{ .TrustDomain }}/ns/{{ .PodMeta.Namespace }}/ws/{{ .PodMeta.Name }}"
  podSelector:
    matchLabels:
      workspaces.rc.ayaka.io/data-plane: "true"
```

请确保网关的 `podSelector` 与实际网关 Pod 标签一致。

</details>

### 2. 配置 manager 和网关 {#_2-configure-the-manager-and-the-gateway}

Pod 证书模式（全运行时通用）：

```yaml
managerConfig:
  config:
    dataPlane:
      gatewaySPIFFEID: spiffe://cluster.example.com/ns/rc-system/sa/rc-data-plane-gateway
      podCertificateSigner: spiffe.io/spire

dataPlaneGateway:
  enabled: true
  spiffe:
    mode: podCertificate
    trustDomain: cluster.example.com
    podCertificateSigner: spiffe.io/spire
```

CSI socket 模式（不含 Kata 的集群）：

```yaml
managerConfig:
  config:
    dataPlane:
      gatewaySPIFFEID: spiffe://cluster.example.com/ns/rc-system/sa/rc-data-plane-gateway

dataPlaneGateway:
  enabled: true
  spiffe:
    mode: csi
    trustDomain: cluster.example.com
```

> [!IMPORTANT]
> `gatewaySPIFFEID` 必须与网关实际签发的身份严格一致（使用 chart 默认值且 release 名为 `rc` 时，<KubernetesServiceAccount /> 为 `rc-data-plane-gateway`）。`gatewaySPIFFEID` 为空时，开启 datad 的 Workspace 将启动失败。

> [!IMPORTANT]
> `dataPlaneGateway.spiffe.mode` 默认为 `csi`。只要设置了 `managerConfig.config.dataPlane.podCertificateSigner`，必须同步将其设为 `podCertificate`，使网关与 <RcWorkspace /> 采用同一投递模式。

完整网关 chart values 见 [Helm Chart](../../../configuration/helm.md#data-plane-gateway)。

### 3. 在 Workspace 上启用 datad {#_3-enable-the-data-plane-on-a-workspace}

为需要开放外部接入的 <RcWorkspace /> 配置 `spec.dataPlane` 并读取其访问令牌，步骤见[在 Workspace 上开启 datad](../../connect/data-plane.md#enable-the-data-plane-on-a-workspace)与[读取访问令牌](../../connect/data-plane.md#read-the-access-token)。

### 4. 通过 TLS 暴露网关 {#_4-expose-the-gateway-with-tls}

将网关置于单个 HTTPS 入口之后——Ingress、Gateway API 路由、负载均衡器或隧道（如 `https://dataplane.example.com`），无需通配符 DNS 或按 <RcWorkspace /> 拆分 Ingress。

> [!WARNING]
> `--listen` 监听的是明文 HTTP/1.1 与 h2c。必须在前端终止 TLS，或配置 `--tls-cert-file` 与 `--tls-key-file`，严禁访问令牌明文传输。

## 网关标志 {#gateway-flags}

网关以 manager 镜像的 `data-plane-gateway` 子命令运行，Helm chart 会自动注入监听与 SPIFFE 参数。源码：[`internal/datad/gateway/options.go`](../../../../../../internal/datad/gateway/options.go)。

| 标志 | 默认值 | 说明 |
| --- | --- | --- |
| `--listen` | `:8080` | `envd` 与 `execd` 的 HTTP 监听地址。 |
| `--tls-cert-file`、`--tls-key-file` | `""` | 直接在 `--listen` 启用 TLS。 |
| `--cors-allowed-origins` | `""` | HTTP 端点允许的逗号分隔 CORS 来源。 |
| `--ip-rate-limit-rps`、`--ip-rate-limit-burst` | `0`、`40` | 按客户端 IP 限流（`0` 表示禁用）。 |
| `--bandwidth-limit-mbps` | `0` | 单流带宽上限（MB/s，`0` 表示禁用）。 |
| `--ssh-listen` | `""` | SSH 监听地址（如 `:2222`）。 |
| `--unified-tls-listen` | `""` | 单端口复用 SSH 与 HTTPS 的 TLS 监听（如 `:443`），配合 `--ssh-tls-cert-file` 与 `--ssh-tls-key-file`。 |
| `--ssh-host-key-file` | `""` | SSH 主机密钥路径；为空时每次启动生成新的 Ed25519 密钥。 |
| `--ssh-allow-password-auth` | `false` | 允许以 Workspace 访问令牌进行 SSH 密码登录。 |
| `--ssh-wait-ready-timeout` | `0` | 等待启动中 Workspace 变为 `Ready` 的最长时长。 |
| `--auth-grpc-target` | `""` | 实现 `DataPlaneAuthService`（[`auth.proto`](../../../../../../apis/proto/datad/auth/v1alpha1/auth.proto)）的外部认证服务，负责 SSH、`execd` 与 E2B 认证路由。 |
| `--auth-grpc-ca-file`、`--auth-grpc-spiffe-id`、`--auth-grpc-insecure` | `""`、`""`、`false` | 连接认证服务的传输安全：CA 文件、SPIFFE mTLS 或显式明文。 |
| `--auth-grpc-timeout`、`--auth-grpc-cache-ttl` | 内置值、`5s` | 外部认证单次调用超时与放行结果缓存 TTL。 |
| `--spiffe-socket` | `$SPIFFE_ENDPOINT_SOCKET`，否则 `unix:///spiffe-workload-api/spire-agent.sock` | SPIFFE Workload API socket（CSI 模式）。 |
| `--spiffe-credential-dir` | `""` | 投射的 SPIFFE 证书目录（Pod 证书模式），优先于 `--spiffe-socket`。 |
| `--spiffe-trust-domain` | `""` | Workspace Pod 信任域（必填）。 |
| `--execd-upstream-port`、`--upstream-port`、`--ssh-upstream-port` | `44772`、`49983`、`2222` | Workspace Pod 上的 `execd`、`envd` 与 SSH 上游端口。 |

## 网关能访问什么 {#what-the-gateway-can-access}

Chart 为网关的 <KubernetesServiceAccount /> 绑定 ClusterRole，对所有<KubernetesNamespace>命名空间</KubernetesNamespace>内的 <RcWorkspace />、<KubernetesPod /> 与 <KubernetesSecret /> 具备 `get`、`list`、`watch` 权限（用于读取访问令牌与 SSH 授权公钥）。请将网关视为高敏组件：限制其 <KubernetesDeployment /> 的写权限，且勿复用其 ServiceAccount。

## 验证 {#verify}

```sh
kubectl -n example-team wait workspace/example --for=condition=Ready --timeout=5m
kubectl -n example-team get workspace example -o jsonpath='{.status.dataPlane.accessTokenSecretName}'
curl -fsS https://dataplane.example.com/healthz
```

随后按 [SSH](../../connect/ssh.md)、[E2B SDK](../../connect/e2b.md) 或 [OpenSandbox SDK](../../connect/opensandbox.md) 接入验证。

## 故障排查 {#troubleshooting}

| 现象 | 可能原因 | 解决方法 |
| --- | --- | --- |
| <TechKata>Kata</TechKata> <KubernetesPod /> 无法访问 `spire-agent.sock` | <KubernetesCSI /> Unix socket 无法跨越 microVM 边界。 | 改用 Pod 证书：配置 `dataPlane.podCertificateSigner` 与 `dataPlaneGateway.spiffe.mode: podCertificate`。 |
| mTLS 握手失败，提示 SPIFFE ID 不符 | `dataPlane.gatewaySPIFFEID` 与网关实际签发的 SVID 不一致。 | 对照 `ClusterSPIFFEID` 核对信任域、命名空间与 ServiceAccount。 |
| `503 Service Unavailable` | <RcWorkspace /> 已挂起或尚未 `Ready`。 | 先启动 Workspace；网关不会自动唤醒。 |
| `404 Not Found` | Workspace 不存在或未启用 datad。 | 核对路径中的命名空间与名称及 `spec.dataPlane.enabled`。 |
| `401 Unauthorized` | 访问令牌请求头缺失或错误。 | 使用 `status.dataPlane.accessTokenSecretName` 对应 <KubernetesSecret /> 中的令牌。 |
| `502 Bad Gateway` | 网关缺少 SPIFFE 来源，或 Workspace 未获得 SPIFFE ID。 | 检查 `--spiffe-trust-domain` 与网关 SPIFFE 卷挂载。 |

网关健康度监控见[可观测性](../observability.md)中的 `rc.datad.*` 指标。

## 另请参阅 {#see-also}

- [安全模型](README.md)
- [E2B `envd` 兼容性设计](../../../../../design/e2b-envd-compatibility.md)
- [rc-manager-config：`dataPlane`](../../../reference/manager-config.md#dataplane)
- [Helm Chart：Sandbox Gateway](../../../configuration/helm.md#data-plane-gateway)
