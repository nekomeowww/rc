# RuntimeDefinitions

This page explains what a RuntimeDefinition is, how rc picks one for a workload, and how to write one. Every field is in the [RuntimeDefinition reference](../reference/crds/configs/runtime-definition.md).

## What problem they solve

A Kubernetes <KubernetesRuntimeClass /> names a container runtime, such as `runc`, <TechGvisor />, <TechSysbox />, or <TechKata>Kata</TechKata>. It does not say what the runtime can do. rc must know that before it creates a <KubernetesPod />:

- Can this runtime run <TechDocker>Docker-in-Docker</TechDocker>, and how safely?
- How does it expose GPUs?
- Which SPIFFE identity delivery does it support?
- Can it resize CPU and memory in place, or must the Pod be replaced?
- Which home volume modes and <TechLXCFS /> mounts does it support?
- Which <KubernetesNode>nodes</KubernetesNode> can run it?

A **RuntimeDefinition** answers these questions for a group of workloads. It is a cluster-scoped resource (`configs.rc.ayaka.io/v1alpha1`, short names `rdef` and `runtimedef`), so the platform operator manages each runtime's policy as its own object. <RcWorkspace>Workspaces</RcWorkspace>, <RcWorkspaceWarmPool>WorkspaceWarmPools</RcWorkspaceWarmPool>, and <RcDevice /> Pods use it.

You do not need a RuntimeDefinition for every runtime. rc has a **built-in preset** for each common runtime. A RuntimeDefinition only changes what differs from the preset, and adds placement.

## How a workload gets its RuntimeDefinition

The controller resolves the runtime of each workload in these steps ([`resolve.go`](../../../../internal/objects/configs/runtimedefinition/resolve.go)):

1. **Find the effective <KubernetesRuntimeClass />.** This is `spec.runtimeClassName`, or the RuntimeClass from `defaults` and `docker.runtimeClass` in `rc-manager-config`. An empty name means the cluster's default runtime.
2. **Take the built-in preset** of that RuntimeClass.
3. **Find the candidates.** A candidate is a RuntimeDefinition that is `Accepted=True` at its current generation and whose `spec.match` selects the workload.
4. **Pick one winner.** The candidate with the highest `spec.priority` wins. If two or more share the highest priority, resolution fails with `RuntimeDefinitionTie`. If no candidate exists, only the preset applies.
5. **Merge.** The winner's fields override the preset (see [How overrides merge](#how-overrides-merge)). Then its <KubernetesPod /> placement joins the workload's own placement.
6. **Check the Features.** Each Feature the workload asks for (<TechDocker />, GPU, <RcDatad />) must have a matching capability.
7. **Compare with the running Pod.** The result is a plan with a fingerprint. If a Pod runs an older plan, `spec.updatePolicy` decides what happens.

RuntimeDefinitions do not stack. Exactly one applies. Put everything a group of workloads needs into one definition.

### Matching

`spec.match` selects workloads. All set fields must match (logical AND). An empty field matches every workload.

| Field | Matches |
| --- | --- |
| `runtimeClasses` | Glob patterns (<TechGo /> `path.Match`) against the effective RuntimeClass, for example `"kata-*"`. `""` matches the default runtime. |
| `namespaces` | Glob patterns against the workload <KubernetesNamespace>namespace</KubernetesNamespace> |
| `labels` | Label key-value pairs that must all be present |
| `annotations` | Annotation key-value pairs that must all be present |
| `when` | A CEL boolean expression. Variables: `name`, `uid`, `runtimeClass`, `labels`, `annotations`, `hasGPU`, `hasResourceClaims`, and the maps `workspace` and `env`, which also hold `namespace`. |

A WorkspaceWarmPool matches with its own metadata, not with the metadata of the <RcWorkspace>Workspaces</RcWorkspace> that later claim its Pods.

### Update policy

`spec.updatePolicy` decides what happens to a workload that already has a Pod when its plan changes. A plan changes when you edit the applied definition, when another definition starts to win, or when a <RcManager>manager</RcManager> setting that is part of the plan changes (see [rc-manager-config](manager-config.md#when-a-change-takes-effect)).

| Policy | Effect |
| --- | --- |
| `ReplaceWhenIdle` (default) | The workload becomes `Outdated` with reason `RuntimeDefinitionAdvanced`. The controller replaces the Pod when no process is active. |
| `Pin` | The workload becomes `Outdated` and keeps its Pod. The new plan applies the next time a Pod is created for another reason. |

If either the old or the new definition says `Pin`, the workload pins.

A workload that has a Pod never falls back to another definition. If you delete its applied definition, or the definition stops being accepted, resolution fails with `AppliedRuntimeDefinitionUnavailable` and the Pod keeps running. A workload without a Pod resolves again.

## Built-in presets

The preset is chosen by the lowercase prefix of the <KubernetesRuntimeClass /> name ([`pkg/k8s/runtimedef/defaults.go`](../../../../pkg/k8s/runtimedef/defaults.go)):

| RuntimeClass prefix | Docker | GPU | SPIFFE modes | CPU and memory resize | Volume modes | LXCFS | Pod |
| --- | --- | --- | --- | --- | --- | --- | --- |
| `sysbox` | `unprivileged` | `hostDevice` | `CSI`, `PodCertificate` | `rebuild` | `Filesystem` | not supported | `hostUsers: false` |
| `kata` | `privileged` | `vfio` | `PodCertificate` | `rebuild` | `Filesystem`, `Block` | not supported | |
| `gvisor`, `runsc` | `disabled` | `nvproxy` | `CSI`, `PodCertificate` | `rebuild` | `Filesystem` | not supported | |
| anything else, including empty (`runc`) | `unsafePrivileged` | `hostDevice` | `CSI`, `PodCertificate` | `inPlace` | `Filesystem`, `Block` | supported | |

A RuntimeClass named, for example, `kata-clh-runtime-rs` gets the <TechKata>Kata</TechKata> preset. A RuntimeClass whose name has none of these prefixes gets the last row, even if it runs a VM. Write a RuntimeDefinition for it.

## Capabilities

`spec.capabilities` describes what the runtime can do. Some fields are unions: set at most one branch, as an empty object such as `unprivileged: {}`. The <KubernetesCRD /> rejects a union with two branches.

| Field | Values | What rc does with it |
| --- | --- | --- |
| `docker` | one of `disabled`, `unprivileged`, `privileged`, `unsafePrivileged` | The <TechDocker /> mode of `spec.docker`. `disabled` rejects Docker. `unsafePrivileged` (privileged Docker on the host kernel) also needs `docker.allowUnsafeDefaultRuntime: true` in `rc-manager-config`, or resolution fails with `FeatureGateRefused`. |
| `resources.gpu` | one of `disabled`, `hostDevice`, `nvproxy`, `vfio` | The GPU mode of `spec.gpu`. With `gpu.mode: DRA`, `gpu.dra.driverType: VFIO` needs `vfio`, and `HostDevice` needs `hostDevice` or `nvproxy`. |
| `resources.cpu.resizeBehavior`, `resources.memory.resizeBehavior` | one of `inPlace`, `rebuild` | Only when both are `inPlace` does rc resize a running <KubernetesPod /> in place. Otherwise a resource change replaces the Pod. |
| `trust.spiffe.modes` | list of `CSI`, `PodCertificate` | The <RcDatad /> identity. A <RcWorkspace /> with datad on needs `PodCertificate` when `dataPlane.podCertificateSigner` is set, and `CSI` otherwise. |
| `storage.volume.modes` | list of `Filesystem`, `Block` | Allowed home volume modes. If an inherited default mode is not allowed, rc uses `Filesystem`, or the first listed mode. A mode that is not allowed fails when it comes from the Workspace spec, a rollout rule, or an existing <KubernetesPVC />. The Docker volume uses `Block` only when `Block` is listed. |
| `storage.lxcfs.supported` | `true`, `false` | rc mounts <TechLXCFS /> only when this is `true` and `runtime.lxcfsDir` is set. |

If a Feature has no matching capability, resolution fails with `IncompatibleRuntimeCapabilities`. rc never picks a weaker mode for a workload.

> [!WARNING]
> rc trusts a RuntimeDefinition. It does not check that the runtime really isolates what the definition claims. For example, a definition that says `docker: {privileged: {}}` for a `runc` RuntimeClass bypasses the `docker.allowUnsafeDefaultRuntime` gate. Claim only what the runtime provides. To check a claim on a real Pod, see [below](#check-a-runtimedefinition-against-a-real-pod).

## Pod placement

`spec.pod` uses the native <Kubernetes /> field names and types: `hostUsers`, `nodeSelector`, `affinity`, and `tolerations`. They join the workload's own settings by one rule per field:

| Field | Rule |
| --- | --- |
| `nodeSelector` | Keys join. The same key with different values is a conflict. |
| `tolerations` | Lists join, without duplicates. |
| `affinity` | Belongs to whichever side sets it. Set on both sides is a conflict. |
| `hostUsers` | Same as `affinity`. |

A conflict fails resolution with `RuntimeSchedulingConflict`. Source: [`merge.go`](../../../../internal/objects/configs/runtimedefinition/merge.go).

## How overrides merge

The winner overrides the preset field by field ([`definition.go`](../../../../pkg/k8s/runtimedef/definition.go), `ApplyOverride`):

- A field you leave out keeps the preset value.
- A union you set replaces the whole union. Setting `gpu: {vfio: {}}` removes the preset's `hostDevice`.
- A list you set (`trust.spiffe.modes`, `storage.volume.modes`) replaces the preset list.
- `storage.lxcfs` replaces the preset only when `supported` is set.
- In `spec.pod`, `hostUsers` and `affinity` replace when set. `nodeSelector` and `tolerations` replace when not empty.

## What the controller validates

The RuntimeDefinition controller sets the `Accepted` condition ([`validate.go`](../../../../internal/objects/configs/runtimedefinition/validate.go)). Only `Accepted=True` at the current generation makes a definition a candidate.

| Check | Where |
| --- | --- |
| At most one branch per union, enum values, list types | <KubernetesCRD /> schema (OpenAPI and CEL). The API server rejects the object. |
| Glob patterns in `match.namespaces` and `match.runtimeClasses` | Controller. `Accepted=False`, reason `Invalid`. |
| `match.when` compiles in the <RcManager>manager</RcManager>'s CEL environment | Controller. `Accepted=False`, reason `Invalid`. |
| Capability unions and duplicate modes in lists | Controller. `Accepted=False`, reason `Invalid`. |

A definition that is not accepted is skipped. If it would have selected a workload, the workload lists it as skipped in `status.runtime`.

## Set it with Helm

The chart renders each entry of `runtimeDefinitions` as a RuntimeDefinition. See [Helm Chart](helm.md#runtimedefinitions).

```yaml
runtimeDefinitions:
  - name: kata-nodes
    spec:
      match:
        runtimeClasses: ["kata-*"]
      pod:
        nodeSelector:
          feature.node.kubernetes.io/kvm: "true"
```

Without <TechHelm />, apply the object with `kubectl apply -f`. A sample is in [`config/samples/configs_v1alpha1_runtimedefinition.yaml`](../../../../config/samples/configs_v1alpha1_runtimedefinition.yaml).

## Examples

### runc: keep Docker off the host kernel

The `runc` preset allows privileged <TechDocker /> behind the unsafe gate. To refuse Docker on the default runtime even if someone turns the gate on, and to turn <TechLXCFS /> off:

```yaml
apiVersion: configs.rc.ayaka.io/v1alpha1
kind: RuntimeDefinition
metadata:
  name: default-runtime
spec:
  match:
    runtimeClasses: [""]
  capabilities:
    docker:
      disabled: {}
    storage:
      lxcfs:
        supported: false
```

`runtimeClasses: [""]` selects only workloads with no <KubernetesRuntimeClass />. A <RcWorkspace /> on this runtime that sets `spec.docker` fails with `IncompatibleRuntimeCapabilities`.

### gVisor: route to gVisor nodes

The gVisor preset already disables Docker and uses `nvproxy` for GPUs. Add only the placement:

```yaml
apiVersion: configs.rc.ayaka.io/v1alpha1
kind: RuntimeDefinition
metadata:
  name: gvisor-nodes
spec:
  match:
    runtimeClasses: ["gvisor"]
  pod:
    nodeSelector:
      sandbox.example.com/runtime: gvisor
    tolerations:
      - key: sandbox.example.com/gvisor
        operator: Exists
        effect: NoSchedule
```

### Kata: KVM nodes, Block storage, pinned Pods

```yaml
apiVersion: configs.rc.ayaka.io/v1alpha1
kind: RuntimeDefinition
metadata:
  name: kata-clh
spec:
  updatePolicy: Pin
  match:
    runtimeClasses: ["kata-*"]
  pod:
    nodeSelector:
      feature.node.kubernetes.io/kvm: "true"
  capabilities:
    storage:
      volume:
        modes: ["Block"]
```

With `modes: ["Block"]`, new homes that only inherit `Filesystem` get `Block`. `updatePolicy: Pin` keeps running <KubernetesPod>Pods</KubernetesPod> when you later edit this definition. <RcDatad /> Workspaces on <TechKata>Kata</TechKata> need `dataPlane.podCertificateSigner`, because the Kata preset supports only `PodCertificate`.

### GPU workloads on Sysbox

Send only GPU workloads to GPU <KubernetesNode>nodes</KubernetesNode>, and leave other <TechSysbox /> Workspaces where they are. This is the definition in [`values-sysbox-dra-gpu.yaml`](../../../../charts/rc/examples/values-sysbox-dra-gpu.yaml):

```yaml
apiVersion: configs.rc.ayaka.io/v1alpha1
kind: RuntimeDefinition
metadata:
  name: sysbox-gpu-nodes
spec:
  priority: 50
  match:
    runtimeClasses: ["sysbox-*"]
    when: "hasGPU || hasResourceClaims"
  pod:
    nodeSelector:
      accelerator: nvidia-gpu
  capabilities:
    docker:
      unprivileged: {}
    resources:
      gpu:
        hostDevice: {}
    storage:
      volume:
        modes: ["Filesystem"]
```

If you also have a general `sysbox-*` definition, give this one a higher `priority` than it. Two definitions that select the same workload at the same priority fail with `RuntimeDefinitionTie`.

## Check the result

```sh
# Is the definition accepted?
kubectl get runtimedefinitions

# Which definition and Features did a Workspace get?
kubectl -n <namespace> get workspace <name> -o jsonpath='{.status.runtime}'

# Why did resolution fail?
kubectl -n <namespace> get workspace <name> \
  -o jsonpath='{.status.conditions[?(@.type=="RuntimeResolved")]}'
```

`status.runtime` holds the applied definition, the plan fingerprint, the enabled Features with their modes, the Feature Gates consulted, and skipped definitions. `rcctl doctor` also audits RuntimeDefinitions. See [Doctor](../guide/operate/doctor.md).

### Check a RuntimeDefinition against a real Pod

`rc-kube modules --probe` runs read-only probes inside a <KubernetesPod /> and reports what the Pod really provides. With `--runtime-definition FILE`, it compares each claim in the file with the probe results. FILE holds a RuntimeDefinition `spec` or a <RcWorkspace /> `status.runtime`, in JSON or YAML.

```sh
kubectl -n <namespace> exec <pod> -c rc-kube -- \
  /opt/rc/bin/rc-kube modules --probe --runtime-definition /tmp/rdef.yaml
```

The command changes nothing and exits `0` whatever it finds. Source: [`cmd/rc-kube/modules.go`](../../../../cmd/rc-kube/modules.go).

## See also

- [RuntimeDefinition reference](../reference/crds/configs/runtime-definition.md): every field.
- [Choose a Runtime](../guide/deploy/runtimes/README.md): compare and install the runtimes.
- [Isolation](../guide/operate/security/isolation.md): what each runtime isolates.
