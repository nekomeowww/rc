# Configuration

This section explains how rc is configured: which parts you deploy, where each setting lives, and which setting wins when several layers set the same value. Exhaustive field lists are in the [Reference](../reference/README.md).

## Start here

<Cards>

<Card icon="i-lucide-boxes" title="Components" link="components.md">

Learn what runs where, what talks to what, and which settings configure each part.

</Card>

<Card icon="i-lucide-ship-wheel" title="Helm Chart" link="helm.md">

Install, configure, and upgrade rc with the Helm chart.

</Card>

<Card icon="i-lucide-sliders-horizontal" title="rc-manager-config" link="manager-config.md">

Set the cluster-wide defaults of the manager and change them without a restart.

</Card>

<Card icon="i-lucide-cpu" title="RuntimeDefinitions" link="runtime-definitions.md">

Describe what each RuntimeClass can do and where its Pods run.

</Card>

<Card icon="i-lucide-split" title="Progressive Rollouts" link="rollouts.md">

Give a new value to a group of Workspaces first, then widen or undo it.

</Card>

</Cards>

## The four layers

rc is configured in four layers. Each layer is a different kind of object. A different person usually owns it, and it changes at a different speed:

1. **Install-time values.** The <TechHelm>Helm chart</TechHelm> values (or the Kustomize manifests) decide which <KubernetesDeployment>Deployments</KubernetesDeployment>, <KubernetesService>Services</KubernetesService>, RBAC objects, and manager command line flags exist.
2. **Cluster defaults.** The `rc-manager-config` <KubernetesConfigMap /> holds cluster-wide defaults for the <RcManager>manager</RcManager>, such as <RcRunnerImage>runner images</RcRunnerImage>, <TechDocker>Docker-in-Docker</TechDocker>, archiving, GPU mode, and the <RcDatad /> identity.
3. **Cluster policy objects.** Cluster-scoped <KubernetesCRD>custom resources</KubernetesCRD> describe what a runtime or a device model can do and how its <KubernetesPod>Pods</KubernetesPod> are placed. A <RcRuntimeDefinition /> does this for a <KubernetesRuntimeClass />. A <RcDeviceDefinition /> does it for a device model.
4. **Per-object specs.** A <RcWorkspace />, <RcWorkspaceEnvironment />, <RcWorkspaceWarmPool />, <RcDevice />, or <RcRepository /> spec states what one object asks for.

| Layer | Where it lives | Who usually changes it | When a change takes effect | How-to | Reference |
| --- | --- | --- | --- | --- | --- |
| Helm values | `charts/rc/values.yaml` and your values file | Platform operator | On `helm upgrade` | [Helm Chart](helm.md) | [Helm values](../reference/helm-values.md) |
| Manager flags | The manager Deployment `args` | Platform operator | On manager restart | [Which value wins](#which-value-wins-in-the-manager) | [rc-manager](../reference/cli/rc-manager.md) |
| `rc-manager-config` | ConfigMap in the manager namespace, key `config.yaml` | Platform operator | On save (hot reload), except `needy` | [rc-manager-config](manager-config.md) | [Fields](../reference/manager-config.md) |
| RuntimeDefinition, DeviceDefinition | Cluster-scoped custom resources | Platform operator | On the next reconcile of each workload | [RuntimeDefinitions](runtime-definitions.md) | [RuntimeDefinition](../reference/crds/configs/runtime-definition.md), [DeviceDefinition](../reference/crds/devices/device-definition.md) |
| Workspace and other specs | Namespaced custom resources | Users, agents, `rcctl` | On the next reconcile of that object | [Concepts](../guide/get-started/concepts.md) | [Custom Resources](../reference/crds/README.md) |

The Helm chart renders the ConfigMap from `managerConfig.config` and RuntimeDefinitions from `runtimeDefinitions`. So with Helm, layers 1 to 3 can come from one values file. They are still separate at run time. You can edit the ConfigMap or a RuntimeDefinition directly, and the manager reads the live object. The next `helm upgrade` writes the values file back.

## Which value wins in the manager

The manager merges built-in defaults, the `rc-manager-config` document, supported `RC_ARCHIVE_*` environment variables, and the command line flags that are set, from lowest to highest precedence, into one validated, immutable snapshot. A flag left at its default does not override the <KubernetesConfigMap />. [rc-manager-config](manager-config.md#which-value-wins) explains the order and lists the flags of the Kustomize manifest that win over the document.

The Helm chart passes only a few flags; [The manager](helm.md#the-manager) lists them. Most `rc-manager-config` fields have a matching flag, for example `--runner-image` for `runtime.runnerImage`. The [field reference](../reference/manager-config.md) lists the flag or environment variable of each field.

## Which value wins for one Workspace

The manager snapshot is not the last word. For each <RcWorkspace />, the controller combines the snapshot with cluster policy and the Workspace spec. Read each row from lowest to highest precedence:

| Value | Order (low to high) |
| --- | --- |
| <TechLinux /> Workspace and <RcWorkspaceWarmPool /> <RcRunnerImage>runner image</RcRunnerImage> | `runtime.runnerImage` → `defaults.workspace.image` → matching `defaults.rules` in order → `rollouts.runnerImage.default` → first matching `rollouts.runnerImage` rule → `Workspace.spec.image` |
| <RcRepository /> and <RcWorktree /> runner image | `runtime.runnerImage` at manager startup. Restart the manager to pick up a change. |
| <KubernetesRuntimeClass /> | `defaults.workspace.runtimeClassName` (and matching rules) → `docker.runtimeClass` when <TechDocker /> is enabled → `Workspace.spec.runtimeClassName` |
| Home volume mode | `Filesystem` → `defaults.workspace.storage.volumeMode` and matching rules → `rollouts.homeVolumeMode` → `Workspace.spec.storage.volumeMode` |
| Workspace <KubernetesServiceAccount /> token automount | Runtime default (`true` on Linux and Windows, `false` on Darwin and Hyper-V VMs) → `defaults.workspace.automountServiceAccountToken` and matching rules (Linux and native Windows only) → `Workspace.spec.automountServiceAccountToken` |
| <RcWorkspaceEnvironment /> storage | `defaults.env` → matching rules with an `env` overlay → explicit storage fields on the WorkspaceEnvironment |
| <RcCapability>Capabilities</RcCapability> | Built-in preset of the RuntimeClass → the one <RcRuntimeDefinition /> that applies |
| <KubernetesPod /> placement (`nodeSelector`, `affinity`, `tolerations`, `hostUsers`) | The applied RuntimeDefinition and the workload's own settings, joined. A conflict fails resolution. |
| <RcDevice /> storage | Built-in `10Gi` → <RcDeviceDefinition /> `spec.defaults` → the Device or <RcDeviceWarmPool /> request |

Notes:

- `defaults.rules` see the RuntimeClass the Workspace has before defaults apply. Rollouts and RuntimeDefinitions see the RuntimeClass after defaults.
- Each WorkspaceWarmPool is matched with its own metadata, not the metadata of the Workspaces that later claim its Pods.
- Windows and Darwin Workspaces use their platform image settings (`runtime.windowsRunnerImage`, `runtime.darwinRunnerImage`) and skip the Linux placement defaults.
- An existing <KubernetesPVC /> or a clone source can constrain the home volume mode. An explicit request that conflicts with it fails planning.
- RuntimeDefinitions do not stack. Exactly one applies. See [RuntimeDefinitions](runtime-definitions.md).

Source: [`resolved_test.go`](../../../../internal/managerconfig/resolved_test.go), [`defaults_test.go`](../../../../internal/managerconfig/defaults_test.go), [`device.go`](../../../../internal/managerconfig/device.go), [`runtime_definition_test.go`](../../../../internal/controllers/workspaces/workspace/runtime_definition_test.go), and [`cmd/rc-manager/main.go`](../../../../cmd/rc-manager/main.go).

## What happens when you change a value

A <KubernetesConfigMap /> edit reloads without a restart, except for `needy`. [When a change takes effect](manager-config.md#when-a-change-takes-effect) lists what each kind of edit does to running <RcWorkspace>Workspaces</RcWorkspace>. The other layers:

| Change | Effect on running Workspaces |
| --- | --- |
| <RcRuntimeDefinition /> edit | Workspaces whose runtime plan changes become `Outdated` with reason `RuntimeDefinitionAdvanced`. `spec.updatePolicy` decides whether the <KubernetesPod /> is replaced when idle (`ReplaceWhenIdle`) or kept (`Pin`). |
| Workspace spec edit | The Workspace controller reconciles it. Some changes resize in place. Others replace the runtime Pod when no process is active. |

Source: the [Workspace runtime design](../../../design/workspace-runtime.md).

## Next steps

- [Installation](../guide/deploy/installation.md): install rc step by step.
- [Doctor](../guide/operate/doctor.md): check the configuration before an upgrade.
