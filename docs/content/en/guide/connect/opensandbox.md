# Connect with the OpenSandbox SDK (`execd`)

Wire an orchestrator or coding agent built on [`@alibaba-group/opensandbox`](https://github.com/alibaba/OpenSandbox) directly into a running <RcWorkspace />.

Inside every <RcWorkspacePod />, <RcKube /> serves the OpenSandbox `execd` protocol on port `44772`, exposed through the <RcSandboxGateway /> (`rc-data-plane-gateway`).

> [!NOTE]
> `rc` implements the `execd` data plane API in <RcDatad />, not a separate sandbox control-plane API. Create, start, and stop Workspaces through the <Kubernetes /> API or <Rcctl />, then point the SDK at the gateway.

## Prerequisites {#prerequisites}

Replace `<namespace>`, `<workspace>`, and `dataplane.example.com` with your values.

<Prerequisites check="curl -fsS https://dataplane.example.com/healthz
kubectl -n <namespace> wait workspace/<workspace> --for=condition=Ready --timeout=5m
kubectl -n <namespace> get workspace <workspace> -o jsonpath='{.spec.dataPlane}'
echo ${#WORKSPACE_ACCESS_TOKEN}
curl -i https://dataplane.example.com/namespaces/<namespace>/workspaces/<workspace>/execd/ping
npm ls @alibaba-group/opensandbox">
<Prerequisite title="datad is ready" command="curl -fsS https://dataplane.example.com/healthz">

`rc-data-plane-gateway` is deployed and healthy ([Prerequisites](data-plane.md#prerequisites), [Sandbox Gateway and mTLS](../operate/security/sandbox-gateway.md)).

</Prerequisite>
<Prerequisite title="A Ready Workspace with datad enabled" command="kubectl -n <namespace> wait workspace/<workspace> --for=condition=Ready --timeout=5m
kubectl -n <namespace> get workspace <workspace> -o jsonpath='{.spec.dataPlane}'">

Confirms `spec.dataPlane.enabled: true` ([Turn on datad for a Workspace](data-plane.md#enable-the-data-plane-on-a-workspace)).

</Prerequisite>
<Prerequisite title="Its access token in WORKSPACE_ACCESS_TOKEN" command="echo ${#WORKSPACE_ACCESS_TOKEN}">

Prints the token length (`0` if unset; see [Read the access token](data-plane.md#read-the-access-token)).

</Prerequisite>
<Prerequisite title="The execd endpoint answers" command="curl -i https://dataplane.example.com/namespaces/<namespace>/workspaces/<workspace>/execd/ping">

Requires no token and returns `200`. A `503` means the <RcWorkspace /> is not `Ready` yet.

</Prerequisite>
<Prerequisite title="The SDK is installed" command="npm ls @alibaba-group/opensandbox">

Required only for the SDK; plain HTTP needs no extra packages.

</Prerequisite>
</Prerequisites>

## Build the Workspace URL {#build-the-workspace-url}

The gateway routes `execd` requests under the `/execd` prefix:

```text
https://<gateway-host>/namespaces/<namespace>/workspaces/<name>/execd
```

Send the access token in the `X-EXECD-ACCESS-TOKEN` header or as `Authorization: Bearer <token>`.

## Connect with the SDK {#connect-with-the-sdk}

Create an `execd` client targeting your <RcWorkspace /> to manage files and execute commands:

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

Files and processes are shared across `rcctl`, <TechSSH />, and <TechE2B /> clients on the same <RcDatad /> Workspace (activity tracking, suspension, and HTTP status codes are detailed in [How datad behaves](data-plane.md#how-the-data-plane-behaves)).

## Next steps {#next-steps}

- [Connect with the E2B SDK](e2b.md)
- [Connect with SSH](ssh.md): interactive shells, `scp`, and port forwarding through the same gateway.
- [Sandbox Gateway and mTLS](../operate/security/sandbox-gateway.md): deploy the gateway, pick a SPIFFE mode, and troubleshoot.
