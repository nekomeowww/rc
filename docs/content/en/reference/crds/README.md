# Custom Resources

Every rc object is a Kubernetes custom resource, so you can read and change it with `rcctl`, `kubectl`, or any Kubernetes client. rc defines 16 kinds. Each kind has its own reference page that lists every spec and status field, with its type, default, and validation. The pages are generated from the CRD schemas in `config/crd/bases/`, which are generated from the Go types.

You can also read a schema from a cluster with `kubectl explain`, for example `kubectl explain workspaces.spec.dataPlane`.

::: warning
Every rc API is `v1alpha1`. Fields and behavior may change between releases without a deprecation period. Read the [Changelog](../../changelog.md) before you upgrade.
:::

## Workspaces

| Kind | What it is |
| --- | --- |
| [Workspace](workspaces/workspace.md) | A persistent development machine: a home volume, code mounts, credentials, and a runtime Pod that runs processes, services, and agents. |
| [WorkspaceEnvironment](workspaces/workspace-environment.md) | A reusable environment, defined by an EnvSpec, that provides a Workspace's image and home or adds tools under a prefix. |
| [WorkspaceExec](workspaces/workspace-exec.md) | One rc-managed, at-most-once command in a Workspace or an environment draft. `rcctl exec` and `rcctl run` create them. |
| [WorkspaceWarmPool](workspaces/workspace-warm-pool.md) | Pre-booted Linux Workspace runtime Pods and home PVCs that a new Workspace can claim instead of starting cold. |
| [Actor](workspaces/actor.md) | One needy run, whose actor runs in a Firecracker VM and sends commands to executor Workspaces. |

## Repositories

| Kind | What it is |
| --- | --- |
| [Repository](repositories/repository.md) | A Git remote mirrored into a persistent parent volume, which Worktrees clone from. |
| [RepositorySync](repositories/repository-sync.md) | A one-time request to synchronize a Repository with its remote. |
| [RepositoryExec](repositories/repository-exec.md) | A one-time command run in a Repository's parent volume, in a Job. |
| [Worktree](repositories/worktree.md) | An isolated checkout in its own child volume, cloned from a Repository. Workspaces mount Worktrees. |
| [WorktreeExec](repositories/worktree-exec.md) | A one-time command run in a Worktree's child volume, in a Job. |

## Devices

| Kind | What it is |
| --- | --- |
| [DeviceDefinition](devices/device-definition.md) | A cluster-scoped description of a supported virtual or physical device and its pre-packaged assets. |
| [Device](devices/device.md) | A managed device instance created from a DeviceDefinition. |
| [DeviceWarmPool](devices/device-warm-pool.md) | Pre-booted, paused Device Pods ready for fast claim and resume. |

## Configs

| Kind | What it is |
| --- | --- |
| [Credential](configs/credential.md) | References to Secret keys plus the way to present them: SSH key, HTTP Basic, Bearer token, HTTP headers, or process files and env. |
| [AgentCredential](configs/agent-credential.md) | The credential file of one coding agent, such as a Codex `auth.json`. |
| [RuntimeDefinition](configs/runtime-definition.md) | Cluster-wide capabilities and Pod requirements of a RuntimeClass. See [RuntimeDefinitions](../../configuration/runtime-definitions.md). |

## API groups

| Group | Version | Kinds |
| --- | --- | --- |
| `workspaces.rc.ayaka.io` | `v1alpha1` | [Workspace](workspaces/workspace.md), [WorkspaceEnvironment](workspaces/workspace-environment.md), [WorkspaceExec](workspaces/workspace-exec.md), [WorkspaceWarmPool](workspaces/workspace-warm-pool.md), [Actor](workspaces/actor.md) |
| `repositories.rc.ayaka.io` | `v1alpha1` | [Repository](repositories/repository.md), [RepositorySync](repositories/repository-sync.md), [RepositoryExec](repositories/repository-exec.md), [Worktree](repositories/worktree.md), [WorktreeExec](repositories/worktree-exec.md) |
| `devices.rc.ayaka.io` | `v1alpha1` | [DeviceDefinition](devices/device-definition.md), [Device](devices/device.md), [DeviceWarmPool](devices/device-warm-pool.md) |
| `configs.rc.ayaka.io` | `v1alpha1` | [Credential](configs/credential.md), [AgentCredential](configs/agent-credential.md), [RuntimeDefinition](configs/runtime-definition.md) |

Every kind has a `status` subresource. Conditions are standard `metav1.Condition` entries in `status.conditions`. For each kind, `Ready` is derived from the other conditions its controller reports. RuntimeDefinition and DeviceDefinition are cluster-scoped; every other kind is namespaced. The words used here follow [Terms and Concepts](../../../../TERMS_AND_CONCEPTS.md).

## See also

- [Labels & Annotations](../labels-and-annotations.md)
- [rc-manager-config](../../configuration/manager-config.md): cluster defaults for these resources.
- [Concepts](../../guide/get-started/concepts.md)
