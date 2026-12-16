# Connect with E2B SDK (`envd`)

Connect the official [`e2b`](https://github.com/e2b-dev/e2b) JavaScript/TypeScript SDK (or plain HTTP / ConnectRPC clients) directly to a running `rc` Workspace using the in-Pod `envd`-compatible Data Plane (port `49983`).

> [!IMPORTANT]
> **Prerequisites**
> 1. **Workspace enabled**: The target `Workspace` must have `spec.dataPlane.enabled: true`.
> 2. **Gateway deployed**: Your cluster operator must deploy `rc-data-plane-gateway` with SPIFFE mTLS configured — see [Sandbox Data Plane Gateway & SPIFFE mTLS](../operations/sandbox-gateway.md).

> [!NOTE]
> `rc` provides **data-plane wire compatibility** (`envd`), not the E2B control-plane API (`/sandboxes`, templates, snapshots). Create, start, and stop `Workspace` resources through the Kubernetes API (or [`rcctl`](rcctl.md)), then point the E2B SDK at your Data Plane Gateway URL.

## 1. Enable the Data Plane on a Workspace

Set `spec.dataPlane.enabled: true` on your `Workspace`:

```yaml
apiVersion: workspaces.rc.ayaka.io/v1alpha1
kind: Workspace
metadata:
  name: sandbox-1
  namespace: development
spec:
  image: ghcr.io/nekomeowww/rc/runner:latest
  dataPlane:
    enabled: true
    # Optional: supply your own Secret key (must be >= 32 bytes).
    # When omitted, the controller generates a Workspace-owned Secret
    # and publishes its name in status.dataPlane.accessTokenSecretName.
    # accessTokenSecretRef:
    #   name: sandbox-1-token
    #   key: token
```

Wait for the Workspace to become `Ready`, then read the generated access token Secret name from `status.dataPlane`:

```sh
SECRET_NAME=$(kubectl -n development get workspace sandbox-1 \
  -o jsonpath='{.status.dataPlane.accessTokenSecretName}')
export WORKSPACE_ACCESS_TOKEN=$(kubectl -n development get secret "$SECRET_NAME" \
  -o jsonpath='{.data.token}' | base64 -d)
```

## 2. Gateway URL Format

The Data Plane Gateway routes E2B `envd` requests using either the explicit `/envd` prefix or the default Workspace root prefix:

- Explicit: `https://<gateway-host>/namespaces/<namespace>/workspaces/<name>/envd`
- Default: `https://<gateway-host>/namespaces/<namespace>/workspaces/<name>/`

Pass the Workspace access token in the `X-Access-Token` header (or use signed `/files` URLs).

## 3. Connect with the E2B SDK

```ts
import { Sandbox } from 'e2b'

const sandbox = new Sandbox({
  sandboxId: 'sandbox-1',
  envdVersion: '0.11.0',
  envdAccessToken: process.env.WORKSPACE_ACCESS_TOKEN!,
  sandboxUrl: 'https://dataplane.example.com/namespaces/development/workspaces/sandbox-1/envd',
  debug: true,
})

await sandbox.files.write([
  { path: '/workspace/hello.txt', data: 'hello from e2b' },
])

const res = await sandbox.commands.run('cat /workspace/hello.txt')
console.log(res.stdout)
```

## 4. Plain HTTP (`fetch` / `curl`)

You can also call `envd` endpoints directly over HTTPS:

```sh
# Health check (unauthenticated, returns 204 + X-Envd-Version)
curl -i https://dataplane.example.com/namespaces/development/workspaces/sandbox-1/envd/health

# Read a file
curl -H "X-Access-Token: $WORKSPACE_ACCESS_TOKEN" \
  "https://dataplane.example.com/namespaces/development/workspaces/sandbox-1/envd/files?path=/workspace/hello.txt"
```

## Runtime & Lifecycle Semantics

- **Shared filesystem & supervisor**: Files written via `envd` are immediately visible to [`opensandbox` (`execd`)](opensandbox.md) and [`rcctl`](rcctl.md). Commands run via `envd` appear in `rcctl ps` with transcripts.
- **Activity tracking**: Active requests and running Data Plane processes count as Workspace activity (preventing premature idle suspension), but they are not `WorkspaceExec` resources and do not block `maxRunDuration`, topology replacement, or deletion.
- **HTTP status codes**: The Gateway never wakes a suspended Workspace automatically. It returns `503` when the Workspace is suspended or not ready, `404` when the Workspace is missing or has `dataPlane` disabled, and `401` on missing or invalid auth.
- **Immediate token rotation**: Rotating the backing Kubernetes Secret takes effect immediately without restarting the Workspace Pod.

## Further Reading

- [Sandbox Data Plane Gateway & SPIFFE mTLS](../operations/sandbox-gateway.md) — deploying `rc-data-plane-gateway`, SPIFFE mTLS (`spire-agent.sock` vs `PodCertificateRequest`), and troubleshooting.
- [E2B `envd` compatibility specification](../../design/e2b-envd-compatibility.md) and [ADR 0012: Workspace Data Plane](../../adr/0012-workspace-data-plane.md).
