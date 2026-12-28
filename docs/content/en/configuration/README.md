# Configuration

rc configures clusters in four layers, from install manifests down to per-workload specs. Full field definitions: [Reference](../reference/README.md).

## The four layers {#the-four-layers}

1. **Install-time** — <KubernetesDeployment>Deployments</KubernetesDeployment>, <KubernetesService>Services</KubernetesService>, RBAC, and <RcManager>manager</RcManager> CLI flags (<TechHelm /> or Kustomize).
2. **Cluster defaults** — <RcRunnerImage>runner images</RcRunnerImage>, <TechDocker>Docker-in-Docker</TechDocker>, <RcStorageArchive>archiving</RcStorageArchive>, GPU mode, and <RcDatad /> identity (`rc-manager-config` <KubernetesConfigMap />).
3. **Cluster policy** — <RcRuntimeDefinition /> (<KubernetesRuntimeClass /> <RcCapability>capabilities</RcCapability> and placement) and <RcDeviceDefinition /> (device models).
4. **Per-object specs** — <RcWorkspace />, <RcWorkspaceEnvironment />, <RcWorkspaceWarmPool />, <RcDevice />, and <RcRepository /> requests.

| Layer | Location | Owner | Takes effect | Guide | Reference |
| --- | --- | --- | --- | --- | --- |
| <TechHelm /> values | `charts/rc/values.yaml` + custom values | Platform operator | On `helm upgrade` | [Helm Chart](helm.md) | [Helm values](../reference/helm-values.md) |
| <RcManager>Manager</RcManager> flags | Manager <KubernetesDeployment /> `args` | Platform operator | On manager restart | [Manager precedence](#which-value-wins-in-the-manager) | [rc-manager](../reference/cli/rc-manager.md) |
| `rc-manager-config` | Manager-<KubernetesNamespace>namespace</KubernetesNamespace> <KubernetesConfigMap /> (`config.yaml`) | Platform operator | Hot reload on save (except `needy`) | [rc-manager-config](manager-config.md) | [Fields](../reference/manager-config.md) |
| <RcRuntimeDefinition />, <RcDeviceDefinition /> | Cluster-scoped <KubernetesCRD>custom resources</KubernetesCRD> | Platform operator | Next workload reconcile | [RuntimeDefinitions](runtime-definitions.md) | [RuntimeDefinition](../reference/crds/configs/runtime-definition.md), [DeviceDefinition](../reference/crds/devices/device-definition.md) |
| <RcWorkspace /> and other specs | Namespaced <KubernetesCRD>custom resources</KubernetesCRD> | Users, agents, <Rcctl /> | Next object reconcile | [Concepts](../guide/get-started/concepts.md) | [Custom Resources](../reference/crds/README.md) |

- **<TechHelm />:** `managerConfig.config` renders `rc-manager-config` and `runtimeDefinitions` renders <RcRuntimeDefinition>RuntimeDefinitions</RcRuntimeDefinition>, keeping layers 1–3 in one values file.
- **Live edits:** At runtime they remain independent <Kubernetes /> objects; direct edits apply immediately until the next `helm upgrade` overwrites them.

## Manager precedence {#which-value-wins-in-the-manager}

The <RcManager>manager</RcManager> merges four sources into one validated, immutable snapshot (low to high):

1. Built-in defaults
2. `rc-manager-config` (`config.yaml`)
3. Supported `RC_ARCHIVE_*` environment variables
4. Explicitly set CLI flags

- **Default flags:** Unset flags yield to `rc-manager-config`. Most fields map to a CLI flag (e.g., `--runner-image` → `runtime.runnerImage`) or env var ([field reference](../reference/manager-config.md)).
- **<TechHelm />:** Passes only a small set of flags ([The manager](helm.md#the-manager)); everything else comes from the <KubernetesConfigMap />.
- **Kustomize:** Passes extra flags that override `rc-manager-config`; see [rc-manager-config](manager-config.md#which-value-wins) for merge rules and the override list.

## Per-Workspace precedence {#which-value-wins-for-one-workspace}

During reconciliation, controllers combine the <RcManager>manager</RcManager> snapshot, cluster policy, and object spec (low to high):

| Setting | Precedence (low to high) |
| --- | --- |
| <TechLinux /> <RcWorkspace /> / <RcWorkspaceWarmPool /> <RcRunnerImage>runner image</RcRunnerImage> | `runtime.runnerImage` → `defaults.workspace.image` → matching `defaults.rules` in order → `rollouts.runnerImage.default` → first matching `rollouts.runnerImage` rule → `Workspace.spec.image` |
| <RcRepository /> / <RcWorktree /> <RcRunnerImage>runner image</RcRunnerImage> | `runtime.runnerImage` at manager startup (restart manager to apply) |
| <KubernetesRuntimeClass /> | `defaults.workspace.runtimeClassName` (and matching rules) → `docker.runtimeClass` when <TechDocker /> is enabled → `Workspace.spec.runtimeClassName` |
| Home volume mode | `Filesystem` → `defaults.workspace.storage.volumeMode` and matching rules → `rollouts.homeVolumeMode` → `Workspace.spec.storage.volumeMode` |
| <RcWorkspace /> <KubernetesServiceAccount /> token automount | Runtime default (`true` on <TechLinux />/<TechWindows />; `false` on Darwin and Hyper-V VMs) → `defaults.workspace.automountServiceAccountToken` and matching rules (<TechLinux /> and native <TechWindows /> only) → `Workspace.spec.automountServiceAccountToken` |
| <RcWorkspaceEnvironment /> storage | `defaults.env` → matching rules with `env` overlay → explicit WorkspaceEnvironment storage fields |
| <RcCapability>Capabilities</RcCapability> | <KubernetesRuntimeClass /> built-in preset → single applicable <RcRuntimeDefinition /> |
| <KubernetesPod /> placement (`nodeSelector`, `affinity`, `tolerations`, `hostUsers`) | Applied <RcRuntimeDefinition /> merged with workload settings (conflicts fail resolution) |
| <RcDevice /> storage | Built-in `10Gi` → <RcDeviceDefinition /> `spec.defaults` → <RcDevice /> or <RcDeviceWarmPool /> request |

Resolution subtleties:

- **`defaults.rules` run before defaults:** Rules see the pre-default <KubernetesRuntimeClass />; rollouts and <RcRuntimeDefinition>RuntimeDefinitions</RcRuntimeDefinition> see the post-default RuntimeClass.
- **WarmPools match their own metadata:** Claiming <RcWorkspace>Workspaces</RcWorkspace> do not affect <RcWorkspaceWarmPool /> matching.
- **<TechWindows /> / Darwin skip <TechLinux /> defaults:** They read `runtime.windowsRunnerImage` / `runtime.darwinRunnerImage` and skip Linux placement defaults.
- **Existing storage constrains volume mode:** A pre-existing <KubernetesPVC /> or clone source restricts home volume mode; conflicting requests fail planning.
- **<RcRuntimeDefinition>RuntimeDefinitions</RcRuntimeDefinition> do not stack:** Exactly one applies per workload ([RuntimeDefinitions](runtime-definitions.md)).

Source: [`resolved_test.go`](../../../../internal/managerconfig/resolved_test.go), [`defaults_test.go`](../../../../internal/managerconfig/defaults_test.go), [`device.go`](../../../../internal/managerconfig/device.go), [`runtime_definition_test.go`](../../../../internal/controllers/workspaces/workspace/runtime_definition_test.go), [`cmd/rc-manager/main.go`](../../../../cmd/rc-manager/main.go).

## Live reload and change propagation {#what-happens-when-you-change-a-value}

- **`rc-manager-config`:** Hot-reloads in the <RcManager>manager</RcManager> without restart, except `needy` ([per-field effects](manager-config.md#when-a-change-takes-effect)).
- **<RcRuntimeDefinition />:** <RcWorkspace>Workspaces</RcWorkspace> whose resolved plan changes become `Outdated` (`RuntimeDefinitionAdvanced`); `spec.updatePolicy` replaces idle <KubernetesPod>Pods</KubernetesPod> (`ReplaceWhenIdle`) or keeps them (`Pin`).
- **<RcWorkspace /> spec:** Reconciled by the Workspace controller — some fields resize in place; others replace the <KubernetesPod /> once no processes are active.

Source: [Workspace runtime design](../../../design/workspace-runtime.md).

## In this section {#start-here}

<Cards>

<Card icon="i-lucide-boxes" title="Components" link="components.md">

Where binaries run, how they communicate, and what configures each.

</Card>

<Card icon="i-lucide-ship-wheel" title="Helm Chart" link="helm.md">

Install, configure, and upgrade rc with Helm.

</Card>

<Card icon="i-lucide-sliders-horizontal" title="rc-manager-config" link="manager-config.md">

Cluster-wide defaults and live reload without restart.

</Card>

<Card icon="i-lucide-cpu" title="RuntimeDefinitions" link="runtime-definitions.md">

Capabilities and Pod placement per RuntimeClass.

</Card>

<Card icon="i-lucide-split" title="Progressive Rollouts" link="rollouts.md">

Roll out new defaults to a subset of Workspaces, then expand or revert.

</Card>

</Cards>

## Next steps {#next-steps}

- [Installation](../guide/deploy/installation.md): deploy rc step by step.
- [Doctor](../guide/operate/doctor.md): validate cluster configuration before upgrading.
