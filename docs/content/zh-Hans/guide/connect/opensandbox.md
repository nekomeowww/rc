# 通过 OpenSandbox SDK 连接（`execd`）

将基于 [`@alibaba-group/opensandbox`](https://github.com/alibaba/OpenSandbox) 的编排器或编码 Agent 直接接入运行中的 <RcWorkspace />。

在每个 <RcWorkspacePod /> 内，<RcKube /> 在端口 `44772` 上提供 OpenSandbox `execd` 协议，并经由 <RcSandboxGateway />（`rc-data-plane-gateway`）对外暴露。

> [!NOTE]
> `rc` 在 <RcDatad /> 中实现的是 `execd` 数据平面协议，不提供独立的沙箱控制面 API。请通过 <Kubernetes /> API 或 <Rcctl /> 创建、启停 Workspace，再将 SDK 连接到网关。

## 前提条件 {#prerequisites}

将下方命令中的 `<namespace>`、`<workspace>` 和 `dataplane.example.com` 替换为你的实际值。

<Prerequisites check="curl -fsS https://dataplane.example.com/healthz
kubectl -n <namespace> wait workspace/<workspace> --for=condition=Ready --timeout=5m
kubectl -n <namespace> get workspace <workspace> -o jsonpath='{.spec.dataPlane}'
echo ${#WORKSPACE_ACCESS_TOKEN}
curl -i https://dataplane.example.com/namespaces/<namespace>/workspaces/<workspace>/execd/ping
npm ls @alibaba-group/opensandbox">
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
<Prerequisite title="execd 端点响应正常" command="curl -i https://dataplane.example.com/namespaces/<namespace>/workspaces/<workspace>/execd/ping">

无需令牌，正常返回 `200`；返回 `503` 说明 <RcWorkspace /> 尚未 `Ready`。

</Prerequisite>
<Prerequisite title="已安装 OpenSandbox SDK" command="npm ls @alibaba-group/opensandbox">

仅使用 SDK 时需要；直接发起 HTTP 请求无需额外依赖。

</Prerequisite>
</Prerequisites>

## 构造 Workspace URL {#build-the-workspace-url}

网关在 `/execd` 前缀下路由 `execd` 请求：

```text
https://<gateway-host>/namespaces/<namespace>/workspaces/<name>/execd
```

在 `X-EXECD-ACCESS-TOKEN` 请求头中发送访问令牌，或使用 `Authorization: Bearer <token>`。

## 使用 SDK 连接 {#connect-with-the-sdk}

初始化指向 <RcWorkspace /> 的 `execd` 客户端，即可读写文件并执行命令：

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

所有文件与进程都与同一 <RcDatad /> Workspace 下的 `rcctl`、<TechSSH /> 和 <TechE2B /> 客户端实时共享（活跃度统计、挂起策略与 HTTP 状态码见 [datad 的行为](data-plane.md#how-the-data-plane-behaves)）。

## 下一步 {#next-steps}

- [通过 E2B SDK 连接](e2b.md)
- [通过 SSH 连接](ssh.md)：复用同一网关获取交互式 shell、`scp` 与端口转发。
- [Sandbox Gateway 与 mTLS](../operate/security/sandbox-gateway.md)：部署网关、选择 SPIFFE 模式及排查故障。
