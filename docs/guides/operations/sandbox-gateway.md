# Sandbox Data Plane Gateway & SPIFFE mTLS

The optional **Workspace Data Plane** (`rc-data-plane-gateway`, with internal package and OpenTelemetry metric prefix `datad` / `rc.datad.*`) exposes per-Workspace HTTP, ConnectRPC, WebSocket, and SSH endpoints. External orchestrators, serverless runtimes (such as Cloudflare Workers), and agent SDKs connect through the Gateway without Kubernetes API or Pod `exec` access.

If you only use [`rcctl`](../connect/rcctl.md) over the Kubernetes API, skip this guide. For client SDK setup, see [Connect with E2B SDK (`envd`)](../connect/e2b.md) and [Connect with OpenSandbox SDK (`execd`)](../connect/opensandbox.md).

---

## Architecture & Ports

```mermaid
flowchart LR
    Caller["Orchestrator / SDK<br/>(OpenSandbox execd · E2B envd · SSH · fetch)"]
    GW["rc-data-plane-gateway<br/>(Token / SSH key auth + routing)"]
    Pod["Workspace Pod<br/>rc-kube serve"]

    Caller -- "HTTPS + Access Token<br/>or SSH + Public Key" --> GW
    GW -- "SPIFFE TLS 1.3 mTLS<br/>(:44772 execd · :49983 envd · :2222 ssh)" --> Pod
```

- **`execd` (`:44772`, `@alibaba-group/opensandbox`)**: Routed at `/namespaces/<namespace>/workspaces/<name>/execd`. Enable it with `spec.dataPlane.enabled: true`.
- **`envd` (`:49983`, `e2b` `Sandbox` with `sandboxUrl`)**: Routed at `/namespaces/<namespace>/workspaces/<name>/envd` and default `/namespaces/<namespace>/workspaces/<name>/`. Enable it with `spec.dataPlane.enabled: true`.
- **`ssh` (`:2222`, OpenSSH clients)**: Exposed through the Gateway SSH listener. Enable it with `spec.dataPlane.ssh.enabled: true` and `authorizedKeys` or `authorizedKeysSecretRefs`.

Key architectural properties:

- **No sidecars or image changes**: `rc-kube serve` implements `execd`, `envd`, and SSH directly. The controller injects `rc-kube` into Linux Pods via `ImageVolume`, so every Linux Workspace supports the Data Plane without runner image changes.
- **SPIFFE/SPIRE TLS 1.3 mTLS**: Both the Gateway and Workspace Pods authenticate with short-lived X.509-SVIDs. Each Workspace Pod has SPIFFE ID `spiffe://<trust-domain>/ns/<namespace>/ws/<name>` and accepts connections only from `dataPlane.gatewaySPIFFEID`. The Gateway verifies the exact target Workspace SPIFFE ID on every connection. Kubernetes Secrets store no CA or TLS private keys.
- **Per-Workspace access token and auth**: The Gateway checks caller tokens (`X-EXECD-ACCESS-TOKEN` for `execd`, `X-Access-Token` or signed `/files` URL for `envd`) in constant time. The controller never writes the token into the Pod spec, and rotating the backing Secret takes effect immediately. For SSH, the Gateway verifies OpenSSH public keys against `spec.dataPlane.ssh.authorizedKeys` and `authorizedKeysSecretRefs`.
- **Activity and lifecycle**: Data Plane requests and running Data Plane processes count as Workspace activity and reset idle suspension timers. They are not `WorkspaceExec` resources and do not block `maxRunDuration`, topology replacement, or deletion. The Gateway never wakes a suspended Workspace automatically. It returns `503` when suspended or not ready, `404` when missing or disabled, and `401` on invalid or missing auth.

See [ADR 0012: Workspace Data Plane](../../adr/0012-workspace-data-plane.md) and [E2B `envd` compatibility spec](../../design/e2b-envd-compatibility.md) for protocol and security details.

---

## Choosing a SPIFFE Identity Transport

Select the SPIFFE credential delivery transport that matches your cluster runtimes:

- **`PodCertificateRequest` and `ClusterTrustBundle`** (`dataPlane.podCertificateSigner: spiffe.io/spire`): Works on **`Kata CLH`**, **`gVisor`**, and **`runc`**. Requires Kubernetes `>= 1.37` (or `PodCertificateRequest` and `ClusterTrustBundle` feature gates) and the SPIRE `PodCertificateRequest` signer.
- **`spire-agent.sock` via `csi.spiffe.io`** (`dataPlane.spiffeSocketDir`, default CSI mount): Works on **`runc`** and **`gVisor`** only (not Kata). Requires SPIRE and the `csi.spiffe.io` CSI driver.

### Why `spire-agent.sock` Fails on Kata CLH

The `csi.spiffe.io` driver bind-mounts a host Unix domain socket (`/spiffe-workload-api/spire-agent.sock`) into Pods. Inside a Kata microVM, `virtio-fs` cannot proxy host Unix domain sockets across the VM boundary into the guest kernel, so `rc-kube` cannot reach the SPIRE Workload API.

If the cluster uses Kata, configure `PodCertificateRequest` and `ClusterTrustBundle` (`dataPlane.podCertificateSigner: spiffe.io/spire`). Kubelet obtains short-lived X.509-SVID files and projects them directly into the Pod filesystem (`--spiffe-credential-dir`) without a host socket.

---

## 1. SPIRE Prerequisites & `ClusterSPIFFEID`

If SPIRE is not installed in your cluster, install it with the official hardened Helm chart (which includes `spiffe-csi-driver`):

```sh
helm upgrade --install --create-namespace -n spire-system spire-crds spire-crds \
  --repo https://spiffe.github.io/helm-charts-hardened/
helm upgrade --install -n spire-system spire spire \
  --repo https://spiffe.github.io/helm-charts-hardened/ \
  --set global.spire.clusterName=my-cluster \
  --set global.spire.trustDomain=my-cluster.example.com
```

Register `ClusterSPIFFEID` entries for the Gateway and Data Plane Workspace Pods:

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
      app.kubernetes.io/name: data-plane-gateway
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

> [!IMPORTANT]
> The ServiceAccount segment in `dataPlane.gatewaySPIFFEID` must match the ServiceAccount of your gateway Deployment (`sa/rc-data-plane-gateway` by default in `charts/rc`).

---

## 2. Helm Configuration (`dataPlaneGateway.*`)

### Option A: `PodCertificateRequest` (Required for Kata, Works on All Runtimes)

```yaml
managerConfig:
  config:
    dataPlane:
      gatewaySPIFFEID: spiffe://my-cluster.example.com/ns/rc-system/sa/rc-data-plane-gateway
      podCertificateSigner: spiffe.io/spire

dataPlaneGateway:
  enabled: true
  spiffe:
    mode: podCertificate
    trustDomain: my-cluster.example.com
```

> [!IMPORTANT]
> Always set `dataPlaneGateway.spiffe.mode: podCertificate` together with `managerConfig.config.dataPlane.podCertificateSigner`. If you omit `spiffe.mode`, the chart falls back to `csi` (`spire-agent.sock`), which fails on Kata CLH nodes.

If you switch an existing `runc` or `gVisor` gateway to **Kata and `PodCertificateRequest`**, apply this diff:

```diff
 dataPlaneGateway:
   spiffe:
-    mode: csi
+    mode: podCertificate
     trustDomain: example.internal
 managerConfig:
   config:
     dataPlane:
       gatewaySPIFFEID: spiffe://example.internal/ns/rc-system/sa/rc-data-plane-gateway
+      podCertificateSigner: spiffe.io/spire
```

### Option B: `spire-agent.sock` via `csi.spiffe.io` (`runc` / `gVisor` Clusters)

```yaml
managerConfig:
  config:
    dataPlane:
      gatewaySPIFFEID: spiffe://my-cluster.example.com/ns/rc-system/sa/rc-data-plane-gateway
      # Omit podCertificateSigner to use csi.spiffe.io Workload API socket.

dataPlaneGateway:
  enabled: true
  spiffe:
    mode: csi
    trustDomain: my-cluster.example.com
```

### Running the Gateway Binary Directly (Non-Helm)

If you deploy without Helm, mount the `csi.spiffe.io` CSI volume read-only at `/spiffe-workload-api` on the Gateway Pod. Pass `--data-plane-gateway-spiffe-id` (or `dataPlane.gatewaySPIFFEID` in `rc-manager-config`) to `rc-controller-manager`, and run the `data-plane-gateway` subcommand from the `controller` image:

```sh
/manager data-plane-gateway \
  --listen :8080 \
  --spiffe-socket unix:///spiffe-workload-api/spire-agent.sock \
  --spiffe-trust-domain my-cluster.example.com
```

Key flags:

- `--listen` (default `:8080`): Serves HTTP/1.1 and h2c behind an Ingress, Gateway API route, or Cloudflare Tunnel. Pass `--tls-cert-file` and `--tls-key-file` to terminate TLS directly (hot-reloaded on disk change).
- `--spiffe-socket` (default `$SPIFFE_ENDPOINT_SOCKET` or `unix:///spiffe-workload-api/spire-agent.sock`) and `--spiffe-trust-domain`: Connects to the SPIRE Workload API for TLS 1.3 mTLS to Workspace Pods and verifies each Pod's `spiffe://<trust-domain>/ns/<namespace>/ws/<name>` identity.
- `--auth-grpc-spiffe-id` (optional): Enables SPIFFE mTLS when talking to an external `--auth-grpc-target` auth plugin.
- `--execd-upstream-port` (default `44772`) and `--upstream-port` (default `49983`): Upstream mTLS ports on Workspace runtime Pods.

Expose the Gateway behind one HTTPS or TLS-terminating Ingress, Gateway API route, or Tunnel endpoint (for example `https://dataplane.example.com`). You do not need wildcard DNS or per-Workspace Ingress objects. External E2B (`envd`) and OpenSandbox (`execd`) SDK clients require TLS termination at the Ingress, load balancer, or Gateway (`--tls-cert-file` and `--tls-key-file`) so access tokens never travel in plaintext.

---

## Interaction with `WorkspaceWarmPool`

Workspaces with `spec.dataPlane.enabled: true` require a per-Workspace SPIFFE identity (`spiffe://<trust-domain>/ns/<ns>/ws/<name>`). The controller cannot pre-mint this identity before the Workspace name exists. If a Workspace requests both `spec.dataPlane.enabled: true` and a `warmPoolRef`, it falls back to cold creation.

---

## Verification

```sh
kubectl apply -f - <<'EOF'
apiVersion: workspaces.rc.ayaka.io/v1alpha1
kind: Workspace
metadata:
  name: smoke-dataplane
  namespace: smoke-test
spec:
  dataPlane:
    enabled: true
EOF

kubectl -n smoke-test wait workspace/smoke-dataplane --for=condition=Ready --timeout=5m
kubectl -n smoke-test get workspace smoke-dataplane -o jsonpath='{.status.conditions[?(@.type=="DataPlaneReady")]}'
kubectl -n smoke-test delete workspace smoke-dataplane
```

---

## Troubleshooting

- **Kata Pod fails to connect to SPIRE (`connection refused` or `no such file` on `spire-agent.sock`)**: `csi.spiffe.io` host sockets cannot cross `virtio-fs` into Kata. Set both `managerConfig.config.dataPlane.podCertificateSigner: spiffe.io/spire` and `dataPlaneGateway.spiffe.mode: podCertificate` on a cluster with Kubernetes `>= 1.37` (or `PodCertificateRequest` and `ClusterTrustBundle` feature gates) and the SPIRE signer.
- **Gateway logs mTLS peer verification failure (`unexpected SPIFFE ID`)**: `dataPlane.gatewaySPIFFEID` does not match the Gateway Pod's actual SPIFFE ID or ServiceAccount. Confirm it uses `sa/rc-data-plane-gateway` (or your custom ServiceAccount) and matches `ClusterSPIFFEID` and `dataPlaneGateway.spiffe.trustDomain`.
- **Gateway returns `503 Service Unavailable`**: The target Workspace is suspended or not `Ready`. Wake it first through the Kubernetes API or `rcctl workspace start`. The Gateway never auto-wakes Workspaces.
- **Gateway returns `404 Not Found`**: The Workspace does not exist or `spec.dataPlane.enabled` is not `true`. Check the namespace and name in the URL path and verify `spec.dataPlane.enabled`.
- **Gateway returns `401 Unauthorized`**: The access token header is missing or mismatched. Send `X-Access-Token` (`envd`) or `X-EXECD-ACCESS-TOKEN` (`execd`) matching `status.dataPlane.accessTokenSecretName`.

Monitor `rc.datad.requests`, `rc.datad.request.duration`, and `rc.datad.connection.active` (see [Observability & Metrics](observability.md#key-metrics)) to track gateway health and active sessions.

**Next**: Connect clients with [E2B SDK (`envd`)](../connect/e2b.md) or [OpenSandbox SDK (`execd`)](../connect/opensandbox.md), or configure [Progressive Rollouts](rollout.md).
