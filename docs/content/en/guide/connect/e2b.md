# Connect with the E2B SDK (`envd`)

Run existing [`e2b`](https://github.com/e2b-dev/e2b) JavaScript and TypeScript agent code—or plain HTTPS requests from runtimes like Cloudflare Workers—directly against a running <RcWorkspace />.

Inside every <RcWorkspacePod />, <RcKube /> serves the E2B `envd` `0.11.0` wire protocol on port `49983`, exposed through the <RcSandboxGateway /> (`rc-data-plane-gateway`).

> [!NOTE]
> `rc` implements the `envd` data plane API in <RcDatad />, not the E2B control-plane API (`/sandboxes`, templates, snapshots). Create, start, and stop Workspaces through the <Kubernetes /> API or <Rcctl />, then point the SDK at the gateway.

## Prerequisites {#prerequisites}

Replace `<namespace>`, `<workspace>`, and `dataplane.example.com` with your values.

<Prerequisites check="curl -fsS https://dataplane.example.com/healthz
kubectl -n <namespace> wait workspace/<workspace> --for=condition=Ready --timeout=5m
kubectl -n <namespace> get workspace <workspace> -o jsonpath='{.spec.dataPlane}'
echo ${#WORKSPACE_ACCESS_TOKEN}
curl -i https://dataplane.example.com/namespaces/<namespace>/workspaces/<workspace>/envd/health
npm ls e2b">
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
<Prerequisite title="The envd endpoint answers" command="curl -i https://dataplane.example.com/namespaces/<namespace>/workspaces/<workspace>/envd/health">

Requires no token and returns `204`. A `503` means the <RcWorkspace /> is not `Ready` yet.

</Prerequisite>
<Prerequisite title="The SDK is installed" command="npm ls e2b">

Required only for the JS/TS SDK; plain HTTP needs no extra packages.

</Prerequisite>
</Prerequisites>

## Build the Workspace URL {#build-the-workspace-url}

The gateway routes `envd` traffic under the explicit `/envd` prefix or directly under the <RcWorkspace /> root:

```text
https://<gateway-host>/namespaces/<namespace>/workspaces/<name>/envd
https://<gateway-host>/namespaces/<namespace>/workspaces/<name>/
```

Authenticate requests with `X-Access-Token` (or `Authorization: Bearer <token>`), or use signed `/files` URLs.

## Connect with the SDK {#connect-with-the-sdk}

Instantiate `Sandbox` pointing at your <RcWorkspace /> endpoint to read and write files or run commands:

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

## Call `envd` over plain HTTP {#call-envd-over-plain-http}

You can also call the `envd` endpoints directly with `curl` or `fetch`:

```sh
# Health check (no auth; returns 204 and the X-Envd-Version header)
curl -i https://dataplane.example.com/namespaces/development/workspaces/sandbox-1/envd/health

# Read a file
curl -H "X-Access-Token: $WORKSPACE_ACCESS_TOKEN" \
  "https://dataplane.example.com/namespaces/development/workspaces/sandbox-1/envd/files?path=/workspace/hello.txt"
```

Files and processes are shared across `rcctl`, <TechSSH />, and <TechOpenSandbox /> clients on the same <RcDatad /> Workspace (activity tracking, suspension, and HTTP status codes are detailed in [How datad behaves](data-plane.md#how-the-data-plane-behaves)).

## Next steps {#next-steps}

- [Connect with the OpenSandbox SDK](opensandbox.md)
- [Connect with SSH](ssh.md): interactive shells, `scp`, and port forwarding through the same gateway.
- [Sandbox Gateway and mTLS](../operate/security/sandbox-gateway.md): deploy the gateway, pick a SPIFFE mode, and troubleshoot.
- [E2B `envd` compatibility specification](../../../../design/e2b-envd-compatibility.md).
