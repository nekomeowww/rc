# Connect with E2B SDK (`envd`)

Connect the official [`e2b`](https://github.com/e2b-dev/e2b) JavaScript/TypeScript SDK (or plain HTTP / ConnectRPC clients) directly to a running `rc` Workspace using the in-Pod `envd`-compatible Data Plane (port `49983`).

> [!IMPORTANT]
> **Prerequisites**: Enable `spec.dataPlane.enabled: true` on your `Workspace` and export `WORKSPACE_ACCESS_TOKEN` as shown in [Connect to Workspaces](README.md#enable-the-data-plane-on-a-workspace). Your cluster operator must also deploy `rc-data-plane-gateway` with SPIFFE mTLS; see [Sandbox Data Plane Gateway & SPIFFE mTLS](../operations/sandbox-gateway.md).

> [!NOTE]
> `rc` provides **data-plane wire compatibility** (`envd`), not the E2B control-plane API (`/sandboxes`, templates, snapshots). Create, start, and stop `Workspace` resources through the Kubernetes API (or [`rcctl`](rcctl.md)), then point the E2B SDK at your Data Plane Gateway URL.

## Gateway URL Format

The Data Plane Gateway routes E2B `envd` requests using either the explicit `/envd` prefix or the default Workspace root prefix:

```text
https://<gateway-host>/namespaces/<namespace>/workspaces/<name>/envd
https://<gateway-host>/namespaces/<namespace>/workspaces/<name>/
```

Pass the Workspace access token in the `X-Access-Token` header (or use signed `/files` URLs).

## Connect with the E2B SDK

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

## Plain HTTP (`fetch` / `curl`)

<details>
<summary>Call <code>envd</code> endpoints directly over HTTPS</summary>

```sh
# Health check (unauthenticated, returns 204 + X-Envd-Version)
curl -i https://dataplane.example.com/namespaces/development/workspaces/sandbox-1/envd/health

# Read a file
curl -H "X-Access-Token: $WORKSPACE_ACCESS_TOKEN" \
  "https://dataplane.example.com/namespaces/development/workspaces/sandbox-1/envd/files?path=/workspace/hello.txt"
```

</details>

## Further Reading

- [Connect to Workspaces](README.md#runtime--lifecycle-semantics): Shared filesystem, activity tracking, HTTP status codes, and immediate token rotation.
- [Sandbox Data Plane Gateway & SPIFFE mTLS](../operations/sandbox-gateway.md): Deploying `rc-data-plane-gateway`, SPIFFE mTLS (`spire-agent.sock` vs `PodCertificateRequest`), and troubleshooting.
- [E2B `envd` compatibility specification](../../design/e2b-envd-compatibility.md) and [ADR 0012: Workspace Data Plane](../../adr/0012-workspace-data-plane.md).
