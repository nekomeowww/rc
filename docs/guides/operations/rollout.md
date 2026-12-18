# Progressive Rollouts

`rollouts` and `defaults.rules` in `rc-manager-config` (`config.rc.ayaka.io/v1alpha1`) route runtime, storage, Docker, and S3 archival settings by RuntimeClass, namespace, label, annotation, CEL expression, or deterministic percentage. The controller hot-reloads changes without restarting `rc-controller-manager` and without evicting running Workspaces.

---

## How Evaluation Works

```mermaid
flowchart LR
    Spec["Workspace.spec (explicit)"] -->|"if unset"| Rules["First matching rules[] (AND)"]
    Rules -->|"no match"| FlagDefault["rollouts.flag.default"]
    FlagDefault -->|"if unset"| Base["Base managerConfig.config"]
```

- Give every rule a unique name within its list. Duplicate names in one list reject the configuration. The same name may appear in different lists.
- Each rollout flag accepts an optional `default` (which falls back to the base `managerConfig.config` field when omitted) and an ordered `rules[]` list where the **first matching rule wins**.
- All matchers on a rule (`matchRuntimeClasses`, `matchNamespaces`, `matchLabels`, `matchAnnotations`, `when`, `percentage`) combine with logical **AND**.
- Explicit fields on `Workspace.spec` always override rollout values where applicable (for example, an explicit `spec.storage.volumeMode` wins over `rollouts.homeVolumeMode`).
- The controller records every evaluation in `rc.manager.rollout.evaluations` (`flag`, `rule`, `variant`). When a Pod is created with non-default rollout decisions, the controller stamps `workspaces.rc.ayaka.io/rollouts` on the Pod for A/B attribution.

---

## Available Rollout Targets (`rollouts.*`)

- **Runtime and images**: `runnerImage` (image ref), `rcKubeImage` (image ref), `lxcfsDir` (host directory path, where `""` disables LXCFS).
- **Storage and Docker**: `homeVolumeMode` (`Filesystem` | `Block`), `dockerDinDImage` (image ref), `dockerStorageVolumeMode` (`filesystem` | `block`), `features.dockerLazy` (`true` | `false`).
- **S3 Archival**: `archiveKopiaImage` (image ref), `archiveFormat` (`kopia` | `ext4-block`), `archiveRestoreMode` (`pod` | `job`), `archiveRestoreParallel` (positive integer), `archiveAfterSuspended` (non-negative duration, for example `24h`).

<details>
<summary>Rule Matcher Reference &amp; CEL context variables</summary>

`rollouts.*.rules[]` and `defaults.rules[]` share the same rule matcher schema:

- **`name`** *(required)*: Stable rule identifier recorded in `rc.manager.rollout.evaluations` metrics and `workspaces.rc.ayaka.io/rollouts` Pod annotations.
- **`matchRuntimeClasses`**: Glob patterns (`path.Match`) matched against the effective RuntimeClass (for example `["kata-*"]` or `["gvisor"]`).
- **`matchNamespaces`**: Glob patterns (`path.Match`) matched against the Workspace namespace (for example `["canary-*"]` or `["staging"]`).
- **`matchLabels`**: Exact key-value label matches on the Workspace.
- **`matchAnnotations`**: Exact key-value annotation matches on the Workspace.
- **`when`**: Optional CEL boolean expression (cost limit `1000`) with `workspace` and `env` maps and top-level `name`, `uid`, `runtimeClass`, `labels`, and `annotations`.
- **`percentage` (`0`–`100`) and `bucketBy`**: Deterministic FNV hash bucketing by `workspace.uid` (default), `workspace.name`, `namespace`, `label:<key>`, or `annotation:<key>`.

</details>

---

## Example: Canary Rule & Multi-Runtime Routing

Minimal 10% canary rule for `runnerImage`:

```yaml
managerConfig:
  config:
    rollouts:
      runnerImage:
        rules:
          - name: canary-runner-10pct
            matchNamespaces: ["canary-*"]
            percentage: 10
            bucketBy: workspace.uid
            value: ghcr.io/nekomeowww/rc/runner:<canary-version>
```

<details>
<summary>Full multi-runtime + canary example</summary>

```yaml
managerConfig:
  config:
    rollouts:
      homeVolumeMode:
        default: Filesystem
        rules:
          - name: kata-virtio-blk
            matchRuntimeClasses: ["kata-*"]
            value: Block
      archiveFormat:
        default: kopia
        rules:
          - name: kata-ext4-block
            matchRuntimeClasses: ["kata-*"]
            value: ext4-block
      archiveRestoreMode:
        default: pod
        rules:
          - name: gvisor-native-runc-restore
            matchRuntimeClasses: ["gvisor"]
            value: job
      lxcfsDir:
        rules:
          - name: disable-on-kata-and-gvisor
            matchRuntimeClasses: ["kata-*", "gvisor"]
            value: ""
          - name: opt-out-via-label
            when: '"rc.ayaka.io/disable-lxcfs" in labels && labels["rc.ayaka.io/disable-lxcfs"] == "true"'
            value: ""
      runnerImage:
        rules:
          - name: canary-runner-10pct
            matchNamespaces: ["canary-*"]
            matchLabels:
              tier: canary
            percentage: 10
            bucketBy: workspace.uid
            value: ghcr.io/nekomeowww/rc/runner:<canary-version>
      features:
        dockerLazy:
          default: true
```

</details>

---

## Inspecting Rollout Attribution

### 1. Pod Annotation (`workspaces.rc.ayaka.io/rollouts`)

When the controller creates a runtime Pod or a pre-warmed `WorkspaceWarmPool` Pod with non-default rollout decisions, it writes a JSON map of `<flag>: "<rule-name>=<variant>"` to the Pod's `workspaces.rc.ayaka.io/rollouts` annotation:

```sh
kubectl -n development get pod sandbox-1 \
  -o jsonpath='{.metadata.annotations.workspaces\.rc\.ayaka\.io/rollouts}'
```

Example output:

```json
{"features.dockerLazy":"canary-lazy=true","homeVolumeMode":"kata-virtio-blk=Block"}
```

You can also inspect `workspaces.rc.ayaka.io/runtime-config-hash` on the Pod and the `Outdated` condition (`reason: ManagerConfigChanged`) on running Workspaces to identify Pods created before your latest `rc-manager-config` reload.

### 2. Metrics & ConfigMap Events

- Run `kubectl -n rc-system describe configmap rc-manager-config` to verify `ConfigReloaded`. If a YAML key or CEL expression is invalid, the controller emits `ConfigReloadFailed` and keeps the previous valid snapshot.
- Query `rc.manager.rollout.evaluations` (labels `flag`, `rule`, `variant`) alongside `rc.workspace.starts` and `rc.workspace.start.duration` to compare canary and baseline outcomes.

---

## Safe Canary & Rollback Workflow

1. **Validate syntax and target a narrow cohort**: Add a rule scoped to `matchNamespaces: ["canary-*"]` or `matchLabels: { tier: canary }` (or `percentage: 5` with `bucketBy: workspace.uid`). Apply the change with `helm upgrade` or `kubectl apply` on `rc-manager-config`.
2. **Confirm clean reload**: Check `ConfigReloaded` on `configmap/rc-manager-config`. Running Workspaces are never evicted. They report `Outdated=True` (`ManagerConfigChanged`) and adopt the new configuration on their next start.
3. **Verify attribution and health**: Create or wake a canary Workspace, inspect `workspaces.rc.ayaka.io/rollouts` on its Pod, and monitor `rc.workspace.starts`, `rc.workspace.start.duration`, and `rc.workspace.suspend.duration`.
4. **Ramp up**: Increase `percentage` (`10` -> `25` -> `50` -> `100`), or promote the value into the flag's `default` (or base `managerConfig.config` field) and remove the temporary rule.
5. **Roll back immediately**: Revert the rule or set `percentage` to `0` in `rc-manager-config`. The controller hot-reloads the ConfigMap within seconds with no restart, so new Workspaces and wakes revert immediately.

---

## Interaction with `WorkspaceWarmPool`

`WorkspaceWarmPool` evaluates `rollouts` when pre-warming idle Pods and stamps `workspaces.rc.ayaka.io/rollouts` and the warm pool template hash onto each pre-warmed Pod:

- If a rollout change alters the resolved configuration for a `WorkspaceWarmPool` (for example `runnerImage`, `homeVolumeMode`, or `features.dockerLazy`), the template hash changes and the controller replaces idle warm Pods with updated ones.
- Already-claimed Workspaces keep running without disruption using the configuration stamped at Pod creation time.

> [!WARNING]
> **Avoid `workspace.uid` / `workspace.name` percentage bucketing on `WorkspaceWarmPool` namespaces**: Pre-warmed slots share an identical template before a Workspace claims them, so per-Workspace `percentage` rules cannot vary across slots. Use `matchRuntimeClasses`, `matchNamespaces`, `matchLabels`, or `bucketBy: namespace` instead.

See [Warm Pools](../deployment/features/warm-pools.md) for `WorkspaceWarmPool` setup and constraints.
