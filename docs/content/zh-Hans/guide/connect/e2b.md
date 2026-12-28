# 通过 E2B SDK 连接（`envd`）

将现有的 [`e2b`](https://github.com/e2b-dev/e2b) JavaScript / TypeScript Agent 代码——或 Cloudflare Workers 等仅支持 HTTPS 的运行环境——直接接入运行中的 <RcWorkspace />。

在每个 <RcWorkspacePod /> 内，<RcKube /> 在端口 `49983` 上提供 E2B `envd` `0.11.0` 线协议，并经由 <RcSandboxGateway />（`rc-data-plane-gateway`）对外暴露。

> [!NOTE]
> `rc` 在 <RcDatad /> 中实现的是 `envd` 数据平面协议，不包含 E2B 控制面 API（`/sandboxes`、模板、快照等）。请通过 <Kubernetes /> API 或 <Rcctl /> 创建、启停 Workspace，再将 SDK 指向网关。

## 前提条件 {#prerequisites}

将下方命令中的 `<namespace>`、`<workspace>` 和 `dataplane.example.com` 替换为你的实际值。

<Prerequisites check="curl -fsS https://dataplane.example.com/healthz
kubectl -n <namespace> wait workspace/<workspace> --for=condition=Ready --timeout=5m
kubectl -n <namespace> get workspace <workspace> -o jsonpath='{.spec.dataPlane}'
echo ${#WORKSPACE_ACCESS_TOKEN}
curl -i https://dataplane.example.com/namespaces/<namespace>/workspaces/<workspace>/envd/health
npm ls e2b">
<Prerequisite title="datad 已就绪" command="curl -fsS https://dataplane.example.com/healthz">

`rc-data-plane-gateway` 已部署并正常响应（见[前提条件](data-plane.md#prerequisites)与 [Sandbox Gateway 与 mTLS](../operate/security/sandbox-gateway.md)）。

</Prerequisite>
<Prerequisite title="Workspace 已开启 datad 且处于 Ready 状态" command="kubectl -n <namespace> wait workspace/<workspace> --for=condition=Ready --timeout=5m
kubectl -n <namespace> get workspace <workspace> -o jsonpath='{.spec.dataPlane}'">

确认已开启 `spec.dataPlane.enabled: true`（见[在 Workspace 上开启 datad](data-plane.md#enable-the-data-plane-on-a-workspace)）。

</Prerequisite>
<Prerequisite title="访问令牌已写入 WORKSPACE_ACCESS_TOKEN" command="echo ${#WORKSPACE_ACCESS_TOKEN}">

命令会打印令牌长度，未设置时为 `0`（见[读取访问令牌](data-plane.md#read-the-access-token)）。

</Prerequisite>
<Prerequisite title="envd 端点响应正常" command="curl -i https://dataplane.example.com/namespaces/<namespace>/workspaces/<workspace>/envd/health">

无需令牌，正常返回 `204`；返回 `503` 说明 <RcWorkspace /> 尚未 `Ready`。

</Prerequisite>
<Prerequisite title="已安装 E2B SDK" command="npm ls e2b">

仅使用 JS/TS SDK 时需要；直接发起 HTTP 请求无需额外依赖。

</Prerequisite>
</Prerequisites>

## 构造 Workspace URL {#build-the-workspace-url}

网关在显式的 `/envd` 前缀或 <RcWorkspace /> 根路径下均支持路由 `envd` 请求：

```text
https://<gateway-host>/namespaces/<namespace>/workspaces/<name>/envd
https://<gateway-host>/namespaces/<namespace>/workspaces/<name>/
```

可通过 `X-Access-Token` 请求头（或 `Authorization: Bearer <token>`）携带访问令牌，也可以使用带签名的 `/files` URL。

## 使用 SDK 连接 {#connect-with-the-sdk}

初始化指向 <RcWorkspace /> 端点的 `Sandbox` 实例，即可读写文件并执行命令：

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

也可以直接使用 `curl` 或 `fetch` 调用 `envd` 接口：

```sh
# Health check (no auth; returns 204 and the X-Envd-Version header)
curl -i https://dataplane.example.com/namespaces/development/workspaces/sandbox-1/envd/health

# Read a file
curl -H "X-Access-Token: $WORKSPACE_ACCESS_TOKEN" \
  "https://dataplane.example.com/namespaces/development/workspaces/sandbox-1/envd/files?path=/workspace/hello.txt"
```

所有文件与进程都与同一 <RcDatad /> Workspace 下的 `rcctl`、<TechSSH /> 和 <TechOpenSandbox /> 客户端实时共享（活跃度统计、挂起策略与 HTTP 状态码见 [datad 的行为](data-plane.md#how-the-data-plane-behaves)）。

## 下一步 {#next-steps}

- [通过 OpenSandbox SDK 连接](opensandbox.md)
- [通过 SSH 连接](ssh.md)：复用同一网关获取交互式 shell、`scp` 与端口转发。
- [Sandbox Gateway 与 mTLS](../operate/security/sandbox-gateway.md)：部署网关、选择 SPIFFE 模式及排查故障。
- [E2B `envd` 兼容性规范](../../../../design/e2b-envd-compatibility.md)。
