# Security Model

Each <RcWorkspace /> runs as a <Kubernetes /> <KubernetesPod />, inheriting its core isolation from Kubernetes primitives (<KubernetesNamespace>namespaces</KubernetesNamespace>, RBAC, container runtimes, and <KubernetesSecret>Secrets</KubernetesSecret>). On top of that foundation, rc adds per-Workspace runtime selection, an authenticated external data plane (<RcDatad />), and explicit per-process credential delivery.

## What is the trust boundary? {#what-is-the-trust-boundary}

- **One <RcWorkspace /> = one trust boundary:** Every process inside a Workspace runs as the same user and shares files, the home volume, and process environment. One process can read another's files and environment—selecting a <RcCredential /> per process is ergonomic scoping, not isolation. Run mutually untrusted tasks in separate Workspaces ([Workspace runtime design, "Credentials and Agent homes"](../../../../../design/workspace-runtime.md#credentials-and-agent-homes)).
- **One <KubernetesNamespace>namespace</KubernetesNamespace> = one tenant boundary:** By default, a Workspace runs under the namespace's `rc-workspace` <KubernetesServiceAccount />, whose Role permits full rc resource management and `pods/exec` across every <KubernetesPod /> in that namespace (including sibling Workspaces). Isolate tenants that must not reach each other into separate namespaces. The [needy integration](../../../configuration/components.md#needy-actors) also uses the namespace as its tenant boundary.

## What can a Workspace reach? {#what-can-a-workspace-reach}

| Target | Default access | How to restrict |
| --- | --- | --- |
| <Kubernetes /> API | Allowed as the namespace's `rc-workspace` <KubernetesServiceAccount /> | Set `spec.automountServiceAccountToken: false` (`rcctl workspace create --no-service-account`), or assign a narrower ServiceAccount via `spec.serviceAccountName`. |
| rc resources in the same <KubernetesNamespace>namespace</KubernetesNamespace> | Full access to <RcWorkspace>Workspaces</RcWorkspace>, <RcWorkspaceEnvironment>WorkspaceEnvironments</RcWorkspaceEnvironment>, <RcWorkspaceExec>WorkspaceExecs</RcWorkspaceExec>, <RcRepository>Repositories</RcRepository>, <RcRepositoryExec>RepositoryExecs</RcRepositoryExec>, <RcRepositorySync>RepositorySyncs</RcRepositorySync>, and <RcWorktree>Worktrees</RcWorktree>; read access to <RcCredential>Credentials</RcCredential> and <RcAgentCredential>AgentCredentials</RcAgentCredential> | Bind a narrower ServiceAccount. |
| <KubernetesPod>Pods</KubernetesPod> in the same namespace | Full access, including `pods/exec`, `pods/log`, and `pods/portforward` | Bind a narrower ServiceAccount, or isolate one tenant per namespace. |
| <KubernetesSecret>Secrets</KubernetesSecret> in the same namespace | Create only (default Role cannot read Secrets) | Note that `pods/exec` into another Pod exposes Secrets mounted inside that Pod. |
| Other namespaces | None under the default Role | Do not bind the ServiceAccount to cluster roles. |
| Pod network | Whatever the CNI permits (rc creates no NetworkPolicy for Workspace Pods) | Enforce your own NetworkPolicies. |
| Credentials | Only Credentials and AgentCredentials listed on the Workspace, via the paths in [Credentials](credentials.md) | Omit any Credential the Workspace does not require. |

Default Role source: [`internal/models/workspaceaccess/workspaceaccess.go`](../../../../../../internal/models/workspaceaccess/workspaceaccess.go). Runtime Pods set `enableServiceLinks: false` so sibling <KubernetesService>Services</KubernetesService> do not inject environment variables; when the ServiceAccount token is not mounted, `rc-kube` also strips `KUBERNETES_*` variables before launching processes ([Workspace runtime design, "Kubernetes access from a Workspace"](../../../../../design/workspace-runtime.md#kubernetes-access-from-a-workspace)).

> [!WARNING]
> Assigning a higher-privilege <KubernetesServiceAccount /> grants every process inside the <RcWorkspace /> that account's permissions. rc adds no authorization layer on top of Kubernetes RBAC.

## How is a Workspace isolated from the node? {#how-is-a-workspace-isolated-from-the-node}

On <TechLinux />, the runtime container runs as UID `1000`, with `allowPrivilegeEscalation: false`, all Linux capabilities dropped, and the `RuntimeDefault` seccomp profile ([`internal/k8s/podspec/security_context.go`](../../../../../../internal/k8s/podspec/security_context.go)). Kernel isolation from the <KubernetesNode>node</KubernetesNode> depends on the <KubernetesRuntimeClass />:

- **<TechRunc />:** Shares the host kernel.
- **<TechGvisor />:** Interposes a user-space kernel (Sentry) between the <RcWorkspace /> and the host.
- **<TechKata>Kata</TechKata>:** Runs each <KubernetesPod /> inside a hardware-virtualized microVM with its own guest kernel.

Certain features require privileged containers—specifically <TechDocker>Docker-in-Docker</TechDocker> on some runtimes. Linux <RcWorktree /> hot mounts keep their privileged part in the <RcNode /> DaemonSet outside the Workspace namespace. See [Isolation](isolation.md) for the full runtime comparison and privileged-component inventory.

## How do clients outside the cluster authenticate? {#how-do-clients-outside-the-cluster-authenticate}

External callers enter through two paths:

- **`rcctl` and Kubernetes clients:** Authenticate via kubeconfig. Every operation is a standard Kubernetes API call (creating a <RcWorkspace /> or <RcWorkspaceExec />, or attaching via <KubernetesPod /> exec) governed solely by Kubernetes RBAC; rc has no separate login system. Grant users Roles scoped to their own <KubernetesNamespace>namespaces</KubernetesNamespace>.
- **<RcSandboxGateway />:** Serves callers that must not hold Kubernetes credentials (such as <TechE2B /> or <TechOpenSandbox /> SDKs in serverless functions). The caller authenticates to the gateway with a per-Workspace access token or <TechSSH>OpenSSH</TechSSH> key, and the gateway connects to the Workspace Pod over SPIFFE mutual TLS. The access token is never written to the Pod spec, so the runtime never sees it ([How a request is authenticated](sandbox-gateway.md#how-a-request-is-authenticated)).

## How do credentials reach a Workspace? {#how-do-credentials-reach-a-workspace}

A <RcCredential /> or <RcAgentCredential /> points to a key inside a <KubernetesSecret /> in the same <KubernetesNamespace>namespace</KubernetesNamespace>. Each <RcWorkspace /> explicitly lists the references it may use:

- Certain types mount into the runtime <KubernetesPod /> as read-only files.
- Per-process Credentials appear at a temporary memory-backed path only when a process selects them.
- A <RcRepository /> consumes its Credential strictly inside its checkout <KubernetesJob />.

rc never copies credential material into the persistent home volume ([Credentials](credentials.md)).

## What are you responsible for? {#what-are-you-responsible-for}

Operator responsibilities outside rc's scope:

- **Namespaces and RBAC:** Give every tenant a dedicated namespace, grant least-privilege Roles, and audit the default `rc-workspace` Role before running untrusted agents.
- **Runtime selection:** Run untrusted code on <TechGvisor /> or <TechKata>Kata</TechKata>; never set `docker.allowUnsafeDefaultRuntime: true` on multi-tenant clusters.
- **Pod Security admission:** <TechLinux /> <RcWorktree /> hot mounts only create `restricted` carrier <KubernetesPod>Pods</KubernetesPod> in the <RcWorkspace /> <KubernetesNamespace>namespace</KubernetesNamespace>; the privileged <RcNode /> DaemonSet runs in the rc system namespace. Features such as LXCFS and Docker on some runtimes still need `hostPath` volumes or privileged containers; decide whether your Pod Security policy permits them ([Isolation](isolation.md#hot-mount-node-plugin)).
- **Network policy:** rc imposes no ingress or egress restrictions on Workspace Pods; author NetworkPolicies and enforce them with your CNI.
- **TLS in front of the gateway:** Terminate TLS at your Ingress, load balancer, or gateway (`--tls-cert-file`) so access tokens never traverse the network in plaintext.
- **Gateway blast radius:** The chart's gateway ClusterRole reads Pods and Secrets across all namespaces. Lock down write access to the gateway <KubernetesDeployment /> and do not reuse its <KubernetesServiceAccount />.
- **SPIRE operations:** Deploy and operate SPIRE (or another SPIFFE issuer) and maintain identity registrations for the gateway and Workspaces.
- **Secrets at rest:** Credentials, datad access tokens, and archive credentials reside in <Kubernetes /> <KubernetesSecret>Secrets</KubernetesSecret>—enable etcd encryption at rest.
- **Sensitive volumes:** Process transcripts are written to the Workspace volume and may contain secrets printed to stdout/stderr. Treat home volumes and their archives as sensitive data.
- **needy traffic:** needy listeners do not speak TLS, so tokens traverse the Pod network in plaintext. Protect them with NetworkPolicies or a service mesh.

## Next steps {#next-steps}

<Cards>

<Card icon="i-lucide-shield" title="Isolation" link="isolation.md">

runc, gVisor, Kata, Docker-in-Docker, and privileged helpers.

</Card>

<Card icon="i-lucide-network" title="Sandbox Gateway & mTLS" link="sandbox-gateway.md">

Set up the gateway and SPIFFE.

</Card>

<Card icon="i-lucide-key-round" title="Credentials" link="credentials.md">

Create, scope, rotate, and revoke credentials.

</Card>

<Card icon="i-lucide-terminal" title="Command Line Interface" link="../../cli/README.md">
</Card>

</Cards>
