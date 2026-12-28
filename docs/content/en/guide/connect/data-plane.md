# datad Prerequisites {#data-plane-prerequisites}

Clients connecting over <TechSSH />, the <TechE2B /> SDK (`envd`), or the <TechOpenSandbox /> SDK (`execd`) all reach a <RcWorkspace /> through <RcDatad />—rc's sandbox data plane. It pairs the cluster-wide <RcSandboxGateway /> with the in-Pod servers managed by <RcKube /> inside each <RcWorkspacePod />.

Complete the checklist below before configuring a client. If you only use <Rcctl />, skip this page—it talks to Workspaces directly through the <Kubernetes /> API (see [Protocols & SDKs](README.md)).

## Checklist {#prerequisites}

All checks below are read-only and assume the <TechHelm /> release `rc` in the `rc-system` <KubernetesNamespace>namespace</KubernetesNamespace> (matching [Installation](../deploy/installation.md)). Replace `<namespace>` and `<workspace>` with your values.

<Prerequisites check="kubectl -n rc-system get deploy rc-controller-manager rc-data-plane-gateway
kubectl -n rc-system get svc rc-data-plane-gateway
kubectl -n rc-system get configmap rc-manager-config -o yaml | grep gatewaySPIFFEID
curl -fsS https://dataplane.example.com/healthz
kubectl -n <namespace> get workspace <workspace> -o jsonpath='{.spec.dataPlane}'
kubectl -n <namespace> auth can-i patch workspaces.workspaces.rc.ayaka.io
kubectl -n <namespace> auth can-i get secrets">
<Prerequisite title="rc is installed" command="kubectl -n rc-system get deploy rc-controller-manager">

The controller manager deployment is `Available`. Follow [Installation](../deploy/installation.md) if it is not deployed yet.

</Prerequisite>
<Prerequisite title="The Sandbox Gateway runs" command="kubectl -n rc-system get deploy rc-data-plane-gateway">

Deployed by the chart when `dataPlaneGateway.enabled: true` is set ([Turn on the gateway](#turn-on-the-gateway)).

</Prerequisite>
<Prerequisite title="The manager knows the gateway's SPIFFE ID" command="kubectl -n rc-system get configmap rc-manager-config -o yaml | grep gatewaySPIFFEID">

`managerConfig.config.dataPlane.gatewaySPIFFEID` must be non-empty; otherwise a <RcWorkspace /> with datad enabled fails to reconcile.

</Prerequisite>
<Prerequisite title="SPIFFE identities are registered" command="kubectl get clusterspiffeids">

With SPIRE, register two `ClusterSPIFFEID` resources: one for the gateway and one for <RcWorkspacePod>Workspace Pods</RcWorkspacePod> serving datad ([Sandbox Gateway and mTLS](../operate/security/sandbox-gateway.md#set-up-the-gateway)).

</Prerequisite>
<Prerequisite title="You can reach the gateway" command="curl -fsS https://dataplane.example.com/healthz">

Use the HTTPS address provided by your cluster operator. For <TechSSH />, verify the gateway <KubernetesService /> exposes an `ssh` or `unified-tls` port (`kubectl -n rc-system get svc rc-data-plane-gateway`).

</Prerequisite>
<Prerequisite title="The Workspace has datad enabled" command="kubectl -n <namespace> get workspace <workspace> -o jsonpath='{.spec.dataPlane}'">

Empty output means datad is disabled on this Workspace ([Turn on datad for a Workspace](#enable-the-data-plane-on-a-workspace)).

</Prerequisite>
<Prerequisite title="You can edit the Workspace and read its Secrets" command="kubectl -n <namespace> auth can-i patch workspaces.workspaces.rc.ayaka.io
kubectl -n <namespace> auth can-i get secrets">

Both checks must return `yes`. Reading <KubernetesSecret>Secrets</KubernetesSecret> is only required for `envd` and `execd` access tokens.

</Prerequisite>
</Prerequisites>

## How datad works {#how-the-data-plane-works}

Every datad request traverses three components:

| Part | Where it runs | Responsibility |
| --- | --- | --- |
| In-Pod servers | <RcKube /> inside each <RcWorkspacePod /> | Serves `execd` on port `44772`, `envd` on port `49983`, and <TechSSH /> on port `2222` ([`internal/datad`](../../../../../internal/datad/)). Adds no sidecar and requires no changes to the <RcRunnerImage>runner image</RcRunnerImage>. |
| <RcSandboxGateway /> | `rc-data-plane-gateway` <KubernetesDeployment /> | Single public entry point. Authenticates callers (access token or SSH key), resolves the target Workspace Pod, and forwards traffic. |
| SPIFFE mTLS | Between the gateway and each Workspace Pod | Mutual TLS 1.3 with short-lived SPIFFE X.509 SVIDs. The Pod trusts only the gateway's SPIFFE ID, and the gateway trusts only `spiffe://<trust-domain>/ns/<namespace>/ws/<name>`. |

```mermaid
flowchart LR
  client["Client<br/>(ssh, E2B SDK, OpenSandbox SDK)"]
  gw["rc-data-plane-gateway<br/>checks token or SSH key"]
  subgraph pod["Workspace Pod"]
    kube["rc-kube<br/>execd :44772<br/>envd :49983<br/>SSH :2222"]
  end
  client -- "HTTPS or SSH" --> gw
  gw -- "TLS 1.3 mTLS<br/>(SPIFFE SVIDs)" --> kube
  class client client
  class gw gateway
  class kube workspace
```

Authentication happens across two separate hops (details in [How a request is authenticated](../operate/security/sandbox-gateway.md#how-a-request-is-authenticated)):

- **Client to gateway**: verified by an access token (`envd`, `execd`) or an OpenSSH public key (`SSH`). The access token is never injected into the Pod spec.
- **Gateway to Workspace Pod**: mutually authenticated over SPIFFE mTLS on every connection.

## Turn on the gateway (cluster operator) {#turn-on-the-gateway}

Run this once per cluster. The minimal <TechHelm /> configuration enables the gateway, declares its SPIFFE ID to the manager, and selects a SPIFFE mode:

```yaml
managerConfig:
  config:
    dataPlane:
      gatewaySPIFFEID: spiffe://cluster.example.com/ns/rc-system/sa/rc-data-plane-gateway

dataPlaneGateway:
  enabled: true
  listen: ":8080"            # HTTP listener for envd and execd (the default)
  sshListen: ":2222"         # Optional: a separate SSH listener
  # unifiedTlsListen: ":443" # Optional: SSH and HTTPS on one TLS port
  spiffe:
    mode: csi                # Or podCertificate, which Kata CLH requires
    trustDomain: cluster.example.com
```

After upgrading the release:

- Expose the gateway behind one HTTPS endpoint (for example `https://dataplane.example.com`).
- For full SPIRE setup and troubleshooting, follow [Sandbox Gateway and mTLS](../operate/security/sandbox-gateway.md#set-up-the-gateway).
- For all chart defaults and options, refer to the [Helm chart reference](../../configuration/helm.md#data-plane-gateway).

## Turn on datad for a Workspace {#enable-the-data-plane-on-a-workspace}

All three protocols share a single `spec.dataPlane` block on each <RcWorkspace />. Because `rcctl workspace create` does not expose a datad flag, patch an existing Workspace or set the block in its manifest:

```sh
kubectl -n development patch workspace sandbox-1 --type merge \
  -p '{"spec":{"dataPlane":{"enabled":true}}}'
```

```yaml
apiVersion: workspaces.rc.ayaka.io/v1alpha1
kind: Workspace
metadata:
  name: sandbox-1
  namespace: development
spec:
  image: ghcr.io/nekomeowww/rc/runner:<version>
  storage:
    size: 20Gi
  dataPlane:
    enabled: true
    # Optional: SSH. See the SSH page.
    ssh:
      authorizedKeys:
        - ssh-ed25519 AAAA... user@example.com
```

| Field | Default | Meaning |
| --- | --- | --- |
| `spec.dataPlane.enabled` | `true` when `dataPlane` is set | Starts `envd` and `execd` inside the Pod and enables gateway routing. |
| `spec.dataPlane.accessTokenSecretRef` | none | Reference to your own <KubernetesSecret /> key holding a token of at least 32 bytes. Generated automatically if omitted. |
| `spec.dataPlane.ssh.enabled` | `true` when `ssh` is set | Starts the in-Pod SSH server and enables SSH routing in the gateway. |
| `spec.dataPlane.ssh.authorizedKeys` | none | Inline <TechSSH>OpenSSH</TechSSH> public keys (up to 64). |
| `spec.dataPlane.ssh.authorizedKeysSecretRefs` | none | Secret keys containing `authorized_keys` lines (key defaults to `authorized_keys`). |

Schema definition: [`workspace_types.go`](../../../../../apis/kubernetes/workspaces/v1alpha1/workspace_types.go) (`WorkspaceDataPlaneSpec`).

::: warning Warm pools
A <RcWorkspace /> with datad enabled is never claimed from a <RcWorkspaceWarmPool />. It always starts cold because its SPIFFE ID is bound to the Workspace's name (see [Warm pools](../operate/warm-pools.md)).
:::

## Read the access token {#read-the-access-token}

HTTP protocols (`envd` and `execd`) authenticate with an access token; <TechSSH /> does not use it.

- **Auto-generated token (default)**: the controller creates a <KubernetesSecret /> owned by the <RcWorkspace /> with key `token` and writes its name to `status.dataPlane.accessTokenSecretName`. Wait for `Ready`, then export it:

  ```sh
  SECRET_NAME=$(kubectl -n development get workspace sandbox-1 \
    -o jsonpath='{.status.dataPlane.accessTokenSecretName}')
  export WORKSPACE_ACCESS_TOKEN=$(kubectl -n development get secret "$SECRET_NAME" \
    -o jsonpath='{.data.token}' | base64 -d)
  ```

- **Bring your own token**: point `spec.dataPlane.accessTokenSecretRef` to an existing Secret key (at least 32 bytes):

  ```yaml
  spec:
    dataPlane:
      enabled: true
      accessTokenSecretRef:
        name: sandbox-1-token
        key: token
  ```

- **Live rotation & validation**: the gateway reads the Secret on every request, so rotating a token takes effect immediately without restarting the <RcWorkspacePod />. A missing Secret, missing key, or token shorter than 32 bytes blocks the Workspace.

## How datad behaves {#how-the-data-plane-behaves}

| Topic | Behavior |
| --- | --- |
| Shared filesystem and supervisor | All clients share one filesystem and one `rc-kube` supervisor. Files written through `envd` are immediately visible via `execd`, <TechSSH />, and `rcctl`. Commands launched over datad appear in `rcctl ps` with transcripts. |
| Activity | Active requests and running datad processes count as <RcWorkspace /> activity and delay idle suspension. They are not <RcWorkspaceExec /> resources and do not block `maxRunDuration`, <KubernetesPod /> replacement, or deletion. |
| Suspended Workspaces | The gateway never auto-starts a suspended Workspace. Start it first with `rcctl workspace start`. |
| HTTP `503` | The Workspace is suspended, starting, or not `Ready`. Responses include `Retry-After: 5`. |
| HTTP `404` | The Workspace does not exist, or datad is disabled on it. |
| HTTP `401` | The access token is missing or invalid. |

## Verify {#verify}

Wait for the Workspace to become `Ready`, confirm the gateway is healthy, and probe the unauthenticated `envd` health endpoint:

```sh
kubectl -n development wait workspace/sandbox-1 --for=condition=Ready --timeout=5m
curl -fsS https://dataplane.example.com/healthz
curl -i https://dataplane.example.com/namespaces/development/workspaces/sandbox-1/envd/health
```

Expected results:

- `kubectl wait` succeeds with `condition met`.
- `/healthz` returns HTTP `200`.
- `/envd/health` requires no token and returns HTTP `204`.

## Next steps {#next-steps}

- [Connect with SSH](ssh.md)
- [Connect with the E2B SDK](e2b.md)
- [Connect with the OpenSandbox SDK](opensandbox.md)
- [Sandbox Gateway and mTLS](../operate/security/sandbox-gateway.md): deploy and troubleshoot the gateway.
- [datad concept](../get-started/concepts.md#datad): architectural overview.
