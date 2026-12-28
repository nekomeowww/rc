# Registries and Upgrades

Mirror `rc` container images into a private registry, manage <KubernetesCRD>CRDs</KubernetesCRD> cleanly through <TechHelm />, and execute safe cluster upgrades and rollbacks without hitting public registry rate limits during <KubernetesNode>node</KubernetesNode> scale-out.

## Prerequisites {#prerequisites}

<Prerequisites>
<Prerequisite title="Every Linux node supports ImageVolume" command="kubectl get nodes -o custom-columns=NAME:.metadata.name,KUBELET:.status.nodeInfo.kubeletVersion,RUNTIME:.status.nodeInfo.containerRuntimeVersion">

Kubernetes `1.35` and `containerd` `2.1`, or CRI-O with `ImageVolume` support. See the [Support Matrix](../deploy/support-matrix.md#kubernetes-and-cluster-requirements).

</Prerequisite>
<Prerequisite title="You know the installed release" command="helm -n rc-system history rc">

For an upgrade or a rollback with Helm. The release `rc` in `rc-system`, as in [Installation](../deploy/installation.md).

</Prerequisite>
<Prerequisite title="The rcctl of the target release" command="rcctl doctor -A">

Run it before you upgrade. See [Check the cluster with the new `rcctl`](#_2-check-the-cluster-with-the-new-rcctl).

</Prerequisite>
<Prerequisite title="Private registry: your mirror serves the images" command="docker manifest inspect registry.example.com/rc/controller:<version>">

You have push access to the registry, and every node can pull from it.

</Prerequisite>
</Prerequisites>

> [!WARNING]
> `rc` `v0.52.2` and later mount <RcKube /> and `tini` into every <TechLinux /> <RcWorkspacePod />, and `env-tools` into <RcWorkspaceEnvironment /> build Pods, via <KubernetesImageVolume />. The legacy `rc-kube-install` init container is removed. Upgrade kubelet and <TechContainerd /> on every Linux <KubernetesNode>node</KubernetesNode> before upgrading `rc`; older nodes stall <KubernetesPod>Pods</KubernetesPod> in `ContainerCreating` with kubelet errors for unsupported `image` volume sources or `subPath` on an image volume.

## Mirror images to a private registry {#mirror-images-to-a-private-registry}

For production or air-gapped clusters, mirror these 9 images so autoscaled <KubernetesNode>nodes</KubernetesNode> never pull from public registries. Each row lists the Helm value that redirects `rc` to your mirror.

| # | Image | Used for | Helm value |
| --- | --- | --- | --- |
| 1 | `ghcr.io/nekomeowww/rc/controller:<version>` | <RcManager>Controller manager</RcManager> and <RcSandboxGateway /> | `image.repository` and `image.tag` |
| 2 | `ghcr.io/nekomeowww/rc/rc-kube:<version>` | `rc-kube` and `tini`, mounted via `ImageVolume` | `managerConfig.config.runtime.rcKubeImage` |
| 3 | `ghcr.io/nekomeowww/rc/env-tools:<version>` | `WorkspaceEnvironment` build tools, mounted via `ImageVolume` | `managerConfig.config.runtime.envToolsImage` |
| 4 | `ghcr.io/nekomeowww/rc/block-archive:<version>` | `ext4-block` archiver (`partclone.ext4` and `zstd`) | `managerConfig.config.storageArchive.blockArchiveImage` |
| 5 | `ghcr.io/nekomeowww/rc/runner:<version>` | Default <TechLinux /> <RcWorkspace /> runner | `managerConfig.config.runtime.runnerImage` |
| 6 | `ghcr.io/nekomeowww/rc/runner-wayland:<version>` | Optional headless Wayland GUI and Computer Use runner | `Workspace.spec.image` |
| 7 | `docker.io/library/docker:<tag>-dind` | <TechDocker>Docker-in-Docker</TechDocker> sidecar (chart defaults to `docker:29-dind`; binary default is `docker:28-dind`) | `managerConfig.config.docker.dindImage` |
| 8 | `docker.io/kopia/kopia:0.22.3` | Kopia archive and restore <KubernetesJob>Jobs</KubernetesJob> | `managerConfig.config.storageArchive.kopia.image` |
| 9 | `registry.k8s.io/pause:3.10` | Holds a node-local <KubernetesPVC /> during archive Jobs | `managerConfig.config.storageArchive.holdImage` |

Tags and supported platforms: [Published container images](../deploy/installation.md#published-container-images).

<details>
<summary>Helm values for a private mirror and <code>docker.registryMirror</code></summary>

```yaml
image:
  repository: registry.example.com/rc/controller
  tag: "<version>"

managerConfig:
  config:
    runtime:
      runnerImage: registry.example.com/rc/runner:<version>
      rcKubeImage: registry.example.com/rc/rc-kube:<version>
      envToolsImage: registry.example.com/rc/env-tools:<version>
    docker:
      dindImage: registry.example.com/rc/docker:28-dind
      # Optional: a pull-through registry mirror passed to dockerd inside Docker-in-Docker sidecars.
      registryMirror: http://registry-mirror.rc-system.svc.cluster.local:5000
    storageArchive:
      blockArchiveImage: registry.example.com/rc/block-archive:<version>
      holdImage: registry.example.com/rc/pause:3.10
      kopia:
        image: registry.example.com/rc/kopia:0.22.3
```

</details>

## Helm CRD lifecycle {#helm-crd-lifecycle}

The `charts/rc` OCI chart (`oci://ghcr.io/nekomeowww/rc/charts/rc`) follows the cert-manager <KubernetesCRD /> lifecycle pattern. Release CI bundles the generated CRDs from `config/crd/bases/` into the chart, keeping `config/crd/bases/` as the single source of truth in <TechGit />.

```yaml
crds:
  # Install and upgrade rc CRDs on `helm upgrade --install`.
  # Set to false when you manage CRDs another way (for example GitOps or kubectl apply).
  enabled: true
  # Annotate CRDs with `helm.sh/resource-policy: keep`, so `helm uninstall` does not
  # delete the CRDs and, with them, every Workspace, Repository, and Worktree.
  keep: true
```

| Setup | Values | Operator action |
| --- | --- | --- |
| Standard <TechHelm /> install (recommended) | `crds.enabled: true`, `crds.keep: true` (defaults) | `helm upgrade --install` upgrades CRDs and retains them on `helm uninstall`. |
| GitOps or external CRD management | `crds.enabled: false` | Run `kubectl apply --server-side -f config/crd/bases/` before upgrading the controller. |

## Upgrade `rc` {#upgrade-rc}

### 1. Back up the current state {#_1-back-up-the-current-state}

```sh
kubectl -n rc-system get configmap rc-manager-config -o yaml > rc-manager-config.backup.yaml
kubectl -n rc-system get deployment rc-controller-manager \
  -o jsonpath='{.spec.template.spec.containers[0].image}{"\n"}' > rc-controller-image.backup.txt
```

### 2. Check the cluster with the new `rcctl` {#_2-check-the-cluster-with-the-new-rcctl}

Run the target release's <Rcctl /> against the cluster before upgrading. It evaluates live <RcRuntimeDefinition>RuntimeDefinitions</RcRuntimeDefinition>, <RcWorkspace>Workspaces</RcWorkspace>, <RcDevice>Devices</RcDevice>, and `rc-manager-config` under the new rules—flagging ties, scheduling conflicts, legacy stacking, and removed manager config fields ([Doctor](doctor.md#check-runtimedefinitions-before-an-upgrade)). Resolve all blocking findings first.

```sh
rcctl doctor -A
```

### 3. Upgrade the Helm release {#_3-upgrade-the-helm-release}

```sh
helm upgrade --install rc oci://ghcr.io/nekomeowww/rc/charts/rc \
  --namespace rc-system --create-namespace \
  -f my-cluster-values.yaml

kubectl rollout status deployment/rc-controller-manager -n rc-system
```

Verify that `rc-manager-config` reloaded cleanly with no `ConfigReloadFailed` events:

```sh
kubectl -n rc-system get events \
  --field-selector involvedObject.name=rc-manager-config \
  --sort-by=.lastTimestamp | tail -n 5
```

### 4. Smoke-test every runtime {#_4-smoke-test-every-runtime}

Run a smoke <RcWorkspace /> on each runtime enabled in the cluster (for example `runc`, `kata-clh-runtime-rs`, and `gvisor`; pass `--runtime-class` for each):

```sh
kubectl create namespace smoke-test --dry-run=client -o yaml | kubectl apply -f -

rcctl -n smoke-test workspace create upgrade-smoke
rcctl -n smoke-test exec upgrade-smoke -- /opt/rc/bin/rc-kube --version
rcctl -n smoke-test doctor
rcctl -n smoke-test workspace delete upgrade-smoke
```

Monitor [key metrics](observability.md#key-metrics) as the upgraded controller handles live traffic.

## Roll back {#roll-back}

> [!WARNING]
> Never delete <KubernetesCRD>CRDs</KubernetesCRD> during a rollback. CRD schemas are additive across minor releases; deleting a CRD wipes every `Workspace`, `Repository`, `Worktree`, and `WorkspaceEnvironment` of that kind.

<details>
<summary>Rollback commands (Helm and Kustomize)</summary>

```sh
# 1. Restore the previous ConfigMap
kubectl apply -f rc-manager-config.backup.yaml

# 2. Roll back the Helm release
helm rollback rc -n rc-system
# Kustomize alternative:
# kubectl -n rc-system rollout undo deployment/rc-controller-manager

kubectl rollout status deployment/rc-controller-manager -n rc-system
```

</details>

## Next steps {#next-steps}

- [Progressive Rollouts](../../configuration/rollouts.md): roll out new runner images to a canary cohort first.
- [Observability](observability.md): metrics and alerts to watch during upgrades.
- [Doctor](doctor.md): diagnose post-upgrade issues.
