# Connect with the E2B SDK (`envd`)

This page shows how to use the [`e2b`](https://github.com/e2b-dev/e2b)
JavaScript and TypeScript SDK, or plain HTTP, against a running rc <RcWorkspace />.

rc serves the E2B `envd` 0.11.0 wire protocol inside each <RcWorkspacePod /> on
port `49983`. The SDK reaches it through `rc-data-plane-gateway`. Use this
when your agent code already uses the E2B SDK, or runs where only HTTPS is
available.

> [!NOTE]
> rc implements the `envd` data plane API in <RcDatad />, not the E2B control-plane API
> (`/sandboxes`, templates, snapshots). Create, start, and stop Workspaces
> through the <Kubernetes /> API or [`rcctl`](../cli/README.md), then point the SDK at
> the gateway.

## Prerequisites {#prerequisites}

Replace `<namespace>`, `<workspace>`, and `dataplane.example.com` with your own.

<Prerequisites check="curl -fsS https://dataplane.example.com/healthz
kubectl -n <namespace> wait workspace/<workspace> --for=condition=Ready --timeout=5m
kubectl -n <namespace> get workspace <workspace> -o jsonpath='{.spec.dataPlane}'
echo ${#WORKSPACE_ACCESS_TOKEN}
curl -i https://dataplane.example.com/namespaces/<namespace>/workspaces/<workspace>/envd/health
npm ls e2b">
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
<Prerequisite title="The envd endpoint answers" command="curl -i https://dataplane.example.com/namespaces/<namespace>/workspaces/<workspace>/envd/health">

It needs no token and returns `204`. A `503` means the <RcWorkspace /> is not Ready yet.

</Prerequisite>
<Prerequisite title="The SDK is installed" command="npm ls e2b">

Only for the SDK. Plain HTTP needs nothing more.

</Prerequisite>
</Prerequisites>

## Build the Workspace URL

The gateway routes `envd` requests under the explicit `/envd` prefix, or under
the <RcWorkspace /> root:

```text
https://<gateway-host>/namespaces/<namespace>/workspaces/<name>/envd
https://<gateway-host>/namespaces/<namespace>/workspaces/<name>/
```

Send the access token in the `X-Access-Token` header, or use signed `/files`
URLs.

## Connect with the SDK

Pass the <RcWorkspace /> URL as `sandboxUrl` and the token as `envdAccessToken`:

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

## Call `envd` over plain HTTP

You can call the endpoints directly with `curl` or `fetch`:

```sh
# Health check (no auth; returns 204 and the X-Envd-Version header)
curl -i https://dataplane.example.com/namespaces/development/workspaces/sandbox-1/envd/health

# Read a file
curl -H "X-Access-Token: $WORKSPACE_ACCESS_TOKEN" \
  "https://dataplane.example.com/namespaces/development/workspaces/sandbox-1/envd/files?path=/workspace/hello.txt"
```

Files and commands are shared with `rcctl`, <TechSSH />, and the <TechOpenSandbox /> clients of <RcDatad />. See
[How datad behaves](data-plane.md#how-the-data-plane-behaves) for
activity, suspension, and HTTP status codes.

## Next steps

- [Connect with the OpenSandbox SDK](opensandbox.md)
- [Connect with SSH](ssh.md): a shell, `scp`, and port forwarding through the same gateway.
- [Sandbox Gateway and mTLS](../operate/security/sandbox-gateway.md): deploy the gateway, choose a SPIFFE transport, and troubleshoot.
- [E2B `envd` compatibility specification](../../../../design/e2b-envd-compatibility.md).
