# Connect with OpenSandbox SDK (`execd`)

Connect the [`@alibaba-group/opensandbox`](https://github.com/alibaba/OpenSandbox) SDK directly to a running `rc` Workspace using the in-Pod `execd`-compatible Data Plane (port `44772`).

> [!IMPORTANT]
> **Prerequisites**
> 1. **Workspace enabled**: The target `Workspace` must have `spec.dataPlane.enabled: true`.
> 2. **Gateway deployed**: Your cluster operator must deploy `rc-data-plane-gateway` with SPIFFE mTLS configured — see [Sandbox Data Plane Gateway & SPIFFE mTLS](../operations/sandbox-gateway.md).

> [!NOTE]
> `rc` provides **data-plane wire compatibility** (`execd`), not a separate sandbox control-plane API. Create, start, and stop `Workspace` resources through the Kubernetes API (or [`rcctl`](rcctl.md)), then connect the OpenSandbox SDK to your Data Plane Gateway URL.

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

The Data Plane Gateway routes OpenSandbox `execd` requests under the `/execd` path prefix:

```text
https://<gateway-host>/namespaces/<namespace>/workspaces/<name>/execd
```

Pass the Workspace access token in the `X-EXECD-ACCESS-TOKEN` request header.

## 3. Connect with the OpenSandbox SDK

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

## Runtime & Lifecycle Semantics

- **Shared filesystem & supervisor**: Files written via `execd` are immediately visible to [`e2b` (`envd`)](e2b.md) and [`rcctl`](rcctl.md). Processes started via `execd` appear in `rcctl ps` with transcripts.
- **Activity tracking**: Active requests and running Data Plane processes count as Workspace activity (preventing premature idle suspension), but they are not `WorkspaceExec` resources and do not block `maxRunDuration`, topology replacement, or deletion.
- **HTTP status codes**: The Gateway never wakes a suspended Workspace automatically. It returns `503` when the Workspace is suspended or not ready, `404` when the Workspace is missing or has `dataPlane` disabled, and `401` on missing or invalid auth.
- **Immediate token rotation**: Rotating the backing Kubernetes Secret takes effect immediately without restarting the Workspace Pod.

## Further Reading

- [Sandbox Data Plane Gateway & SPIFFE mTLS](../operations/sandbox-gateway.md) — deploying `rc-data-plane-gateway`, SPIFFE mTLS (`spire-agent.sock` vs `PodCertificateRequest`), and troubleshooting.
- [ADR 0012: Workspace Data Plane](../../adr/0012-workspace-data-plane.md).
