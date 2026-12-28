# Security Model

This page explains what protects a <RcWorkspace />, what a Workspace can reach, and what you, as the operator, must secure yourself.

rc runs each Workspace as a <Kubernetes /> <KubernetesPod />. So most of its security comes from Kubernetes: <KubernetesNamespace>namespaces</KubernetesNamespace>, RBAC, the container runtime, and <KubernetesSecret>Secrets</KubernetesSecret>. rc adds a few things on top: a runtime choice per Workspace, an authenticated data plane, <RcDatad />, for clients outside the cluster, and explicit, per-process delivery of credentials. This page names each boundary and links to the code or decision record that backs it.

## What is the trust boundary?

**A <RcWorkspace /> is one trust boundary.** All processes in a Workspace run as the same user and share its files, its home volume, and its process environment. A process can read another process's files and environment in the same Workspace. Selecting a <RcCredential /> for one process is a convenience, not isolation. Run tasks that do not trust each other in different Workspaces. Source: [Workspace runtime design, "Credentials and Agent homes"](../../../../../design/workspace-runtime.md#credentials-and-agent-homes).

**A <KubernetesNamespace>namespace</KubernetesNamespace> is the tenant boundary.** By default a Workspace runs with the namespace's `rc-workspace` <KubernetesServiceAccount />. Its Role lets processes create and change rc resources in the namespace and run `pods/exec` on any <KubernetesPod /> there, which includes other Workspaces. So put users or agents that must not reach each other in different namespaces. The [needy integration](../../../configuration/components.md#needy-actors) uses the namespace as its tenant boundary too.

## What can a Workspace reach?

| Target | Default | How to restrict it |
| --- | --- | --- |
| The <Kubernetes /> API | Yes, as the `rc-workspace` <KubernetesServiceAccount /> of its <KubernetesNamespace>namespace</KubernetesNamespace> | Set `spec.automountServiceAccountToken: false` (`rcctl workspace create --no-service-account`), or choose another ServiceAccount with `spec.serviceAccountName`. |
| rc resources in its namespace | Full access to <RcWorkspace>Workspaces</RcWorkspace>, <RcWorkspaceEnvironment>WorkspaceEnvironments</RcWorkspaceEnvironment>, <RcWorkspaceExec>WorkspaceExecs</RcWorkspaceExec>, <RcRepository>Repositories</RcRepository>, <RcRepositoryExec>RepositoryExecs</RcRepositoryExec>, <RcRepositorySync>RepositorySyncs</RcRepositorySync>, and <RcWorktree>Worktrees</RcWorktree>; read access to <RcCredential>Credentials</RcCredential> and <RcAgentCredential>AgentCredentials</RcAgentCredential> | Use a narrower ServiceAccount. |
| <KubernetesPod>Pods</KubernetesPod> in its namespace | Full access, including `pods/exec`, `pods/log`, and `pods/portforward` | Use a narrower ServiceAccount, or one namespace per tenant. |
| <KubernetesSecret>Secrets</KubernetesSecret> in its namespace | Create only. The default Role cannot read Secrets. | Note that `pods/exec` into another Pod reaches that Pod's mounted Secrets. |
| Other namespaces | No access through the default Role | Keep it so: do not bind the ServiceAccount to cluster roles. |
| The Pod network | Whatever your CNI allows. rc creates no NetworkPolicy for Workspace Pods. | Add your own NetworkPolicies. |
| Credentials | Only the Credentials and AgentCredentials that the Workspace lists, and only through the paths described in [Credentials](credentials.md) | Do not list a Credential the Workspace does not need. |

The default Role is defined in [`internal/models/workspaceaccess/workspaceaccess.go`](../../../../../../internal/models/workspaceaccess/workspaceaccess.go). The runtime Pod sets `enableServiceLinks: false`, so other <KubernetesService>Services</KubernetesService> in the namespace are not added to the process environment. When the token is not mounted, `rc-kube` also removes the `KUBERNETES_*` variables before it starts a process. Source: [Workspace runtime design, "Kubernetes access from a Workspace"](../../../../../design/workspace-runtime.md#kubernetes-access-from-a-workspace).

> [!WARNING]
> Choosing a more privileged <KubernetesServiceAccount /> gives every process in the <RcWorkspace /> that account's permissions. rc adds no extra check on top of Kubernetes RBAC.

## How is a Workspace isolated from the node?

On <TechLinux />, the runtime container runs as UID `1000`, with no privilege escalation, all capabilities dropped, and the `RuntimeDefault` seccomp profile ([`internal/k8s/podspec/security_context.go`](../../../../../../internal/k8s/podspec/security_context.go)). How strongly the <KubernetesPod /> is separated from the host kernel depends on its <KubernetesRuntimeClass />:

- `runc` shares the host kernel.
- gVisor puts a user-space kernel between the <RcWorkspace /> and the host.
- Kata runs the Pod in a microVM with its own kernel.

Some features need privileged containers: <TechDocker>Docker-in-Docker</TechDocker> on some runtimes, and the helper Pods that hot-mount <RcWorktree>Worktrees</RcWorktree> on Linux. [Isolation](isolation.md) compares the runtimes and lists every privileged component.

## How do clients outside the cluster authenticate?

There are two entry points.

**`rcctl` and other Kubernetes clients** use your kubeconfig. Every action is a normal Kubernetes API call (create a <RcWorkspace />, create a <RcWorkspaceExec />, <KubernetesPod /> exec to attach). Kubernetes RBAC decides what each user may do. rc adds no login of its own. Grant users Roles in their own <KubernetesNamespace>namespaces</KubernetesNamespace>.

**The <RcSandboxGateway />** is for clients that should not hold a Kubernetes credential, such as an <TechE2B /> or <TechOpenSandbox /> SDK running in a serverless function. The caller presents the Workspace's access token or an <TechSSH>OpenSSH</TechSSH> key to the gateway, and the gateway reaches the Workspace Pod over SPIFFE mutual TLS. The token never appears in the Pod spec, so the runtime never sees it. [Sandbox Gateway & mTLS](sandbox-gateway.md#how-a-request-is-authenticated) explains both hops.

## How do credentials reach a Workspace?

A <RcCredential /> or <RcAgentCredential /> is a reference to a key in a <KubernetesSecret /> in the same <KubernetesNamespace>namespace</KubernetesNamespace>. A <RcWorkspace /> lists the ones it may use. Then:

- Some types are mounted into the runtime <KubernetesPod /> as read-only files.
- A process gets a Credential at a temporary path only when it selects that Credential.
- A <RcRepository /> uses its Credential only inside its checkout <KubernetesJob />.

Credential material is never copied into the persistent home volume by rc. See [Credentials](credentials.md).

## What are you responsible for?

rc does not do these things for you:

- **Namespaces and RBAC.** Give each tenant its own namespace. Grant users only the Roles they need. Review the `rc-workspace` Role before you let untrusted agents run.
- **Runtime choice.** Use <TechGvisor /> or <TechKata>Kata</TechKata> for untrusted code. Do not set `docker.allowUnsafeDefaultRuntime` in a multi-tenant cluster.
- **Pod Security admission.** <TechLinux /> <RcWorktree /> hot-mounts create privileged helper <KubernetesPod>Pods</KubernetesPod> with `hostPath` volumes in the <RcWorkspace /> <KubernetesNamespace>namespace</KubernetesNamespace>. Decide whether your Pod Security policy allows that, and know that it gives <KubernetesNode>node</KubernetesNode>-level access to whatever creates those Pods.
- **Network policy.** rc does not restrict Workspace egress or ingress. Write NetworkPolicies, and use a CNI that enforces them.
- **TLS in front of the gateway.** Terminate TLS at your Ingress, load balancer, or the gateway itself (`--tls-cert-file`). Tokens must not travel in plaintext.
- **The gateway's own access.** The chart's gateway ClusterRole reads Pods and Secrets in all namespaces. Protect the gateway <KubernetesDeployment /> and its <KubernetesServiceAccount />.
- **SPIRE.** Install and operate SPIRE (or another SPIFFE issuer), and register entries for the gateway and Workspaces.
- **Secrets at rest.** Credentials, datad access tokens, and archive credentials live in <Kubernetes /> <KubernetesSecret>Secrets</KubernetesSecret>. Enable encryption at rest for Secrets in your cluster.
- **Sensitive volumes.** Process transcripts are stored on the Workspace volume and can contain secrets that a process printed. Treat home volumes, and archives of them, as sensitive data.
- **needy traffic.** needy's listeners have no TLS, so its tokens cross the Pod network in clear text. Protect them with a NetworkPolicy or a service mesh.

## Next steps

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
