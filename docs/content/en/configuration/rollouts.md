# Progressive Rollouts

This page explains how to change a runtime, storage, <TechDocker />, or archive setting for a group of <RcWorkspace>Workspaces</RcWorkspace> first, check the result, and then widen or undo the change.

A **rollout** is a section of `rc-manager-config` that chooses a value per Workspace. A **rollout flag** is one setting that can be rolled out, such as `runnerImage`. Each flag has ordered **rules**. A rule selects Workspaces by <KubernetesRuntimeClass />, <KubernetesNamespace>namespace</KubernetesNamespace>, label, annotation, a CEL expression, or a stable percentage. The <RcManager>manager</RcManager> hot-reloads the <KubernetesConfigMap />, so you change a rollout without restarting `rc-controller-manager` and without evicting running Workspaces.

Use rollouts for canaries, for A/B comparisons, and to route settings per runtime in a mixed cluster. Every field is in the [field reference](../reference/manager-config.md#rollouts).

## Prerequisites

- rc installed with `rc-manager-config`. The <TechHelm>Helm chart</TechHelm> creates it.
- To compare variants: the [metrics](../guide/operate/observability.md) of `rc-controller-manager`.

## How a value is chosen

Each flag is written as:

```yaml
rollouts:
  <flag>:
    default: <value>          # optional
    rules:
      - name: <rule-name>
        <matchers>
        value: <value>
```

For each <RcWorkspace /> and flag, the controller takes the first of these that applies:

1. An explicit field on the Workspace spec, where one exists. For example, `spec.image` wins over `rollouts.runnerImage`, and `spec.storage.volumeMode` wins over `rollouts.homeVolumeMode`.
2. The first rule in `rules`, in list order, that matches.
3. The flag's `default`.
4. The base field in `rc-manager-config`, after `defaults` apply. For example, `runnerImage` falls back to `defaults.workspace.image` and then `runtime.runnerImage`.

Rules work like this:

- All matchers on a rule must match (logical AND). A rule with no matchers matches every Workspace.
- Every rule needs a `name` that is unique within its list. A duplicate name rejects the document. The same name can appear in different flags.
- The controller evaluates rollouts after `defaults`. So `matchRuntimeClasses` sees the <KubernetesRuntimeClass /> that `defaults` or `docker.runtimeClass` gave the Workspace.
- A new value reaches a Workspace when the controller creates its next runtime <KubernetesPod />. A running Pod keeps its values.

Source: `ResolveForWorkspaceWithDefaults` and `selectValue` in [`rollout.go`](../../../../internal/managerconfig/rollout.go).

## Rollout flags

| Group | Flag | Overrides | Values |
| --- | --- | --- | --- |
| Runtime and images | `runnerImage` | `runtime.runnerImage` | image reference |
| | `rcKubeImage` | `runtime.rcKubeImage` | image reference |
| | `lxcfsDir` | `runtime.lxcfsDir` | absolute path; `""` turns <TechLXCFS /> off |
| Storage and Docker | `homeVolumeMode` | the home volume mode when the <RcWorkspace /> sets none | `Filesystem`, `Block` |
| | `dockerDinDImage` | `docker.dindImage` | image reference |
| | `dockerStorageVolumeMode` | `docker.storageVolumeMode` | `filesystem`, `block` |
| | `features.dockerLazy` | `docker.lazy` | `true`, `false` |
| Archiving | `archiveKopiaImage` | `storageArchive.kopia.image` | image reference |
| | `archiveFormat` | `storageArchive.format` | `kopia`, `ext4-block`, `volume-snapshot` |
| | `archiveRestoreMode` | `storageArchive.restoreMode` | `pod`, `job` |
| | `archiveRestoreParallel` | `storageArchive.restoreParallel` | positive integer |
| | `archiveAfterSuspended` | `storageArchive.afterSuspended` | non-negative duration, for example `24h` |

`features` accepts any name, but only `features.dockerLazy` is read today.

## Rule matchers

`rollouts.<flag>.rules[]` and `defaults.rules[]` use the same matchers:

| Field | Matches |
| --- | --- |
| `name` (required) | Nothing. The stable rule name, recorded in metrics and in the <KubernetesPod /> annotation. |
| `matchRuntimeClasses` | Glob patterns (<TechGo /> `path.Match`) against the effective <KubernetesRuntimeClass />, for example `["kata-*"]` or `["gvisor"]`. |
| `matchNamespaces` | Glob patterns against the <RcWorkspace /> <KubernetesNamespace>namespace</KubernetesNamespace>, for example `["canary-*"]`. |
| `matchLabels` | Exact label key-value pairs on the Workspace. |
| `matchAnnotations` | Exact annotation key-value pairs on the Workspace. |
| `when` | A CEL boolean expression, cost limit `1000`. Variables: `name`, `uid`, `runtimeClass`, `labels`, `annotations`, `hasGPU`, `hasResourceClaims`, and the maps `workspace` and `env`, which also hold `namespace`. A compile error rejects the document. |
| `percentage` (`0` to `100`) | A stable share of the Workspaces that pass the other matchers. Omitted means all of them. |
| `bucketBy` | The key that `percentage` hashes: `workspace.uid` (default), `workspace.name`, `namespace`, `label:<key>`, or `annotation:<key>`. A missing label or annotation falls back to the UID. |

### How `percentage` works

The controller hashes the flag name and the `bucketBy` key with 64-bit FNV-1a and takes the result modulo 100. This gives each Workspace a bucket from `0` to `99`. The rule matches when the bucket is below `percentage`. Source: `deterministicBucket` in [`rollout.go`](../../../../internal/managerconfig/rollout.go).

What follows from this:

- **Stable.** The same Workspace gets the same bucket on every evaluation. Raising `percentage` from `10` to `25` keeps the first 10% and adds more.
- **Per flag.** The flag name is part of the hash. `percentage: 10` on `runnerImage` and `percentage: 10` on `rcKubeImage` select different Workspaces. To move several flags for the same cohort, select it with `matchLabels`, `matchNamespaces`, or `when`, not with matching percentages.
- **Grouped.** `bucketBy: namespace` puts all Workspaces of a namespace in one bucket. `bucketBy: label:<key>` groups Workspaces that share a label value.

## Write a canary rule

This rule gives a new <RcRunnerImage>runner image</RcRunnerImage> to 10% of the <RcWorkspace>Workspaces</RcWorkspace> in `canary-*` <KubernetesNamespace>namespaces</KubernetesNamespace>:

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

Without <TechHelm />, put the same `rollouts` section in the `config.yaml` key of the <KubernetesConfigMap />.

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

## Roll out a change safely

1. **Target a small group.** Add a rule scoped with `matchNamespaces: ["canary-*"]` or `matchLabels: {tier: canary}`, or use `percentage: 5`. Apply it with `helm upgrade` or `kubectl apply` on `rc-manager-config`.
2. **Check the reload.** Look for the `ConfigReloaded` event on the <KubernetesConfigMap /> (see [Events](#events)).
3. **Check attribution and health.** Create or wake a canary <RcWorkspace />. Read the `workspaces.rc.ayaka.io/rollouts` annotation on its <KubernetesPod />. Watch `rc.workspace.starts`, `rc.workspace.start.duration`, and `rc.workspace.suspend.duration`.
4. **Widen.** Raise `percentage` (`10`, `25`, `50`, `100`). Or move the value into the flag's `default` (or the base field) and remove the temporary rule.
5. **Undo if needed.** Revert the rule, or set `percentage: 0`. After the reload, new Workspaces and wakes use the old value again. Pods created during the canary keep the canary value until their next Pod.

## Inspect decisions

### Pod annotation

When the controller creates a runtime <KubernetesPod /> or a warm Pod, it writes the decisions that came from a rule to the annotation `workspaces.rc.ayaka.io/rollouts`. The value is a JSON map from flag to decision:

- For image flags (`runnerImage`, `rcKubeImage`, `dockerDinDImage`, `archiveKopiaImage`), the decision is the rule name.
- For the other flags, it is `<rule-name>=<value>`.
- The key `defaults` lists the `defaults.rules` that matched, joined with commas.

A flag that fell back to `default` or to the base field is not listed.

```sh
kubectl -n <namespace> get pod <pod> \
  -o jsonpath='{.metadata.annotations.workspaces\.rc\.ayaka\.io/rollouts}'
```

Example output:

```json
{"defaults":"kata-block-defaults","features.dockerLazy":"canary-lazy=true","homeVolumeMode":"kata-virtio-blk=Block","runnerImage":"canary-runner-10pct"}
```

Source: `rolloutRecorder.record` in [`rollout.go`](../../../../internal/managerconfig/rollout.go).

### Events

`ConfigReloaded` on the ConfigMap means the new rules are active. `ConfigReloadFailed` means a key, a value, or a CEL expression is invalid, and the <RcManager>manager</RcManager> keeps the last valid configuration. [Check that the manager accepted it](manager-config.md#check-that-the-manager-accepted-it) shows how to read these events.

### Metrics

The manager counts every evaluation in `rc.manager.rollout.evaluations`, with the attributes `flag`, `rule`, and `variant`. `rule` is `default` when no rule matched. Compare it with `rc.workspace.starts` and `rc.workspace.start.duration` for the canary and the baseline. See [Observability](../guide/operate/observability.md).

## Rollouts and warm pools

A `WorkspaceWarmPool` evaluates `rollouts` when it warms idle <KubernetesPod>Pods</KubernetesPod>. It matches rules against the pool's own metadata and writes `workspaces.rc.ayaka.io/rollouts` and its template hash on each warm Pod.

- If a rollout changes the resolved configuration of a pool, for example `runnerImage`, `homeVolumeMode`, or `features.dockerLazy`, the template hash changes and the controller replaces the idle warm Pods.
- Workspaces that already claimed a Pod keep the configuration from when the Pod was created.

> [!WARNING]
> Do not bucket by `workspace.uid` or `workspace.name` in <KubernetesNamespace>namespaces</KubernetesNamespace> with a `WorkspaceWarmPool`. Warm Pods share one template before a <RcWorkspace /> claims them, so a per-Workspace percentage cannot differ between them. Use `matchRuntimeClasses`, `matchNamespaces`, `matchLabels`, or `bucketBy: namespace` instead.

See [Warm pools](../guide/operate/warm-pools.md) for setup and limits.

## See also

- [rc-manager-config](manager-config.md): how to set and reload the document.
- [Field reference](../reference/manager-config.md#rollouts): every rollout field.
- [Registries & Upgrades](../guide/operate/registries-and-upgrades.md): upgrade rc itself.
