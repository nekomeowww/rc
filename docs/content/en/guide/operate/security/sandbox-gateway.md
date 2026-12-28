# Sandbox Gateway & SPIFFE mTLS

This page explains how the Sandbox Gateway authenticates callers and <RcWorkspace>Workspaces</RcWorkspace>, and how to set it up with SPIFFE mutual TLS.

rc's <RcDatad /> is the data plane of sandboxes. It lets clients outside the cluster use a Workspace without a <Kubernetes /> credential or <KubernetesPod /> exec. A client can read and write files, run processes, or open <TechSSH />. The <RcSandboxGateway /> (`rc-data-plane-gateway`) is the public part of datad and the single entry point for those clients: <TechE2B /> SDKs (`envd`), <TechOpenSandbox /> SDKs (`execd`), OpenSSH, or an orchestrator in a serverless runtime.

If you only use [`rcctl`](../../cli/README.md), you do not need the gateway: `rcctl` talks to the Kubernetes API and Kubernetes RBAC protects it. For client setup, see [SSH](../../connect/ssh.md), [E2B SDK](../../connect/e2b.md), and [OpenSandbox SDK](../../connect/opensandbox.md).

## How a request is authenticated

A request crosses two hops, and each hop has its own check.

| Hop | Who proves what | How |
| --- | --- | --- |
| Caller to gateway | The caller proves it may use this <RcWorkspace />. | A per-Workspace access token, an <TechE2B /> signed file URL, or an <TechSSH>OpenSSH</TechSSH> public key. Optionally an external auth service. |
| Gateway to <RcWorkspacePod /> | Each side proves its identity. | TLS 1.3 mutual TLS with SPIFFE X.509 SVIDs. |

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

**Caller to gateway.** Each Workspace has one access token of at least 32 bytes. The gateway reads it from the Workspace's token <KubernetesSecret /> on each request and compares it in constant time ([`internal/datad/gateway/gateway.go`](../../../../../../internal/datad/gateway/gateway.go)):

- `envd` requests send `X-Access-Token`, or use an E2B signed `/files` URL with `signature` and `signature_expiration` query parameters.
- `execd` requests send `X-EXECD-ACCESS-TOKEN` or `Authorization: Bearer <token>`.
- SSH clients authenticate with a public key listed in `spec.dataPlane.ssh.authorizedKeys` or `authorizedKeysSecretRefs`. Password login with the access token is off unless the gateway runs with `--ssh-allow-password-auth`.

Because the gateway reads the Secret each time, a rotated token takes effect at once. The token is never written into the Pod spec, so the Workspace runtime never knows it.

**Gateway to Workspace.** A Workspace with datad enabled listens on its <KubernetesPod /> IP only for TLS 1.3 clients that present the gateway's SPIFFE ID (`dataPlane.gatewaySPIFFEID` in [rc-manager-config](../../../reference/manager-config.md#dataplane)). The gateway in turn checks that the server presents exactly `spiffe://<trust-domain>/ns/<namespace>/ws/<name>` for the Workspace it routes to ([`pkg/pki/zerotrust/providerspiffe/tls.go`](../../../../../../pkg/pki/zerotrust/providerspiffe/tls.go)). No CA or TLS private key is stored in a <Kubernetes /> Secret: SPIRE (or another SPIFFE issuer) delivers short-lived certificates to each Pod.

## Endpoints and ports

`rc-kube` serves every endpoint inside the <RcWorkspacePod />. There is no sidecar and no change to the <RcRunnerImage>runner image</RcRunnerImage>, because the controller injects `rc-kube` into <TechLinux /> <KubernetesPod>Pods</KubernetesPod>.

| Protocol | Gateway route | Pod port | Enabled by |
| --- | --- | --- | --- |
| <TechOpenSandbox /> `execd` | `/namespaces/<namespace>/workspaces/<name>/execd` | `44772` | `spec.dataPlane.enabled: true` |
| <TechE2B /> `envd` | `/namespaces/<namespace>/workspaces/<name>/envd`, and any other path under `/namespaces/<namespace>/workspaces/<name>/` | `49983` | `spec.dataPlane.enabled: true` |
| <TechSSH /> | The gateway SSH listener. User name `<workspace>.<namespace>` or `<user>@<workspace>.<namespace>`. | `2222` | `spec.dataPlane.ssh.enabled: true` plus authorized keys |

The gateway also serves `/healthz` and `/readyz`. Port constants: [`pkg/execd/types.go`](../../../../../../pkg/execd/types.go), [`pkg/envd/types.go`](../../../../../../pkg/envd/types.go), [`pkg/sshproto/sshproto.go`](../../../../../../pkg/sshproto/sshproto.go).

## How the gateway treats Workspace state

The HTTP status for each <RcWorkspace /> state, and how datad activity counts
toward idle suspension, are in
[How datad behaves](../../connect/data-plane.md#how-the-data-plane-behaves).
Two points matter for operators:

- The gateway never starts a suspended Workspace, but it can wait for one that is already starting: set `--ssh-wait-ready-timeout` (for example `30s`) to hold a request until the <KubernetesPod /> is Ready.
- datad processes are not <RcWorkspaceExec>WorkspaceExecs</RcWorkspaceExec>, so they are lost when the runtime Pod is replaced.

## Choose a SPIFFE delivery mode

The gateway and each <RcWorkspacePod /> need an X.509 SVID. There are two ways to deliver it:

| Mode | How it works | `runc` | <TechGvisor /> | <TechKata>Kata</TechKata> | Requires |
| --- | --- | :---: | :---: | :---: | --- |
| Pod certificate | The kubelet requests a certificate through a `PodCertificateRequest` and projects it into the Pod as files. | Yes | Yes | Yes | <Kubernetes /> `>= 1.37`, or the `PodCertificateRequest` and `ClusterTrustBundle` feature gates, and a signer such as `spiffe.io/spire` |
| <KubernetesCSI /> socket | The `csi.spiffe.io` driver mounts the SPIRE agent's Workload API socket into the Pod. | Yes | Yes | No | SPIRE and the `csi.spiffe.io` CSI driver |

Use Pod certificates on any cluster that runs Kata. A Kata microVM cannot reach a Unix socket on the host through its shared file system, so the CSI socket does not work there. The Kata preset allows only the Pod certificate mode.

The manager picks the Workspace mode from `dataPlane.podCertificateSigner`: set, the Pod gets a projected Pod certificate; empty, it gets the CSI socket.

## Set up the gateway

### 1. Install SPIRE and register identities

You need two SPIRE registrations (`ClusterSPIFFEID`):

- the gateway, as `spiffe://<trust-domain>/ns/<namespace>/sa/<service account>`;
- The <RcWorkspacePod>Workspace Pods</RcWorkspacePod> with datad on, which carry the label `workspaces.rc.ayaka.io/data-plane: "true"`, as `spiffe://<trust-domain>/ns/<namespace>/ws/<pod name>`.

The simplest way is to let the rc chart do it. With `spire.enabled: true` and `dataPlaneGateway.enabled: true`, the chart installs SPIRE and renders both `ClusterSPIFFEID` objects ([`templates/spire-clusterspiffeids.yaml`](../../../../../../charts/rc/templates/spire-clusterspiffeids.yaml)). For <TechKata>Kata</TechKata>, add `dataPlaneGateway.spiffe.pcrSigner.enabled: true` to deploy a SPIRE `PodCertificateRequest` signer. [`values-baremetal-full-stack.yaml`](../../../../../../charts/rc/examples/values-baremetal-full-stack.yaml) shows the whole setup.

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

Match the gateway `podSelector` to the labels of your gateway Pods.

</details>

### 2. Configure the manager and the gateway

With Pod certificates, which work on every runtime:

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

With the CSI socket, on clusters without Kata:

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
> `gatewaySPIFFEID` must match the gateway's real identity. With the chart defaults and a release named `rc`, the gateway <KubernetesServiceAccount /> is `rc-data-plane-gateway`. A Workspace with datad enabled fails while `gatewaySPIFFEID` is empty.

> [!IMPORTANT]
> `dataPlaneGateway.spiffe.mode` defaults to `csi`. Set it to `podCertificate` whenever you set `managerConfig.config.dataPlane.podCertificateSigner`, so the gateway and the <RcWorkspace>Workspaces</RcWorkspace> use the same mode.

All gateway chart values are in [Helm Chart](../../../configuration/helm.md#data-plane-gateway).

### 3. Turn on datad for a Workspace {#_3-enable-the-data-plane-on-a-workspace}

Set `spec.dataPlane` on each <RcWorkspace /> that clients should reach, and read its
access token, as described in
[Turn on datad for a Workspace](../../connect/data-plane.md#enable-the-data-plane-on-a-workspace)
and [Read the access token](../../connect/data-plane.md#read-the-access-token).

### 4. Expose the gateway with TLS

Put the gateway behind one HTTPS endpoint: an Ingress, a Gateway API route, a load balancer, or a tunnel, for example `https://dataplane.example.com`. You do not need wildcard DNS or one Ingress per <RcWorkspace />.

> [!WARNING]
> The gateway's `--listen` port serves plain HTTP/1.1 and h2c. Terminate TLS in front of it, or pass `--tls-cert-file` and `--tls-key-file`, so tokens never cross the network in clear text.

## Gateway flags

The gateway is the `data-plane-gateway` subcommand of the manager image. The chart sets the listener and SPIFFE flags for you. Source: [`internal/datad/gateway/options.go`](../../../../../../internal/datad/gateway/options.go).

| Flag | Default | Description |
| --- | --- | --- |
| `--listen` | `:8080` | HTTP listener for `envd` and `execd`. |
| `--tls-cert-file`, `--tls-key-file` | `""` | Serve TLS on `--listen` directly. |
| `--cors-allowed-origins` | `""` | Comma-separated CORS origins for HTTP endpoints. |
| `--ip-rate-limit-rps`, `--ip-rate-limit-burst` | `0`, `40` | Per-client-IP rate limit. `0` disables it. |
| `--bandwidth-limit-mbps` | `0` | Per-stream bandwidth cap in MB/s. `0` disables it. |
| `--ssh-listen` | `""` | SSH listener, for example `:2222`. |
| `--unified-tls-listen` | `""` | One TLS port that carries both SSH and HTTPS, for example `:443`. Uses `--ssh-tls-cert-file` and `--ssh-tls-key-file`. |
| `--ssh-host-key-file` | `""` | SSH host key. Empty generates a new Ed25519 key on each start. |
| `--ssh-allow-password-auth` | `false` | Allow SSH password login with the Workspace access token. |
| `--ssh-wait-ready-timeout` | `0` | How long to wait for a starting Workspace to become Ready. |
| `--auth-grpc-target` | `""` | External auth service implementing `DataPlaneAuthService` ([`auth.proto`](../../../../../../apis/proto/datad/auth/v1alpha1/auth.proto)) for SSH, `execd`, and E2B auth and routing. |
| `--auth-grpc-ca-file`, `--auth-grpc-spiffe-id`, `--auth-grpc-insecure` | `""`, `""`, `false` | TLS to the auth service: a CA file, SPIFFE mTLS, or explicit plain text. |
| `--auth-grpc-timeout`, `--auth-grpc-cache-ttl` | built-in, `5s` | Per-call timeout and positive-decision cache for the auth service. |
| `--spiffe-socket` | `$SPIFFE_ENDPOINT_SOCKET`, else `unix:///spiffe-workload-api/spire-agent.sock` | SPIFFE Workload API socket (CSI mode). |
| `--spiffe-credential-dir` | `""` | Directory with SPIFFE files (Pod certificate mode). Wins over `--spiffe-socket`. |
| `--spiffe-trust-domain` | `""` | Trust domain of Workspace Pods. Required. |
| `--execd-upstream-port`, `--upstream-port`, `--ssh-upstream-port` | `44772`, `49983`, `2222` | Ports of `execd`, `envd`, and SSH on Workspace Pods. |

## What the gateway can access

The chart gives the gateway <KubernetesServiceAccount /> a ClusterRole with `get`, `list`, and `watch` on <RcWorkspace>Workspaces</RcWorkspace>, <KubernetesPod>Pods</KubernetesPod>, and <KubernetesSecret>Secrets</KubernetesSecret> in all <KubernetesNamespace>namespaces</KubernetesNamespace>. It needs the Secrets to read access tokens and authorized keys. Treat the gateway as a sensitive component: limit who can change its <KubernetesDeployment />, and do not reuse its ServiceAccount.

## Verify

```sh
kubectl -n example-team wait workspace/example --for=condition=Ready --timeout=5m
kubectl -n example-team get workspace example -o jsonpath='{.status.dataPlane.accessTokenSecretName}'
curl -fsS https://dataplane.example.com/healthz
```

Then connect as described in [SSH](../../connect/ssh.md), [E2B SDK](../../connect/e2b.md), or [OpenSandbox SDK](../../connect/opensandbox.md).

## Troubleshooting

| Symptom | Likely cause | Fix |
| --- | --- | --- |
| A <TechKata>Kata</TechKata> <KubernetesPod /> cannot reach `spire-agent.sock` | The <KubernetesCSI /> socket does not cross the microVM boundary. | Use Pod certificates: set `dataPlane.podCertificateSigner` and `dataPlaneGateway.spiffe.mode: podCertificate`. |
| mTLS fails with an unexpected SPIFFE ID | `dataPlane.gatewaySPIFFEID` does not match the gateway's identity. | Check the trust domain, namespace, and ServiceAccount in the ID against the `ClusterSPIFFEID`. |
| `503 Service Unavailable` | The <RcWorkspace /> is suspended or not Ready. | Start it first. The gateway does not start Workspaces. |
| `404 Not Found` | The Workspace does not exist, or datad is off for it. | Check the namespace and name in the path, and `spec.dataPlane.enabled`. |
| `401 Unauthorized` | The token header is missing or wrong. | Send the token from the <KubernetesSecret /> in `status.dataPlane.accessTokenSecretName`. |
| `502 Bad Gateway` | The gateway has no SPIFFE source, or the Workspace has no SPIFFE ID. | Check `--spiffe-trust-domain` and the gateway's SPIFFE volume. |

To watch gateway health, see the `rc.datad.*` metrics in [Observability](../observability.md).

## See also

- [Security Model](README.md)
- [E2B `envd` compatibility design](../../../../../design/e2b-envd-compatibility.md)
- [rc-manager-config: `dataPlane`](../../../reference/manager-config.md#dataplane)
- [Helm Chart: Sandbox Gateway](../../../configuration/helm.md#data-plane-gateway)
