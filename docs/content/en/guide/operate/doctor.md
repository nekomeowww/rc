# Doctor

This page helps you find broken storage, missing runtime <KubernetesPod>Pods</KubernetesPod>, stale status, deletion blockers, and <RcRuntimeDefinition /> problems with `rcctl doctor`.

`rcctl doctor` is read-only: it never deletes, updates, or patches an object. Run it when a <RcWorkspace /> does not become ready, when an object does not delete, and before every `rc` upgrade.

## Prerequisites

- `rcctl` with read access to the <KubernetesNamespace>namespaces</KubernetesNamespace> you check. See [Install `rcctl`](../deploy/installation.md#install-rcctl).
- Before an upgrade: the `rcctl` of the release you upgrade to.

## Run doctor

```sh
rcctl -n development doctor
rcctl doctor -A -o json
```

| Flag | Meaning | Default |
| --- | --- | --- |
| `-n`, `-A` (`--all-namespaces`) | One namespace, or all namespaces. Missing permissions show as `unknown`. | current namespace |
| `-o` (`--output`) | `table`, `wide`, `json`, or `yaml` | |
| `--large-pvc` | Report <KubernetesPVC /> requests at or above this capacity (not actual usage) | `100Gi` |
| `--unhealthy-for` | Minimum time a condition is unhealthy before doctor reports it | `30m` |
| `--unused-for` | Minimum <RcWorktree /> age and execution inactivity. This is not proof that the data is safe to delete. | `168h` |
| `--manager-namespace`, `--manager-configmap`, `--manager-configmap-key` | Where to read the manager config | `rc-system`, `rc-manager-config`, `config.yaml` |

Warnings and hints go to stderr. Structured stdout contains exactly one document.

## What doctor reports

Doctor reports runtime/storage failures, references, owner identity, deletion
blockers and <KubernetesPVC /> requests. Requested capacity is not actual usage or reclaimed
storage. Missing permissions remain `unknown`; a successful list of another kind
can still prove that its referenced dependency is absent.

Doctor reads the decisions that the controllers publish in status. It does not
derive them again on the client:

| Finding | Source |
| --- | --- |
| `MissingStorage`, `PVCConflict` | `StorageReady` (<RcWorkspace />, <RcWorkspaceEnvironment />, <RcRepository />) or `VolumeReady` (<RcWorktree />) with reason `VolumeClaimLost` or `VolumeClaimConflict` |
| `MissingRuntime`, `TerminalRuntimePod` | Workspace `RuntimeReady` with reason `RuntimeMissing` or `RuntimeTerminal`. The message says whether the runtime completed or failed, and why. `Ready` can name another condition first, so doctor reads `RuntimeReady` |
| `DeletionPending`, `DeletionBlocker` | `DeletionBlocked` (Workspace, Worktree, Repository): reason, message and the time since its last transition. Other kinds, and these kinds before the controller writes the condition, show their finalizers instead |
| `StorageUnpublished` | Status names no PVC. Doctor never predicts a PVC name from the object name |
| Execution completion time | `status.completedAt` on <RcWorkspaceExec />, <RcWorktreeExec />, <RcRepositoryExec /> and <RcRepositorySync /> |
| Workspace evidence `idle-suspend-at`, `delete-at`, `active-executions` | `status.lifecycle`; `none` means no automatic action is scheduled |

Doctor keeps these checks on the client, because status cannot report them:

- One existence check of the PVC and <KubernetesPod /> named in status. If the named object
  is absent, doctor reports `MissingStorage` or `MissingRuntime` even when
  `Ready` is `True`: the status can be stale, or the controller can be down.
- `StaleStatus` when `status.observedGeneration` is lower than the generation.
- PVCs without an owner reference, and reachability from rc resources.
- `VisibilityUnknown`, `RuntimeUnknown` and `StorageUnknown` for kinds that RBAC
  hides.
- Thresholds: `LongUnhealthy`, `LargeStorageRequest`, and `ProvisioningFailure`
  from PVC Events.

## Check RuntimeDefinitions before an upgrade

Doctor also checks [RuntimeDefinitions](../../configuration/runtime-definitions.md)
with the resolver of the `rcctl` version you run.
Run the `rcctl` of the release you upgrade to, before you upgrade the manager:

```sh
rcctl doctor -A
rcctl doctor -A --manager-namespace rc-system --manager-configmap rc-manager-config
```

RuntimeDefinitions no longer stack. Exactly one definition applies to a
workload: the selecting definition with the highest priority. A conflict between the
definition and the workload fails resolution. Doctor reports what changes:

| Finding | Meaning | Fix |
| --- | --- | --- |
| `RuntimeDefinitionTie` | Two or more definitions select the <RcWorkspace /> or <RcDevice /> at its highest priority. It does not start, and a running one keeps its <KubernetesPod /> but reports `RuntimeResolved=False` | Give one definition a higher priority, or narrow `spec.match` |
| `RuntimeSchedulingConflict` | The applied definition and the workload set the same `nodeSelector` key to different values, both set `affinity`, or set different `hostUsers` | Remove the field from one side |
| `RuntimeResolutionRejected` | The resolver rejects the workload for another reason, for example a Feature the runtime does not provide | Read the reason in the message |
| `RuntimeDefinitionStacking` | Several definitions select the workload. Only the first one listed applies; fields set only by the others no longer reach it | Merge the definitions into one per target |
| `RuntimeDefinitionInvalid` | The definition fails validation in this version (for example a `match.when` that does not compile). It is not a candidate | Fix the definition |
| `RuntimeDefinitionNotAccepted` | The cluster reports `Accepted=False`, but the definition is valid in this version. The manager may run another version | Check the manager version |
| `RuntimeDefinitionNotValidated` | No RuntimeDefinition controller has validated the current generation yet. This is expected before an upgrade | None |
| `LegacyDockerPlacement` | The manager config still sets `docker.nodeSelector` or `docker.tolerations`, which are removed | Express the placement as a RuntimeDefinition that matches the <TechDocker /> runtime build |
| `ManagerConfigUnavailable` | Doctor could not read or decode the manager config, so it used the built-in defaults | Check `--manager-namespace` and `--manager-configmap` |

How these checks work:

- Doctor validates every definition itself and does not trust its `Accepted`
  condition, because a cluster that runs an older manager has no
  RuntimeDefinition controller.
- It reads the manager config from the <KubernetesConfigMap />. Manager flags are not
  visible to it. It ignores the removed Docker placement fields after it
  reports them, so the other settings still apply.
- It resolves each Workspace and Device with the same code the controllers
  run, and treats a Workspace that names a runtime Pod in status as running.
- Runtime findings are under `runtime` in JSON and YAML output.

`rcctl workspace get` and `rcctl device get` show the <RcResolvedRuntime /> each
workload recorded in `status.runtime`, and its `RuntimeResolved` and
`Outdated` conditions.

Execution history is not a doctor or cleanup concern: each
Workspace's <RcKube>supervisor</RcKube> keeps and prunes it, and `rcctl ps -a` lists it. See
[`design/workspace-exec-history.md`](../../../../design/workspace-exec-history.md).

The `rcctl` tests (`go test ./internal/rcctl/...`) use a local HTTP fixture that rejects every non-GET request, and no test uses a real cluster.

## Next steps

- [Registries and upgrades](registries-and-upgrades.md#upgrade-rc): the full upgrade procedure.
- [Observability](observability.md): metrics and alerts that point to problems.
- [Command Line Interface](../cli/README.md): inspect <RcWorkspace>Workspaces</RcWorkspace> and processes.
