# Components

rc separates control-plane reconciliation, optional external data-plane ingress, in-Pod runtime supervision, and CLI management across distinct binaries.

## Overview {#overview}

```mermaid
flowchart TB
  subgraph user["User machine"]
    rcctl["rcctl"]
  end
  clients["E2B / OpenSandbox SDK<br/>SSH client"]
  subgraph cluster["Kubernetes cluster"]
    api["kube-apiserver"]
    manager["rc-controller-manager<br/>(controllers)"]
    needy["needy daemon (one per namespace)<br/>and Actor runner Pods"]
    gateway["Sandbox Gateway<br/>(optional Deployment)"]
    subgraph pod["Workspace Pod"]
      rckube["container rc-kube: rc-kube run<br/>supervisor, execd, envd, ssh modules"]
      docker["container docker (optional): rc-kube run<br/>docker and gpu-cdi modules"]
    end
  end
  rcctl -- "Kubernetes API and Pod exec" --> api
  manager -- "watch, write" --> api
  manager --> needy
  manager -- "creates Pods, PVCs, Jobs" --> pod
  clients -- "HTTPS / SSH" --> gateway
  gateway -- "mTLS" --> rckube
```

| Component | Runs as | Runs where | Configured by |
| --- | --- | --- | --- |
| [rc-manager](#rc-manager) | <KubernetesDeployment /> `<release>-controller-manager` | Manager <KubernetesNamespace>namespace</KubernetesNamespace> | <TechHelm /> values, manager flags, `rc-manager-config` |
| [Sandbox Gateway](#data-plane-gateway) | <KubernetesDeployment /> `<release>-data-plane-gateway` (optional) | Manager namespace | `dataPlaneGateway.*` Helm values, gateway flags, `dataPlane` in `rc-manager-config` |
| [rc-kube](#rc-kube) | Entry point of each <RcWorkspace /> and <RcDevice /> <KubernetesPod /> | User namespaces | <RcPodManifest /> written by the <RcManager>manager</RcManager>; `runtime.rcKubeImage` |
| [rcctl](#rcctl) | CLI binary | User or CI machine | kubeconfig and command flags |
| [Warm pools](#warm-pools) | Idle Pods maintained by <RcWorkspaceWarmPool /> and <RcDeviceWarmPool /> | User namespaces | Pool spec, `defaults.workspace.warmPoolRef`, `rollouts` |
| [needy Actors](#needy-actors) | One needy daemon per namespace and one runner Pod per <RcActor /> | User namespaces with Actors | `needy` in `rc-manager-config` (startup only), Actor spec |
| [Optional subcharts](#optional-subcharts) | Community charts in the same Helm release | Respective namespaces and <KubernetesNode>nodes</KubernetesNode> | `<subchart>.enabled` and subchart values |

## rc-manager {#rc-manager}

Control plane binary `/manager` in `ghcr.io/nekomeowww/rc/controller`.

- **Role:** Reconciles rc <KubernetesCRD>custom resources</KubernetesCRD> into <KubernetesPod>Pods</KubernetesPod>, <KubernetesPVC>PVCs</KubernetesPVC>, <KubernetesJob>Jobs</KubernetesJob>, and <KubernetesSecret>Secrets</KubernetesSecret> (`buildControllerRegistrations` in [`cmd/rc-manager/main.go`](../../../../cmd/rc-manager/main.go)). Registers no admission webhooks; validation runs in CRD OpenAPI/CEL schemas and controllers, which report errors as status conditions.
- **Placement:** Runs in the manager <KubernetesNamespace>namespace</KubernetesNamespace> (for example `rc-system`). Keep leader election enabled when running multiple replicas so only one reconciles.
- **Communication:** Talks to the <Kubernetes /> API server, executes commands in <RcWorkspacePod>Workspace Pods</RcWorkspacePod> via Pod exec and the <RcKube /> process bridge, and creates archive Jobs plus <TechS3 /> STS credentials when archiving is enabled.
- **Endpoints (<TechHelm />):** `/healthz` and `/readyz` on `:8081`; HTTPS metrics with Kubernetes authentication on `:8443` ([Observability](../guide/operate/observability.md)).

| API group | Controllers |
| --- | --- |
| `configs.rc.ayaka.io` | <RcRuntimeDefinition /> (validates and sets `Accepted`), <RcCredential />, <RcAgentCredential />, and the `rc-manager-config` <KubernetesConfigMap /> watcher |
| `workspaces.rc.ayaka.io` | <RcWorkspace />, <RcWorkspaceEnvironment />, <RcWorkspaceWarmPool />, <RcWorkspaceExec />, <RcActor />, and the needy daemon |
| `repositories.rc.ayaka.io` | <RcRepository />, <RcRepositoryExec />, <RcRepositorySync />, <RcWorktree />, <RcWorktreeExec /> |
| `devices.rc.ayaka.io` | <RcDeviceDefinition />, <RcDevice />, <RcDeviceWarmPool /> |

Configuration:

| What | Where |
| --- | --- |
| Image, replicas, resources, RBAC, <KubernetesServiceAccount />, metrics, probes | <TechHelm /> values: `image.*`, `replicas`, `leaderElect`, `resources`, `serviceAccount.*`, `metrics.*`, `healthProbe.*` ([Helm Chart](helm.md#the-manager)) |
| Cluster-wide defaults (images, <TechDocker />, archiving, GPU, <RcDatad />, defaults, rollouts) | [`rc-manager-config`](manager-config.md), rendered from `managerConfig.config` |
| Flag overrides above the ConfigMap | `extraArgs` ([rc-manager](../reference/cli/rc-manager.md)) |
| S3 archive credentials, <TechOpenTelemetry /> export | `extraEnv` and `extraEnvFrom` |
| Per-runtime capabilities and placement | <RcRuntimeDefinition>RuntimeDefinitions</RcRuntimeDefinition> |

## Sandbox Gateway {#data-plane-gateway}

Optional ingress proxy (disabled by default) for <TechE2B /> `envd`, <TechOpenSandbox /> `execd`, and <TechSSH /> clients.

- **Role:** Authenticates requests with the <RcWorkspace /> access token (or a signed `/files` URL), locates the runtime <KubernetesPod />, and proxies traffic over mTLS to the in-Pod server. Pods accept only the gateway's SPIFFE ID ([Sandbox Gateway & mTLS](../guide/operate/security/sandbox-gateway.md)).
- **Placement:** Separate <KubernetesDeployment /> and <KubernetesService /> in the manager <KubernetesNamespace>namespace</KubernetesNamespace>, running `/manager data-plane-gateway` from the manager image ([`internal/datad/gateway`](../../../../internal/datad/gateway/)).
- **Communication:**
  - Accepts clients on HTTP `:8080`, an optional SSH port (for example `:2222`), and an optional unified TLS port multiplexing SSH and HTTPS (for example `:443`).
  - Reads Workspaces, Pods, and Secrets from the Kubernetes API server (read-only).
  - Obtains its SPIFFE identity from the Workload API socket (`csi` mode) or a projected Pod certificate (`podCertificate` mode).
  - Connects upstream to Workspace Pods on `execd` (`44772`), `envd` (`49983`), and SSH (`2222`).

Configuration:

| What | Where |
| --- | --- |
| Enablement, listeners, Service, resources | `dataPlaneGateway.*` Helm values ([Helm Chart](helm.md#data-plane-gateway)) |
| Gateway SPIFFE identity | `dataPlaneGateway.spiffe.*` Helm values |
| Rate limits, CORS, external TLS, SSH options | `dataPlaneGateway.extraArgs` ([Gateway flags](../guide/operate/security/sandbox-gateway.md#gateway-flags)) |
| Trusted gateway identity on <RcWorkspacePod>Workspace Pods</RcWorkspacePod> | `dataPlane.gatewaySPIFFEID` and `dataPlane.podCertificateSigner` in `rc-manager-config` |
| Per-Workspace <RcDatad /> enablement | `spec.dataPlane.enabled` on the Workspace |
| Supported SPIFFE modes per runtime | `capabilities.trust.spiffe.modes` in [RuntimeDefinition](runtime-definitions.md#capabilities) |

## rc-kube {#rc-kube}

In-Pod runtime daemon and entry point of every <TechLinux /> <RcWorkspacePod /> and <RcDevice /> Pod.

- **Role:** Reads the <RcPodManifest /> written by the <RcManager>manager</RcManager> and runs the <RcModule>Modules</RcModule> assigned to its container (`rc-kube run --container=NAME`).
- **Placement:** Mounted inside each Pod at `/opt/rc/bin` alongside `tini` via a <KubernetesImageVolume /> from `runtime.rcKubeImage`, requiring no changes to the <RcRunnerImage>runner image</RcRunnerImage>.
- **Communication:** Exposes a local supervisor control socket reached by the manager and <Rcctl /> via Pod exec (`rc-kube process ...`). Its <RcDatad /> servers accept mTLS connections solely from the <RcSandboxGateway />.
- **Configuration:** Managed automatically through the Pod Manifest from the Workspace spec, `rc-manager-config`, and the resolved <RcRuntimeDefinition />. Subcommands are listed in the [rc-kube reference](../reference/cli/rc-kube.md).

Core <RcModule>Modules</RcModule> ([`internal/rckube`](../../../../internal/rckube/), [`internal/datad/dataplane/dataplane.go`](../../../../internal/datad/dataplane/dataplane.go)):

| Container | Module | Responsibility |
| --- | --- | --- |
| `rc-kube` (runtime container) | `supervisor` | Starts, tracks, and logs Workspace processes; reports activity so idle suspension waits for active work. |
| `rc-kube` | `dataplane-identity`, `execd`, `envd`, `ssh` | mTLS <RcDatad /> servers (<TechOpenSandbox /> `execd`, <TechE2B /> `envd`, <TechSSH />); active only when datad is enabled on the <RcWorkspace />. |
| `rc-kube` | `initialize-actions`, `shell-activation`, `edit-session` | Lifecycle actions, <RcActivation>environment activation</RcActivation>, and environment edit sessions. |
| `docker` (sidecar when <TechDocker /> is on) | `docker` | Supervises `dockerd`, restarts it on exit, and starts it on first socket connection in lazy mode. |
| `docker` | `gpu-cdi` | Generates the CDI spec exposing the Pod's GPUs to nested containers; runs only when the sidecar receives a GPU. |
| `rc-kube` | `opsserver` | Container health probe listener. |
| `device` | `device` | Serves a Device Pod. |

Relevant settings:

| What | Where |
| --- | --- |
| `rc-kube` version for new Pods | `runtime.rcKubeImage`, or `rollouts.rcKubeImage` for a cohort |
| Docker sidecar | `spec.docker` on the Workspace; `docker` in `rc-manager-config` |
| datad servers | `spec.dataPlane.enabled` on the Workspace; `dataPlane` in `rc-manager-config` |
| Live Pod capability verification | Run `rc-kube modules --probe` (add `--runtime-definition FILE` to verify claims; see [RuntimeDefinitions](runtime-definitions.md#check-a-runtimedefinition-against-a-real-pod)) |

## rcctl {#rcctl}

Command-line client for users, agents, and operators.

- **Role:** Manages <RcWorkspace>Workspaces</RcWorkspace>, <RcWorkspaceEnvironment>Environments</RcWorkspaceEnvironment>, <RcRepository>Repositories</RcRepository>, <RcWorktree>Worktrees</RcWorktree>, <RcCredential>Credentials</RcCredential>, <RcDevice>Devices</RcDevice>, and executions. `rcctl doctor` runs read-only cluster audits covering `rc-manager-config` and <RcRuntimeDefinition>RuntimeDefinitions</RcRuntimeDefinition>.
- **Placement:** Runs on a user or CI host; not deployed in-cluster.
- **Communication:** Talks to the <Kubernetes /> API server using the active kubeconfig context, reaching <RcWorkspacePod>Workspace Pods</RcWorkspacePod> through Pod exec and the `rc-kube` process bridge without requiring the gateway.
- **Configuration:** `KUBECONFIG` / `--kubeconfig` and the caller's Kubernetes RBAC ([rcctl guide](../guide/cli/README.md), [rcctl reference](../reference/cli/rcctl.md)).

## Warm pools {#warm-pools}

Pools of pre-booted idle <KubernetesPod>Pods</KubernetesPod> enabling sub-second startup, reconciled by the <RcManager>manager</RcManager> in each pool's <KubernetesNamespace>namespace</KubernetesNamespace>.

- **<RcWorkspaceWarmPool />:** Maintains booted <TechLinux /> <RcWorkspacePod>Workspace Pods</RcWorkspacePod> with formatted home <KubernetesPVC>PVCs</KubernetesPVC> for immediate claim by new <RcWorkspace>Workspaces</RcWorkspace>.
- **<RcDeviceWarmPool />:** Maintains pre-booted, paused <RcDevice /> Pods.

Configuration:

| What | Where |
| --- | --- |
| Pool size and Pod template | WorkspaceWarmPool or DeviceWarmPool spec ([Warm pools](../guide/operate/warm-pools.md)) |
| Default pool for new Workspaces | `defaults.workspace.warmPoolRef.name` in `rc-manager-config` |
| Runtime and placement of warm Pods | <RcRuntimeDefinition /> matching the pool's own metadata |
| Gradual warm-Pod updates | `rollouts`; template hash changes replace idle warm Pods ([Rollouts and warm pools](rollouts.md#rollouts-and-warm-pools)) |

## needy Actors {#needy-actors}

[needy](https://github.com/needy-dev/needy) executes a driving program (such as a coding agent) inside an <RcActor /> — a networkless <TechFirecracker /> VM — forwarding commands to executor <RcWorkspace>Workspaces</RcWorkspace>. See [KVM](../guide/deploy/features/kvm.md#needy-actors) for `/dev/kvm` device provisioning.

- **Placement:** Disabled while `needy.image` is empty. When enabled, the <RcManager>manager</RcManager> runs one needy daemon <KubernetesDeployment /> per <KubernetesNamespace>namespace</KubernetesNamespace> containing Actors or executor Workspaces, and one runner <KubernetesPod /> per Actor on a <TechKVM /> <KubernetesNode>node</KubernetesNode>.
- **Communication:** Runners connect to the namespace daemon. The manager authenticates to the daemon with an admin token stored in a <KubernetesSecret />. Actor VMs reach external networks only through the daemon gateway, which blocks `needy.gatewayBlockCIDRs`.

Configuration:

| What | Where |
| --- | --- |
| needy image, KVM placement, daemon storage, NetworkPolicies | `needy` in `rc-manager-config` (startup only; see [Change needy settings](manager-config.md#change-needy-settings)) |
| `/dev/kvm` supplemental group | `needyKvmGroup` Helm value (`--needy-kvm-group`) or `needy.kvmGroup` |
| Single run | Actor resource (`workspaces.rc.ayaka.io`; see [Actor](../reference/crds/workspaces/actor.md)) |

## Optional subcharts {#optional-subcharts}

The <TechHelm>Helm chart</TechHelm> bundles optional cluster prerequisites (all disabled by default): Node Feature Discovery, `kata-deploy`, SPIRE, TopoLVM, the TrueNAS <KubernetesCSI>CSI driver</KubernetesCSI>, and the NFS CSI driver. See [Optional subcharts](helm.md#optional-subcharts) for installed components and related rc settings.

## See also {#see-also}

- [Configuration](README.md): configuration layers and precedence.
- [Concepts](../guide/get-started/concepts.md): Workspaces, Environments, Repositories, and related resources.
- [Isolation](../guide/operate/security/isolation.md): isolation boundaries per runtime.
