<script setup>
import ProtocolGrid from '../../../../.vitepress/components/connect/ProtocolGrid.vue'

const lanes = [
  {
    title: 'Kubernetes API',
    hint: 'Uses your kubeconfig and Kubernetes RBAC—no extra components to deploy.',
    icon: 'i-mingcute-server-line',
    protocols: [
      {
        icon: 'i-mingcute-terminal-box-line',
        title: 'rcctl',
        link: '../cli/README.md',
        summary: 'The rc CLI for running commands, copying files, and forwarding ports (`rcctl exec`, `rcctl cp`, `rcctl workspace port-forward`) over Pod exec.',
        facts: [
          { label: 'Transport', value: 'Pod exec via the Kubernetes API server' },
          { label: 'Port', value: 'Kubernetes API server only (no extra ports)' },
          { label: 'Caller auth', value: 'kubeconfig and Kubernetes RBAC' },
          { label: 'Best for', value: 'Day-to-day development: Git mirrors, Worktrees, Environments, and interactive debugging' },
        ],
      },
    ],
  },
  {
    title: 'datad',
    hint: 'Routed through `rc-data-plane-gateway`—clients never hold Kubernetes credentials.',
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
          { label: 'Caller auth', value: 'OpenSSH public key configured on the Workspace' },
          { label: 'Best for', value: 'Remote SSH editors (VS Code, JetBrains), `scp` and `sftp`, `ssh -L` port forwarding' },
        ],
      },
      {
        icon: 'i-mingcute-code-line',
        title: 'E2B SDK (envd)',
        link: 'e2b.md',
        summary: 'Serves the E2B `envd` protocol so existing E2B SDK code runs directly against a Workspace.',
        facts: [
          { label: 'Transport', value: 'HTTPS, ConnectRPC, and WebSocket through the gateway' },
          { label: 'Pod port', value: '`49983`' },
          { label: 'Caller auth', value: '`X-Access-Token`, `Authorization: Bearer`, or signed `/files` URLs' },
          { label: 'Best for', value: 'Agents built on the E2B SDK, or HTTPS-only runtimes such as Cloudflare Workers' },
        ],
      },
      {
        icon: 'i-mingcute-box-3-line',
        title: 'OpenSandbox SDK (execd)',
        link: 'opensandbox.md',
        summary: 'Serves the OpenSandbox `execd` protocol so OpenSandbox SDK clients run directly against a Workspace.',
        facts: [
          { label: 'Transport', value: 'HTTPS and WebSocket through the gateway' },
          { label: 'Pod port', value: '`44772`' },
          { label: 'Caller auth', value: '`X-EXECD-ACCESS-TOKEN` or `Authorization: Bearer`' },
          { label: 'Best for', value: 'Orchestrators and coding agents speaking OpenSandbox `execd`' },
        ],
      },
    ],
  },
]
</script>

# Protocols & SDKs

Connect your terminal, remote editor, coding agent, or serverless runtime to a <RcWorkspace /> over the protocol it already speaks.

Clients reach a Workspace through one of two paths:

- **<Kubernetes /> API**: <Rcctl /> connects over Pod exec using your existing kubeconfig and Kubernetes RBAC, with no extra components to deploy. Best for day-to-day developer workflows.
- **<RcDatad />**: built-in <TechSSH />, <TechE2B /> `envd`, and <TechOpenSandbox /> `execd` servers inside each <RcWorkspacePod />, fronted by the <RcSandboxGateway /> (`rc-data-plane-gateway`). Clients authenticate with an SSH key or access token and never hold Kubernetes credentials—ideal for remote editors, agent platforms, orchestrators, and HTTPS-only runtimes.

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

Every path shares one filesystem and one <RcKube /> supervisor. A file written over SSH appears immediately to `rcctl`, `envd`, and `execd`, and every command shows up in the same process list.

::: tip Not sure which to choose?
If you have a kubeconfig for the cluster, start with `rcctl`. Enable `datad` when a tool expects SSH or when a client cannot—or should not—hold Kubernetes credentials.
:::

## Choose what to read next {#choose-what-to-read-next}

Select a protocol card above to jump to its client guide. Before using any <RcDatad /> client, review the shared setup and operator guides:

<Cards min="15rem">
  <Card icon="i-mingcute-safe-shield-line" title="Prerequisites" link="data-plane.md">
    Verify cluster readiness, enable the gateway and datad on a Workspace, read the access token, and test connectivity.
  </Card>
  <Card icon="i-lucide-shield-check" title="Sandbox Gateway and mTLS" link="../operate/security/sandbox-gateway.md">
    For operators: install SPIRE, deploy and tune the gateway, and troubleshoot connections.
  </Card>
</Cards>
