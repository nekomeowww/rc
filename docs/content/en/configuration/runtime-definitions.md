# RuntimeDefinitions

A **RuntimeDefinition** (`configs.rc.ayaka.io/v1alpha1`, cluster-scoped; short names `rdef`, `runtimedef`) declares the <RcCapability>capabilities</RcCapability>, update policy, and <KubernetesPod /> placement of a <KubernetesRuntimeClass /> for <RcWorkspace>Workspaces</RcWorkspace>, <RcWorkspaceWarmPool>WorkspaceWarmPools</RcWorkspaceWarmPool>, and <RcDevice /> Pods. Every field is documented in the [RuntimeDefinition reference](../reference/crds/configs/runtime-definition.md).

## What problem they solve {#what-problem-they-solve}

A Kubernetes <KubernetesRuntimeClass /> names a container runtime (`runc`, <TechGvisor />, <TechSysbox />, <TechKata>Kata</TechKata>), but does not expose what that runtime supports. Before creating a <KubernetesPod />, rc needs to know:

- Whether <TechDocker>Docker-in-Docker</TechDocker> is supported and under which isolation level.
- Which GPU attachment model applies.
- Which SPIFFE identity delivery modes work.
- Whether CPU and memory resize in place or require Pod replacement.
- Which home volume modes and <TechLXCFS /> mounts are valid.
- Which <KubernetesNode>nodes</KubernetesNode> can schedule the runtime.

rc ships **built-in presets** for common runtimes. Create a RuntimeDefinition only to override preset capabilities or attach node placement.

## How a workload gets its RuntimeDefinition {#how-a-workload-gets-its-runtimedefinition}

Controllers resolve a workload's runtime in seven steps ([`resolve.go`](../../../../internal/objects/configs/runtimedefinition/resolve.go)):

1. **Determine effective <KubernetesRuntimeClass />:** From `spec.runtimeClassName`, or from `defaults` and `docker.runtimeClass` in `rc-manager-config` (empty = cluster default runtime).
2. **Load built-in preset:** Matched by RuntimeClass prefix.
3. **Collect candidates:** RuntimeDefinitions with `Accepted=True` at their current generation whose `spec.match` selects the workload.
4. **Select a single winner:** Highest `spec.priority` wins. Ties fail with `RuntimeDefinitionTie`. Zero candidates leave the preset unchanged.
5. **Merge overrides and placement:** Winner fields override the preset ([How overrides merge](#how-overrides-merge)), then `spec.pod` merges with workload placement.
6. **Validate Features:** Every requested Feature (<TechDocker />, GPU, <RcDatad />) must have a compatible capability.
7. **Fingerprint comparison:** If a running Pod executes an older plan fingerprint, `spec.updatePolicy` governs replacement.

RuntimeDefinitions never stack — exactly one applies per workload. Include every capability override and placement constraint a workload cohort needs in that single definition.

### Matching {#matching}

All set fields in `spec.match` must match (logical AND); omitted fields match everything.

| Field | Matches |
| --- | --- |
| `runtimeClasses` | Glob patterns (<TechGo /> `path.Match`) against the effective RuntimeClass (e.g., `"kata-*"`); `""` matches the default runtime |
| `namespaces` | Glob patterns against the workload <KubernetesNamespace>namespace</KubernetesNamespace> |
| `labels` | Exact label key-value pairs that must all be present |
| `annotations` | Exact annotation key-value pairs that must all be present |
| `when` | CEL boolean expression with variables `name`, `uid`, `os`, `runtimeClass`, `labels`, `annotations`, `hasGPU`, `hasResourceClaims`, plus maps `workspace` and `env` (each including `namespace`) |

A <RcWorkspaceWarmPool /> matches on its own metadata, not on <RcWorkspace>Workspaces</RcWorkspace> that later claim its Pods.

### Update policy {#update-policy}

`spec.updatePolicy` governs running Pods when the resolved plan changes — due to editing the applied definition, switching winners, or changing a plan-fingerprinted <RcManager>manager</RcManager> setting ([rc-manager-config](manager-config.md#when-a-change-takes-effect)).

| Policy | Effect |
| --- | --- |
| `ReplaceWhenIdle` (default) | Marks the workload `Outdated` (`RuntimeDefinitionAdvanced`) and replaces the Pod once no processes are active. |
| `Pin` | Marks the workload `Outdated` and keeps the running Pod; the new plan applies on the next Pod recreation for another reason. |

- **Strict pinning:** If either the old or the new definition sets `Pin`, the workload stays pinned.
- **No silent fallback:** A workload with a running Pod never falls back to another definition. Deleting its applied definition or rendering it unaccepted fails resolution with `AppliedRuntimeDefinitionUnavailable` while keeping the Pod running; workloads without a Pod re-resolve normally.

## Built-in presets {#built-in-presets}

Selected by lowercase prefix of the <KubernetesRuntimeClass /> name ([`pkg/k8s/runtimedef/defaults.go`](../../../../pkg/k8s/runtimedef/defaults.go)):

| RuntimeClass prefix | Docker | GPU | SPIFFE modes | CPU and memory resize | Volume modes | LXCFS | Pod |
| --- | --- | --- | --- | --- | --- | --- | --- |
| `sysbox` | `unprivileged` | `hostDevice` | `CSI`, `PodCertificate` | `rebuild` | `Filesystem` | not supported | `hostUsers: false` |
| `kata` | `privileged` | `vfio` | `PodCertificate` | `rebuild` | `Filesystem`, `Block` | not supported | |
| `gvisor`, `runsc` | `disabled` | `nvproxy` | `CSI`, `PodCertificate` | `rebuild` | `Filesystem` | not supported | |
| anything else, including empty (`runc`) | `unsafePrivileged` | `hostDevice` | `CSI`, `PodCertificate` | `inPlace` | `Filesystem`, `Block` | supported | |

For example, `kata-clh-runtime-rs` matches the <TechKata>Kata</TechKata> preset. Any custom VM RuntimeClass without one of these prefixes falls into the `runc` row; write a RuntimeDefinition for it explicitly.

## Capabilities {#capabilities}

Union fields in `spec.capabilities` accept at most one branch as an empty object (e.g., `unprivileged: {}`); setting multiple branches is rejected by the <KubernetesCRD /> schema.

| Field | Values | Enforcement |
| --- | --- | --- |
| `docker` | one of `disabled`, `unprivileged`, `privileged`, `unsafePrivileged` | Controls `spec.docker`. `disabled` rejects Docker; `unsafePrivileged` (privileged Docker on the host kernel) also requires `docker.allowUnsafeDefaultRuntime: true` in `rc-manager-config`, otherwise failing with `FeatureGateRefused`. |
| `resources.gpu` | one of `disabled`, `hostDevice`, `nvproxy`, `vfio` | Controls `spec.gpu`. Under `gpu.mode: DRA`, `gpu.dra.driverType: VFIO` requires `vfio`; `HostDevice` requires `hostDevice` or `nvproxy`. |
| `resources.cpu.resizeBehavior`, `resources.memory.resizeBehavior` | one of `inPlace`, `rebuild` | In-place <KubernetesPod /> resize runs only when both are `inPlace`; otherwise resource changes replace the Pod. |
| `trust.spiffe.modes` | list of `CSI`, `PodCertificate` | Controls <RcDatad /> identity: requires `PodCertificate` when `dataPlane.podCertificateSigner` is set, and `CSI` otherwise. |
| `storage.volume.modes` | list of `Filesystem`, `Block` | Permitted home volume modes. Inherited default modes outside the list fall back to `Filesystem` or the first listed mode; explicit Workspace spec, rollout rule, or existing <KubernetesPVC /> mismatches fail. Docker volumes use `Block` only when `Block` is listed. |
| `storage.lxcfs.supported` | `true`, `false` | Mounts <TechLXCFS /> only when `true` and `runtime.lxcfsDir` is non-empty. |

Missing capabilities fail resolution with `IncompatibleRuntimeCapabilities`; rc never downgrades a requested Feature to a weaker mode.

> [!WARNING]
> rc trusts declared capabilities without runtime enforcement. Declaring `docker: {privileged: {}}` on a `runc` RuntimeClass bypasses `docker.allowUnsafeDefaultRuntime`. Declare only capabilities the runtime actually provides, and verify claims against a live Pod ([below](#check-a-runtimedefinition-against-a-real-pod)).

## Pod placement {#pod-placement}

`spec.pod` accepts native <Kubernetes /> `hostUsers`, `nodeSelector`, `affinity`, and `tolerations`, merged with workload placement per field ([`merge.go`](../../../../internal/objects/configs/runtimedefinition/merge.go)):

| Field | Merge rule |
| --- | --- |
| `nodeSelector` | Union of keys; identical key with different values conflicts. |
| `tolerations` | Deduplicated concatenation. |
| `affinity` | Single-sided; set on both sides conflicts. |
| `hostUsers` | Single-sided; set on both sides conflicts. |

Any conflict fails resolution with `RuntimeSchedulingConflict`.

## How overrides merge {#how-overrides-merge}

The winning RuntimeDefinition overrides the built-in preset field by field (`ApplyOverride` in [`definition.go`](../../../../pkg/k8s/runtimedef/definition.go)):

- **Omitted fields:** Keep the preset value.
- **Unions:** Replace the entire union (e.g., `gpu: {vfio: {}}` clears the preset's `hostDevice`).
- **Lists (`trust.spiffe.modes`, `storage.volume.modes`):** Replace the preset list completely.
- **`storage.lxcfs`:** Replaces the preset only when `supported` is explicitly set.
- **`spec.pod`:** `hostUsers` and `affinity` replace when set; `nodeSelector` and `tolerations` replace when non-empty.

## What the controller validates {#what-the-controller-validates}

The RuntimeDefinition controller maintains the `Accepted` condition ([`validate.go`](../../../../internal/objects/configs/runtimedefinition/validate.go)). Only definitions with `Accepted=True` at their current generation enter candidate selection.

| Check | Enforced by | Failure result |
| --- | --- | --- |
| Single union branch, enum values, list types | <KubernetesCRD /> OpenAPI + CEL schema | API server rejects write |
| Glob syntax in `match.namespaces` and `match.runtimeClasses` | Controller | `Accepted=False` (`Invalid`) |
| `match.when` compiles in the <RcManager>manager</RcManager> CEL environment | Controller | `Accepted=False` (`Invalid`) |
| Capability unions and duplicate list entries | Controller | `Accepted=False` (`Invalid`) |

Unaccepted definitions are skipped and recorded as skipped in `status.runtime` of any workload they would have matched.

## Set it with Helm {#set-it-with-helm}

Render cluster definitions via `runtimeDefinitions` in Helm values ([Helm Chart](helm.md#runtimedefinitions)):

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

Without <TechHelm />, apply with `kubectl apply -f` (sample: [`config/samples/configs_v1alpha1_runtimedefinition.yaml`](../../../../config/samples/configs_v1alpha1_runtimedefinition.yaml)).

## Examples {#examples}

### runc: keep Docker off the host kernel {#runc-keep-docker-off-the-host-kernel}

Refuse <TechDocker /> on the default runtime (even if `allowUnsafeDefaultRuntime` is enabled) and disable <TechLXCFS />:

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

`runtimeClasses: [""]` matches only workloads without a <KubernetesRuntimeClass />; setting `spec.docker` fails with `IncompatibleRuntimeCapabilities`.

### gVisor: route to gVisor nodes {#gvisor-route-to-gvisor-nodes}

The <TechGvisor /> preset already sets `docker: disabled` and `gpu: nvproxy`; add placement only:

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

### Kata: KVM nodes, Block storage, pinned Pods {#kata-kvm-nodes-block-storage-pinned-pods}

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

- `modes: ["Block"]` converts inherited `Filesystem` defaults to `Block`.
- `updatePolicy: Pin` preserves running <KubernetesPod>Pods</KubernetesPod> across future edits to this definition.
- Enabling <RcDatad /> on <TechKata>Kata</TechKata> Workspaces requires `dataPlane.podCertificateSigner` because the Kata preset supports only `PodCertificate`.

### GPU workloads on Sysbox {#gpu-workloads-on-sysbox}

Route only GPU workloads to GPU <KubernetesNode>nodes</KubernetesNode> while leaving non-GPU <TechSysbox /> Workspaces unpinned (from [`values-sysbox-dra-gpu.yaml`](../../../../charts/rc/examples/values-sysbox-dra-gpu.yaml)):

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

Assign a higher `priority` than any general `sysbox-*` definition to avoid `RuntimeDefinitionTie`.

## Check the result {#check-the-result}

```sh
# Is the definition accepted?
kubectl get runtimedefinitions

# Which definition and Features did a Workspace get?
kubectl -n <namespace> get workspace <name> -o jsonpath='{.status.runtime}'

# Why did resolution fail?
kubectl -n <namespace> get workspace <name> \
  -o jsonpath='{.status.conditions[?(@.type=="RuntimeResolved")]}'
```

`status.runtime` records the applied definition, plan fingerprint, enabled Features and modes, evaluated Feature Gates, and skipped definitions. `rcctl doctor` also audits all RuntimeDefinitions ([Doctor](../guide/operate/doctor.md)).

### Check a RuntimeDefinition against a real Pod {#check-a-runtimedefinition-against-a-real-pod}

`rc-kube modules --probe` runs read-only capability probes inside a <KubernetesPod />. Passing `--runtime-definition FILE` (JSON or YAML holding a RuntimeDefinition `spec` or <RcWorkspace /> `status.runtime`) compares declared claims against observed Pod behavior:

```sh
kubectl -n <namespace> exec <pod> -c rc-kube -- \
  /opt/rc/bin/rc-kube modules --probe --runtime-definition /tmp/rdef.yaml
```

The command is strictly read-only and always exits `0` ([`cmd/rc-kube/modules.go`](../../../../cmd/rc-kube/modules.go)).

## See also {#see-also}

- [RuntimeDefinition reference](../reference/crds/configs/runtime-definition.md): complete field schema.
- [Choose a Runtime](../guide/deploy/runtimes/README.md): runtime comparison and setup.
- [Isolation](../guide/operate/security/isolation.md): isolation guarantees per runtime.
