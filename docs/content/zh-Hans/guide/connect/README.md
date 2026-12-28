<script setup>
import ProtocolGrid from '../../../../.vitepress/components/connect/ProtocolGrid.vue'

const lanes = [
  {
    title: 'Kubernetes API',
    hint: '直接使用你的 kubeconfig 和 Kubernetes RBAC，无需部署额外组件。',
    icon: 'i-mingcute-server-line',
    protocols: [
      {
        icon: 'i-mingcute-terminal-box-line',
        title: 'rcctl',
        link: '../cli/README.md',
        summary: 'rc 自带的命令行工具，通过 Pod exec 执行命令、拷贝文件和转发端口（`rcctl exec`、`rcctl cp`、`rcctl workspace port-forward`）。',
        facts: [
          { label: '传输方式', value: '经 Kubernetes API server 的 Pod exec' },
          { label: '端口', value: '仅使用 Kubernetes API server，无需额外端口' },
          { label: '调用方认证', value: 'kubeconfig 与 Kubernetes RBAC' },
          { label: '适用场景', value: '日常开发：Git 镜像、Worktree、环境管理与交互式调试' },
        ],
      },
    ],
  },
  {
    title: 'datad',
    hint: '经由 `rc-data-plane-gateway` 转发，客户端无需持有任何 Kubernetes 凭据。',
    icon: 'i-mingcute-safe-shield-line',
    protocols: [
      {
        icon: 'i-mingcute-terminal-line',
        title: 'SSH',
        link: 'ssh.md',
        summary: 'Workspace 内的标准 SSH 服务，经由网关转发接入。',
        facts: [
          { label: '传输方式', value: '经网关转发的 SSH' },
          { label: 'Pod 端口', value: '`2222`' },
          { label: '调用方认证', value: '配置在 Workspace 上的 OpenSSH 公钥' },
          { label: '适用场景', value: '远程 SSH 编辑器（VS Code、JetBrains）、`scp`/`sftp` 与 `ssh -L` 端口转发' },
        ],
      },
      {
        icon: 'i-mingcute-code-line',
        title: 'E2B SDK（envd）',
        link: 'e2b.md',
        summary: '兼容 E2B `envd` 协议，现有 E2B SDK 代码可直接操作 Workspace。',
        facts: [
          { label: '传输方式', value: '经网关的 HTTPS、ConnectRPC 与 WebSocket' },
          { label: 'Pod 端口', value: '`49983`' },
          { label: '调用方认证', value: '`X-Access-Token`、`Authorization: Bearer` 或带签名的 `/files` URL' },
          { label: '适用场景', value: '基于 E2B SDK 的 Agent 代码，或仅支持 HTTPS 的运行环境（如 Cloudflare Workers）' },
        ],
      },
      {
        icon: 'i-mingcute-box-3-line',
        title: 'OpenSandbox SDK（execd）',
        link: 'opensandbox.md',
        summary: '兼容 OpenSandbox `execd` 协议，OpenSandbox SDK 客户端可直接操作 Workspace。',
        facts: [
          { label: '传输方式', value: '经网关的 HTTPS 与 WebSocket' },
          { label: 'Pod 端口', value: '`44772`' },
          { label: '调用方认证', value: '`X-EXECD-ACCESS-TOKEN` 或 `Authorization: Bearer`' },
          { label: '适用场景', value: '支持 OpenSandbox `execd` 协议的编排器与编码 Agent' },
        ],
      },
    ],
  },
]
</script>

# 协议与 SDK

无论是用终端和远程编辑器写代码，还是让编码 Agent 和 Serverless 运行时驱动沙箱，都可以直接用它们原本支持的协议接入 <RcWorkspace />。

客户端进入 Workspace 有两条路径：

- **<Kubernetes /> API**：<Rcctl /> 直接复用你本机的 kubeconfig 和 Kubernetes RBAC，通过 Pod exec 与开发机通信，无需部署额外组件，适合日常开发。
- **<RcDatad />**：由 <RcWorkspacePod /> 内的 `rc-kube` 提供 <TechSSH />、<TechE2B /> `envd` 和 <TechOpenSandbox /> `execd` 端点，统一经由 <RcSandboxGateway />（`rc-data-plane-gateway`）对外转发。客户端只需持有 SSH 密钥或访问令牌，无需接触 Kubernetes 凭据，适合远程编辑器、Agent 平台、任务编排器以及仅支持 HTTPS 的运行环境。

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

所有接入方式共享同一套文件系统与 <RcKube /> 监管器：通过 SSH 写入的文件会立刻对 `rcctl`、`envd` 和 `execd` 可见，启动的命令也都在同一份进程列表中。

::: tip 不确定该选哪一种？
如果本机已经有集群的 kubeconfig，直接从 `rcctl` 入手最省事；当工具需要标准 SSH，或客户端不便持有 Kubernetes 凭据时，再开启 `datad`。
:::

## 接下来读什么 {#choose-what-to-read-next}

点击上方协议卡片即可进入对应的客户端指南。使用任何 <RcDatad /> 协议之前，建议先查看以下通用准备与运维文档：

<Cards min="15rem">
  <Card icon="i-mingcute-safe-shield-line" title="前提条件" link="data-plane.md">
    核对集群和 Workspace 准备项，开启网关与 datad，获取访问令牌并验证连通性。
  </Card>
  <Card icon="i-lucide-shield-check" title="Sandbox Gateway 与 mTLS" link="../operate/security/sandbox-gateway.md">
    面向集群运维人员：安装 SPIRE、部署并调优网关以及排查连接问题。
  </Card>
</Cards>
