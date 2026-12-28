<script setup>
import ProtocolGrid from '../../../../.vitepress/components/connect/ProtocolGrid.vue'

const lanes = [
  {
    title: 'Kubernetes API',
    hint: 'Your kubeconfig and Kubernetes RBAC. No extra component.',
    icon: 'i-mingcute-server-line',
    protocols: [
      {
        icon: 'i-mingcute-terminal-box-line',
        title: 'rcctl',
        link: '../cli/README.md',
        summary: 'The rc command line client. `rcctl exec`, `rcctl cp`, and `rcctl workspace port-forward` reach the Workspace through Pod exec.',
        facts: [
          { label: 'Transport', value: 'Pod exec through the Kubernetes API server' },
          { label: 'Port', value: 'None beyond the Kubernetes API server' },
          { label: 'Caller auth', value: 'kubeconfig and Kubernetes RBAC' },
          { label: 'Best for', value: 'Developers: Git mirrors, Worktrees, Environments, interactive debugging' },
        ],
      },
    ],
  },
  {
    title: 'datad',
    hint: 'Through `rc-data-plane-gateway`. Clients never hold a Kubernetes credential.',
    icon: 'i-mingcute-safe-shield-line',
    protocols: [
      {
        icon: 'i-mingcute-terminal-line',
        title: 'SSH',
        link: 'ssh.md',
        summary: 'A standard SSH server inside the Workspace, reached through the gateway.',
        facts: [
          { label: 'Transport', value: 'SSH through the gateway' },
          { label: 'Pod port', value: '`2222`' },
          { label: 'Caller auth', value: 'An OpenSSH public key listed on the Workspace' },
          { label: 'Best for', value: 'Editors with remote SSH, `scp` and `sftp`, `ssh -L` port forwarding' },
        ],
      },
      {
        icon: 'i-mingcute-code-line',
        title: 'E2B SDK (envd)',
        link: 'e2b.md',
        summary: 'The E2B `envd` protocol, so the E2B SDK works against a Workspace.',
        facts: [
          { label: 'Transport', value: 'HTTPS, ConnectRPC, and WebSocket through the gateway' },
          { label: 'Pod port', value: '`49983`' },
          { label: 'Caller auth', value: '`X-Access-Token` or `Authorization: Bearer`, or a signed `/files` URL' },
          { label: 'Best for', value: 'Agent code on the E2B SDK, or runtimes with only HTTPS, such as Cloudflare Workers' },
        ],
      },
      {
        icon: 'i-mingcute-box-3-line',
        title: 'OpenSandbox SDK (execd)',
        link: 'opensandbox.md',
        summary: 'The OpenSandbox `execd` protocol, so the OpenSandbox SDK works against a Workspace.',
        facts: [
          { label: 'Transport', value: 'HTTPS and WebSocket through the gateway' },
          { label: 'Pod port', value: '`44772`' },
          { label: 'Caller auth', value: '`X-EXECD-ACCESS-TOKEN` or `Authorization: Bearer`' },
          { label: 'Best for', value: 'Orchestrators and coding agents that speak OpenSandbox `execd`' },
        ],
      },
    ],
  },
]
</script>

# Protocols & SDKs

This page lists every way a client can reach a <RcWorkspace />, so you can pick the
one that fits your client.

There are two paths into a Workspace:

- **The <Kubernetes /> API.** `rcctl` uses your kubeconfig and Kubernetes RBAC.
  No extra component is needed. Use this path for day-to-day developer work.
- **<RcDatad />, the data plane of sandboxes.** Endpoints inside the <RcWorkspacePod /> that speak <TechSSH />,
  the <TechE2B /> `envd` protocol, and the <TechOpenSandbox /> `execd` protocol. Clients reach
  them through the Sandbox Gateway (`rc-data-plane-gateway`) and never need a Kubernetes credential.
  Use this path for agent platforms, orchestrators, serverless runtimes, and
  plain SSH clients.

<ProtocolGrid :lanes="lanes" />

```mermaid
flowchart LR
  dev["rcctl"]
  sdk["SSH client<br/>E2B SDK<br/>OpenSandbox SDK"]
  api["Kubernetes API server"]
  gw["rc-data-plane-gateway"]
  pod["Workspace Pod<br/>rc-kube"]
  dev -- "kubeconfig + RBAC" --> api
  api -- "Pod exec" --> pod
  sdk -- "access token or SSH key" --> gw
  gw -- "SPIFFE mTLS" --> pod
  class dev,sdk client
  class api external
  class gw gateway
  class pod workspace
```

All paths share one filesystem and one `rc-kube` supervisor. A file written
over SSH is visible at once to `rcctl`, `envd`, and `execd`.

::: tip Not sure?
If you have a kubeconfig for the cluster, start with `rcctl`. Turn on the data
plane only when a client cannot or should not hold Kubernetes credentials.
:::

## Choose what to read next

The cards above link to the page for each client. Two more pages apply to
every <RcDatad /> client:

<Cards min="15rem">
  <Card icon="i-mingcute-safe-shield-line" title="Prerequisites" link="data-plane.md">
    Check what must be ready, turn on the gateway and datad on a Workspace, read the access token, and verify the setup. Read this before any datad client.
  </Card>
  <Card icon="i-lucide-shield-check" title="Sandbox Gateway and mTLS" link="../operate/security/sandbox-gateway.md">
    For operators: install SPIRE, deploy the gateway, and troubleshoot it.
  </Card>
</Cards>
