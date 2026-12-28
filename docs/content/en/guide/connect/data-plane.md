# datad Prerequisites {#data-plane-prerequisites}

SSH, the <TechE2B /> SDK (`envd`), and the <TechOpenSandbox /> SDK (`execd`) all reach a <RcWorkspace />
through <RcDatad />. datad is rc's dedicated data plane of sandboxes. It has
two parts: the <RcSandboxGateway />, the public entry point that clients connect
to, and the servers that `rc-kube` runs in each <RcWorkspacePod />. See
[datad](../get-started/concepts.md#datad) for the concept.

Check the list below before you follow the page for your client. The rest of
this page shows how datad works, what a cluster operator sets up, how to turn
it on for a Workspace, and how to read the access token.

`rcctl` does not need any of this. It reaches Workspaces through the <Kubernetes />
API. See [Protocols & SDKs](README.md) to choose a client.

## Checklist {#prerequisites}

The commands are read-only. They assume the <TechHelm /> release `rc`
in the <KubernetesNamespace>namespace</KubernetesNamespace> `rc-system`, as in [Installation](../deploy/installation.md).
Replace `<namespace>` and `<workspace>` with your own.

<Prerequisites check="kubectl -n rc-system get deploy rc-controller-manager rc-data-plane-gateway
kubectl -n rc-system get svc rc-data-plane-gateway
kubectl -n rc-system get configmap rc-manager-config -o yaml | grep gatewaySPIFFEID
curl -fsS https://dataplane.example.com/healthz
kubectl -n <namespace> get workspace <workspace> -o jsonpath='{.spec.dataPlane}'
kubectl -n <namespace> auth can-i patch workspaces.workspaces.rc.ayaka.io
kubectl -n <namespace> auth can-i get secrets">
<Prerequisite title="rc is installed" command="kubectl -n rc-system get deploy rc-controller-manager">

The controller manager is Available. See [Installation](../deploy/installation.md).

</Prerequisite>
<Prerequisite title="The Sandbox Gateway runs" command="kubectl -n rc-system get deploy rc-data-plane-gateway">

The chart deploys it with `dataPlaneGateway.enabled: true`. See [Turn on the gateway](#turn-on-the-gateway).

</Prerequisite>
<Prerequisite title="The manager knows the gateway's SPIFFE ID" command="kubectl -n rc-system get configmap rc-manager-config -o yaml | grep gatewaySPIFFEID">

`managerConfig.config.dataPlane.gatewaySPIFFEID` is set. A <RcWorkspace /> with datad enabled fails while it is empty.

</Prerequisite>
<Prerequisite title="SPIFFE identities are registered" command="kubectl get clusterspiffeids">

With SPIRE, two `ClusterSPIFFEID` objects: one for the gateway and one for the <RcWorkspacePod>Workspace Pods</RcWorkspacePod> that serve datad. See [Sandbox Gateway and mTLS](../operate/security/sandbox-gateway.md#set-up-the-gateway).

</Prerequisite>
<Prerequisite title="You can reach the gateway" command="curl -fsS https://dataplane.example.com/healthz">

Use the HTTPS address your operator gave you. For <TechSSH />, the gateway <KubernetesService /> must list an `ssh` or `unified-tls` port: `kubectl -n rc-system get svc rc-data-plane-gateway`.

</Prerequisite>
<Prerequisite title="The Workspace has datad enabled" command="kubectl -n <namespace> get workspace <workspace> -o jsonpath='{.spec.dataPlane}'">

Empty output means it is off. See [Turn on datad for a Workspace](#enable-the-data-plane-on-a-workspace).

</Prerequisite>
<Prerequisite title="You may edit the Workspace and read its Secrets" command="kubectl -n <namespace> auth can-i patch workspaces.workspaces.rc.ayaka.io
kubectl -n <namespace> auth can-i get secrets">

Both print `yes`. Reading <KubernetesSecret>Secrets</KubernetesSecret> is only needed for the access token of `envd` and `execd`.

</Prerequisite>
</Prerequisites>

## How datad works {#how-the-data-plane-works}

A datad request passes through three parts:

| Part | Where it runs | What it does |
| --- | --- | --- |
| In-Pod servers | `rc-kube`, the process supervisor inside every <RcWorkspacePod /> | Serve `execd` on port `44772`, `envd` on port `49983`, and <TechSSH /> on port `2222`. The code is in [`internal/datad`](../../../../../internal/datad/). No sidecar is added, and the <RcRunnerImage>runner image</RcRunnerImage> needs no change. |
| <RcSandboxGateway /> | `rc-data-plane-gateway`, a <KubernetesDeployment /> in the cluster | The single entry point for clients. It checks the caller (access token or SSH key), finds the Workspace Pod, and forwards the request. |
| SPIFFE mTLS | Between the gateway and each Workspace Pod | Both sides prove their identity with short-lived SPIFFE X.509 certificates (SVIDs). The Pod accepts only the gateway's SPIFFE ID, and the gateway accepts only the Workspace's ID, `spiffe://<trust-domain>/ns/<namespace>/ws/<name>`. |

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

Each request crosses two hops: the client proves to the gateway that it may
use the Workspace (access token or SSH key), and the gateway and the Pod prove
their identities to each other with SPIFFE mTLS. The access token never enters
the Pod spec. [How a request is authenticated](../operate/security/sandbox-gateway.md#how-a-request-is-authenticated)
explains both checks.

## Turn on the gateway (cluster operator) {#turn-on-the-gateway}

A cluster operator does this once per cluster. The full procedure, with
SPIRE installation and troubleshooting, is in
[Sandbox Gateway and mTLS](../operate/security/sandbox-gateway.md#set-up-the-gateway).
In short, the <TechHelm /> values look like this:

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

Every value, with its default, is in the
[Helm chart reference](../../configuration/helm.md#data-plane-gateway).
Then expose the gateway behind one HTTPS endpoint, for example
`https://dataplane.example.com`.

## Turn on datad for a Workspace {#enable-the-data-plane-on-a-workspace}

All three protocols share one datad endpoint set per <RcWorkspace />. `rcctl workspace
create` has no datad flag, so set the field on the Workspace resource:

```sh
kubectl -n development patch workspace sandbox-1 --type merge \
  -p '{"spec":{"dataPlane":{"enabled":true}}}'
```

Or in a manifest:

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
| `spec.dataPlane.enabled` | `true` when `dataPlane` is set | Turns on `envd` and `execd` in the Pod and routing in the gateway. |
| `spec.dataPlane.accessTokenSecretRef` | none | Your own <KubernetesSecret /> key with a token of at least 32 bytes. Without it, the controller generates one. |
| `spec.dataPlane.ssh.enabled` | `true` when `ssh` is set | Turns on the in-Pod SSH listener and SSH routing in the gateway. |
| `spec.dataPlane.ssh.authorizedKeys` | none | <TechSSH>OpenSSH</TechSSH> public keys, at most 64. |
| `spec.dataPlane.ssh.authorizedKeysSecretRefs` | none | Secret keys that hold `authorized_keys` lines. The key defaults to `authorized_keys`. |

The source of these fields is
[`workspace_types.go`](../../../../../apis/kubernetes/workspaces/v1alpha1/workspace_types.go)
(`WorkspaceDataPlaneSpec`).

::: warning Warm pools
A <RcWorkspace /> with datad enabled is never claimed from a <RcWorkspaceWarmPool />.
It starts cold, because its SPIFFE ID depends on its name.
See [Warm pools](../operate/warm-pools.md).
:::

## Read the access token {#read-the-access-token}

The HTTP protocols (`envd` and `execd`) use the access token. <TechSSH /> does not.

By default, the controller generates the token into a <KubernetesSecret /> that the <RcWorkspace />
owns, under the key `token`, and publishes the Secret's name in
`status.dataPlane.accessTokenSecretName`. Wait for the Workspace to become
`Ready`, then read the token:

```sh
SECRET_NAME=$(kubectl -n development get workspace sandbox-1 \
  -o jsonpath='{.status.dataPlane.accessTokenSecretName}')
export WORKSPACE_ACCESS_TOKEN=$(kubectl -n development get secret "$SECRET_NAME" \
  -o jsonpath='{.data.token}' | base64 -d)
```

To bring your own token instead, point `spec.dataPlane.accessTokenSecretRef`
at a Secret key:

```yaml
spec:
  dataPlane:
    enabled: true
    accessTokenSecretRef:
      name: sandbox-1-token
      key: token
```

The gateway reads the token from the Secret on each request. A rotated token
takes effect at once, without restarting the <RcWorkspacePod />. A missing Secret,
a missing key, or a token shorter than 32 bytes blocks the Workspace.

## How datad behaves {#how-the-data-plane-behaves}

| Topic | Behavior |
| --- | --- |
| Shared filesystem and supervisor | All clients share one filesystem and one `rc-kube` supervisor. A file written through `envd` is visible at once through `execd`, <TechSSH />, and `rcctl`. Commands started through datad appear in `rcctl ps`, with transcripts. |
| Activity | Active requests and running datad processes count as <RcWorkspace /> activity, so they delay idle suspension. They are not <RcWorkspaceExec /> resources: they do not hold back `maxRunDuration`, <KubernetesPod /> replacement, or deletion. |
| Suspended Workspaces | The gateway never starts a suspended Workspace. Start it with `rcctl workspace start` first. |
| HTTP `503` | The Workspace is suspended, starting, or not Ready. The response has `Retry-After: 5`. |
| HTTP `404` | The Workspace does not exist, or datad is turned off for it. |
| HTTP `401` | The token is missing or wrong. |

## Verify {#verify}

```sh
kubectl -n development wait workspace/sandbox-1 --for=condition=Ready --timeout=5m
curl -fsS https://dataplane.example.com/healthz
curl -i https://dataplane.example.com/namespaces/development/workspaces/sandbox-1/envd/health
```

The `envd` health check needs no token and returns `204`. Then follow the page
for your client.

## Next steps {#next-steps}

- [Connect with SSH](ssh.md)
- [Connect with the E2B SDK](e2b.md)
- [Connect with the OpenSandbox SDK](opensandbox.md)
- [Sandbox Gateway and mTLS](../operate/security/sandbox-gateway.md): deploy and troubleshoot the gateway.
