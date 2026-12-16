# Data Plane & SPIFFE mTLS

The optional **Workspace Data Plane** exposes per-Workspace HTTP, ConnectRPC, WebSocket, and SSH endpoints (`execd` for `@alibaba-group/opensandbox` and `envd` for `e2b`) through `rc-data-plane-gateway` without giving callers Kubernetes API or Pod `exec` access.

Skip this guide if you only use `rcctl` over the Kubernetes API. For full SDK usage, authentication, and protocol details, see [Workspace Data Plane (`execd` & `envd`)](../../data-plane.md).

---

## Choosing a SPIFFE Identity Transport

Both `rc-data-plane-gateway` and each `spec.dataPlane.enabled: true` Workspace Pod mutually authenticate over TLS 1.3 using SPIFFE X.509-SVIDs. Choose the transport that matches your runtimes:

| Transport | Config field | Supported runtimes | Cluster requirement |
| --- | --- | --- | --- |
| **`PodCertificateRequest` + `ClusterTrustBundle`** | `dataPlane.podCertificateSigner: spiffe.io/spire` | **`Kata CLH`**, **`gVisor`**, **`runc`** | Kubernetes `>= 1.37` (or `PodCertificateRequest` + `ClusterTrustBundle` feature gates enabled) + SPIRE `PodCertificateRequest` signer |
| **`spire-agent.sock` (`csi.spiffe.io`)** | `dataPlane.spiffeSocketDir` (default CSI mount) | **`runc`**, **`gVisor`** (not Kata) | SPIRE + `csi.spiffe.io` CSI driver |

### Why `spire-agent.sock` Fails on Kata CLH

The standard `csi.spiffe.io` driver bind-mounts a host Unix domain socket (`spire-agent.sock`) into Pods. Inside a Kata microVM, `virtio-fs` cannot proxy host Unix domain sockets across the VM boundary into the guest kernel, so `rc-kube` cannot connect to the SPIRE Workload API.

**Solution**: Use `PodCertificateRequest` + `ClusterTrustBundle` (`dataPlane.podCertificateSigner: spiffe.io/spire`). Kubelet obtains and projects short-lived X.509-SVID files directly into the Pod filesystem with no host socket required.

---

## Atomic Config Fragments

### Option A: `PodCertificateRequest` (Required for Kata; Works on All Runtimes)

```yaml
managerConfig:
  config:
    dataPlane:
      gatewaySPIFFEID: spiffe://my-cluster.example.com/ns/rc-system/sa/rc-data-plane-gateway
      podCertificateSigner: spiffe.io/spire

dataPlaneGateway:
  enabled: true
  spiffe:
    trustDomain: my-cluster.example.com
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
    trustDomain: my-cluster.example.com
```

> [!IMPORTANT]
> Make sure the ServiceAccount segment in `dataPlane.gatewaySPIFFEID` matches the actual ServiceAccount of your gateway Deployment — `sa/rc-data-plane-gateway` by default in `charts/rc`.

---

## SPIRE Prerequisites

Install SPIRE (if not already deployed in the cluster):

```sh
helm upgrade --install --create-namespace -n spire-system spire-crds spire-crds \
  --repo https://spiffe.github.io/helm-charts-hardened/
helm upgrade --install -n spire-system spire spire \
  --repo https://spiffe.github.io/helm-charts-hardened/ \
  --set global.spire.clusterName=my-cluster \
  --set global.spire.trustDomain=my-cluster.example.com
```

Register `ClusterSPIFFEID` entries for:
1. The gateway (`spiffe://my-cluster.example.com/ns/rc-system/sa/rc-data-plane-gateway`).
2. Workspace Pods (`spiffe://my-cluster.example.com/ns/<namespace>/ws/<workspace>`).

See [Data Plane prerequisites](../../data-plane.md#1-prerequisites-spire--clusterspiffeid) for exact `ClusterSPIFFEID` manifests and gateway ingress/TLS configuration.

---

## Interaction with `WorkspaceWarmPool`

Workspaces with `spec.dataPlane.enabled: true` require a per-Workspace SPIFFE identity (`spiffe://<trust-domain>/ns/<ns>/ws/<name>`) that cannot be pre-minted before the Workspace name is known. If a Workspace requests both `spec.dataPlane.enabled: true` and a `warmPoolRef`, it automatically falls back to cold creation.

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

**Next**: Configure [Warm Pools & Rollouts](warm-pools-and-rollouts.md) or [Registries & Upgrades](registries-and-upgrades.md).
