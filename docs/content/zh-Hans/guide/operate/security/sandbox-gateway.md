# Sandbox Gateway 与 SPIFFE mTLS

本页说明 Sandbox Gateway 如何认证调用方和 <RcWorkspace />，以及如何用 SPIFFE 双向 TLS 配置它。

rc 的 <RcDatad />（沙箱的数据平面）让集群外的客户端无需 <Kubernetes /> 凭据或 <KubernetesPod /> exec 就能使用 Workspace。客户端可以读写文件、运行进程或打开 <TechSSH />。Sandbox Gateway（`rc-data-plane-gateway`）是 datad 的公共入口，也是这些客户端的唯一入口：<TechE2B /> SDK（`envd`）、<TechOpenSandbox /> SDK（`execd`）、OpenSSH，或运行在 serverless 运行时中的编排程序。

如果你只使用 [`rcctl`](../../cli/README.md)，就不需要网关：`rcctl` 与 Kubernetes API 通信，由 Kubernetes RBAC 保护。客户端配置见 [E2B SDK](../../connect/e2b.md) 和 [OpenSandbox SDK](../../connect/opensandbox.md)。

## 请求如何认证 {#how-a-request-is-authenticated}

一个请求要经过两跳，每一跳都有自己的检查。

| 跳 | 谁证明什么 | 方式 |
| --- | --- | --- |
| 调用方到网关 | 调用方证明自己可以使用这个 <RcWorkspace />。 | 每个 Workspace 一个访问令牌、一个 <TechE2B /> 签名文件 URL，或一个 <TechSSH>OpenSSH</TechSSH> 公钥。也可以选用外部认证服务。 |
| 网关到 <RcWorkspacePod /> | 双方各自证明身份。 | 使用 SPIFFE X.509 SVID 的 TLS 1.3 双向 TLS。 |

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

**调用方到网关。** 每个 Workspace 有一个至少 32 字节的访问令牌。网关在每次请求时从 Workspace 的令牌 <KubernetesSecret /> 中读取它，并以常数时间进行比较（[`internal/datad/gateway/gateway.go`](../../../../../../internal/datad/gateway/gateway.go)）：

- `envd` 请求发送 `X-Access-Token`，或使用带 `signature` 和 `signature_expiration` 查询参数的 E2B 签名 `/files` URL。
- `execd` 请求发送 `X-EXECD-ACCESS-TOKEN` 或 `Authorization: Bearer <token>`。
- SSH 客户端使用列在 `spec.dataPlane.ssh.authorizedKeys` 或 `authorizedKeysSecretRefs` 中的公钥认证。除非网关以 `--ssh-allow-password-auth` 运行，否则不能用访问令牌进行密码登录。

由于网关每次都读取 Secret，轮换后的令牌会立即生效。令牌从不写入 Pod spec，所以 Workspace 运行时从不知道它。

**网关到 Workspace。** 启用了 datad 的 Workspace 在其 <KubernetesPod /> IP 上监听，只接受出示网关 SPIFFE ID（[rc-manager-config](../../../reference/manager-config.md#dataplane) 中的 `dataPlane.gatewaySPIFFEID`）的 TLS 1.3 客户端。反过来，网关会检查服务端出示的身份恰好是它要路由到的 Workspace 的 `spiffe://<trust-domain>/ns/<namespace>/ws/<name>`（[`pkg/pki/zerotrust/providerspiffe/tls.go`](../../../../../../pkg/pki/zerotrust/providerspiffe/tls.go)）。<Kubernetes /> Secret 中不保存任何 CA 或 TLS 私钥：SPIRE（或其他 SPIFFE 签发方）向每个 Pod 投递短期证书。

## 端点与端口 {#endpoints-and-ports}

`rc-kube` 在 <RcWorkspacePod /> 内提供所有端点。不需要 sidecar，也不需要修改 <RcRunnerImage>runner 镜像</RcRunnerImage>，因为控制器会把 `rc-kube` 注入 <TechLinux /> <KubernetesPod />。

| 协议 | 网关路由 | Pod 端口 | 启用方式 |
| --- | --- | --- | --- |
| <TechOpenSandbox /> `execd` | `/namespaces/<namespace>/workspaces/<name>/execd` | `44772` | `spec.dataPlane.enabled: true` |
| <TechE2B /> `envd` | `/namespaces/<namespace>/workspaces/<name>/envd`，以及 `/namespaces/<namespace>/workspaces/<name>/` 下的任何其他路径 | `49983` | `spec.dataPlane.enabled: true` |
| <TechSSH /> | 网关的 SSH 监听端口。用户名为 `<workspace>.<namespace>` 或 `<user>@<workspace>.<namespace>`。 | `2222` | `spec.dataPlane.ssh.enabled: true`，并配置授权密钥 |

网关还提供 `/healthz` 和 `/readyz`。端口常量：[`pkg/execd/types.go`](../../../../../../pkg/execd/types.go)、[`pkg/envd/types.go`](../../../../../../pkg/envd/types.go)、[`pkg/sshproto/sshproto.go`](../../../../../../pkg/sshproto/sshproto.go)。

## 网关如何对待 Workspace 状态 {#how-the-gateway-treats-workspace-state}

每种 <RcWorkspace /> 状态对应的 HTTP 状态码，以及 datad 活动如何计入空闲挂起，见[datad 的行为](../../connect/data-plane.md#how-the-data-plane-behaves)。对运维人员来说有两点：

- 网关从不启动已暂停的 Workspace，但可以等待一个已经在启动的 Workspace：设置 `--ssh-wait-ready-timeout`（例如 `30s`），让请求一直等到 <KubernetesPod /> Ready。
- datad 进程不是 <RcWorkspaceExec />，所以运行时 Pod 被替换时它们会丢失。

## 选择 SPIFFE 投递模式 {#choose-a-spiffe-delivery-mode}

网关和每个 <RcWorkspacePod /> 都需要一个 X.509 SVID。有两种投递方式：

| 模式 | 工作方式 | `runc` | <TechGvisor /> | <TechKata>Kata</TechKata> | 要求 |
| --- | --- | :---: | :---: | :---: | --- |
| Pod 证书 | kubelet 通过 `PodCertificateRequest` 申请证书，并以文件形式投射到 Pod 中。 | 是 | 是 | 是 | <Kubernetes /> `>= 1.37`，或开启 `PodCertificateRequest` 和 `ClusterTrustBundle` 特性门控，并有一个签发者，例如 `spiffe.io/spire` |
| <KubernetesCSI /> socket | `csi.spiffe.io` 驱动把 SPIRE agent 的 Workload API socket 挂载到 Pod 中。 | 是 | 是 | 否 | SPIRE 和 `csi.spiffe.io` CSI 驱动 |

在任何运行 Kata 的集群上都请使用 Pod 证书。Kata microVM 无法通过其共享文件系统访问宿主机上的 Unix socket，所以 CSI socket 在那里不可用。Kata 预设只允许 Pod 证书模式。

manager 根据 `dataPlane.podCertificateSigner` 为 Workspace 选择模式：设置了它，Pod 获得投射的 Pod 证书；为空时，获得 CSI socket。

## 配置网关 {#set-up-the-gateway}

### 1. 安装 SPIRE 并注册身份 {#_1-install-spire-and-register-identities}

你需要两条 SPIRE 注册（`ClusterSPIFFEID`）：

- 网关，身份为 `spiffe://<trust-domain>/ns/<namespace>/sa/<service account>`；
- 启用 datad 的 <RcWorkspacePod />，它们带有标签 `workspaces.rc.ayaka.io/data-plane: "true"`，身份为 `spiffe://<trust-domain>/ns/<namespace>/ws/<pod name>`。

最简单的方式是让 rc chart 来完成。设置 `spire.enabled: true` 和 `dataPlaneGateway.enabled: true` 后，chart 会安装 SPIRE 并渲染这两个 `ClusterSPIFFEID` 对象（[`templates/spire-clusterspiffeids.yaml`](../../../../../../charts/rc/templates/spire-clusterspiffeids.yaml)）。对于 <TechKata>Kata</TechKata>，再加上 `dataPlaneGateway.spiffe.pcrSigner.enabled: true`，部署一个 SPIRE `PodCertificateRequest` 签发者。[`values-baremetal-full-stack.yaml`](../../../../../../charts/rc/examples/values-baremetal-full-stack.yaml) 展示了完整的配置。

<details>
<summary>自行安装 SPIRE 和注册条目</summary>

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

让网关的 `podSelector` 与你的网关 Pod 的标签一致。

</details>

### 2. 配置 manager 和网关 {#_2-configure-the-manager-and-the-gateway}

使用 Pod 证书（适用于所有运行时）：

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

使用 CSI socket（适用于没有 Kata 的集群）：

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
> `gatewaySPIFFEID` 必须与网关的真实身份一致。使用 chart 默认值且 release 名为 `rc` 时，网关的 <KubernetesServiceAccount /> 是 `rc-data-plane-gateway`。`gatewaySPIFFEID` 为空时，启用了 datad 的 Workspace 会失败。

> [!IMPORTANT]
> `dataPlaneGateway.spiffe.mode` 默认为 `csi`。只要设置了 `managerConfig.config.dataPlane.podCertificateSigner`，就要把它设为 `podCertificate`，让网关和 <RcWorkspace /> 使用同一种模式。

所有网关 chart values 见 [Helm Chart](../../../configuration/helm.md#data-plane-gateway)。

### 3. 在 Workspace 上启用 datad {#_3-enable-the-data-plane-on-a-workspace}

在客户端需要访问的每个 <RcWorkspace /> 上设置 `spec.dataPlane` 并读取其访问令牌，做法见[在 Workspace 上开启 datad](../../connect/data-plane.md#enable-the-data-plane-on-a-workspace)和[读取访问令牌](../../connect/data-plane.md#read-the-access-token)。

### 4. 通过 TLS 暴露网关 {#_4-expose-the-gateway-with-tls}

把网关放在一个 HTTPS 端点后面：Ingress、Gateway API 路由、负载均衡器或隧道，例如 `https://dataplane.example.com`。你不需要通配符 DNS，也不需要为每个 <RcWorkspace /> 配置一个 Ingress。

> [!WARNING]
> 网关的 `--listen` 端口提供的是普通 HTTP/1.1 和 h2c。请在它前面终止 TLS，或传入 `--tls-cert-file` 和 `--tls-key-file`，确保令牌从不以明文在网络上传输。

## 网关标志 {#gateway-flags}

网关是 manager 镜像的 `data-plane-gateway` 子命令。chart 会替你设置监听和 SPIFFE 相关标志。来源：[`internal/datad/gateway/options.go`](../../../../../../internal/datad/gateway/options.go)。

| 标志 | 默认值 | 说明 |
| --- | --- | --- |
| `--listen` | `:8080` | `envd` 和 `execd` 的 HTTP 监听地址。 |
| `--tls-cert-file`、`--tls-key-file` | `""` | 直接在 `--listen` 上提供 TLS。 |
| `--cors-allowed-origins` | `""` | HTTP 端点允许的 CORS 来源，以逗号分隔。 |
| `--ip-rate-limit-rps`、`--ip-rate-limit-burst` | `0`、`40` | 按客户端 IP 的速率限制。`0` 表示禁用。 |
| `--bandwidth-limit-mbps` | `0` | 每个流的带宽上限，单位 MB/s。`0` 表示禁用。 |
| `--ssh-listen` | `""` | SSH 监听地址，例如 `:2222`。 |
| `--unified-tls-listen` | `""` | 同时承载 SSH 和 HTTPS 的单一 TLS 端口，例如 `:443`。使用 `--ssh-tls-cert-file` 和 `--ssh-tls-key-file`。 |
| `--ssh-host-key-file` | `""` | SSH 主机密钥。为空时每次启动都会生成一个新的 Ed25519 密钥。 |
| `--ssh-allow-password-auth` | `false` | 允许用 Workspace 访问令牌进行 SSH 密码登录。 |
| `--ssh-wait-ready-timeout` | `0` | 等待正在启动的 Workspace 变为 Ready 的时长。 |
| `--auth-grpc-target` | `""` | 实现 `DataPlaneAuthService`（[`auth.proto`](../../../../../../apis/proto/datad/auth/v1alpha1/auth.proto)）的外部认证服务，用于 SSH、`execd` 和 E2B 的认证与路由。 |
| `--auth-grpc-ca-file`、`--auth-grpc-spiffe-id`、`--auth-grpc-insecure` | `""`、`""`、`false` | 到认证服务的 TLS：CA 文件、SPIFFE mTLS，或显式的明文。 |
| `--auth-grpc-timeout`、`--auth-grpc-cache-ttl` | 内置值、`5s` | 认证服务的单次调用超时和肯定结果缓存。 |
| `--spiffe-socket` | `$SPIFFE_ENDPOINT_SOCKET`，否则为 `unix:///spiffe-workload-api/spire-agent.sock` | SPIFFE Workload API socket（CSI 模式）。 |
| `--spiffe-credential-dir` | `""` | 存放 SPIFFE 文件的目录（Pod 证书模式）。优先于 `--spiffe-socket`。 |
| `--spiffe-trust-domain` | `""` | Workspace Pod 的信任域。必填。 |
| `--execd-upstream-port`、`--upstream-port`、`--ssh-upstream-port` | `44772`、`49983`、`2222` | Workspace Pod 上 `execd`、`envd` 和 SSH 的端口。 |

## 网关能访问什么 {#what-the-gateway-can-access}

chart 为网关的 <KubernetesServiceAccount /> 授予一个 ClusterRole，对所有<KubernetesNamespace>命名空间</KubernetesNamespace>中的 <RcWorkspace />、<KubernetesPod /> 和 <KubernetesSecret /> 拥有 `get`、`list` 和 `watch` 权限。它需要读取 Secret 来获取访问令牌和授权密钥。请把网关视为敏感组件：限制谁能修改它的 <KubernetesDeployment />，并且不要复用它的 ServiceAccount。

## 验证 {#verify}

```sh
kubectl -n example-team wait workspace/example --for=condition=Ready --timeout=5m
kubectl -n example-team get workspace example -o jsonpath='{.status.dataPlane.accessTokenSecretName}'
curl -fsS https://dataplane.example.com/healthz
```

然后按照 [E2B SDK](../../connect/e2b.md) 或 [OpenSandbox SDK](../../connect/opensandbox.md) 中的说明，用 SDK 连接。

## 故障排查 {#troubleshooting}

| 现象 | 可能原因 | 解决方法 |
| --- | --- | --- |
| <TechKata>Kata</TechKata> <KubernetesPod /> 无法访问 `spire-agent.sock` | <KubernetesCSI /> socket 无法穿过 microVM 边界。 | 使用 Pod 证书：设置 `dataPlane.podCertificateSigner` 和 `dataPlaneGateway.spiffe.mode: podCertificate`。 |
| mTLS 失败，提示 SPIFFE ID 不符合预期 | `dataPlane.gatewaySPIFFEID` 与网关的身份不一致。 | 对照 `ClusterSPIFFEID` 检查 ID 中的信任域、命名空间和 ServiceAccount。 |
| `503 Service Unavailable` | <RcWorkspace /> 已暂停或未 Ready。 | 先启动它。网关不会启动 Workspace。 |
| `404 Not Found` | Workspace 不存在，或 datad 已关闭。 | 检查路径中的命名空间和名称，以及 `spec.dataPlane.enabled`。 |
| `401 Unauthorized` | 令牌请求头缺失或错误。 | 发送 `status.dataPlane.accessTokenSecretName` 所指 <KubernetesSecret /> 中的令牌。 |
| `502 Bad Gateway` | 网关没有 SPIFFE 来源，或 Workspace 没有 SPIFFE ID。 | 检查 `--spiffe-trust-domain` 和网关的 SPIFFE 卷。 |

要监控网关的健康状况，请查看[可观测性](../observability.md)中的 `rc.datad.*` 指标。

## 另请参阅 {#see-also}

- [安全模型](README.md)
- [E2B `envd` 兼容性设计](../../../../../design/e2b-envd-compatibility.md)
- [rc-manager-config：`dataPlane`](../../../reference/manager-config.md#dataplane)
- [Helm Chart：Sandbox Gateway](../../../configuration/helm.md#data-plane-gateway)
