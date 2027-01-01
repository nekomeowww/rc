# Progressive Rollouts

The `rollouts` section of `rc-manager-config` selects runtime, storage, <TechDocker />, and archive settings per <RcWorkspace /> using ordered rules (by <KubernetesRuntimeClass />, <KubernetesNamespace>namespace</KubernetesNamespace>, label, annotation, CEL expression, or stable percentage). Because the <RcManager>manager</RcManager> hot-reloads the <KubernetesConfigMap />, rollout changes take effect without restarting `rc-controller-manager` or evicting running Workspaces.

Use rollouts for canary releases, A/B comparisons, and per-runtime routing in mixed clusters. Every field is documented in the [field reference](../reference/manager-config.md#rollouts).

## Prerequisites {#prerequisites}

- rc deployed with `rc-manager-config` (created automatically by the <TechHelm>Helm chart</TechHelm>).
- For variant comparison: `rc-controller-manager` [metrics](../guide/operate/observability.md).

## How a value is chosen {#how-a-value-is-chosen}

```yaml
rollouts:
  <flag>:
    default: <value>          # optional
    rules:
      - name: <rule-name>
        <matchers>
        value: <value>
```

For each <RcWorkspace /> and rollout flag, the controller picks the first applicable value:

1. Explicit field on the Workspace spec, if one exists (e.g., `spec.image` overrides `rollouts.runnerImage`; `spec.storage.volumeMode` overrides `rollouts.homeVolumeMode`).
2. First matching rule in `rules` (list order).
3. The flag's `default`.
4. Base field in `rc-manager-config` after `defaults` apply (e.g., `defaults.workspace.image` → `runtime.runnerImage`).

Evaluation semantics (`ResolveForWorkspaceWithDefaults` and `selectValue` in [`rollout.go`](../../../../internal/managerconfig/rollout.go)):

- **Logical AND:** All set matchers on a rule must match; a rule with no matchers matches every Workspace.
- **Unique names per list:** Each rule requires a `name` unique within its flag's `rules` list (duplicates reject the document; different flags may reuse names).
- **Evaluated after `defaults`:** `matchRuntimeClasses` sees the <KubernetesRuntimeClass /> already assigned by `defaults` or `docker.runtimeClass`.
- **Next-Pod effect:** Running <KubernetesPod>Pods</KubernetesPod> keep their values; changes apply when the Workspace creates its next runtime Pod.

## Rollout flags {#rollout-flags}

| Group | Flag | Overrides | Values |
| --- | --- | --- | --- |
| Runtime and images | `runnerImage` | `runtime.runnerImage` | image reference |
| | `rcKubeImage` | `runtime.rcKubeImage` | image reference |
| | `lxcfsDir` | `runtime.lxcfsDir` | absolute path; `""` disables <TechLXCFS /> |
| Storage and Docker | `homeVolumeMode` | home volume mode when <RcWorkspace /> omits it | `Filesystem`, `Block` |
| | `dockerDinDImage` | `docker.dindImage` | image reference |
| | `dockerStorageVolumeMode` | `docker.storageVolumeMode` | `filesystem`, `block` |
| | `features.dockerLazy` | `docker.lazy` | `true`, `false` |
| Archiving | `archiveKopiaImage` | `storageArchive.kopia.image` | image reference |
| | `archiveFormat` | `storageArchive.format` | `kopia`, `ext4-block`, `volume-snapshot` |
| | `archiveRestoreMode` | `storageArchive.restoreMode` | `pod`, `job` |
| | `archiveRestoreParallel` | `storageArchive.restoreParallel` | positive integer |
| | `archiveAfterSuspended` | `storageArchive.afterSuspended` | non-negative duration (e.g., `24h`) |

`features` accepts arbitrary keys, but only `features.dockerLazy` is currently consumed.

## Rule matchers {#rule-matchers}

`rollouts.<flag>.rules[]` and `defaults.rules[]` share the same matcher schema:

| Field | Matches |
| --- | --- |
| `name` (required) | Does not filter; stable identifier recorded in metrics and the <KubernetesPod /> annotation |
| `matchRuntimeClasses` | Glob patterns (<TechGo /> `path.Match`) against effective <KubernetesRuntimeClass /> (e.g., `["kata-*"]`, `["gvisor"]`) |
| `matchNamespaces` | Glob patterns against <RcWorkspace /> <KubernetesNamespace>namespace</KubernetesNamespace> (e.g., `["canary-*"]`) |
| `matchLabels` | Exact label key-value pairs on the Workspace |
| `matchAnnotations` | Exact annotation key-value pairs on the Workspace |
| `when` | CEL boolean expression (cost limit `1000`); variables: `name`, `uid`, `os`, `runtimeClass`, `labels`, `annotations`, `hasGPU`, `hasResourceClaims`, and maps `workspace` / `env` (each with `namespace`). Compile errors reject the document. |
| `percentage` (`0` to `100`) | Deterministic share of Workspaces passing all other matchers; omitted means `100` |
| `bucketBy` | Hash key for `percentage`: `workspace.uid` (default), `workspace.name`, `namespace`, `label:<key>`, or `annotation:<key>`. Missing label/annotation falls back to UID. |

### How `percentage` works {#how-percentage-works}

The controller hashes the flag name and `bucketBy` key with 64-bit FNV-1a modulo 100 (`deterministicBucket` in [`rollout.go`](../../../../internal/managerconfig/rollout.go)), assigning each Workspace a bucket in `0..99`. A rule matches when `bucket < percentage`.

- **Monotonic:** Raising `percentage` from `10` to `25` retains the original 10% and expands smoothly.
- **Independent per flag:** Because the flag name is hashed in, `percentage: 10` on `runnerImage` and `percentage: 10` on `rcKubeImage` pick different sets. To move multiple flags together for one cohort, select via `matchLabels`, `matchNamespaces`, or `when`.
- **Cohort bucketing:** `bucketBy: namespace` buckets all Workspaces in a namespace together; `bucketBy: label:<key>` groups by label value.

## Write a canary rule {#write-a-canary-rule}

Assign a new <RcRunnerImage>runner image</RcRunnerImage> to 10% of <RcWorkspace>Workspaces</RcWorkspace> in `canary-*` <KubernetesNamespace>namespaces</KubernetesNamespace>:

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

Without <TechHelm />, place the same `rollouts` block directly under `config.yaml` in `rc-manager-config`.

<details>
<summary>Full example: per-runtime routing and a canary</summary>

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

## Roll out a change safely {#roll-out-a-change-safely}

1. **Scope a canary:** Add a rule limited by `matchNamespaces: ["canary-*"]`, `matchLabels: {tier: canary}`, or `percentage: 5`, and apply via `helm upgrade` or `kubectl apply`.
2. **Verify reload:** Confirm `ConfigReloaded` on `rc-manager-config` ([Events](#events)).
3. **Verify attribution and health:** Create or wake a canary <RcWorkspace />, inspect `workspaces.rc.ayaka.io/rollouts` on its <KubernetesPod />, and monitor `rc.workspace.starts`, `rc.workspace.start.duration`, and `rc.workspace.suspend.duration`.
4. **Expand:** Increase `percentage` (`10` → `25` → `50` → `100`), or promote the value into the flag's `default` (or base field) and remove the temporary rule.
5. **Revert if needed:** Remove the rule or set `percentage: 0`. After reload, new Workspaces and wakes revert to the previous value; existing canary Pods keep their value until recreated.

## Inspect decisions {#inspect-decisions}

### Pod annotation {#pod-annotation}

On runtime <KubernetesPod /> or warm Pod creation, the controller records rule-driven decisions in `workspaces.rc.ayaka.io/rollouts` as a JSON map (`rolloutRecorder.record` in [`rollout.go`](../../../../internal/managerconfig/rollout.go)):

- **Image flags** (`runnerImage`, `rcKubeImage`, `dockerDinDImage`, `archiveKopiaImage`): `<rule-name>`.
- **Other flags:** `<rule-name>=<value>`.
- **`defaults`:** Comma-separated list of matched `defaults.rules`.
- **Fallbacks:** Flags that fell back to `default` or the base field are omitted.

```sh
kubectl -n <namespace> get pod <pod> \
  -o jsonpath='{.metadata.annotations.workspaces\.rc\.ayaka\.io/rollouts}'
```

Example output:

```json
{"defaults":"kata-block-defaults","features.dockerLazy":"canary-lazy=true","homeVolumeMode":"kata-virtio-blk=Block","runnerImage":"canary-runner-10pct"}
```

### Events {#events}

- **`ConfigReloaded`:** New rules validated and active.
- **`ConfigReloadFailed`:** Invalid key, value, or CEL expression; the <RcManager>manager</RcManager> retains the previous valid configuration ([Check that the manager accepted it](manager-config.md#check-that-the-manager-accepted-it)).

### Metrics {#metrics}

The manager increments `rc.manager.rollout.evaluations` with attributes `flag`, `rule` (`default` when no rule matched), and `variant`. Correlate with `rc.workspace.starts` and `rc.workspace.start.duration` between canary and baseline cohorts ([Observability](../guide/operate/observability.md)).

## Rollouts and warm pools {#rollouts-and-warm-pools}

A <RcWorkspaceWarmPool /> evaluates `rollouts` against its own metadata when warming idle <KubernetesPod>Pods</KubernetesPod>, writing `workspaces.rc.ayaka.io/rollouts` and its template hash onto each warm Pod.

- **Template changes:** If a rollout alters the pool's resolved settings (e.g., `runnerImage`, `homeVolumeMode`, or `features.dockerLazy`), the template hash changes and the controller replaces idle warm Pods.
- **Claimed Pods:** Workspaces that already claimed a Pod keep the configuration captured at Pod creation.

> [!WARNING]
> Do not bucket by `workspace.uid` or `workspace.name` in <KubernetesNamespace>namespaces</KubernetesNamespace> using a `WorkspaceWarmPool`. Warm Pods share one pool template before a <RcWorkspace /> claims them, so per-Workspace bucketing cannot split them. Use `matchRuntimeClasses`, `matchNamespaces`, `matchLabels`, or `bucketBy: namespace` instead.

See [Warm pools](../guide/operate/warm-pools.md) for setup and constraints.

## See also {#see-also}

- [rc-manager-config](manager-config.md): configuring and hot-reloading the document.
- [Field reference](../reference/manager-config.md#rollouts): complete rollout schema.
- [Registries & Upgrades](../guide/operate/registries-and-upgrades.md): upgrading rc itself.
