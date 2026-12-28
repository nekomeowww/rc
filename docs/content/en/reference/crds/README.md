# Custom Resources

rc defines 16 <KubernetesCRD>custom resource</KubernetesCRD> kinds manageable via <Rcctl />, <KubernetesKubectl />, or any <Kubernetes /> client. Each kind's reference page lists all spec and status fields, types, defaults, and validation rules generated from `config/crd/bases/` (derived from the Go types).

Inspect live schemas on a cluster with `kubectl explain`, for example `kubectl explain workspaces.spec.dataPlane`.

::: warning
Every rc API is `v1alpha1`. Fields and behavior may change between releases without a deprecation period. Read the [Changelog](../../changelog.md) before upgrading.
:::

## Workspaces {#workspaces}

| Kind | Role |
| --- | --- |
| [Workspace](workspaces/workspace.md) | Persistent development environment: home volume, code mounts, credentials, and runtime <KubernetesPod /> running processes, services, and agents. |
| [WorkspaceEnvironment](workspaces/workspace-environment.md) | Reusable environment defined by an <RcEnvSpec /> supplying a Workspace's image and home, or prefix-mounted toolchains. |
| [WorkspaceExec](workspaces/workspace-exec.md) | rc-managed, at-most-once command executed in a <RcWorkspace /> or <RcEnvironmentDraft /> (created by `rcctl exec` and `rcctl run`). |
| [WorkspaceWarmPool](workspaces/workspace-warm-pool.md) | Pre-booted <TechLinux /> <RcWorkspacePod>Workspace runtime Pods</RcWorkspacePod> and home <KubernetesPVC>PVCs</KubernetesPVC> ready for instant claim. |
| [Actor](workspaces/actor.md) | Single needy run executing inside a <TechFirecracker /> VM and dispatching commands to executor Workspaces. |

## Repositories {#repositories}

| Kind | Role |
| --- | --- |
| [Repository](repositories/repository.md) | <TechGit /> remote mirrored into a persistent parent volume from which Worktrees clone. |
| [RepositorySync](repositories/repository-sync.md) | One-shot request to synchronize a <RcRepository /> with its remote. |
| [RepositoryExec](repositories/repository-exec.md) | One-shot command run against a Repository's parent volume in a <KubernetesJob />. |
| [Worktree](repositories/worktree.md) | Isolated checkout in a child volume cloned from a Repository and mounted into Workspaces. |
| [WorktreeExec](repositories/worktree-exec.md) | One-shot command run against a <RcWorktree /> child volume in a <KubernetesJob />. |

## Devices {#devices}

| Kind | Role |
| --- | --- |
| [DeviceDefinition](devices/device-definition.md) | Cluster-scoped specification of a supported virtual or physical device and its packaged assets. |
| [Device](devices/device.md) | Managed device instance provisioned from a <RcDeviceDefinition />. |
| [DeviceWarmPool](devices/device-warm-pool.md) | Pre-booted, paused <RcDevice /> Pods ready for fast claim and resume. |

## Configs {#configs}

| Kind | Role |
| --- | --- |
| [Credential](configs/credential.md) | References to <KubernetesSecret /> keys and delivery formats: SSH key, HTTP Basic, Bearer token, HTTP headers, or process files/env. |
| [AgentCredential](configs/agent-credential.md) | Credential file for a coding agent (such as Codex `auth.json`). |
| [RuntimeDefinition](configs/runtime-definition.md) | Cluster-wide <RcCapability>capabilities</RcCapability> and <KubernetesPod /> requirements per <KubernetesRuntimeClass /> ([RuntimeDefinitions](../../configuration/runtime-definitions.md)). |

## API groups {#api-groups}

| Group | Version | Kinds |
| --- | --- | --- |
| `workspaces.rc.ayaka.io` | `v1alpha1` | [Workspace](workspaces/workspace.md), [WorkspaceEnvironment](workspaces/workspace-environment.md), [WorkspaceExec](workspaces/workspace-exec.md), [WorkspaceWarmPool](workspaces/workspace-warm-pool.md), [Actor](workspaces/actor.md) |
| `repositories.rc.ayaka.io` | `v1alpha1` | [Repository](repositories/repository.md), [RepositorySync](repositories/repository-sync.md), [RepositoryExec](repositories/repository-exec.md), [Worktree](repositories/worktree.md), [WorktreeExec](repositories/worktree-exec.md) |
| `devices.rc.ayaka.io` | `v1alpha1` | [DeviceDefinition](devices/device-definition.md), [Device](devices/device.md), [DeviceWarmPool](devices/device-warm-pool.md) |
| `configs.rc.ayaka.io` | `v1alpha1` | [Credential](configs/credential.md), [AgentCredential](configs/agent-credential.md), [RuntimeDefinition](configs/runtime-definition.md) |

Common conventions:

- **Status and conditions:** Every kind exposes a `status` subresource with standard `metav1.Condition` entries in `status.conditions`; `Ready` is always derived from the controller's other conditions.
- **Scope:** <RcRuntimeDefinition /> and <RcDeviceDefinition /> are cluster-scoped; all other kinds are namespaced.
- **Terminology:** Follows [Terms and Concepts](../../../../TERMS_AND_CONCEPTS.md).

## See also {#see-also}

- [Labels & Annotations](../labels-and-annotations.md)
- [rc-manager-config](../../configuration/manager-config.md): cluster defaults for these resources.
- [Concepts](../../guide/get-started/concepts.md)
