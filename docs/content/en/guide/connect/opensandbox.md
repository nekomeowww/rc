# Connect with the OpenSandbox SDK (`execd`)

This page shows how to use the
[`@alibaba-group/opensandbox`](https://github.com/alibaba/OpenSandbox) SDK
against a running rc <RcWorkspace />.

rc serves the OpenSandbox `execd` protocol inside each <RcWorkspacePod /> on port
`44772`. The SDK reaches it through `rc-data-plane-gateway`. Use this when
your orchestrator or coding agent already speaks `execd`.

> [!NOTE]
> rc implements the `execd` data plane API in <RcDatad />, not a separate sandbox control-plane
> API. Create, start, and stop Workspaces through the <Kubernetes /> API or
> [`rcctl`](../cli/README.md), then connect the SDK to the gateway.

## Prerequisites {#prerequisites}

Replace `<namespace>`, `<workspace>`, and `dataplane.example.com` with your own.

<Prerequisites check="curl -fsS https://dataplane.example.com/healthz
kubectl -n <namespace> wait workspace/<workspace> --for=condition=Ready --timeout=5m
kubectl -n <namespace> get workspace <workspace> -o jsonpath='{.spec.dataPlane}'
echo ${#WORKSPACE_ACCESS_TOKEN}
curl -i https://dataplane.example.com/namespaces/<namespace>/workspaces/<workspace>/execd/ping
npm ls @alibaba-group/opensandbox">
<Prerequisite title="datad is ready" command="curl -fsS https://dataplane.example.com/healthz">

`rc-data-plane-gateway` is deployed by your cluster operator and answers. See
[Prerequisites](data-plane.md#prerequisites) and
[Sandbox Gateway and mTLS](../operate/security/sandbox-gateway.md).

</Prerequisite>
<Prerequisite title="A Ready Workspace with datad enabled" command="kubectl -n <namespace> wait workspace/<workspace> --for=condition=Ready --timeout=5m
kubectl -n <namespace> get workspace <workspace> -o jsonpath='{.spec.dataPlane}'">

`spec.dataPlane.enabled: true`. See
[Turn on datad for a Workspace](data-plane.md#enable-the-data-plane-on-a-workspace).

</Prerequisite>
<Prerequisite title="Its access token in WORKSPACE_ACCESS_TOKEN" command="echo ${#WORKSPACE_ACCESS_TOKEN}">

The command prints the token's length, `0` when it is not set. See
[Read the access token](data-plane.md#read-the-access-token).

</Prerequisite>
<Prerequisite title="The execd endpoint answers" command="curl -i https://dataplane.example.com/namespaces/<namespace>/workspaces/<workspace>/execd/ping">

It needs no token and returns `200`. A `503` means the <RcWorkspace /> is not Ready yet.

</Prerequisite>
<Prerequisite title="The SDK is installed" command="npm ls @alibaba-group/opensandbox">

Only for the SDK. Plain HTTP needs nothing more.

</Prerequisite>
</Prerequisites>

## Build the Workspace URL

The gateway routes `execd` requests under the `/execd` prefix:

```text
https://<gateway-host>/namespaces/<namespace>/workspaces/<name>/execd
```

Send the access token in the `X-EXECD-ACCESS-TOKEN` header, or as `Authorization: Bearer <token>`.

## Connect with the SDK

Create an `execd` stack with the <RcWorkspace /> URL as `execdBaseUrl` and the token
as an endpoint header:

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

Files and commands are shared with `rcctl`, <TechSSH />, and the <TechE2B /> clients of <RcDatad />. See
[How datad behaves](data-plane.md#how-the-data-plane-behaves) for
activity, suspension, and HTTP status codes.

## Next steps

- [Connect with the E2B SDK](e2b.md)
- [Connect with SSH](ssh.md): a shell, `scp`, and port forwarding through the same gateway.
- [Sandbox Gateway and mTLS](../operate/security/sandbox-gateway.md): deploy the gateway, choose a SPIFFE transport, and troubleshoot.
