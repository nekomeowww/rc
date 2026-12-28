# 通过 SSH 连接

直接用 <TechVSCode>VS Code</TechVSCode> Remote - SSH、JetBrains Gateway 或本地终端打开 <RcWorkspace />，用 `scp`/`sftp` 传文件，或做本地端口转发——全程无需分发 kubeconfig，也不用把 <RcWorkspacePod /> 直接暴露到外部网络。

所有 SSH 流量都经由 <RcDatad /> 转发：客户端连接 <RcSandboxGateway />（`rc-data-plane-gateway`），网关校验公钥后，通过 mTLS 将会话转发给 <RcKube /> 在 Pod 内托管的 SSH 服务（完整链路见 [datad 如何工作](data-plane.md#how-the-data-plane-works)）。

::: tip 用 SSH 还是 `rcctl`？
如果本机已有 kubeconfig，`rcctl exec -it NAME -- bash` 无需额外配置就能直接进入 shell。当工具需要标准 SSH 主机（如 VS Code Remote - SSH、JetBrains Gateway、`rsync`、`scp`），或客户端不应持有 <Kubernetes /> 凭据时，优先使用 SSH。
:::

## 前提条件 {#prerequisites}

将下方命令中的 `<namespace>` 和 `ssh.example.com` 替换为你的实际值。若网关使用 `unifiedTlsListen`，请把端口 `2222` 改为 `443`。

<Prerequisites check="kubectl -n rc-system get svc rc-data-plane-gateway -o jsonpath='{.spec.ports[*].name}'
nc -vz ssh.example.com 2222
ssh-keygen -lf ~/.ssh/id_ed25519.pub
kubectl -n <namespace> auth can-i patch workspaces.workspaces.rc.ayaka.io">
<Prerequisite title="网关已开启 SSH 监听器" command="kubectl -n rc-system get svc rc-data-plane-gateway -o jsonpath='{.spec.ports[*].name}'">

输出包含 `ssh` 或 `unified-tls`。集群运维可通过 `dataPlaneGateway.sshListen: ":2222"`（独立 SSH 端口）或 `dataPlaneGateway.unifiedTlsListen: ":443"`（SSH 与 HTTPS 共用 TLS 端口）开启，详见[暴露 SSH 监听器](#expose-the-ssh-listener)。

</Prerequisite>
<Prerequisite title="本机可连通 SSH 地址" command="nc -vz ssh.example.com 2222" />
<Prerequisite title="网关与 Workspace Pod 之间的 SPIFFE mTLS 正常">

参考 <RcDatad /> 的[前提条件](data-plane.md#prerequisites)与 [Sandbox Gateway 与 mTLS](../operate/security/sandbox-gateway.md) 完成核对。

</Prerequisite>
<Prerequisite title="本机已准备 OpenSSH 密钥对" command="ssh-keygen -lf ~/.ssh/id_ed25519.pub">

例如 `~/.ssh/id_ed25519`；如果没有，可用 `ssh-keygen -t ed25519` 生成。

</Prerequisite>
<Prerequisite title="具备编辑该 Workspace 的权限" command="kubectl -n <namespace> auth can-i patch workspaces.workspaces.rc.ayaka.io" />
</Prerequisites>

## SSH 会话的行为 {#how-ssh-sessions-behave}

| 主题 | 行为 |
| --- | --- |
| 用户名 | SSH 用户名用于定位目标 <RcWorkspace />：格式为 `<workspace>.<namespace>` 或 `<anything>@<workspace>.<namespace>`，两部分都需满足 DNS-1123 规范。`@` 前的前缀不会用来切换 <TechLinux /> 用户。 |
| Linux 用户 | 会话以 `rc-kube` 所在用户身份运行（rc <RcRunnerImage>runner 镜像</RcRunnerImage>中为 UID `1000`），主目录为 `/home/agent`。 |
| 工作目录 | `/workspace` |
| 交互式 shell | 若镜像包含 `/bin/bash` 则启动 `/bin/bash -l`，否则回退到 `/bin/sh`。 |
| 远程命令 | `ssh host CMD` 与 `sshd` 一致，通过登录 shell 执行 `$SHELL -c CMD`；若 `SHELL` 不可用，则改用交互式 shell。 |
| 支持的能力 | 带 PTY 的交互式 shell、远程命令、SFTP（支持 `sftp` 与新版 `scp`）、本地端口转发（`ssh -L`）、keepalive 及客户端传入的环境变量。 |
| 不支持的能力 | 远程端口转发（`ssh -R`）、Agent 转发（`ssh -A`）与 X11 转发，网关会直接拒绝。 |
| 进程与活跃度 | 每个会话都作为 `rc-kube` 监管的子进程运行，会出现在 `rcctl ps` 中并计为 Workspace 活动，从而推迟空闲挂起。 |

网关不会自动唤醒已挂起的 Workspace；状态码、文件系统共享等通用规则见 [datad 的行为](data-plane.md#how-the-data-plane-behaves)。

实现参考：[`internal/datad/gateway/ssh.go`](../../../../../internal/datad/gateway/ssh.go)、[`internal/datad/sshserver/session.go`](../../../../../internal/datad/sshserver/session.go) 和 [`internal/datad/sshserver/server.go`](../../../../../internal/datad/sshserver/server.go)。

## 在 Workspace 上开启 SSH {#enable-ssh-on-a-workspace}

1. 将公钥写入 <RcWorkspace />。只要配置了 `spec.dataPlane.ssh`，`spec.dataPlane.enabled` 和 `spec.dataPlane.ssh.enabled` 都会默认开启：

   ```sh
   KEY=$(cat ~/.ssh/id_ed25519.pub)
   kubectl -n development patch workspace dev --type merge -p "$(cat <<EOF
   {"spec":{"dataPlane":{"ssh":{"authorizedKeys":["$KEY"]}}}}
   EOF
   )"
   ```

   也可以在清单中声明：

   ```yaml
   spec:
     dataPlane:
       enabled: true
       ssh:
         enabled: true
         authorizedKeys:
           - ssh-ed25519 AAAA... user@example.com
   ```

2. 等待 Workspace 进入 `Ready` 状态：

   ```sh
   kubectl -n development wait workspace/dev --for=condition=Ready --timeout=5m
   ```

### 把密钥放在 Secret 中 {#keep-keys-in-a-secret}

团队协作或需要频繁轮换密钥时，可以把 `authorized_keys` 存入 <KubernetesSecret /> 并在 Workspace 中引用。网关每次登录都会实时读取该 Secret，新增密钥立即可用：

```sh
kubectl -n development create secret generic dev-ssh-keys \
  --from-file=authorized_keys=./team_authorized_keys
```

```yaml
spec:
  dataPlane:
    ssh:
      authorizedKeysSecretRefs:
        - name: dev-ssh-keys
          key: authorized_keys   # the default when key is empty
```

`authorizedKeys` 最多内联 64 个公钥，可与 `authorizedKeysSecretRefs` 同时使用。引用的 Secret 缺失时会被跳过，不会报错。

::: warning 密码登录
网关默认只允许公钥认证。运维可通过网关参数 `--ssh-allow-password-auth` 允许将 Workspace 访问令牌作为 SSH 密码；除非客户端确实无法使用密钥，否则建议保持关闭。
:::

## 连接 {#connect}

以下示例假设网关 SSH 地址为 `ssh.example.com`，目标 <RcWorkspace /> 为 `development` <KubernetesNamespace>命名空间</KubernetesNamespace>下的 `dev`。

### 普通 SSH 端口 {#plain-ssh-port}

网关配置了 `dataPlaneGateway.sshListen: ":2222"` 时：

```sh
ssh -p 2222 dev.development@ssh.example.com
```

在 `~/.ssh/config` 中配置一个别名，编辑器和命令行工具就能直接用短名称连接：

```ssh-config
Host dev.rc
  HostName ssh.example.com
  Port 2222
  User dev.development
  IdentityFile ~/.ssh/id_ed25519
  ServerAliveInterval 30
```

```sh
ssh dev.rc
ssh dev.rc 'go version'
scp ./notes.txt dev.rc:/workspace/
sftp dev.rc
ssh -N -L 3000:localhost:3000 dev.rc   # open http://localhost:3000
```

### SSH 和 HTTPS 共用一个 TLS 端口 {#one-tls-port-for-ssh-and-https}

网关配置了 `dataPlaneGateway.unifiedTlsListen: ":443"` 时，同一个端口可同时承载 SSH 和 <RcDatad /> 的 HTTP 协议。网关按以下规则分流连接：

1. 直接以 SSH banner（`SSH-`）开头的明文连接转交给 SSH，因此普通的 `ssh -p 443` 可以直接连通。
2. 携带 ALPN 协议 `ssh` 或 `rc-ssh-v1` 的 TLS 连接转交给 SSH。
3. 其余 TLS 连接全部转交给 datad 的 HTTP 服务（`envd` 与 `execd`）。

如果链路中没有要求必须走 TLS 的代理或防火墙，直接连接即可：

```sh
ssh -p 443 dev.development@ssh.example.com
```

若代理或防火墙只放行 TLS 流量，可通过 `openssl s_client` 携带 ALPN `ssh` 将 SSH 封装在 TLS 中：

```ssh-config
Host dev.rc
  HostName ssh.example.com
  User dev.development
  ProxyCommand openssl s_client -quiet -connect %h:443 -servername %h -alpn ssh
```

实现参考：[`internal/datad/gateway/mux.go`](../../../../../internal/datad/gateway/mux.go)（`UnifiedTLSServer`）。

::: info 没有 `rcctl ssh` 子命令
`rcctl` 不提供 SSH 或代理子命令，请直接用 OpenSSH 或任意标准 SSH 客户端按上述方式连接网关。
:::

## 暴露 SSH 监听器 {#expose-the-ssh-listener}

集群运维可在 <TechHelm /> values 中配置 SSH 监听器（完整参数见 [Helm Chart 参考](../../configuration/helm.md#data-plane-gateway)）：

```yaml
dataPlaneGateway:
  enabled: true
  sshListen: ":2222"          # plain SSH, Service port "ssh" (2222)
  # unifiedTlsListen: ":443"  # SSH + HTTPS on one TLS port, Service port "unified-tls" (443)
  service:
    type: LoadBalancer
  extraArgs:
    - --ssh-host-key-file=/etc/rc-ssh/ssh_host_ed25519_key
    - --ssh-wait-ready-timeout=30s
  extraVolumes:
    - name: ssh-host-key
      secret:
        secretName: rc-gateway-ssh-host-key
  extraVolumeMounts:
    - name: ssh-host-key
      mountPath: /etc/rc-ssh
      readOnly: true
```

部署时需要注意以下参数：

- 使用 `unifiedTlsListen` 时必须在 `extraArgs` 中提供 `--ssh-tls-cert-file` 和 `--ssh-tls-key-file`，否则网关无法启动。
- 若未指定 `--ssh-host-key-file`，网关每次重启或不同副本都会生成各自的 Ed25519 主机密钥，导致客户端报主机密钥变更警告。请按上述方式通过 <KubernetesSecret /> 为所有副本挂载同一份密钥。
- `--ssh-wait-ready-timeout` 会在目标 <RcWorkspace /> 正在启动时短暂等待其进入 `Ready`，避免立刻拒绝登录请求。

## 故障排查 {#troubleshooting}

| 现象 | 可能原因 | 解决方法 |
| --- | --- | --- |
| `Permission denied (publickey)` | 公钥不在 `authorizedKeys` 或引用的 <KubernetesSecret /> 中、SSH 未开启，或用户名格式不对。 | 检查 `spec.dataPlane.ssh`，并确认用户名为 `<workspace>.<namespace>`。 |
| 公钥通过后报 `channel 0: open failed: connect failed: workspace is not ready for ssh` | <RcWorkspace /> 处于挂起、启动中，或其 <KubernetesPod /> 尚未 `Ready`。 | 先执行 `rcctl workspace start`，或请运维配置 `--ssh-wait-ready-timeout`。 |
| `open failed: connect failed: failed to connect to workspace ssh runtime` | 网关无法通过 mTLS 连接到 Pod。 | 检查 SPIFFE 注册状态及 `dataPlane.gatewaySPIFFEID`（见 [Sandbox Gateway 故障排查](../operate/security/sandbox-gateway.md#troubleshooting)）。 |
| `WARNING: REMOTE HOST IDENTIFICATION HAS CHANGED` | 网关未固定主机密钥，重启或切到其他副本后密钥发生了变化。 | 在网关上配置 `--ssh-host-key-file`，随后更新本地 `known_hosts`。 |
| `ssh -R` 或 `ssh -A` 失败 | 网关禁止远程端口转发与 Agent 转发。 | 改用本地端口转发 `ssh -L`，或用 `scp` 传输所需文件。 |
| `scp` 或 `sftp` 失败 | 旧版 `scp` 未启用 SFTP 模式，或防火墙掐断了长连接传输。 | 使用 `scp -s` 或 `sftp`。大文件传输变慢时，也请确认网关是否配置了 `--bandwidth-limit-mbps` 限速。 |
| 远程命令找不到交互式 shell 里可用的工具 | 远程命令以 `$SHELL -c` 执行，不会加载交互式启动脚本。 | 将 `PATH` 配置写入登录 shell 会读取的文件，或通过[环境](../environments/README.md)统一管理工具链。 |

网关的 SSH 相关指标（带有 `network.protocol.name=ssh` 的 `rc.datad.connections` 以及 `rc.datad.ssh.channel.active`）列在[可观测性](../operate/observability.md)中。

## 下一步 {#next-steps}

- [datad 前提条件](data-plane.md)：datad 检查清单与访问令牌配置。
- [通过 E2B SDK 连接](e2b.md)与[通过 OpenSandbox SDK 连接](opensandbox.md)。
- [Sandbox Gateway 与 mTLS](../operate/security/sandbox-gateway.md)：网关参数与 SPIFFE 配置。
