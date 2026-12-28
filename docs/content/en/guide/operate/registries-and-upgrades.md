# Registries and Upgrades

This page helps you pull `rc` images from a private registry, manage the <KubernetesCRD>CRDs</KubernetesCRD> with <TechHelm />, and upgrade or roll back `rc` safely.

Use it when your cluster cannot pull from public registries, when autoscaled <KubernetesNode>nodes</KubernetesNode> hit registry rate limits, and before every `rc` upgrade.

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
> `rc` `v0.52.2` and later mount `rc-kube` and `tini` into every <TechLinux /> <RcWorkspacePod />, and `env-tools` into `WorkspaceEnvironment` build Pods, with `ImageVolume`. The old `rc-kube-install` init container is gone. Upgrade kubelet and `containerd` on every Linux node before you upgrade `rc` past this version. On an older <KubernetesNode>node</KubernetesNode>, <KubernetesPod>Pods</KubernetesPod> stay in `ContainerCreating` with kubelet errors about an unsupported `image` volume source or a `subPath` on an image volume.

## Mirror images to a private registry

In production or air-gapped clusters, mirror these 9 images into your registry, so that new <KubernetesNode>nodes</KubernetesNode> do not pull from public registries during scale-out. Each row names the value that points `rc` at your copy.

| # | Image | Used for | Value |
| --- | --- | --- | --- |
| 1 | `ghcr.io/nekomeowww/rc/controller:<version>` | <RcManager>Controller manager</RcManager> and <RcSandboxGateway /> | `image.repository` and `image.tag` |
| 2 | `ghcr.io/nekomeowww/rc/rc-kube:<version>` | `rc-kube` and `tini`, mounted with `ImageVolume` | `managerConfig.config.runtime.rcKubeImage` |
| 3 | `ghcr.io/nekomeowww/rc/env-tools:<version>` | `WorkspaceEnvironment` build tools, mounted with `ImageVolume` | `managerConfig.config.runtime.envToolsImage` |
| 4 | `ghcr.io/nekomeowww/rc/block-archive:<version>` | `ext4-block` archiver (`partclone.ext4` and `zstd`) | `managerConfig.config.storageArchive.blockArchiveImage` |
| 5 | `ghcr.io/nekomeowww/rc/runner:<version>` | Default <TechLinux /> <RcWorkspace /> runner | `managerConfig.config.runtime.runnerImage` |
| 6 | `ghcr.io/nekomeowww/rc/runner-wayland:<version>` | Optional headless Wayland GUI and Computer Use runner | `Workspace.spec.image` |
| 7 | `docker.io/library/docker:<tag>-dind` | <TechDocker>Docker-in-Docker</TechDocker> sidecar. The chart sets `docker:29-dind`; the built-in default is `docker:28-dind`. | `managerConfig.config.docker.dindImage` |
| 8 | `docker.io/kopia/kopia:0.22.3` | Kopia archive and restore <KubernetesJob>Jobs</KubernetesJob> | `managerConfig.config.storageArchive.kopia.image` |
| 9 | `registry.k8s.io/pause:3.10` | Holds a node-local <KubernetesPVC /> during archive Jobs | `managerConfig.config.storageArchive.holdImage` |

For tags and platforms, see [Published container images](../deploy/installation.md#published-container-images).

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

## Helm CRD lifecycle

The `charts/rc` OCI chart (`oci://ghcr.io/nekomeowww/rc/charts/rc`) follows the cert-manager <KubernetesCRD /> pattern. Release CI packs the generated CRDs from `config/crd/bases/` into the chart. <TechGit /> keeps one source of truth in `config/crd/bases/`.

```yaml
crds:
  # Install and upgrade rc CRDs on `helm upgrade --install`.
  # Set to false when you manage CRDs another way (for example GitOps or kubectl apply).
  enabled: true
  # Annotate CRDs with `helm.sh/resource-policy: keep`, so `helm uninstall` does not
  # delete the CRDs and, with them, every Workspace, Repository, and Worktree.
  keep: true
```

| Setup | Values | What you do |
| --- | --- | --- |
| Standard <TechHelm /> install (recommended) | `crds.enabled: true`, `crds.keep: true` (defaults) | `helm upgrade --install` upgrades the CRDs and keeps them on `helm uninstall`. |
| GitOps or external CRD management | `crds.enabled: false` | Run `kubectl apply --server-side -f config/crd/bases/` before you upgrade the controller. |

## Upgrade `rc`

### 1. Back up the current state

```sh
kubectl -n rc-system get configmap rc-manager-config -o yaml > rc-manager-config.backup.yaml
kubectl -n rc-system get deployment rc-controller-manager \
  -o jsonpath='{.spec.template.spec.containers[0].image}{"\n"}' > rc-controller-image.backup.txt
```

### 2. Check the cluster with the new `rcctl`

Run the `rcctl` of the target release against the cluster. It checks the current <RcRuntimeDefinition>RuntimeDefinitions</RcRuntimeDefinition>, <RcWorkspace>Workspaces</RcWorkspace>, <RcDevice>Devices</RcDevice>, and manager config with the new rules. It reports ties, conflicts, definitions that relied on stacking, and removed manager config fields. Fix them before you upgrade. See [Doctor](doctor.md#check-runtimedefinitions-before-an-upgrade).

```sh
rcctl doctor -A
```

### 3. Upgrade the Helm release

```sh
helm upgrade --install rc oci://ghcr.io/nekomeowww/rc/charts/rc \
  --namespace rc-system --create-namespace \
  -f my-cluster-values.yaml

kubectl rollout status deployment/rc-controller-manager -n rc-system
```

Check that `rc-manager-config` reloaded without `ConfigReloadFailed` warnings:

```sh
kubectl -n rc-system get events \
  --field-selector involvedObject.name=rc-manager-config \
  --sort-by=.lastTimestamp | tail -n 5
```

### 4. Smoke-test every runtime

Run a smoke <RcWorkspace /> on each runtime in your cluster (for example `runc`, `kata-clh-runtime-rs`, and `gvisor`; add `--runtime-class` for each):

```sh
kubectl create namespace smoke-test --dry-run=client -o yaml | kubectl apply -f -

rcctl -n smoke-test workspace create upgrade-smoke
rcctl -n smoke-test exec upgrade-smoke -- /opt/rc/bin/rc-kube --version
rcctl -n smoke-test doctor
rcctl -n smoke-test workspace delete upgrade-smoke
```

Watch the [key metrics](observability.md#key-metrics) while the new version takes traffic.

## Roll back

> [!WARNING]
> Never delete <KubernetesCRD>CRDs</KubernetesCRD> during a rollback. CRD schemas only add fields across minor versions. Deleting a CRD deletes every `Workspace`, `Repository`, `Worktree`, and `WorkspaceEnvironment` object of that kind.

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

## Next steps

- [Progressive Rollouts](../../configuration/rollouts.md): move image versions to a cohort first.
- [Observability](observability.md): metrics to watch during an upgrade.
- [Doctor](doctor.md): diagnose problems after an upgrade.
