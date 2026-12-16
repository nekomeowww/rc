# Progressive Rollouts

`rollouts` (and `defaults.rules`) in `rc-manager-config` (`config.rc.ayaka.io/v1alpha1`) let platform operators route runtime, storage, Docker, and S3 archival settings by RuntimeClass, namespace, label, annotation, CEL expression, or deterministic percentage — hot-reloaded without restarting `rc-controller-manager` and without evicting running Workspaces.

---

## How Evaluation Works

- Each rollout flag accepts an optional `default` (falling back to the base `managerConfig.config` field when omitted) and an ordered `rules[]` list where the **first matching rule wins**.
- All matchers specified on a rule (`matchRuntimeClasses`, `matchNamespaces`, `matchLabels`, `matchAnnotations`, `when`, `percentage`) are **ANDed** together.
- Explicit fields set on a `Workspace.spec` always take precedence over rollout values where applicable (for example, an explicit `spec.storage.volumeMode` wins over `rollouts.homeVolumeMode`).
- Every evaluation is recorded in the `rc.manager.rollout.evaluations` metric (`flag`, `rule`, `variant`), and non-default rollout decisions active when a Pod is created are stamped onto the runtime Pod's `workspaces.rc.ayaka.io/rollouts` annotation for A/B attribution.

---

## Available Rollout Targets (`rollouts.*`)

| Category | Flag | Value type / domain |
| --- | --- | --- |
| **Runtime & images** | `runnerImage` | Image reference string |
| | `rcKubeImage` | Image reference string |
| | `lxcfsDir` | Host directory path string (empty string `""` disables LXCFS) |
| **Storage & Docker** | `homeVolumeMode` | `Filesystem` \| `Block` |
| | `dockerDinDImage` | Image reference string |
| | `dockerStorageVolumeMode` | `filesystem` \| `block` |
| | `features.dockerLazy` | `true` \| `false` |
| **S3 Archival** | `archiveKopiaImage` | Image reference string |
| | `archiveFormat` | `kopia` \| `ext4-block` |
| | `archiveRestoreMode` | `pod` \| `job` |
| | `archiveRestoreParallel` | Positive integer |
| | `archiveAfterSuspended` | Non-negative duration (for example `24h`) |

---

## Rule Matcher Reference

The same rule matcher schema is shared by `rollouts.*.rules[]` and `defaults.rules[]`:

| Field | Semantics |
| --- | --- |
| `name` *(required)* | Stable rule identifier recorded in `rc.manager.rollout.evaluations` metrics and `workspaces.rc.ayaka.io/rollouts` Pod annotations. |
| `matchRuntimeClasses` | Glob patterns matched with `path.Match` against the effective RuntimeClass (for example `["kata-*"]`, `["gvisor"]`). |
| `matchNamespaces` | Glob patterns matched with `path.Match` against the Workspace namespace (for example `["canary-*"]`, `["staging"]`). |
| `matchLabels` | Exact key-value label matches on the Workspace. |
| `matchAnnotations` | Exact key-value annotation matches on the Workspace. |
| `when` | Optional CEL boolean expression (cost-limited to `1000`) evaluated against `workspace` / `env` maps and top-level variables `name`, `uid`, `runtimeClass`, `labels`, and `annotations`. |
| `percentage` (`0`–`100`) & `bucketBy` | Deterministic FNV hash bucketing by `workspace.uid` (default), `workspace.name`, `namespace`, `label:<key>`, or `annotation:<key>`. |

---

## Example: Multi-Runtime Routing + Canary Percentage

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

---

## Inspecting Rollout Attribution

### 1. Pod Annotation (`workspaces.rc.ayaka.io/rollouts`)

When a runtime Pod (or pre-warmed `WorkspaceWarmPool` Pod) is created with non-default rollout decisions, the controller stamps a JSON map of `<flag>: "<rule-name>=<variant>"` onto the Pod's `workspaces.rc.ayaka.io/rollouts` annotation:

```sh
kubectl -n development get pod sandbox-1 \
  -o jsonpath='{.metadata.annotations.workspaces\.rc\.ayaka\.io/rollouts}'
```

Example output:

```json
{"features.dockerLazy":"canary-lazy=true","homeVolumeMode":"kata-virtio-blk=Block"}
```

You can also inspect `workspaces.rc.ayaka.io/runtime-config-hash` on the Pod and the `Outdated` condition (`reason: ManagerConfigChanged`) on running Workspaces to see which Pods predate your latest `rc-manager-config` reload.

### 2. Metrics & ConfigMap Events

- Watch `kubectl -n rc-system describe configmap rc-manager-config` for `ConfigReloaded` (or `ConfigReloadFailed` if a YAML key or CEL expression is invalid — failed reloads keep the previous valid snapshot).
- Query `rc.manager.rollout.evaluations` (labels `flag`, `rule`, `variant`) alongside `rc.workspace.starts` and `rc.workspace.start.duration` to compare canary vs baseline outcomes.

---

## Safe Canary & Rollback Workflow

1. **Validate syntax & target a narrow cohort**: Add a rule scoped to `matchNamespaces: ["canary-*"]` or `matchLabels: { tier: canary }` (or `percentage: 5` with `bucketBy: workspace.uid`). Apply via `helm upgrade` or `kubectl apply` on `rc-manager-config`.
2. **Confirm clean reload**: Check `ConfigReloaded` on `configmap/rc-manager-config`. Existing running Workspaces are never evicted — they only report `Outdated=True` (`ManagerConfigChanged`) and adopt the new config on next start.
3. **Verify attribution & health**: Create or wake a canary Workspace, inspect `workspaces.rc.ayaka.io/rollouts` on its Pod, and monitor `rc.workspace.starts` / `rc.workspace.start.duration` / `rc.workspace.suspend.duration` metrics.
4. **Ramp up**: Increase `percentage` (`10` → `25` → `50` → `100`) or promote the value into the flag's `default` (or base `managerConfig.config` field) and remove the temporary rule.
5. **Instant rollback**: Revert the rule or lower `percentage` to `0` in `rc-manager-config`. Because the controller hot-reloads the ConfigMap immediately, new Workspaces and wakes revert within seconds with zero controller restart.

---

## Interaction with `WorkspaceWarmPool`

`WorkspaceWarmPool` evaluates `rollouts` when pre-warming idle Pods and stamps `workspaces.rc.ayaka.io/rollouts` and the warm pool's template hash onto each pre-warmed Pod:

- When a rollout change alters the resolved configuration for a `WorkspaceWarmPool` (for example changing `runnerImage`, `homeVolumeMode`, or `features.dockerLazy`), the template hash changes and the controller replaces idle warm Pods with new ones matching the updated rollout.
- Already-claimed Workspaces are not disrupted; they continue running with the config stamped when their Pod was created.
- Percentage rules bucketed by `workspace.uid` or `workspace.name` cannot vary across identical pre-warmed slots before a Workspace claims them; for `WorkspaceWarmPool`-backed namespaces, prefer `matchRuntimeClasses`, `matchNamespaces`, `matchLabels`, or `bucketBy: namespace`.

See [Warm Pools](../deployment/features/warm-pools.md) for `WorkspaceWarmPool` setup and constraints.
