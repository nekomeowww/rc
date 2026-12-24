# Doctor

`rcctl doctor` is read-only. It never deletes, updates or patches any object.

## Commands

```sh
rcctl -n development doctor
rcctl doctor -A -o json
```

It supports table, wide, JSON and YAML output, and a namespace or `-A`. Warnings and hints go to stderr; structured stdout contains exactly one
document.

## Doctor

Doctor reports runtime/storage failures, references, owner identity, deletion
blockers and PVC requests. Requested capacity is not actual usage or reclaimed
storage. Missing permissions remain `unknown`; a successful list of another kind
can still prove that its referenced dependency is absent.

Doctor reads the decisions that the controllers publish in status. It does not
derive them again on the client:

| Finding | Source |
| --- | --- |
| `MissingStorage`, `PVCConflict` | `StorageReady` (Workspace, WorkspaceEnvironment, Repository) or `VolumeReady` (Worktree) with reason `VolumeClaimLost` or `VolumeClaimConflict` |
| `MissingRuntime`, `TerminalRuntimePod` | Workspace `RuntimeReady` with reason `RuntimeMissing` or `RuntimeTerminal`. The message says whether the runtime completed or failed, and why. `Ready` can name another condition first, so doctor reads `RuntimeReady` |
| `DeletionPending`, `DeletionBlocker` | `DeletionBlocked` (Workspace, Worktree, Repository): reason, message and the time since its last transition. Other kinds, and these kinds before the controller writes the condition, show their finalizers instead |
| `StorageUnpublished` | Status names no PVC. Doctor never predicts a PVC name from the object name |
| Execution completion time | `status.completedAt` on WorkspaceExec, WorktreeExec, RepositoryExec and RepositorySync |
| Workspace evidence `idle-suspend-at`, `delete-at`, `active-executions` | `status.lifecycle`; `none` means no automatic action is scheduled |

Doctor keeps these checks on the client, because status cannot report them:

- One existence check of the PVC and Pod named in status. If the named object
  is absent, doctor reports `MissingStorage` or `MissingRuntime` even when
  `Ready` is `True`: the status can be stale, or the controller can be down.
- `StaleStatus` when `status.observedGeneration` is lower than the generation.
- PVCs without an owner reference, and reachability from rc resources.
- `VisibilityUnknown`, `RuntimeUnknown` and `StorageUnknown` for kinds that RBAC
  hides.
- Thresholds: `LongUnhealthy`, `LargeStorageRequest`, and `ProvisioningFailure`
  from PVC Events.

## RuntimeDefinition checks before an upgrade

Doctor also checks RuntimeDefinitions with the resolver of the `rcctl` version
you run ([ADR 0016](adr/0016-resolve-one-runtime-definition-per-workload.md)).
Run the `rcctl` of the release you upgrade to, before you upgrade the manager:

```sh
rcctl doctor -A
rcctl doctor -A --manager-namespace rc-system --manager-configmap rc-manager-config
```

ADR 0016 removes stacking. Exactly one definition applies to a workload: the
selecting definition with the highest priority. A conflict between the
definition and the workload fails resolution. Doctor reports what changes:

| Finding | Meaning | Fix |
| --- | --- | --- |
| `RuntimeDefinitionTie` | Two or more definitions select the Workspace or Device at its highest priority. It does not start, and a running one keeps its Pod but reports `RuntimeResolved=False` | Give one definition a higher priority, or narrow `spec.match` |
| `RuntimeSchedulingConflict` | The applied definition and the workload set the same `nodeSelector` key to different values, both set `affinity`, or set different `hostUsers` | Remove the field from one side |
| `RuntimeResolutionRejected` | The resolver rejects the workload for another reason, for example a Feature the runtime does not provide | Read the reason in the message |
| `RuntimeDefinitionStacking` | Several definitions select the workload. Only the first one listed applies; fields set only by the others no longer reach it | Merge the definitions into one per target |
| `RuntimeDefinitionInvalid` | The definition fails validation in this version (for example a `match.when` that does not compile). It is not a candidate | Fix the definition |
| `RuntimeDefinitionNotAccepted` | The cluster reports `Accepted=False`, but the definition is valid in this version. The manager may run another version | Check the manager version |
| `RuntimeDefinitionNotValidated` | No RuntimeDefinition controller has validated the current generation yet. This is expected before an upgrade | None |
| `LegacyDockerPlacement` | The manager config still sets `docker.nodeSelector` or `docker.tolerations`, which are removed | Express the placement as a RuntimeDefinition that matches the Docker runtime build |
| `ManagerConfigUnavailable` | Doctor could not read or decode the manager config, so it used the built-in defaults | Check `--manager-namespace` and `--manager-configmap` |

How these checks work:

- Doctor validates every definition itself and does not trust its `Accepted`
  condition, because a cluster that runs an older manager has no
  RuntimeDefinition controller.
- It reads the manager config from the ConfigMap. Manager flags are not
  visible to it. It ignores the removed Docker placement fields after it
  reports them, so the other settings still apply.
- It resolves each Workspace and Device with the same code the controllers
  run, and treats a Workspace that names a runtime Pod in status as running.
- Runtime findings are under `runtime` in JSON and YAML output.

`rcctl workspace get` and `rcctl device get` show the Resolved Runtime each
workload recorded in `status.runtime`, and its `RuntimeResolved` and
`Outdated` conditions.

Execution history is not a doctor or cleanup concern: each Workspace's
supervisor keeps and prunes it, and `rcctl ps -a` lists it. See
[`design/workspace-exec-history.md`](design/workspace-exec-history.md).

## Verification

```sh
go test ./internal/rcctl/... -count=1
make lint
```

The CLI tests use a local HTTP fixture that rejects every non-GET request. No
test uses a real cluster.
