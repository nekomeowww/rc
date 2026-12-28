# Warm Pools

This page helps you set up a `WorkspaceWarmPool`, so that new <RcWorkspace>Workspaces</RcWorkspace> start in under one second.

A `WorkspaceWarmPool` keeps <TechLinux /> <KubernetesPod>Pods</KubernetesPod> booted and home <KubernetesPVC>PVCs</KubernetesPVC> formatted before anyone asks for them. A new Workspace claims one of these warm Pods instead of creating its own. Use a warm pool when a shared <KubernetesNamespace>namespace</KubernetesNamespace> creates many fresh sandboxes. For rollouts by cohort or percentage, see [Progressive Rollouts](../../configuration/rollouts.md).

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

## What a warm pool speeds up

| Scenario | Uses the warm pool | Notes |
| --- | :---: | --- |
| Fresh <RcWorkspace /> create | Yes | Under 1 s. Claims a booted <TechLinux /> <KubernetesPod /> (including <TechKata>Kata</TechKata> CLH microVMs) and a provisioned home <KubernetesPVC />. |
| `Block` (`virtio-blk`) and `Filesystem` PVCs | Yes | Both `volumeMode` values, optional `docker.enabled: true`, and `rc-manager-config` `rollouts` work. |
| Wake of a `WarmSuspended` or `Archived` Workspace | No | A suspended Workspace already owns its home PVC (or <TechS3 /> archive) and must attach or restore it. |
| Workspace with `spec.dataPlane.enabled: true` | No | Falls back to a cold create. See below. |

## Limits

> [!IMPORTANT]
> - **<RcDatad /> <RcWorkspace>Workspaces</RcWorkspace> create cold.** A per-Workspace SPIFFE ID (`spiffe://<trust-domain>/ns/<ns>/ws/<name>`) cannot exist before the claim, so a Workspace with `spec.dataPlane.enabled: true` falls back to a cold create.
> - **<TechKata>Kata</TechKata> needs an exact `spec.resources` match.** On `runc`, a claiming Workspace that asks for different CPU or memory in the same QoS class resizes the adopted <KubernetesPod /> in place with `pods/resize`. Under Kata CLH, microVM vCPU and memory `limits` are fixed at VM boot, so `WorkspaceWarmPool.spec.resources` must match the Workspace exactly.

- **One <KubernetesNamespace>namespace</KubernetesNamespace>.** A `WorkspaceWarmPool` serves only Workspaces in its own namespace. With one namespace per tenant, warm replicas in every tenant namespace multiply the idle cost. Use warm pools for shared or busy namespaces and for active tenants.
- **Simple Workspaces only.** A Workspace creates cold when it sets any of these: <RcWorkspaceEnvironment>Environments</RcWorkspaceEnvironment>, services, <KubernetesConfigMap /> or <KubernetesSecret /> references, <RcCredential>Credentials</RcCredential> or <RcAgentCredential>AgentCredentials</RcAgentCredential>, mounts, a <RcActor>needy Actor</RcActor>, a GPU or resource claims, a <KubernetesServiceAccount />, a priority class, a <KubernetesNode>node</KubernetesNode> selector, tolerations, affinity, or a persistent <TechDocker /> volume. Non-<TechLinux>Linux</TechLinux> Workspaces also create cold.
- **Matching template.** A Workspace claims a warm Pod only when the image, Docker mode, <KubernetesRuntimeClass />, home volume mode, and QoS class match.

## Create a warm pool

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

A <RcWorkspace /> claims from this pool when it sets `spec.warmPoolRef.name: default-kata`, or with `rcctl workspace create --warm-pool default-kata`.

## Claim from a pool by default

To make new <RcWorkspace>Workspaces</RcWorkspace> in `development` claim from `default-kata` when they omit `spec.warmPoolRef`, add a `defaults.rules` entry to `managerConfig.config`:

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

## Rollouts and warm pools

A `WorkspaceWarmPool` evaluates `rc-manager-config` `rollouts.*` when it warms a <KubernetesPod />. When a rollout changes the resolved template, the controller replaces idle warm Pods. <RcWorkspace>Workspaces</RcWorkspace> that already claimed a Pod are not disturbed. See [Progressive Rollouts](../../configuration/rollouts.md#rollouts-and-warm-pools).

## Next steps

- [Registries and upgrades](registries-and-upgrades.md): mirror images so warm <KubernetesPod>Pods</KubernetesPod> start without public pulls.
- [Progressive Rollouts](../../configuration/rollouts.md): change warm pool templates gradually.
- [Performance](performance.md): warm pool reference baselines.
