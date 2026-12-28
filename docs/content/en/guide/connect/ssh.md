# Connect with SSH

This page shows how to turn on SSH for a <RcWorkspace /> and connect to it with
OpenSSH, `scp`, `sftp`, or an editor's remote SSH feature.

SSH goes through <RcDatad />, the data plane of sandboxes: your client talks to
the Sandbox Gateway (`rc-data-plane-gateway`), which checks your public key and forwards the
connection to the SSH server that `rc-kube` runs inside the <RcWorkspacePod />.
You do not need a kubeconfig, and the Workspace Pod is never exposed directly.
To read how the parts fit, see [How datad works](data-plane.md#how-the-data-plane-works).

::: tip SSH or `rcctl`?
With a kubeconfig, `rcctl exec -it NAME -- bash` gives you a shell with no
extra setup. Use SSH when a tool needs a real SSH host (for example VS Code
Remote - SSH, JetBrains Gateway, `rsync`, or `scp`), or when the client must
not hold <Kubernetes /> credentials.
:::

## Prerequisites {#prerequisites}

Replace `<namespace>` and `ssh.example.com` with your own. Use port `443`
instead of `2222` when the gateway uses `unifiedTlsListen`.

<Prerequisites check="kubectl -n rc-system get svc rc-data-plane-gateway -o jsonpath='{.spec.ports[*].name}'
nc -vz ssh.example.com 2222
ssh-keygen -lf ~/.ssh/id_ed25519.pub
kubectl -n <namespace> auth can-i patch workspaces.workspaces.rc.ayaka.io">
<Prerequisite title="The gateway has an SSH listener" command="kubectl -n rc-system get svc rc-data-plane-gateway -o jsonpath='{.spec.ports[*].name}'">

The output lists `ssh` or `unified-tls`. A cluster operator turns it on with
`dataPlaneGateway.sshListen: ":2222"` for a plain SSH port, or
`dataPlaneGateway.unifiedTlsListen: ":443"` for one TLS port that carries both
SSH and HTTPS. See [Expose the SSH listener](#expose-the-ssh-listener).

</Prerequisite>
<Prerequisite title="You can reach the SSH address" command="nc -vz ssh.example.com 2222" />
<Prerequisite title="SPIFFE mTLS between the gateway and Workspace Pods works">

See the <RcDatad /> [Prerequisites](data-plane.md#prerequisites) and
[Sandbox Gateway and mTLS](../operate/security/sandbox-gateway.md).

</Prerequisite>
<Prerequisite title="An OpenSSH key pair on your machine" command="ssh-keygen -lf ~/.ssh/id_ed25519.pub">

For example `~/.ssh/id_ed25519`. Create one with `ssh-keygen -t ed25519`.

</Prerequisite>
<Prerequisite title="Permission to edit the Workspace" command="kubectl -n <namespace> auth can-i patch workspaces.workspaces.rc.ayaka.io" />
</Prerequisites>

## How SSH sessions behave

| Topic | Behavior |
| --- | --- |
| User name | The SSH user name selects the <RcWorkspace />: `<workspace>.<namespace>`, or `<anything>@<workspace>.<namespace>`. Both parts must be DNS-1123 labels. The part before `@` does not choose a <TechLinux /> user. |
| Linux user | Sessions run as the user that `rc-kube` runs as, the Workspace user (UID `1000` in the rc <RcRunnerImage>runner images</RcRunnerImage>), with home `/home/agent`. |
| Working directory | `/workspace` |
| Interactive shell | `/bin/bash -l` when the image has `/bin/bash`, else `/bin/sh`. |
| Remote commands | `ssh host CMD` runs `CMD` with the login shell, `$SHELL -c CMD`, like `sshd`. Without a usable `SHELL`, it uses the interactive shell. |
| Supported | Shells with a PTY, remote commands, SFTP (so `sftp` and modern `scp` work), local port forwarding (`ssh -L`), keepalives, and environment variables the client sends. |
| Not supported | Remote port forwarding (`ssh -R`), agent forwarding (`ssh -A`), and X11 forwarding. The gateway rejects them. |
| Processes | Every session is a process of the `rc-kube` supervisor. It shows in `rcctl ps` and counts as Workspace activity, so it delays idle suspension. |

The gateway never starts a suspended Workspace. Behavior that SSH shares with
the other <RcDatad /> clients is in
[How datad behaves](data-plane.md#how-the-data-plane-behaves).

Sources: [`internal/datad/gateway/ssh.go`](../../../../../internal/datad/gateway/ssh.go),
[`internal/datad/sshserver/session.go`](../../../../../internal/datad/sshserver/session.go),
and [`internal/datad/sshserver/server.go`](../../../../../internal/datad/sshserver/server.go).

## Enable SSH on a Workspace

1. Add your public key to the <RcWorkspace />. Setting `spec.dataPlane.ssh` also
   turns on `spec.dataPlane.enabled` and `spec.dataPlane.ssh.enabled`, which
   both default to `true`:

   ```sh
   KEY=$(cat ~/.ssh/id_ed25519.pub)
   kubectl -n development patch workspace dev --type merge -p "$(cat <<EOF
   {"spec":{"dataPlane":{"ssh":{"authorizedKeys":["$KEY"]}}}}
   EOF
   )"
   ```

   The same in a manifest:

   ```yaml
   spec:
     dataPlane:
       enabled: true
       ssh:
         enabled: true
         authorizedKeys:
           - ssh-ed25519 AAAA... user@example.com
   ```

2. Wait for the Workspace to become `Ready`:

   ```sh
   kubectl -n development wait workspace/dev --for=condition=Ready --timeout=5m
   ```

### Keep keys in a Secret

For a team, or for keys that change often, keep `authorized_keys` lines in a <KubernetesSecret />
and reference it. The gateway reads the Secret on every login, so a new
key works at once:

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

`authorizedKeys` holds at most 64 keys. You can use both fields together. A
missing Secret is skipped, not an error.

::: warning Password login
The gateway accepts only public keys by default. An operator can allow the
Workspace access token as an SSH password with the gateway flag
`--ssh-allow-password-auth`. Keep it off unless a client cannot use keys.
:::

## Connect

The examples use `ssh.example.com` for the gateway's SSH address, the <RcWorkspace />
`dev`, and the <KubernetesNamespace>namespace</KubernetesNamespace> `development`.

### Plain SSH port

With `dataPlaneGateway.sshListen: ":2222"`:

```sh
ssh -p 2222 dev.development@ssh.example.com
```

Add a host entry to `~/.ssh/config` so tools can use a short name:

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

### One TLS port for SSH and HTTPS

With `dataPlaneGateway.unifiedTlsListen: ":443"`, one port serves SSH and the
HTTP side of <RcDatad />. The gateway tells them apart in three ways:

1. A connection that starts with the SSH banner (`SSH-`) before any TLS goes
   to SSH. So a plain `ssh -p 443` works.
2. A TLS connection that offers the ALPN protocol `ssh` or `rc-ssh-v1` goes to
   SSH.
3. Any other TLS connection goes to the HTTP side of datad (`envd` and `execd`).

Use the plain form when nothing between you and the gateway inspects TLS:

```sh
ssh -p 443 dev.development@ssh.example.com
```

When a proxy or firewall only lets TLS through, wrap SSH in TLS with
`openssl s_client` and the ALPN protocol `ssh`:

```ssh-config
Host dev.rc
  HostName ssh.example.com
  User dev.development
  ProxyCommand openssl s_client -quiet -connect %h:443 -servername %h -alpn ssh
```

Source: [`internal/datad/gateway/mux.go`](../../../../../internal/datad/gateway/mux.go)
(`UnifiedTLSServer`).

::: info There is no `rcctl ssh`
`rcctl` has no SSH or proxy command. Use OpenSSH (or any SSH client) against
the gateway as shown above.
:::

## Expose the SSH listener

These values are for the cluster operator. All gateway values are in
[Helm Chart](../../configuration/helm.md#data-plane-gateway).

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

- `unifiedTlsListen` also needs `--ssh-tls-cert-file` and `--ssh-tls-key-file`
  in `extraArgs`. The gateway does not start without them.
- Without `--ssh-host-key-file`, the gateway makes a new Ed25519 host key every
  time it starts, and each replica has its own. Clients then see a changed host
  key. Give every replica the same key from a <KubernetesSecret />, as above.
- `--ssh-wait-ready-timeout` holds a login while a <RcWorkspace /> that is already
  starting becomes Ready, instead of rejecting it at once.

## Troubleshooting

| Symptom | Likely cause | Fix |
| --- | --- | --- |
| `Permission denied (publickey)` | The key is not in `authorizedKeys` or the referenced <KubernetesSecret />, SSH is not enabled, or the user name is wrong. | Check `spec.dataPlane.ssh` and use `<workspace>.<namespace>` as the user name. |
| The key is accepted, then `channel 0: open failed: connect failed: workspace is not ready for ssh` | The <RcWorkspace /> is suspended, starting, or its <KubernetesPod /> is not Ready. | Start it with `rcctl workspace start`, or ask the operator to set `--ssh-wait-ready-timeout`. |
| `open failed: connect failed: failed to connect to workspace ssh runtime` | The gateway could not reach the Pod over mTLS. | Check the SPIFFE setup and `dataPlane.gatewaySPIFFEID`. See [Sandbox Gateway and mTLS](../operate/security/sandbox-gateway.md#troubleshooting). |
| `WARNING: REMOTE HOST IDENTIFICATION HAS CHANGED` | The gateway restarted, or you hit another replica, without a fixed host key. | Set `--ssh-host-key-file` on the gateway, then update `known_hosts`. |
| `ssh -R` or `ssh -A` fails | The gateway rejects remote forwarding and agent forwarding. | Use `ssh -L`, or copy what you need with `scp`. |
| `scp` or `sftp` fails | Old `scp` without SFTP mode, or a firewall drops long transfers. | Use `scp -s` or `sftp`. Large transfers may be throttled by the gateway flag `--bandwidth-limit-mbps`. |
| Commands miss tools that your interactive shell finds | Remote commands use `$SHELL -c` and do not read interactive startup files. | Put `PATH` changes in a file your login shell reads, or use an [Environment](../environments/README.md). |

The gateway's SSH metrics (`rc.datad.connections` with
`network.protocol.name=ssh`, and `rc.datad.ssh.channel.active`) are listed in
[Observability](../operate/observability.md).

## Next steps

- [Prerequisites](data-plane.md): the datad checklist, and the access token.
- [Connect with the E2B SDK](e2b.md) and [Connect with the OpenSandbox SDK](opensandbox.md).
- [Sandbox Gateway and mTLS](../operate/security/sandbox-gateway.md): gateway flags and SPIFFE setup.
