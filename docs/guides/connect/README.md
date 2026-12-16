# Connect to Workspaces

Choose how developers, coding agents, and orchestrators connect to `rc` Workspaces:

| Client | Transport | Auth | Best for |
| --- | --- | --- | --- |
| **[`rcctl`](rcctl.md)** | Kubernetes API / Pod `exec` | `kubeconfig` / RBAC | Day-to-day developer workflows, Git mirrors, Worktrees, `WorkspaceEnvironment` builds, and interactive debugging |
| **[E2B SDK (`envd`)](e2b.md)** | HTTPS / ConnectRPC / WebSocket via `rc-data-plane-gateway` (`:49983`) | `X-Access-Token` or signed `/files` URL | Agent platforms and edge/serverless runtimes (such as Cloudflare Workers) |
| **[OpenSandbox SDK (`execd`)](opensandbox.md)** | HTTPS / WebSocket via `rc-data-plane-gateway` (`:44772`) | `X-EXECD-ACCESS-TOKEN` | Orchestrators and coding agents using the OpenSandbox `execd` protocol |

> [!NOTE]
> The E2B and OpenSandbox SDK guides require an operator to deploy `rc-data-plane-gateway` with SPIFFE mTLS. If you are setting up the cluster side, see [Sandbox Data Plane Gateway & SPIFFE mTLS](../operations/sandbox-gateway.md).

## Enable the Data Plane on a Workspace

Both SDK protocols share the same per-Workspace Data Plane. Enable `spec.dataPlane.enabled: true` on your `Workspace`:

```diff
 spec:
   image: ghcr.io/nekomeowww/rc/runner:latest
+  dataPlane:
+    enabled: true
```

> [!TIP]
> By default, the controller generates a Workspace-owned Secret and publishes its name in `status.dataPlane.accessTokenSecretName`. To supply your own Secret (minimum 32 bytes), set `spec.dataPlane.accessTokenSecretRef: { name: <secret>, key: token }`.

Wait for the Workspace to become `Ready`, then read the generated access token:

```sh
SECRET_NAME=$(kubectl -n development get workspace sandbox-1 \
  -o jsonpath='{.status.dataPlane.accessTokenSecretName}')
export WORKSPACE_ACCESS_TOKEN=$(kubectl -n development get secret "$SECRET_NAME" \
  -o jsonpath='{.data.token}' | base64 -d)
```

## Runtime & Lifecycle Semantics

- **Shared filesystem & supervisor**: Files written via `envd` or `execd` are immediately visible to each other and to [`rcctl`](rcctl.md). Commands run through either SDK appear in `rcctl ps` with transcripts.
- **Activity tracking**: Active requests and running Data Plane processes count as Workspace activity (preventing premature idle suspension), but they are not `WorkspaceExec` resources and do not block `maxRunDuration`, topology replacement, or deletion.
- **HTTP status codes**: The Gateway never wakes a suspended Workspace automatically. It returns `503` when the Workspace is suspended or not ready, `404` when the Workspace is missing or has `dataPlane` disabled, and `401` on missing or invalid auth.
- **Immediate token rotation**: Rotating the backing Kubernetes Secret takes effect immediately without restarting the Workspace Pod.
