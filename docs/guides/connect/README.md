# Connect to Workspaces

Choose how developers, coding agents, and orchestrators connect to `rc` Workspaces:

- **[Using `rcctl`](rcctl.md)** — CLI over the Kubernetes API and Pod `exec` (`kubeconfig` / RBAC). Best for day-to-day developer workflows, Git mirrors, Worktrees, `WorkspaceEnvironment` builds, and interactive debugging.
- **[Connect with E2B SDK (`envd`)](e2b.md)** — Official `e2b` SDK or plain HTTPS/ConnectRPC/WebSocket via `rc-data-plane-gateway` (`:49983`, `X-Access-Token` or signed `/files` URL). Best for agent platforms and edge/serverless runtimes (such as Cloudflare Workers).
- **[Connect with OpenSandbox SDK (`execd`)](opensandbox.md)** — `@alibaba-group/opensandbox` over HTTPS/WebSocket via `rc-data-plane-gateway` (`:44772`, `X-EXECD-ACCESS-TOKEN`). Best for orchestrators and coding agents using the OpenSandbox `execd` protocol.

All three clients share the same Workspace filesystem and `rc-kube` process supervisor:

- Files written via `e2b` (`envd`) or `opensandbox` (`execd`) are immediately visible to each other and to `rcctl`.
- Processes started through either SDK appear in `rcctl ps` with transcripts and count as Workspace activity (preventing premature idle suspension).

> [!NOTE]
> The E2B and OpenSandbox SDK guides require an operator to deploy `rc-data-plane-gateway` with SPIFFE mTLS. If you are setting up the cluster side, see [Sandbox Data Plane Gateway & SPIFFE mTLS](../operations/sandbox-gateway.md).
