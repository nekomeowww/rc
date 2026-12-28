# Sandbox Gateway & SPIFFE mTLS

rc's <RcDatad /> is the sandbox data plane, letting external callers read/write files, execute processes, and open <TechSSH /> sessions in a <RcWorkspace /> without holding a <Kubernetes /> credential or calling <KubernetesPod /> exec. The <RcSandboxGateway /> (`rc-data-plane-gateway`) is the single public entry point for <TechE2B /> SDKs (`envd`), <TechOpenSandbox /> SDKs (`execd`), OpenSSH clients, and external orchestrators.

If you only interact through [`rcctl`](../../cli/README.md), you do not need the gateway (`rcctl` uses the Kubernetes API protected by RBAC). For client usage, see [SSH](../../connect/ssh.md), [E2B SDK](../../connect/e2b.md), and [OpenSandbox SDK](../../connect/opensandbox.md).

## How a request is authenticated {#how-a-request-is-authenticated}

Every request traverses two independently authenticated hops:

| Hop | Verification | Mechanism |
| --- | --- | --- |
| Caller → gateway | Caller is authorized to access this <RcWorkspace />. | Per-Workspace access token, <TechE2B /> signed file URL, or <TechSSH>OpenSSH</TechSSH> public key (plus optional external gRPC auth service). |
| Gateway → <RcWorkspacePod /> | Mutual workload identity. | TLS 1.3 mTLS using SPIFFE X.509 SVIDs. |

```mermaid
sequenceDiagram
  participant C as Client (SDK or SSH)
  participant G as Sandbox Gateway
  participant K as Kubernetes API
  participant W as Workspace Pod (rc-kube)
  C->>G: Request with the access token or an SSH key
  G->>K: Read the token Secret or the authorized keys
  G->>G: Compare in constant time
  G->>W: TLS 1.3 mutual TLS with SPIFFE SVIDs
  Note over G,W: Each side checks the other's SPIFFE ID
  W-->>G: Response
  G-->>C: Response
```

**Caller to gateway:** Each Workspace holds a unique access token (at least 32 bytes) in its token <KubernetesSecret />. The gateway reads that Secret on every request and validates it in constant time ([`internal/datad/gateway/gateway.go`](../../../../../../internal/datad/gateway/gateway.go)):

- **`envd`:** `X-Access-Token` header, or an E2B signed `/files` URL carrying `signature` and `signature_expiration` query parameters.
- **`execd`:** `X-EXECD-ACCESS-TOKEN` header or `Authorization: Bearer <token>`.
- **SSH:** Public key listed in `spec.dataPlane.ssh.authorizedKeys` or `authorizedKeysSecretRefs`. Password authentication using the access token is disabled unless `--ssh-allow-password-auth` is passed.

Because the gateway reads the Secret per request, token rotation takes effect immediately. The token is never written into the Pod spec, keeping it invisible to the Workspace runtime.

**Gateway to Workspace:** A datad-enabled Workspace listens on its <KubernetesPod /> IP exclusively for TLS 1.3 clients presenting `dataPlane.gatewaySPIFFEID` ([rc-manager-config](../../../reference/manager-config.md#dataplane)). In turn, the gateway requires the server certificate to present exactly `spiffe://<trust-domain>/ns/<namespace>/ws/<name>` ([`pkg/pki/zerotrust/providerspiffe/tls.go`](../../../../../../pkg/pki/zerotrust/providerspiffe/tls.go)). Neither CAs nor TLS private keys live in <Kubernetes /> Secrets—SPIRE (or another SPIFFE issuer) rotates short-lived SVIDs directly into each Pod.

## Endpoints and ports {#endpoints-and-ports}

Inside the <RcWorkspacePod />, <RcKube /> serves all data-plane protocols directly—no extra sidecar or <RcRunnerImage>runner image</RcRunnerImage> changes are needed on <TechLinux />.

| Protocol | Gateway route | Pod port | Enabled by |
| --- | --- | --- | --- |
| <TechOpenSandbox /> `execd` | `/namespaces/<namespace>/workspaces/<name>/execd` | `44772` | `spec.dataPlane.enabled: true` |
| <TechE2B /> `envd` | `/namespaces/<namespace>/workspaces/<name>/envd`, and any other path under `/namespaces/<namespace>/workspaces/<name>/` | `49983` | `spec.dataPlane.enabled: true` |
| <TechSSH /> | Gateway SSH listener; username `<workspace>.<namespace>` or `<user>@<workspace>.<namespace>` | `2222` | `spec.dataPlane.ssh.enabled: true` + authorized keys |

The gateway also exposes `/healthz` and `/readyz`. Port constants: [`pkg/execd/types.go`](../../../../../../pkg/execd/types.go), [`pkg/envd/types.go`](../../../../../../pkg/envd/types.go), [`pkg/sshproto/sshproto.go`](../../../../../../pkg/sshproto/sshproto.go).

## How the gateway treats Workspace state {#how-the-gateway-treats-workspace-state}

HTTP status codes per <RcWorkspace /> state and idle-timeout accounting live in [How datad behaves](../../connect/data-plane.md#how-the-data-plane-behaves). Two operator caveats:

- **No auto-wake:** The gateway never wakes a suspended Workspace. To wait on a Workspace that is already starting, set `--ssh-wait-ready-timeout` (for example `30s`) to hold the connection until the <KubernetesPod /> is `Ready`.
- **Ephemeral processes:** datad processes are not <RcWorkspaceExec>WorkspaceExecs</RcWorkspaceExec> and do not survive runtime Pod replacement.

## Choose a SPIFFE delivery mode {#choose-a-spiffe-delivery-mode}

Both the gateway and each <RcWorkspacePod /> require an X.509 SVID, delivered via one of two modes:

| Mode | Mechanism | `runc` | <TechGvisor /> | <TechKata>Kata</TechKata> | Requirements |
| --- | --- | :---: | :---: | :---: | --- |
| Pod certificate | kubelet requests a certificate via `PodCertificateRequest` and projects it into the Pod as files. | Yes | Yes | Yes | <Kubernetes /> `>= 1.37` (or `PodCertificateRequest` + `ClusterTrustBundle` feature gates) and a signer such as `spiffe.io/spire` |
| <KubernetesCSI /> socket | `csi.spiffe.io` driver mounts the SPIRE agent Workload API socket into the Pod. | Yes | Yes | No | SPIRE + `csi.spiffe.io` CSI driver |

Use Pod certificates on every cluster running Kata: host Unix sockets cannot cross `virtio-fs` into a Kata microVM, so the Kata preset permits Pod certificates only.

The manager selects the Workspace mode from `dataPlane.podCertificateSigner`: non-empty projects a Pod certificate; empty mounts the CSI socket.

## Set up the gateway {#set-up-the-gateway}

### 1. Install SPIRE and register identities {#_1-install-spire-and-register-identities}

Register two `ClusterSPIFFEID` entries:

- **Gateway:** `spiffe://<trust-domain>/ns/<namespace>/sa/<service account>`
- **datad <RcWorkspacePod>Workspace Pods</RcWorkspacePod>** (labeled `workspaces.rc.ayaka.io/data-plane: "true"`): `spiffe://<trust-domain>/ns/<namespace>/ws/<pod name>`

With `spire.enabled: true` and `dataPlaneGateway.enabled: true`, the rc Helm chart deploys SPIRE and renders both `ClusterSPIFFEID` resources automatically ([`templates/spire-clusterspiffeids.yaml`](../../../../../../charts/rc/templates/spire-clusterspiffeids.yaml)). For <TechKata>Kata</TechKata>, also set `dataPlaneGateway.spiffe.pcrSigner.enabled: true` to deploy the SPIRE `PodCertificateRequest` signer (full example: [`values-baremetal-full-stack.yaml`](../../../../../../charts/rc/examples/values-baremetal-full-stack.yaml)).

<details>
<summary>Install SPIRE and the registrations yourself</summary>

```sh
helm upgrade --install --create-namespace -n spire-system spire-crds spire-crds \
  --repo https://spiffe.github.io/helm-charts-hardened/
helm upgrade --install -n spire-system spire spire \
  --repo https://spiffe.github.io/helm-charts-hardened/ \
  --set global.spire.clusterName=example-cluster \
  --set global.spire.trustDomain=cluster.example.com
```

```yaml
apiVersion: spire.spiffe.io/v1alpha1
kind: ClusterSPIFFEID
metadata:
  name: rc-data-plane-gateway
spec:
  spiffeIDTemplate: "spiffe://{{ .TrustDomain }}/ns/{{ .PodMeta.Namespace }}/sa/{{ .PodSpec.ServiceAccountName }}"
  namespaceSelector:
    matchLabels:
      kubernetes.io/metadata.name: rc-system
  podSelector:
    matchLabels:
      app.kubernetes.io/component: data-plane-gateway
---
apiVersion: spire.spiffe.io/v1alpha1
kind: ClusterSPIFFEID
metadata:
  name: rc-workspace-data-plane
spec:
  spiffeIDTemplate: "spiffe://{{ .TrustDomain }}/ns/{{ .PodMeta.Namespace }}/ws/{{ .PodMeta.Name }}"
  podSelector:
    matchLabels:
      workspaces.rc.ayaka.io/data-plane: "true"
```

Match the gateway `podSelector` to your gateway Pod labels.

</details>

### 2. Configure the manager and the gateway {#_2-configure-the-manager-and-the-gateway}

Pod certificate mode (supported on all runtimes):

```yaml
managerConfig:
  config:
    dataPlane:
      gatewaySPIFFEID: spiffe://cluster.example.com/ns/rc-system/sa/rc-data-plane-gateway
      podCertificateSigner: spiffe.io/spire

dataPlaneGateway:
  enabled: true
  spiffe:
    mode: podCertificate
    trustDomain: cluster.example.com
    podCertificateSigner: spiffe.io/spire
```

CSI socket mode (clusters without Kata):

```yaml
managerConfig:
  config:
    dataPlane:
      gatewaySPIFFEID: spiffe://cluster.example.com/ns/rc-system/sa/rc-data-plane-gateway

dataPlaneGateway:
  enabled: true
  spiffe:
    mode: csi
    trustDomain: cluster.example.com
```

> [!IMPORTANT]
> `gatewaySPIFFEID` must match the gateway's actual identity (with chart defaults and release name `rc`, the <KubernetesServiceAccount /> is `rc-data-plane-gateway`). Any datad-enabled Workspace fails while `gatewaySPIFFEID` is empty.

> [!IMPORTANT]
> `dataPlaneGateway.spiffe.mode` defaults to `csi`. Always switch it to `podCertificate` whenever `managerConfig.config.dataPlane.podCertificateSigner` is set so the gateway and <RcWorkspace>Workspaces</RcWorkspace> use the same delivery mode.

Full chart values: [Helm Chart](../../../configuration/helm.md#data-plane-gateway).

### 3. Turn on datad for a Workspace {#_3-enable-the-data-plane-on-a-workspace}

Enable `spec.dataPlane` on target <RcWorkspace>Workspaces</RcWorkspace> and retrieve the generated access token as described in [Turn on datad for a Workspace](../../connect/data-plane.md#enable-the-data-plane-on-a-workspace) and [Read the access token](../../connect/data-plane.md#read-the-access-token).

### 4. Expose the gateway with TLS {#_4-expose-the-gateway-with-tls}

Place the gateway behind a single HTTPS endpoint—Ingress, Gateway API route, load balancer, or tunnel (for example `https://dataplane.example.com`). Wildcard DNS and per-<RcWorkspace /> Ingress objects are not required.

> [!WARNING]
> `--listen` serves plaintext HTTP/1.1 and h2c. Always terminate TLS in front of the gateway, or supply `--tls-cert-file` and `--tls-key-file`, so access tokens never cross the network unencrypted.

## Gateway flags {#gateway-flags}

The gateway runs as the `data-plane-gateway` subcommand of the manager image; the Helm chart configures listener and SPIFFE flags automatically. Source: [`internal/datad/gateway/options.go`](../../../../../../internal/datad/gateway/options.go).

| Flag | Default | Description |
| --- | --- | --- |
| `--listen` | `:8080` | HTTP listener for `envd` and `execd`. |
| `--tls-cert-file`, `--tls-key-file` | `""` | Serve TLS directly on `--listen`. |
| `--cors-allowed-origins` | `""` | Comma-separated CORS origins for HTTP endpoints. |
| `--ip-rate-limit-rps`, `--ip-rate-limit-burst` | `0`, `40` | Per-client-IP rate limit (`0` disables). |
| `--bandwidth-limit-mbps` | `0` | Per-stream bandwidth cap in MB/s (`0` disables). |
| `--ssh-listen` | `""` | SSH listener address (e.g., `:2222`). |
| `--unified-tls-listen` | `""` | Single TLS port multiplexing SSH and HTTPS (e.g., `:443`), using `--ssh-tls-cert-file` and `--ssh-tls-key-file`. |
| `--ssh-host-key-file` | `""` | SSH host key path; empty generates a fresh Ed25519 key on every start. |
| `--ssh-allow-password-auth` | `false` | Permit SSH password login with the Workspace access token. |
| `--ssh-wait-ready-timeout` | `0` | Maximum wait for a starting Workspace to become `Ready`. |
| `--auth-grpc-target` | `""` | External `DataPlaneAuthService` ([`auth.proto`](../../../../../../apis/proto/datad/auth/v1alpha1/auth.proto)) for SSH, `execd`, and E2B auth/routing. |
| `--auth-grpc-ca-file`, `--auth-grpc-spiffe-id`, `--auth-grpc-insecure` | `""`, `""`, `false` | Auth service transport: CA file, SPIFFE mTLS, or explicit plaintext. |
| `--auth-grpc-timeout`, `--auth-grpc-cache-ttl` | built-in, `5s` | Per-call timeout and positive-decision cache TTL for external auth. |
| `--spiffe-socket` | `$SPIFFE_ENDPOINT_SOCKET`, else `unix:///spiffe-workload-api/spire-agent.sock` | SPIFFE Workload API socket (CSI mode). |
| `--spiffe-credential-dir` | `""` | Directory holding projected SPIFFE files (Pod certificate mode); takes precedence over `--spiffe-socket`. |
| `--spiffe-trust-domain` | `""` | Trust domain of Workspace Pods (required). |
| `--execd-upstream-port`, `--upstream-port`, `--ssh-upstream-port` | `44772`, `49983`, `2222` | Upstream `execd`, `envd`, and SSH ports on Workspace Pods. |

## What the gateway can access {#what-the-gateway-can-access}

The chart binds the gateway <KubernetesServiceAccount /> to a ClusterRole with `get`, `list`, and `watch` on <RcWorkspace>Workspaces</RcWorkspace>, <KubernetesPod>Pods</KubernetesPod>, and <KubernetesSecret>Secrets</KubernetesSecret> across all <KubernetesNamespace>namespaces</KubernetesNamespace> (required to read access tokens and authorized SSH keys). Treat the gateway as a high-sensitivity component: restrict write permissions on its <KubernetesDeployment /> and never reuse its ServiceAccount.

## Verify {#verify}

```sh
kubectl -n example-team wait workspace/example --for=condition=Ready --timeout=5m
kubectl -n example-team get workspace example -o jsonpath='{.status.dataPlane.accessTokenSecretName}'
curl -fsS https://dataplane.example.com/healthz
```

Then connect with [SSH](../../connect/ssh.md), [E2B SDK](../../connect/e2b.md), or [OpenSandbox SDK](../../connect/opensandbox.md).

## Troubleshooting {#troubleshooting}

| Symptom | Likely cause | Fix |
| --- | --- | --- |
| <TechKata>Kata</TechKata> <KubernetesPod /> cannot reach `spire-agent.sock` | <KubernetesCSI /> Unix socket cannot cross the microVM boundary. | Switch to Pod certificates: set `dataPlane.podCertificateSigner` and `dataPlaneGateway.spiffe.mode: podCertificate`. |
| mTLS handshake fails with unexpected SPIFFE ID | `dataPlane.gatewaySPIFFEID` does not match the gateway's issued SVID. | Reconcile trust domain, namespace, and ServiceAccount against the `ClusterSPIFFEID`. |
| `503 Service Unavailable` | <RcWorkspace /> is suspended or not `Ready`. | Start the Workspace first; the gateway never auto-starts Workspaces. |
| `404 Not Found` | Workspace does not exist or datad is disabled. | Verify namespace, name, and `spec.dataPlane.enabled`. |
| `401 Unauthorized` | Access token header missing or mismatched. | Pass the token stored in `status.dataPlane.accessTokenSecretName`. |
| `502 Bad Gateway` | Gateway has no SPIFFE source or Workspace lacks a SPIFFE ID. | Check `--spiffe-trust-domain` and the gateway's SPIFFE volume mount. |

Monitor gateway health via `rc.datad.*` metrics in [Observability](../observability.md).

## See also {#see-also}

- [Security Model](README.md)
- [E2B `envd` compatibility design](../../../../../design/e2b-envd-compatibility.md)
- [rc-manager-config: `dataPlane`](../../../reference/manager-config.md#dataplane)
- [Helm Chart: Sandbox Gateway](../../../configuration/helm.md#data-plane-gateway)
