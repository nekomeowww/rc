# Connect with SSH

Open a <RcWorkspace /> in <TechVSCode>VS Code</TechVSCode> Remote - SSH, JetBrains Gateway, or your local terminal, transfer files with `scp` and `sftp`, or forward local ports—without distributing a kubeconfig or exposing the <RcWorkspacePod /> directly.

Every SSH connection travels through <RcDatad />: your client connects to the <RcSandboxGateway /> (`rc-data-plane-gateway`), which verifies your public key and forwards the session over mTLS to the SSH server inside <RcKube /> (see [How datad works](data-plane.md#how-the-data-plane-works) for the full path).

::: tip SSH or `rcctl`?
If you already have a kubeconfig, `rcctl exec -it NAME -- bash` opens a shell with zero extra setup. Reach for SSH when a tool requires a standard SSH host—such as VS Code Remote - SSH, JetBrains Gateway, `rsync`, or `scp`—or when a client should not hold <Kubernetes /> credentials.
:::

## Prerequisites {#prerequisites}

Replace `<namespace>` and `ssh.example.com` with your own values. Use port `443` instead of `2222` if your gateway uses `unifiedTlsListen`.

<Prerequisites check="kubectl -n rc-system get svc rc-data-plane-gateway -o jsonpath='{.spec.ports[*].name}'
nc -vz ssh.example.com 2222
ssh-keygen -lf ~/.ssh/id_ed25519.pub
kubectl -n <namespace> auth can-i patch workspaces.workspaces.rc.ayaka.io">
<Prerequisite title="The gateway has an SSH listener" command="kubectl -n rc-system get svc rc-data-plane-gateway -o jsonpath='{.spec.ports[*].name}'">

Output includes `ssh` or `unified-tls`. A cluster operator enables this via `dataPlaneGateway.sshListen: ":2222"` (dedicated SSH port) or `dataPlaneGateway.unifiedTlsListen: ":443"` (shared TLS port for SSH and HTTPS; see [Expose the SSH listener](#expose-the-ssh-listener)).

</Prerequisite>
<Prerequisite title="You can reach the SSH address" command="nc -vz ssh.example.com 2222" />
<Prerequisite title="SPIFFE mTLS between the gateway and Workspace Pods works">

Confirm the cluster checks in <RcDatad /> [Prerequisites](data-plane.md#prerequisites) and [Sandbox Gateway and mTLS](../operate/security/sandbox-gateway.md).

</Prerequisite>
<Prerequisite title="An OpenSSH key pair on your machine" command="ssh-keygen -lf ~/.ssh/id_ed25519.pub">

For example `~/.ssh/id_ed25519`. Generate one with `ssh-keygen -t ed25519` if needed.

</Prerequisite>
<Prerequisite title="Permission to edit the Workspace" command="kubectl -n <namespace> auth can-i patch workspaces.workspaces.rc.ayaka.io" />
</Prerequisites>

## How SSH sessions behave {#how-ssh-sessions-behave}

| Topic | Behavior |
| --- | --- |
| User name | Selects the target <RcWorkspace />: `<workspace>.<namespace>` or `<anything>@<workspace>.<namespace>`. Both labels must be valid DNS-1123 names. The prefix before `@` does not pick a <TechLinux /> user. |
| Linux user | Runs as the `rc-kube` user—the Workspace user (UID `1000` in rc <RcRunnerImage>runner images</RcRunnerImage>), with home `/home/agent`. |
| Working directory | `/workspace` |
| Interactive shell | `/bin/bash -l` if `/bin/bash` exists in the image, otherwise `/bin/sh`. |
| Remote commands | `ssh host CMD` executes `$SHELL -c CMD` like `sshd`, falling back to the interactive shell if `SHELL` is unavailable. |
| Supported | PTY shells, remote commands, SFTP (enabling `sftp` and modern `scp`), local port forwarding (`ssh -L`), keepalives, and client environment variables. |
| Not supported | Remote port forwarding (`ssh -R`), agent forwarding (`ssh -A`), and X11 forwarding—rejected by the gateway. |
| Processes | Each session runs as a supervised `rc-kube` process, appears in `rcctl ps`, and counts as Workspace activity (delaying idle suspension). |

The gateway never auto-starts a suspended Workspace; shared <RcDatad /> behaviors such as status codes and activity rules are covered in [How datad behaves](data-plane.md#how-the-data-plane-behaves).

Sources: [`internal/datad/gateway/ssh.go`](../../../../../internal/datad/gateway/ssh.go), [`internal/datad/sshserver/session.go`](../../../../../internal/datad/sshserver/session.go), and [`internal/datad/sshserver/server.go`](../../../../../internal/datad/sshserver/server.go).

## Enable SSH on a Workspace {#enable-ssh-on-a-workspace}

1. Add your public key to the <RcWorkspace />. Configuring `spec.dataPlane.ssh` enables both `spec.dataPlane.enabled` and `spec.dataPlane.ssh.enabled` by default:

   ```sh
   KEY=$(cat ~/.ssh/id_ed25519.pub)
   kubectl -n development patch workspace dev --type merge -p "$(cat <<EOF
   {"spec":{"dataPlane":{"ssh":{"authorizedKeys":["$KEY"]}}}}
   EOF
   )"
   ```

   Or declare it in a manifest:

   ```yaml
   spec:
     dataPlane:
       enabled: true
       ssh:
         enabled: true
         authorizedKeys:
           - ssh-ed25519 AAAA... user@example.com
   ```

2. Wait for the Workspace to report `Ready`:

   ```sh
   kubectl -n development wait workspace/dev --for=condition=Ready --timeout=5m
   ```

### Keep keys in a Secret {#keep-keys-in-a-secret}

For teams or frequently rotated keys, store `authorized_keys` lines in a <KubernetesSecret /> and reference it from the Workspace. The gateway reads the Secret on every login, so updates apply immediately:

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

`authorizedKeys` holds up to 64 inline keys and can be combined with `authorizedKeysSecretRefs`. Missing Secrets are skipped rather than treated as an error.

::: warning Password login
The gateway accepts public keys only by default. An operator can permit the Workspace access token as an SSH password via `--ssh-allow-password-auth`; leave it disabled unless a client cannot use keys.
:::

## Connect {#connect}

The examples below target the <RcWorkspace /> `dev` in the `development` <KubernetesNamespace>namespace</KubernetesNamespace> through `ssh.example.com`.

### Plain SSH port {#plain-ssh-port}

With `dataPlaneGateway.sshListen: ":2222"`:

```sh
ssh -p 2222 dev.development@ssh.example.com
```

Add an entry to `~/.ssh/config` so editors and CLI tools can use a short host alias:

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

### One TLS port for SSH and HTTPS {#one-tls-port-for-ssh-and-https}

With `dataPlaneGateway.unifiedTlsListen: ":443"`, a single port serves both SSH and the HTTP side of <RcDatad />. The gateway routes incoming connections in three steps:

1. Connections starting with the raw SSH banner (`SSH-`) go directly to SSH, so plain `ssh -p 443` works out of the box.
2. TLS connections advertising ALPN `ssh` or `rc-ssh-v1` go to SSH.
3. All other TLS connections go to the HTTP data plane (`envd` and `execd`).

When nothing along the path requires TLS wrapping, connect directly:

```sh
ssh -p 443 dev.development@ssh.example.com
```

When a proxy or firewall permits only TLS traffic, tunnel SSH over TLS with `openssl s_client` and ALPN `ssh`:

```ssh-config
Host dev.rc
  HostName ssh.example.com
  User dev.development
  ProxyCommand openssl s_client -quiet -connect %h:443 -servername %h -alpn ssh
```

Source: [`internal/datad/gateway/mux.go`](../../../../../internal/datad/gateway/mux.go) (`UnifiedTLSServer`).

::: info No `rcctl ssh` subcommand
`rcctl` does not include an SSH or proxy subcommand—connect with OpenSSH or any standard SSH client directly against the gateway.
:::

## Expose the SSH listener {#expose-the-ssh-listener}

Cluster operators configure the SSH listener in the <TechHelm /> values (full options in the [Helm Chart reference](../../configuration/helm.md#data-plane-gateway)):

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

Key flags to plan for:

- `unifiedTlsListen` requires `--ssh-tls-cert-file` and `--ssh-tls-key-file` in `extraArgs`; the gateway refuses to start without them.
- Without `--ssh-host-key-file`, each replica generates a fresh Ed25519 host key on startup, triggering host-key mismatch warnings for clients. Mount one shared key from a <KubernetesSecret /> across all replicas.
- `--ssh-wait-ready-timeout` holds incoming logins briefly while a starting <RcWorkspace /> becomes `Ready`, instead of rejecting them immediately.

## Troubleshooting {#troubleshooting}

| Symptom | Likely cause | Fix |
| --- | --- | --- |
| `Permission denied (publickey)` | Public key missing from `authorizedKeys` or referenced <KubernetesSecret />, SSH disabled, or wrong user name. | Check `spec.dataPlane.ssh` and confirm the user name is `<workspace>.<namespace>`. |
| Key accepted, then `channel 0: open failed: connect failed: workspace is not ready for ssh` | The <RcWorkspace /> is suspended, still starting, or its <KubernetesPod /> is not `Ready`. | Start it with `rcctl workspace start`, or ask your operator to set `--ssh-wait-ready-timeout`. |
| `open failed: connect failed: failed to connect to workspace ssh runtime` | The gateway cannot reach the Pod over mTLS. | Check SPIFFE registration and `dataPlane.gatewaySPIFFEID` ([Sandbox Gateway troubleshooting](../operate/security/sandbox-gateway.md#troubleshooting)). |
| `WARNING: REMOTE HOST IDENTIFICATION HAS CHANGED` | The gateway restarted or routed to another replica without a pinned host key. | Configure `--ssh-host-key-file` on the gateway, then refresh `known_hosts`. |
| `ssh -R` or `ssh -A` fails | Remote port forwarding and agent forwarding are rejected by the gateway. | Use `ssh -L` or copy files with `scp`. |
| `scp` or `sftp` fails | Legacy `scp` without SFTP mode, or a firewall interrupting long transfers. | Use `scp -s` or `sftp`. Large transfers may also be rate-limited by `--bandwidth-limit-mbps`. |
| Remote commands miss tools available in interactive shells | Non-interactive commands run via `$SHELL -c` and skip interactive startup files. | Export `PATH` in a login shell profile, or install tools through an [Environment](../environments/README.md). |

Gateway SSH metrics (`rc.datad.connections` with `network.protocol.name=ssh`, and `rc.datad.ssh.channel.active`) are documented in [Observability](../operate/observability.md).

## Next steps {#next-steps}

- [datad Prerequisites](data-plane.md): cluster checklist and access token setup.
- [Connect with the E2B SDK](e2b.md) and [Connect with the OpenSandbox SDK](opensandbox.md).
- [Sandbox Gateway and mTLS](../operate/security/sandbox-gateway.md): gateway flags and SPIFFE setup.
