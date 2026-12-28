# Warm Pools

A <RcWorkspaceWarmPool /> keeps pre-booted <TechLinux /> <KubernetesPod>Pods</KubernetesPod> and formatted home <KubernetesPVC>PVCs</KubernetesPVC> ready ahead of demand so fresh <RcWorkspace>Workspaces</RcWorkspace> claim a warm Pod in under one second instead of booting cold. Use warm pools in shared or high-churn <KubernetesNamespace>namespaces</KubernetesNamespace> that launch many fresh sandboxes. For cohort or percentage rollouts, see [Progressive Rollouts](../../configuration/rollouts.md).

## Prerequisites {#prerequisites}

<Prerequisites>
<Prerequisite title="The WorkspaceWarmPool CRD is installed" command="kubectl get crd workspacewarmpools.workspaces.rc.ayaka.io" />
<Prerequisite title="A Linux runtime and StorageClass that work for normal Workspaces" command="kubectl get runtimeclass
kubectl get storageclass">

See [Choose a Runtime](../deploy/runtimes/README.md) and [Storage volumes](storage-volumes.md).

</Prerequisite>
<Prerequisite title="Idle capacity for the warm Pods" command="kubectl -n <namespace> describe resourcequota">

The namespace has room for `spec.replicas` warm Pods and their PVCs. No output means the namespace has no quota.

</Prerequisite>
<Prerequisite title="You may create warm pools" command="kubectl -n <namespace> auth can-i create workspacewarmpools.workspaces.rc.ayaka.io" />
</Prerequisites>

## What a warm pool speeds up {#what-a-warm-pool-speeds-up}

| Scenario | Uses warm pool | Notes |
| --- | :---: | --- |
| Fresh <RcWorkspace /> create | Yes | Under 1 s; claims a booted <TechLinux /> <KubernetesPod /> (including <TechKata>Kata</TechKata> CLH microVMs) and a provisioned home <KubernetesPVC />. |
| `Block` (`virtio-blk`) and `Filesystem` PVCs | Yes | Supports both `volumeMode` values, optional `docker.enabled: true`, and `rc-manager-config` `rollouts`. |
| Wake of a `WarmSuspended` or `Archived` Workspace | No | Suspended Workspaces already own a bound home PVC or <TechS3 /> archive and must attach or restore it. |
| Workspace with `spec.dataPlane.enabled: true` | No | Falls back to a cold create (see [Limits](#limits)). |

## Limits {#limits}

> [!IMPORTANT]
> - **<RcDatad /> <RcWorkspace>Workspaces</RcWorkspace> create cold:** A per-Workspace SPIFFE ID (`spiffe://<trust-domain>/ns/<ns>/ws/<name>`) cannot be issued before claim time, so Workspaces with `spec.dataPlane.enabled: true` fall back to cold create.
> - **<TechKata>Kata</TechKata> requires an exact `spec.resources` match:** On `runc`, a claiming Workspace with different CPU or memory in the same QoS class resizes the adopted <KubernetesPod /> in place via `pods/resize`. Under Kata CLH, microVM vCPU and memory `limits` are fixed at boot, so `WorkspaceWarmPool.spec.resources` must match the Workspace exactly.

- **Namespace-scoped:** A `WorkspaceWarmPool` serves only its own <KubernetesNamespace>namespace</KubernetesNamespace>. In one-namespace-per-tenant layouts, replicating warm Pods in every tenant namespace multiplies idle cost—reserve warm pools for shared, busy, or active namespaces.
- **Simple Workspaces only:** A Workspace falls back to cold create if it sets any of: <RcWorkspaceEnvironment>Environments</RcWorkspaceEnvironment>, services, <KubernetesConfigMap /> or <KubernetesSecret /> refs, <RcCredential>Credentials</RcCredential> or <RcAgentCredential>AgentCredentials</RcAgentCredential>, mounts, a <RcActor>needy Actor</RcActor>, GPUs or resource claims, a <KubernetesServiceAccount />, priority class, <KubernetesNode>node</KubernetesNode> selector, tolerations, affinity, or a persistent <TechDocker /> volume. Non-<TechLinux>Linux</TechLinux> Workspaces also create cold.
- **Template match required:** Claiming requires matching image, Docker mode, <KubernetesRuntimeClass />, home volume mode, and QoS class.

## Create a warm pool {#create-a-warm-pool}

```yaml
apiVersion: workspaces.rc.ayaka.io/v1alpha1
kind: WorkspaceWarmPool
metadata:
  name: default-kata
  namespace: development
spec:
  replicas: 2
  image: ghcr.io/nekomeowww/rc/runner:<version>
  runtimeClassName: kata-clh-runtime-rs
  storage:
    storageClassName: topolvm-thin
    volumeMode: Block
    size: 20Gi
  resources:
    requests:
      cpu: "1"
      memory: 2Gi
    limits:
      cpu: "4"
      memory: 8Gi
  docker:
    enabled: true
```

Claim from the pool with `spec.warmPoolRef.name: default-kata` or `rcctl workspace create --warm-pool default-kata`.

## Claim from a pool by default {#claim-from-a-pool-by-default}

Route new <RcWorkspace>Workspaces</RcWorkspace> in `development` to `default-kata` when `spec.warmPoolRef` is omitted by adding a `defaults.rules` rule in `managerConfig.config`:

```yaml
managerConfig:
  config:
    defaults:
      rules:
        - name: dev-warm-pool
          matchNamespaces: ["development"]
          workspace:
            warmPoolRef:
              name: default-kata
```

## Rollouts and warm pools {#rollouts-and-warm-pools}

Each `WorkspaceWarmPool` evaluates `rc-manager-config` `rollouts.*` when warming <KubernetesPod>Pods</KubernetesPod>. When a rollout changes the resolved template, the controller replaces idle warm Pods without disturbing already-claimed <RcWorkspace>Workspaces</RcWorkspace> ([Progressive Rollouts](../../configuration/rollouts.md#rollouts-and-warm-pools)).

## Next steps {#next-steps}

- [Registries and upgrades](registries-and-upgrades.md): mirror images so warm <KubernetesPod>Pods</KubernetesPod> avoid public registry pulls.
- [Progressive Rollouts](../../configuration/rollouts.md): roll out warm pool template updates gradually.
- [Performance](performance.md): warm pool latency baselines.
