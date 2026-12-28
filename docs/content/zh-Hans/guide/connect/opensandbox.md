# 通过 OpenSandbox SDK 连接（`execd`）

本页说明如何对运行中的 rc <RcWorkspace /> 使用 [`@alibaba-group/opensandbox`](https://github.com/alibaba/OpenSandbox) SDK。

rc 在每个 <RcWorkspacePod /> 内的端口 `44772` 上提供 OpenSandbox `execd` 协议。SDK 通过 `rc-data-plane-gateway` 访问它。当你的编排器或编程 Agent 已经支持 `execd` 时，使用这种方式。

> [!NOTE]
> rc 在 <RcDatad /> 中实现的是 `execd` 协议，而不是单独的沙箱控制面 API。请通过 <Kubernetes /> API 或 [`rcctl`](../cli/README.md) 创建、启动和停止 Workspace，然后把 SDK 连接到网关。

## 前提条件 {#prerequisites}

把 `<namespace>`、`<workspace>` 和 `dataplane.example.com` 换成你自己的值。

<Prerequisites check="curl -fsS https://dataplane.example.com/healthz
kubectl -n <namespace> wait workspace/<workspace> --for=condition=Ready --timeout=5m
kubectl -n <namespace> get workspace <workspace> -o jsonpath='{.spec.dataPlane}'
echo ${#WORKSPACE_ACCESS_TOKEN}
curl -i https://dataplane.example.com/namespaces/<namespace>/workspaces/<workspace>/execd/ping
npm ls @alibaba-group/opensandbox">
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
<Prerequisite title="execd 端点能响应" command="curl -i https://dataplane.example.com/namespaces/<namespace>/workspaces/<workspace>/execd/ping">

它不需要令牌，返回 `200`。返回 `503` 表示 <RcWorkspace /> 还没有 Ready。

</Prerequisite>
<Prerequisite title="SDK 已安装" command="npm ls @alibaba-group/opensandbox">

只有使用 SDK 时需要。直接使用 HTTP 不需要其他东西。

</Prerequisite>
</Prerequisites>

## 构造 Workspace URL {#build-the-workspace-url}

网关在 `/execd` 前缀下路由 `execd` 请求：

```text
https://<gateway-host>/namespaces/<namespace>/workspaces/<name>/execd
```

在 `X-EXECD-ACCESS-TOKEN` 请求头中发送访问令牌，或以 `Authorization: Bearer <token>` 发送。

## 使用 SDK 连接 {#connect-with-the-sdk}

创建一个 `execd` 栈，把 <RcWorkspace /> URL 作为 `execdBaseUrl`，把令牌作为端点请求头：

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

文件和命令与 `rcctl`、<TechSSH /> 以及 <RcDatad /> 的 <TechE2B /> 接口共享。活动、挂起和 HTTP 状态码见[datad 的行为](data-plane.md#how-the-data-plane-behaves)。

## 下一步 {#next-steps}

- [通过 E2B SDK 连接](e2b.md)
- [通过 SSH 连接](ssh.md)：通过同一个网关获得 shell、`scp` 和端口转发。
- [Sandbox Gateway 与 mTLS](../operate/security/sandbox-gateway.md)：部署网关、选择 SPIFFE 传输方式并排查问题。
