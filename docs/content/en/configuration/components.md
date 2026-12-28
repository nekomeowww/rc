# Components

This page introduces every part of rc that an operator deploys or meets. For each part, it says what the part does, where it runs, what it talks to, and which settings configure it.

## Overview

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
| [Sandbox Gateway](#data-plane-gateway) | Deployment `<release>-data-plane-gateway` (optional) | Manager namespace | `dataPlaneGateway.*` Helm values, gateway flags, `dataPlane` in `rc-manager-config` |
| [rc-kube](#rc-kube) | The entry point of each <RcWorkspace /> and <RcDevice /> <KubernetesPod /> | User namespaces | <RcPodManifest /> written by the <RcManager>manager</RcManager>; `runtime.rcKubeImage` |
| [rcctl](#rcctl) | CLI binary | A user or CI machine | kubeconfig and command flags |
| [Warm pools](#warm-pools) | Idle Pods kept by <RcWorkspaceWarmPool /> and <RcDeviceWarmPool /> | User namespaces | The pool spec, `defaults.workspace.warmPoolRef`, `rollouts` |
| [needy Actors](#needy-actors) | A needy daemon per namespace and a runner Pod per <RcActor /> | User namespaces with Actors | `needy` in `rc-manager-config` (startup only), Actor spec |
| [Optional subcharts](#optional-subcharts) | Community charts in the same Helm release | Their own namespaces and <KubernetesNode>nodes</KubernetesNode> | `<subchart>.enabled` and the values under it |

## rc-manager

The manager is the control plane of rc. It is one binary, `/manager`, in the image `ghcr.io/nekomeowww/rc/controller`.

**What it does.** It runs the controllers that turn <KubernetesCRD>custom resources</KubernetesCRD> into <KubernetesPod>Pods</KubernetesPod>, <KubernetesPVC>PVCs</KubernetesPVC>, <KubernetesJob>Jobs</KubernetesJob>, and <KubernetesSecret>Secrets</KubernetesSecret>:

| API group | Controllers |
| --- | --- |
| `configs.rc.ayaka.io` | <RcRuntimeDefinition /> (validates and sets `Accepted`), <RcCredential />, <RcAgentCredential />, and the `rc-manager-config` <KubernetesConfigMap /> watcher |
| `workspaces.rc.ayaka.io` | <RcWorkspace />, <RcWorkspaceEnvironment />, <RcWorkspaceWarmPool />, <RcWorkspaceExec />, <RcActor />, and the needy daemon |
| `repositories.rc.ayaka.io` | <RcRepository />, <RcRepositoryExec />, <RcRepositorySync />, <RcWorktree />, <RcWorktreeExec /> |
| `devices.rc.ayaka.io` | <RcDeviceDefinition />, <RcDevice />, <RcDeviceWarmPool /> |

The list is `buildControllerRegistrations` in [`cmd/rc-manager/main.go`](../../../../cmd/rc-manager/main.go). The <RcManager>manager</RcManager> registers no admission webhooks. Validation happens in the <KubernetesCRD /> schemas (OpenAPI and CEL rules) and in the controllers, which report problems as status conditions.

**Where it runs.** In the manager <KubernetesNamespace>namespace</KubernetesNamespace> (for example `rc-system`). With more than one replica, keep leader election on, so only one replica reconciles.

**What it talks to.** The <Kubernetes /> API server. It runs commands in <RcWorkspacePod>Workspace Pods</RcWorkspacePod> through Pod exec and the `rc-kube` process bridge. With archiving on, it creates Jobs and STS credentials for <TechS3 />.

**How to configure it.**

| What | Where |
| --- | --- |
| Image, replicas, resources, RBAC, <KubernetesServiceAccount />, metrics, probes | <TechHelm /> values: `image.*`, `replicas`, `leaderElect`, `resources`, `serviceAccount.*`, `metrics.*`, `healthProbe.*`. See [Helm Chart](helm.md#the-manager). |
| Cluster-wide defaults (images, <TechDocker />, archiving, GPU, <RcDatad />, defaults, rollouts) | [`rc-manager-config`](manager-config.md), rendered from `managerConfig.config` |
| A setting that must win over the ConfigMap | A manager flag in `extraArgs`. See [rc-manager](../reference/cli/rc-manager.md). |
| Secrets for S3 archiving, <TechOpenTelemetry /> export | `extraEnv` and `extraEnvFrom` |
| What each runtime can do and where it runs | <RcRuntimeDefinition>RuntimeDefinitions</RcRuntimeDefinition> |

With the Helm chart, the manager serves `/healthz` and `/readyz` on `:8081` and metrics on `:8443` (HTTPS with Kubernetes authentication). See [Observability](../guide/operate/observability.md).

## Sandbox Gateway {#data-plane-gateway}

The gateway is the public entry point for <TechE2B /> `envd`, <TechOpenSandbox /> `execd`, and <TechSSH /> clients. It is optional and off by default.

**What it does.** It authenticates each request with the <RcWorkspace /> access token (or a signed `/files` URL), finds the Workspace runtime <KubernetesPod />, and forwards the request over mTLS to the server inside the Pod. The Pod accepts only the gateway's SPIFFE ID. See [Sandbox Gateway & mTLS](../guide/operate/security/sandbox-gateway.md).

**Where it runs.** As its own <KubernetesDeployment /> and <KubernetesService /> in the manager <KubernetesNamespace>namespace</KubernetesNamespace>. It runs the same image as the <RcManager>manager</RcManager>, with the subcommand `/manager data-plane-gateway` ([`internal/datad/gateway`](../../../../internal/datad/gateway/)).

**What it talks to.**

- Clients, on HTTP `:8080`, an optional SSH port (for example `:2222`), and an optional single TLS port that carries both SSH and HTTPS (for example `:443`).
- The Kubernetes API server, read-only: Workspaces, Pods, and Secrets.
- The SPIFFE Workload API socket (`csi` mode) or a projected Pod certificate (`podCertificate` mode), for its own identity.
- Workspace Pods, on the upstream ports: `execd` `44772`, `envd` `49983`, and SSH `2222`.

**How to configure it.**

| What | Where |
| --- | --- |
| Turn it on, listeners, Service, resources | `dataPlaneGateway.*` Helm values. See [Helm Chart](helm.md#data-plane-gateway). |
| Its SPIFFE identity | `dataPlaneGateway.spiffe.*` Helm values |
| Rate limits, CORS, external TLS, SSH options | Gateway flags in `dataPlaneGateway.extraArgs`. See [Gateway flags](../guide/operate/security/sandbox-gateway.md#gateway-flags). |
| The identity that <RcWorkspacePod>Workspace Pods</RcWorkspacePod> trust | `dataPlane.gatewaySPIFFEID` and `dataPlane.podCertificateSigner` in `rc-manager-config` |
| Which Workspaces serve <RcDatad /> | `spec.dataPlane.enabled` on each Workspace |
| Which runtimes support each SPIFFE mode | `capabilities.trust.spiffe.modes` in a [RuntimeDefinition](runtime-definitions.md#capabilities) |

## rc-kube

`rc-kube` is the in-Pod daemon. It runs as the entry point of every <TechLinux /> <RcWorkspacePod /> and <RcDevice /> Pod.

**What it does.** It reads the <RcPodManifest /> that the <RcManager>manager</RcManager> writes into the <KubernetesPod />, and runs the <RcModule>Modules</RcModule> of its container (`rc-kube run --container=NAME`). A Module is one part of the Pod's runtime with its own state. The main Modules are:

| Container | Module | Job |
| --- | --- | --- |
| `rc-kube` (the runtime container) | `supervisor` | Starts, tracks, and logs Workspace processes. Reports activity, so idle suspension waits for work in progress. |
| `rc-kube` | `dataplane-identity`, `execd`, `envd`, `ssh` | The <RcDatad /> servers: <TechOpenSandbox /> `execd`, <TechE2B /> `envd`, and <TechSSH />, over mTLS. They run only when the <RcWorkspace /> has datad on. |
| `rc-kube` | `initialize-actions`, `shell-activation`, `edit-session` | Lifecycle actions, <RcActivation>environment activation</RcActivation>, and environment edit sessions. |
| `docker` (sidecar, when <TechDocker /> is on) | `docker` | Runs `dockerd`, restarts it when it exits, and in lazy mode starts it on the first socket connection. |
| `docker` | `gpu-cdi` | Writes the CDI spec that lets nested containers use the Pod's GPUs. Runs only when the sidecar receives a GPU. |
| `rc-kube` | `opsserver` | The health listener of the container. |
| `device` | `device` | Serves a Device Pod. |

Source: the Module names in [`internal/rckube`](../../../../internal/rckube/) and [`internal/datad/dataplane/dataplane.go`](../../../../internal/datad/dataplane/dataplane.go).

**Where it runs.** Inside each Pod. The manager mounts the image `runtime.rcKubeImage` as an `ImageVolume`, so `rc-kube` and `tini` appear at `/opt/rc/bin` without changes to the <RcRunnerImage>runner image</RcRunnerImage>.

**What it talks to.** Its supervisor has a local control socket. The manager and `rcctl` reach it through Pod exec (`rc-kube process ...`). The datad servers accept mTLS connections from the gateway only.

**How to configure it.** You do not configure `rc-kube` directly. The manager decides its Modules from the Workspace spec, `rc-manager-config`, and the applied <RcRuntimeDefinition />, and writes them into the Pod Manifest.

| What | Where |
| --- | --- |
| The `rc-kube` version in new Pods | `runtime.rcKubeImage`, or `rollouts.rcKubeImage` for a cohort |
| Docker sidecar | `spec.docker` on the Workspace and the `docker` section of `rc-manager-config` |
| datad servers | `spec.dataPlane.enabled` on the Workspace and the `dataPlane` section |
| What a Pod really provides | Run `rc-kube modules --probe` in the Pod. With `--runtime-definition FILE`, it compares a RuntimeDefinition's claims with what the Pod provides. See [RuntimeDefinitions](runtime-definitions.md#check-a-runtimedefinition-against-a-real-pod). |

Subcommands are in the [rc-kube reference](../reference/cli/rc-kube.md).

## rcctl

`rcctl` is the command line tool for users, agents, and operators.

**What it does.** It creates and manages <RcWorkspace>Workspaces</RcWorkspace>, <RcWorkspaceEnvironment>Environments</RcWorkspaceEnvironment>, <RcRepository>Repositories</RcRepository>, <RcWorktree>Worktrees</RcWorktree>, <RcCredential>Credentials</RcCredential>, <RcDevice>Devices</RcDevice>, and executions. `rcctl doctor` audits a cluster read-only, including the <RcManager>manager</RcManager> config and <RcRuntimeDefinition>RuntimeDefinitions</RcRuntimeDefinition>.

**Where it runs.** On a user or CI machine. It is not deployed to the cluster.

**What it talks to.** The <Kubernetes /> API server, with the current kubeconfig context. It runs commands in <RcWorkspacePod>Workspace Pods</RcWorkspacePod> through Pod exec and the `rc-kube` process bridge, so it needs no gateway.

**How to configure it.** With the kubeconfig (`KUBECONFIG` or `--kubeconfig`) and the Kubernetes RBAC of that user. See [rcctl](../guide/cli/README.md) and the [rcctl reference](../reference/cli/rcctl.md).

## Warm pools

A warm pool keeps idle <KubernetesPod>Pods</KubernetesPod> ready, so a new object starts in less than a second.

- A **<RcWorkspaceWarmPool />** keeps booted <TechLinux /> <RcWorkspacePod>Workspace Pods</RcWorkspacePod> with formatted home <KubernetesPVC>PVCs</KubernetesPVC>. A new <RcWorkspace /> claims one instead of creating its own.
- A **<RcDeviceWarmPool />** keeps pre-booted, paused <RcDevice /> Pods.

**Where they run.** In the <KubernetesNamespace>namespace</KubernetesNamespace> of the pool. The <RcManager>manager</RcManager>'s warm pool controllers keep them.

**How to configure them.**

| What | Where |
| --- | --- |
| Size and template of a pool | The WorkspaceWarmPool or DeviceWarmPool spec. See [Warm pools](../guide/operate/warm-pools.md). |
| Which pool a Workspace claims from by default | `defaults.workspace.warmPoolRef.name` in `rc-manager-config` |
| Runtime and placement of warm Pods | The <RcRuntimeDefinition /> that matches the pool's own metadata |
| Change warm Pods gradually | `rollouts`. A change to the resolved template replaces idle warm Pods. See [Rollouts and warm pools](rollouts.md#rollouts-and-warm-pools). |

## needy Actors

[needy](https://github.com/needy-dev/needy) runs a driving program, such as a coding agent, in an <RcActor />: a <TechFirecracker /> VM with no network interface. Its commands go to <RcWorkspace>Workspaces</RcWorkspace> that serve as needy executors. [KVM](../guide/deploy/features/kvm.md#needy-actors) explains how runner Pods get `/dev/kvm`.

**Where they run.** The <RcManager>manager</RcManager> runs one needy daemon <KubernetesDeployment /> in each <KubernetesNamespace>namespace</KubernetesNamespace> that has an Actor or an executor Workspace. Each Actor gets a runner <KubernetesPod /> on a <TechKVM /> <KubernetesNode>node</KubernetesNode>. needy is off while `needy.image` is empty.

**What they talk to.** Runners dial the daemon. The manager talks to the daemon with an admin client token it keeps in a <KubernetesSecret />. The Actor VM reaches the network only through the daemon's gateway, which refuses `needy.gatewayBlockCIDRs`.

**How to configure them.**

| What | Where |
| --- | --- |
| needy image, KVM placement, daemon storage, NetworkPolicies | `needy` in `rc-manager-config`. Read at startup only. See [Change needy settings](manager-config.md#change-needy-settings). |
| The `/dev/kvm` group | `needyKvmGroup` Helm value (passes `--needy-kvm-group`) or `needy.kvmGroup` |
| One run | The Actor resource (`workspaces.rc.ayaka.io`). See [Actor](../reference/crds/workspaces/actor.md). |

## Optional subcharts

The Helm chart can install cluster prerequisites in the same release: Node Feature Discovery, `kata-deploy`, SPIRE, TopoLVM, the TrueNAS <KubernetesCSI>CSI driver</KubernetesCSI>, and the NFS CSI driver. Each is off by default. [Optional subcharts](helm.md#optional-subcharts) lists what each installs and the rc settings it relates to.

## See also

- [Configuration](README.md): the layers and their precedence.
- [Concepts](../guide/get-started/concepts.md): Workspaces, Environments, Repositories, and the other objects.
- [Isolation](../guide/operate/security/isolation.md): what each runtime isolates.
