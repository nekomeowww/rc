<script setup>
import ProtocolGrid from '../../../../.vitepress/components/connect/ProtocolGrid.vue'

const lanes = [
  {
    title: 'Kubernetes API',
    hint: '使用你的 kubeconfig 和 Kubernetes RBAC，不需要额外组件。',
    icon: 'i-mingcute-server-line',
    protocols: [
      {
        icon: 'i-mingcute-terminal-box-line',
        title: 'rcctl',
        link: '../cli/README.md',
        summary: 'rc 的命令行客户端。`rcctl exec`、`rcctl cp` 和 `rcctl workspace port-forward` 通过 Pod exec 访问 Workspace。',
        facts: [
          { label: '传输方式', value: '经 Kubernetes API server 的 Pod exec' },
          { label: '端口', value: '只用 Kubernetes API server，不需要额外端口' },
          { label: '调用方认证', value: 'kubeconfig 和 Kubernetes RBAC' },
          { label: '适用场景', value: '开发者：Git 镜像、Worktree、环境、交互式调试' },
        ],
      },
    ],
  },
  {
    title: 'datad',
    hint: '经过 `rc-data-plane-gateway`，客户端从不持有 Kubernetes 凭据。',
    icon: 'i-mingcute-safe-shield-line',
    protocols: [
      {
        icon: 'i-mingcute-terminal-line',
        title: 'SSH',
        link: 'ssh.md',
        summary: 'Workspace 内的标准 SSH 服务器，经网关访问。',
        facts: [
          { label: '传输方式', value: '经网关的 SSH' },
          { label: 'Pod 端口', value: '`2222`' },
          { label: '调用方认证', value: 'Workspace 上列出的 OpenSSH 公钥' },
          { label: '适用场景', value: '支持远程 SSH 的编辑器、`scp` 和 `sftp`、`ssh -L` 端口转发' },
        ],
      },
      {
        icon: 'i-mingcute-code-line',
        title: 'E2B SDK（envd）',
        link: 'e2b.md',
        summary: 'E2B `envd` 协议，让 E2B SDK 可以直接操作 Workspace。',
        facts: [
          { label: '传输方式', value: '经网关的 HTTPS、ConnectRPC 和 WebSocket' },
          { label: 'Pod 端口', value: '`49983`' },
          { label: '调用方认证', value: '`X-Access-Token` 或 `Authorization: Bearer`，或签名的 `/files` URL' },
          { label: '适用场景', value: '基于 E2B SDK 的 Agent 代码，或只能使用 HTTPS 的运行环境（例如 Cloudflare Workers）' },
        ],
      },
      {
        icon: 'i-mingcute-box-3-line',
        title: 'OpenSandbox SDK（execd）',
        link: 'opensandbox.md',
        summary: 'OpenSandbox `execd` 协议，让 OpenSandbox SDK 可以直接操作 Workspace。',
        facts: [
          { label: '传输方式', value: '经网关的 HTTPS 和 WebSocket' },
          { label: 'Pod 端口', value: '`44772`' },
          { label: '调用方认证', value: '`X-EXECD-ACCESS-TOKEN` 或 `Authorization: Bearer`' },
          { label: '适用场景', value: '使用 OpenSandbox `execd` 协议的编排器和编程 Agent' },
        ],
      },
    ],
  },
]
</script>

# 协议与 SDK

本页列出客户端访问 <RcWorkspace /> 的所有方式，帮助你为自己的客户端选出合适的一种。

进入 Workspace 有两条路径：

- **<Kubernetes /> API。** `rcctl` 使用你的 kubeconfig 和 Kubernetes RBAC，不需要额外组件。日常开发工作使用这条路径。
- **<RcDatad />。** <RcWorkspacePod /> 内的端点，支持 <TechSSH />、<TechE2B /> `envd` 协议和 <TechOpenSandbox /> `execd` 协议。客户端通过 `rc-data-plane-gateway` 访问它们，从不需要 Kubernetes 凭据。Agent 平台、编排器、Serverless 运行时和普通 SSH 客户端使用这条路径。

<ProtocolGrid :lanes="lanes" />

```mermaid
flowchart LR
  dev["rcctl"]
  sdk["SSH 客户端<br/>E2B SDK<br/>OpenSandbox SDK"]
  api["Kubernetes API server"]
  gw["rc-data-plane-gateway"]
  pod["Workspace Pod<br/>rc-kube"]
  dev -- "kubeconfig + RBAC" --> api
  api -- "Pod exec" --> pod
  sdk -- "访问令牌或 SSH 密钥" --> gw
  gw -- "SPIFFE mTLS" --> pod
  class dev,sdk client
  class api external
  class gw gateway
  class pod workspace
```

所有路径共享同一个文件系统和同一个 `rc-kube` 监管器。通过 SSH 写入的文件，`rcctl`、`envd` 和 `execd` 立即可以看到。

::: tip 不确定？
如果你有集群的 kubeconfig，先从 `rcctl` 开始。只有当客户端无法或不应持有 Kubernetes 凭据时，才开启 datad。
:::

## 接下来读什么 {#choose-what-to-read-next}

上面的卡片链接到每种客户端的页面。另外两页适用于所有 <RcDatad /> 客户端：

<Cards min="15rem">
  <Card icon="i-mingcute-safe-shield-line" title="前提条件" link="data-plane.md">
    检查需要准备好的内容，开启网关和 Workspace 的 datad，读取访问令牌并验证配置。使用任何 datad 客户端之前先读这一页。
  </Card>
  <Card icon="i-lucide-shield-check" title="Sandbox Gateway 与 mTLS" link="../operate/security/sandbox-gateway.md">
    面向运维人员：安装 SPIRE、部署网关并排查问题。
  </Card>
</Cards>
