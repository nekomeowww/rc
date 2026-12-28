# Doctor

`rcctl doctor` runs read-only diagnostics across a <KubernetesNamespace>namespace</KubernetesNamespace> or the entire cluster—surfacing broken storage, missing runtime <KubernetesPod>Pods</KubernetesPod>, stale status, deletion blockers, and <RcRuntimeDefinition /> conflicts without ever modifying, patching, or deleting an object. Run it when a <RcWorkspace /> stalls, an object hangs in deletion, and before every `rc` upgrade.

## Prerequisites {#prerequisites}

- An <Rcctl /> binary with read permissions on the target <KubernetesNamespace>namespaces</KubernetesNamespace> ([Install `rcctl`](../deploy/installation.md#install-rcctl)).
- Before an upgrade: the `rcctl` binary from the target release.

## Run doctor {#run-doctor}

```sh
rcctl -n development doctor
rcctl doctor -A -o json
```

| Flag | Meaning | Default |
| --- | --- | --- |
| `-n`, `-A` (`--all-namespaces`) | Check one namespace or all namespaces; unreadable kinds report `unknown`. | current namespace |
| `-o` (`--output`) | Output format: `table`, `wide`, `json`, or `yaml`. | |
| `--large-pvc` | Flag <KubernetesPVC /> requests at or above this capacity (requested size, not actual usage). | `100Gi` |
| `--unhealthy-for` | Minimum unhealthy duration before reporting `LongUnhealthy`. | `30m` |
| `--unused-for` | Minimum <RcWorktree /> age and execution inactivity threshold (advisory; not proof that data is safe to delete). | `168h` |
| `--manager-namespace`, `--manager-configmap`, `--manager-configmap-key` | Location of `rc-manager-config`. | `rc-system`, `rc-manager-config`, `config.yaml` |

Warnings and hints write to stderr; structured stdout emits a single document.

## What doctor reports {#what-doctor-reports}

Doctor audits runtime/storage failures, object references, owner identity, deletion blockers, and <KubernetesPVC /> requests (requested capacity does not equal actual disk usage or reclaimable space). Missing RBAC permissions report `unknown`, though a successful list of another kind can still prove its referenced dependency is missing.

Doctor trusts controller-published status decisions rather than re-deriving them client-side:

| Finding | Status source |
| --- | --- |
| `MissingStorage`, `PVCConflict` | `StorageReady` (<RcWorkspace />, <RcWorkspaceEnvironment />, <RcRepository />) or `VolumeReady` (<RcWorktree />) with reason `VolumeClaimLost` or `VolumeClaimConflict` |
| `MissingRuntime`, `TerminalRuntimePod` | Workspace `RuntimeReady` with reason `RuntimeMissing` or `RuntimeTerminal` (message distinguishes completion vs failure and cause; read directly because `Ready` may surface another condition first) |
| `DeletionPending`, `DeletionBlocker` | `DeletionBlocked` (Workspace, Worktree, Repository): reason, message, and time since last transition; other kinds (and these before the condition is written) fall back to listing finalizers |
| `StorageUnpublished` | Status names no PVC; doctor never guesses PVC names from object names |
| Execution completion time | `status.completedAt` on <RcWorkspaceExec />, <RcWorktreeExec />, <RcRepositoryExec />, and <RcRepositorySync /> |
| Workspace lifecycle evidence (`idle-suspend-at`, `delete-at`, `active-executions`) | `status.lifecycle` (`none` means no automatic action is scheduled) |

Checks performed client-side because controller status cannot detect them:

- **Live existence check:** Verifies the PVC and <KubernetesPod /> named in status still exist; missing objects emit `MissingStorage` or `MissingRuntime` even when `Ready=True` (stale status or stopped controller).
- **Generation lag:** Reports `StaleStatus` when `status.observedGeneration < metadata.generation`.
- **Orphan & reachability:** Flags PVCs without an owner reference and checks reachability from rc resources.
- **RBAC visibility gaps:** Emits `VisibilityUnknown`, `RuntimeUnknown`, and `StorageUnknown` for kinds hidden by RBAC.
- **Thresholds & events:** Evaluates `LongUnhealthy`, `LargeStorageRequest`, and `ProvisioningFailure` from PVC Events.

## Check RuntimeDefinitions before an upgrade {#check-runtimedefinitions-before-an-upgrade}

Doctor evaluates [RuntimeDefinitions](../../configuration/runtime-definitions.md) using the resolver compiled into the `rcctl` binary you run. Execute the target release's `rcctl` before upgrading the manager:

```sh
rcctl doctor -A
rcctl doctor -A --manager-namespace rc-system --manager-configmap rc-manager-config
```

RuntimeDefinitions do not stack: at most one selecting definition (highest priority) applies per workload, and conflicts between the definition and workload fail resolution.

| Finding | Meaning | Fix |
| --- | --- | --- |
| `RuntimeDefinitionTie` | Two or more definitions match the <RcWorkspace /> or <RcDevice /> at the highest priority. New workloads will not start; running ones keep their <KubernetesPod /> with `RuntimeResolved=False`. | Raise one definition's priority or narrow `spec.match`. |
| `RuntimeSchedulingConflict` | Applied definition and workload set conflicting values for a `nodeSelector` key, both set `affinity`, or set different `hostUsers`. | Remove the conflicting field from one side. |
| `RuntimeResolutionRejected` | Resolver rejected the workload (for example, requesting a feature the runtime lacks). | Inspect the message reason. |
| `RuntimeDefinitionStacking` | Multiple definitions match the workload; only the first listed applies, so fields unique to the others stop taking effect. | Merge definitions into one per target. |
| `RuntimeDefinitionInvalid` | Definition fails validation in this version (for example, uncompilable `match.when`) and is excluded as a candidate. | Fix the definition spec. |
| `RuntimeDefinitionNotAccepted` | Cluster reports `Accepted=False` while this version considers the definition valid (manager version mismatch). | Check the running manager version. |
| `RuntimeDefinitionNotValidated` | No RuntimeDefinition controller has validated the current generation yet (expected pre-upgrade). | None. |
| `LegacyDockerPlacement` | Manager config still sets removed `docker.nodeSelector` or `docker.tolerations`. | Migrate placement to a RuntimeDefinition matching the <TechDocker /> runtime. |
| `ManagerConfigUnavailable` | Doctor could not read or decode `rc-manager-config` and fell back to built-in defaults. | Verify `--manager-namespace` and `--manager-configmap`. |

Resolver behavior in doctor:

- **Independent validation:** Validates every definition locally without trusting `Accepted`, since older managers lack a RuntimeDefinition controller.
- **ConfigMap-only config:** Reads `rc-manager-config` from the <KubernetesConfigMap /> (CLI flags passed to the manager are invisible). Removed Docker placement fields are reported and then ignored so remaining settings still resolve.
- **Shared resolver code:** Runs the exact controller resolution logic for every Workspace and Device, treating any Workspace naming a runtime Pod in status as running.
- **Structured output:** Emits runtime findings under the `runtime` key in JSON and YAML output.

Inspect per-workload resolved state (`status.runtime`, `RuntimeResolved`, `Outdated`) with `rcctl workspace get` and `rcctl device get` (<RcResolvedRuntime />).

Execution history is outside doctor's scope: each Workspace's <RcKube>supervisor</RcKube> retains and prunes it, and `rcctl ps -a` lists it ([`design/workspace-exec-history.md`](../../../../design/workspace-exec-history.md)).

The `rcctl` unit tests (`go test ./internal/rcctl/...`) enforce read-only behavior with a local HTTP fixture that rejects every non-GET request.

## Next steps {#next-steps}

- [Registries and upgrades](registries-and-upgrades.md#upgrade-rc): full upgrade runbook.
- [Observability](observability.md): metrics and alerts pointing to unhealthy resources.
- [Command Line Interface](../cli/README.md): inspect <RcWorkspace>Workspaces</RcWorkspace> and executions.
