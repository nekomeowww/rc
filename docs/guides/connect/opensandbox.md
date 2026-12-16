# Connect with OpenSandbox SDK (`execd`)

Connect the [`@alibaba-group/opensandbox`](https://github.com/alibaba/OpenSandbox) SDK directly to a running `rc` Workspace using the in-Pod `execd`-compatible Data Plane (port `44772`).

> [!IMPORTANT]
> **Prerequisites**: Enable `spec.dataPlane.enabled: true` on your `Workspace` and export `WORKSPACE_ACCESS_TOKEN` as shown in [Connect to Workspaces](README.md#enable-the-data-plane-on-a-workspace). Your cluster operator must also deploy `rc-data-plane-gateway` with SPIFFE mTLS; see [Sandbox Data Plane Gateway & SPIFFE mTLS](../operations/sandbox-gateway.md).

> [!NOTE]
> `rc` provides **data-plane wire compatibility** (`execd`), not a separate sandbox control-plane API. Create, start, and stop `Workspace` resources through the Kubernetes API (or [`rcctl`](rcctl.md)), then connect the OpenSandbox SDK to your Data Plane Gateway URL.

## Gateway URL Format

The Data Plane Gateway routes OpenSandbox `execd` requests under the `/execd` path prefix:

```text
https://<gateway-host>/namespaces/<namespace>/workspaces/<name>/execd
```

Pass the Workspace access token in the `X-EXECD-ACCESS-TOKEN` request header.

## Connect with the OpenSandbox SDK

```ts
import { ConnectionConfig, createDefaultAdapterFactory } from '@alibaba-group/opensandbox'

const execdBaseUrl = 'https://dataplane.example.com/namespaces/development/workspaces/sandbox-1/execd'
const token = process.env.WORKSPACE_ACCESS_TOKEN!

const factory = createDefaultAdapterFactory()
const execd = factory.createExecdStack({
  connectionConfig: new ConnectionConfig({ domain: new URL(execdBaseUrl).host }),
  execdBaseUrl,
  endpointHeaders: { 'X-EXECD-ACCESS-TOKEN': token },
})

await execd.files.writeFiles([
  { path: '/workspace/hello.txt', data: 'hello from opensandbox', mode: 644 },
])

const content = await execd.files.readFile('/workspace/hello.txt')
console.log(content)
```

## Further Reading

- [Connect to Workspaces](README.md#runtime--lifecycle-semantics): Shared filesystem, activity tracking, HTTP status codes, and immediate token rotation.
- [Sandbox Data Plane Gateway & SPIFFE mTLS](../operations/sandbox-gateway.md): Deploying `rc-data-plane-gateway`, SPIFFE mTLS (`spire-agent.sock` vs `PodCertificateRequest`), and troubleshooting.
- [ADR 0012: Workspace Data Plane](../../adr/0012-workspace-data-plane.md).
