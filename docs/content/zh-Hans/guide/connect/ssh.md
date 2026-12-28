# 通过 SSH 连接

本页说明如何为 <RcWorkspace /> 开启 SSH，并用 OpenSSH、`scp`、`sftp` 或编辑器的远程 SSH 功能连接它。

SSH 经过 datad：你的客户端与 `rc-data-plane-gateway` 通信，网关检查你的公钥，然后把连接转发到 `rc-kube` 在 <RcWorkspacePod /> 内运行的 SSH 服务器。你不需要 kubeconfig，Workspace Pod 也从不直接暴露。各部分如何配合，见[datad 如何工作](data-plane.md#how-the-data-plane-works)。

::: tip 用 SSH 还是 `rcctl`？
有 kubeconfig 时，`rcctl exec -it NAME -- bash` 无需额外配置就能给你一个 shell。当工具需要真正的 SSH 主机（例如 VS Code Remote - SSH、JetBrains Gateway、`rsync` 或 `scp`），或客户端不能持有 <Kubernetes /> 凭据时，使用 SSH。
:::

## 前提条件 {#prerequisites}

把 `<namespace>` 和 `ssh.example.com` 换成你自己的值。网关使用 `unifiedTlsListen` 时，把端口 `2222` 换成 `443`。

<Prerequisites check="kubectl -n rc-system get svc rc-data-plane-gateway -o jsonpath='{.spec.ports[*].name}'
nc -vz ssh.example.com 2222
ssh-keygen -lf ~/.ssh/id_ed25519.pub
kubectl -n <namespace> auth can-i patch workspaces.workspaces.rc.ayaka.io">
<Prerequisite title="网关带有 SSH 监听器" command="kubectl -n rc-system get svc rc-data-plane-gateway -o jsonpath='{.spec.ports[*].name}'">

输出中有 `ssh` 或 `unified-tls`。集群运维人员用以下任一 Helm 值开启它：`dataPlaneGateway.sshListen: ":2222"` 提供普通 SSH 端口，`dataPlaneGateway.unifiedTlsListen: ":443"` 提供一个同时承载 SSH 和 HTTPS 的 TLS 端口。见[暴露 SSH 监听器](#expose-the-ssh-listener)。

</Prerequisite>
<Prerequisite title="你能访问 SSH 地址" command="nc -vz ssh.example.com 2222" />
<Prerequisite title="网关与 Workspace Pod 之间的 SPIFFE mTLS 正常工作">

见 <RcDatad /> 的[前提条件](data-plane.md#prerequisites)和[Sandbox Gateway 与 mTLS](../operate/security/sandbox-gateway.md)。

</Prerequisite>
<Prerequisite title="你机器上有一对 OpenSSH 密钥" command="ssh-keygen -lf ~/.ssh/id_ed25519.pub">

例如 `~/.ssh/id_ed25519`。可以用 `ssh-keygen -t ed25519` 创建。

</Prerequisite>
<Prerequisite title="编辑该 Workspace 的权限" command="kubectl -n <namespace> auth can-i patch workspaces.workspaces.rc.ayaka.io" />
</Prerequisites>

## SSH 会话的行为 {#how-ssh-sessions-behave}

| 主题 | 行为 |
| --- | --- |
| 用户名 | SSH 用户名用来选择 <RcWorkspace />：`<workspace>.<namespace>`，或 `<anything>@<workspace>.<namespace>`。两部分都必须是 DNS-1123 标签。`@` 之前的部分不选择 <TechLinux /> 用户。 |
| Linux 用户 | 会话以 `rc-kube` 的运行用户执行，即 Workspace 用户（rc <RcRunnerImage>runner 镜像</RcRunnerImage>中为 UID `1000`），home 目录为 `/home/agent`。 |
| 工作目录 | `/workspace` |
| 交互式 shell | 镜像中有 `/bin/bash` 时为 `/bin/bash -l`，否则为 `/bin/sh`。 |
| 远程命令 | `ssh host CMD` 用登录 shell 运行 `CMD`，即 `$SHELL -c CMD`，与 `sshd` 相同。没有可用的 `SHELL` 时，使用交互式 shell。 |
| 支持 | 带 PTY 的 shell、远程命令、SFTP（因此 `sftp` 和新版 `scp` 可用）、本地端口转发（`ssh -L`）、keepalive，以及客户端发送的环境变量。 |
| 不支持 | 远程端口转发（`ssh -R`）、Agent 转发（`ssh -A`）和 X11 转发。网关会拒绝它们。 |
| 进程 | 每个会话都是 `rc-kube` 监管器的一个进程。它会出现在 `rcctl ps` 中，并算作 Workspace 活动，所以会推迟空闲挂起。 |

网关从不启动已挂起的 Workspace。SSH 与其他 <RcDatad /> 客户端共有的行为见[datad 的行为](data-plane.md#how-the-data-plane-behaves)。

来源：[`internal/datad/gateway/ssh.go`](../../../../../internal/datad/gateway/ssh.go)、[`internal/datad/sshserver/session.go`](../../../../../internal/datad/sshserver/session.go) 和 [`internal/datad/sshserver/server.go`](../../../../../internal/datad/sshserver/server.go)。

## 在 Workspace 上开启 SSH {#enable-ssh-on-a-workspace}

1. 把你的公钥添加到 <RcWorkspace />。设置 `spec.dataPlane.ssh` 也会开启 `spec.dataPlane.enabled` 和 `spec.dataPlane.ssh.enabled`，两者默认都是 `true`：

   ```sh
   KEY=$(cat ~/.ssh/id_ed25519.pub)
   kubectl -n development patch workspace dev --type merge -p "$(cat <<EOF
   {"spec":{"dataPlane":{"ssh":{"authorizedKeys":["$KEY"]}}}}
   EOF
   )"
   ```

   在清单中的等价写法：

   ```yaml
   spec:
     dataPlane:
       enabled: true
       ssh:
         enabled: true
         authorizedKeys:
           - ssh-ed25519 AAAA... user@example.com
   ```

2. 等待 Workspace 变为 `Ready`：

   ```sh
   kubectl -n development wait workspace/dev --for=condition=Ready --timeout=5m
   ```

### 把密钥放在 Secret 中 {#keep-keys-in-a-secret}

对于团队，或经常变化的密钥，把 `authorized_keys` 行保存在一个 <KubernetesSecret /> 中并引用它。网关在每次登录时读取该 Secret，所以新密钥立即可用：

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

`authorizedKeys` 最多保存 64 个密钥。两个字段可以同时使用。缺失的 Secret 会被跳过，不算错误。

::: warning 密码登录
网关默认只接受公钥。运维人员可以用网关参数 `--ssh-allow-password-auth` 允许把 Workspace 访问令牌用作 SSH 密码。除非客户端无法使用密钥，否则保持关闭。
:::

## 连接 {#connect}

示例中，网关的 SSH 地址为 `ssh.example.com`，<RcWorkspace /> 为 `dev`，<KubernetesNamespace>命名空间</KubernetesNamespace>为 `development`。

### 普通 SSH 端口 {#plain-ssh-port}

使用 `dataPlaneGateway.sshListen: ":2222"` 时：

```sh
ssh -p 2222 dev.development@ssh.example.com
```

在 `~/.ssh/config` 中添加一个主机条目，让工具可以使用短名称：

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

使用 `dataPlaneGateway.unifiedTlsListen: ":443"` 时，一个端口同时提供 SSH 和 <RcDatad /> 的 HTTP 服务。网关通过三种方式区分它们：

1. 在任何 TLS 之前以 SSH banner（`SSH-`）开头的连接转到 SSH。所以普通的 `ssh -p 443` 可用。
2. 提供 ALPN 协议 `ssh` 或 `rc-ssh-v1` 的 TLS 连接转到 SSH。
3. 其他所有 TLS 连接转到 datad 的 HTTP 服务（`envd` 和 `execd`）。

当你和网关之间没有任何东西检查 TLS 时，使用普通形式：

```sh
ssh -p 443 dev.development@ssh.example.com
```

当代理或防火墙只放行 TLS 时，用 `openssl s_client` 和 ALPN 协议 `ssh` 把 SSH 包装在 TLS 中：

```ssh-config
Host dev.rc
  HostName ssh.example.com
  User dev.development
  ProxyCommand openssl s_client -quiet -connect %h:443 -servername %h -alpn ssh
```

来源：[`internal/datad/gateway/mux.go`](../../../../../internal/datad/gateway/mux.go)（`UnifiedTLSServer`）。

::: info 没有 `rcctl ssh`
`rcctl` 没有 SSH 或代理命令。请按上面的方式用 OpenSSH（或任意 SSH 客户端）连接网关。
:::

## 暴露 SSH 监听器 {#expose-the-ssh-listener}

这些值供集群运维人员使用。所有网关值见 [Helm Chart](../../configuration/helm.md#data-plane-gateway)。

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

- `unifiedTlsListen` 还需要在 `extraArgs` 中设置 `--ssh-tls-cert-file` 和 `--ssh-tls-key-file`。缺少它们时网关不会启动。
- 不设置 `--ssh-host-key-file` 时，网关每次启动都会生成新的 Ed25519 主机密钥，而且每个副本各有一个。客户端会看到主机密钥发生变化。请像上面那样从 <KubernetesSecret /> 给每个副本提供同一个密钥。
- `--ssh-wait-ready-timeout` 会在一个已经在启动的 <RcWorkspace /> 变为 Ready 期间保持登录，而不是立即拒绝。

## 故障排查 {#troubleshooting}

| 现象 | 可能原因 | 解决方法 |
| --- | --- | --- |
| `Permission denied (publickey)` | 密钥不在 `authorizedKeys` 或所引用的 <KubernetesSecret /> 中，SSH 未开启，或用户名错误。 | 检查 `spec.dataPlane.ssh`，并使用 `<workspace>.<namespace>` 作为用户名。 |
| 密钥被接受，然后出现 `channel 0: open failed: connect failed: workspace is not ready for ssh` | <RcWorkspace /> 已挂起、正在启动，或其 <KubernetesPod /> 未 Ready。 | 用 `rcctl workspace start` 启动它，或请运维人员设置 `--ssh-wait-ready-timeout`。 |
| `open failed: connect failed: failed to connect to workspace ssh runtime` | 网关无法通过 mTLS 连接到 Pod。 | 检查 SPIFFE 配置和 `dataPlane.gatewaySPIFFEID`。见[Sandbox Gateway 与 mTLS](../operate/security/sandbox-gateway.md#troubleshooting)。 |
| `WARNING: REMOTE HOST IDENTIFICATION HAS CHANGED` | 在没有固定主机密钥的情况下，网关重启了，或你连到了另一个副本。 | 在网关上设置 `--ssh-host-key-file`，然后更新 `known_hosts`。 |
| `ssh -R` 或 `ssh -A` 失败 | 网关拒绝远程转发和 Agent 转发。 | 使用 `ssh -L`，或用 `scp` 复制你需要的内容。 |
| `scp` 或 `sftp` 失败 | 旧版 `scp` 没有 SFTP 模式，或防火墙中断了长时间的传输。 | 使用 `scp -s` 或 `sftp`。大文件传输可能受网关参数 `--bandwidth-limit-mbps` 限速。 |
| 命令找不到交互式 shell 能找到的工具 | 远程命令使用 `$SHELL -c`，不读取交互式启动文件。 | 把 `PATH` 修改放到登录 shell 会读取的文件中，或使用[环境](../environments/README.md)。 |

网关的 SSH 指标（带 `network.protocol.name=ssh` 的 `rc.datad.connections`，以及 `rc.datad.ssh.channel.active`）列在[可观测性](../operate/observability.md)中。

## 下一步 {#next-steps}

- [前提条件](data-plane.md)：datad 检查清单和访问令牌。
- [通过 E2B SDK 连接](e2b.md)和[通过 OpenSandbox SDK 连接](opensandbox.md)。
- [Sandbox Gateway 与 mTLS](../operate/security/sandbox-gateway.md)：网关参数和 SPIFFE 配置。
