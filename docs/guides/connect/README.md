# Connect to Workspaces

Choose how developers, coding agents, and orchestrators connect to `rc` Workspaces:

| Client / SDK | Transport & protocol | Auth mechanism | Best for | Guide |
| --- | --- | --- | --- | --- |
| **`rcctl` CLI** | Kubernetes API + Pod exec (`rc-kube`) | `kubeconfig` / Kubernetes RBAC | Day-to-day developer workflows, Git mirrors, Worktrees, `WorkspaceEnvironment` builds, and interactive debugging | [Using `rcctl`](rcctl.md) |
| **E2B SDK (`e2b`)** | HTTPS / ConnectRPC / WebSocket to `envd` (`:49983` via Gateway) | Per-Workspace access token (`X-Access-Token`) or signed `/files` URL | Agent platforms, edge/serverless runtimes (e.g., Cloudflare Workers), and tools built on the E2B `Sandbox` SDK | [Connect with E2B SDK (`envd`)](e2b.md) |
| **OpenSandbox SDK (`@alibaba-group/opensandbox`)** | HTTPS / WebSocket to `execd` (`:44772` via Gateway) | Per-Workspace access token (`X-EXECD-ACCESS-TOKEN`) | Orchestrators and coding agents using the OpenSandbox `execd` protocol | [Connect with OpenSandbox SDK (`execd`)](opensandbox.md) |

All three clients share the same Workspace filesystem and `rc-kube` process supervisor:

- Files written via `e2b` (`envd`) or `opensandbox` (`execd`) are immediately visible to each other and to `rcctl`.
- Processes started through either SDK appear in `rcctl ps` with transcripts and count as Workspace activity (preventing premature idle suspension).

> [!NOTE]
> The E2B and OpenSandbox SDK guides require an operator to deploy `rc-data-plane-gateway` with SPIFFE mTLS. If you are setting up the cluster side, see [Sandbox Data Plane Gateway & SPIFFE mTLS](../operations/sandbox-gateway.md).
