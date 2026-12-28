# 通过 E2B SDK 连接（`envd`）

本页说明如何对运行中的 rc <RcWorkspace /> 使用 [`e2b`](https://github.com/e2b-dev/e2b) JavaScript 和 TypeScript SDK，或直接使用 HTTP。

rc 在每个 <RcWorkspacePod /> 内的端口 `49983` 上提供 E2B `envd` 0.11.0 线协议。SDK 通过 `rc-data-plane-gateway` 访问它。当你的 Agent 代码已经使用 E2B SDK，或运行在只能使用 HTTPS 的环境中时，使用这种方式。

> [!NOTE]
> rc 在 <RcDatad /> 中实现的是 `envd` 协议，而不是 E2B 控制面 API（`/sandboxes`、模板、快照）。请通过 <Kubernetes /> API 或 [`rcctl`](../cli/README.md) 创建、启动和停止 Workspace，然后把 SDK 指向网关。

## 前提条件 {#prerequisites}

把 `<namespace>`、`<workspace>` 和 `dataplane.example.com` 换成你自己的值。

<Prerequisites check="curl -fsS https://dataplane.example.com/healthz
kubectl -n <namespace> wait workspace/<workspace> --for=condition=Ready --timeout=5m
kubectl -n <namespace> get workspace <workspace> -o jsonpath='{.spec.dataPlane}'
echo ${#WORKSPACE_ACCESS_TOKEN}
curl -i https://dataplane.example.com/namespaces/<namespace>/workspaces/<workspace>/envd/health
npm ls e2b">
<Prerequisite title="datad 已就绪" command="curl -fsS https://dataplane.example.com/healthz">

集群运维人员已部署 `rc-data-plane-gateway`，并且它能响应。见[前提条件](data-plane.md#prerequisites)和[Sandbox Gateway 与 mTLS](../operate/security/sandbox-gateway.md)。

</Prerequisite>
<Prerequisite title="一个开启了 datad 且 Ready 的 Workspace" command="kubectl -n <namespace> wait workspace/<workspace> --for=condition=Ready --timeout=5m
kubectl -n <namespace> get workspace <workspace> -o jsonpath='{.spec.dataPlane}'">

设置了 `spec.dataPlane.enabled: true`。见[在 Workspace 上开启 datad](data-plane.md#enable-the-data-plane-on-a-workspace)。

</Prerequisite>
<Prerequisite title="访问令牌保存在 WORKSPACE_ACCESS_TOKEN 中" command="echo ${#WORKSPACE_ACCESS_TOKEN}">

命令输出令牌的长度，未设置时输出 `0`。见[读取访问令牌](data-plane.md#read-the-access-token)。

</Prerequisite>
<Prerequisite title="envd 端点能响应" command="curl -i https://dataplane.example.com/namespaces/<namespace>/workspaces/<workspace>/envd/health">

它不需要令牌，返回 `204`。返回 `503` 表示 <RcWorkspace /> 还没有 Ready。

</Prerequisite>
<Prerequisite title="SDK 已安装" command="npm ls e2b">

只有使用 SDK 时需要。直接使用 HTTP 不需要其他东西。

</Prerequisite>
</Prerequisites>

## 构造 Workspace URL {#build-the-workspace-url}

网关在显式的 `/envd` 前缀下，或在 <RcWorkspace /> 根路径下路由 `envd` 请求：

```text
https://<gateway-host>/namespaces/<namespace>/workspaces/<name>/envd
https://<gateway-host>/namespaces/<namespace>/workspaces/<name>/
```

在 `X-Access-Token` 请求头中发送访问令牌，或使用签名的 `/files` URL。

## 使用 SDK 连接 {#connect-with-the-sdk}

把 <RcWorkspace /> URL 作为 `sandboxUrl` 传入，把令牌作为 `envdAccessToken` 传入：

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

## 通过普通 HTTP 调用 `envd` {#call-envd-over-plain-http}

你可以用 `curl` 或 `fetch` 直接调用这些端点：

```sh
# Health check (no auth; returns 204 and the X-Envd-Version header)
curl -i https://dataplane.example.com/namespaces/development/workspaces/sandbox-1/envd/health

# Read a file
curl -H "X-Access-Token: $WORKSPACE_ACCESS_TOKEN" \
  "https://dataplane.example.com/namespaces/development/workspaces/sandbox-1/envd/files?path=/workspace/hello.txt"
```

文件和命令与 `rcctl`、<TechSSH /> 以及 <RcDatad /> 的 <TechOpenSandbox /> 接口共享。活动、挂起和 HTTP 状态码见[datad 的行为](data-plane.md#how-the-data-plane-behaves)。

## 下一步 {#next-steps}

- [通过 OpenSandbox SDK 连接](opensandbox.md)
- [通过 SSH 连接](ssh.md)：通过同一个网关获得 shell、`scp` 和端口转发。
- [Sandbox Gateway 与 mTLS](../operate/security/sandbox-gateway.md)：部署网关、选择 SPIFFE 传输方式并排查问题。
- [E2B `envd` 兼容性规范](../../../../design/e2b-envd-compatibility.md)。
