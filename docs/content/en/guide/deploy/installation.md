# Installation

Install `rc` on a <Kubernetes /> cluster with the <TechHelm>Helm chart</TechHelm> (recommended) or Kustomize, verify with a smoke <RcWorkspace />, and set up <Rcctl /> and Agent Skills. To plan runtimes, storage modes, <TechS3 /> archival, the <RcSandboxGateway />, or <RcWorkspaceWarmPool>warm pools</RcWorkspaceWarmPool> first, see the [Deployment Guide](README.md).

## Prerequisites {#prerequisites}

Run these read-only checks before installing.

<Prerequisites check="kubectl version
kubectl get nodes -o wide
kubectl get storageclass
helm version
kubectl auth can-i create customresourcedefinitions">
<Prerequisite title="Kubernetes 1.35 or later" command="kubectl version">

The server version must meet the [Support Matrix](support-matrix.md#kubernetes-and-cluster-requirements). Every <TechLinux /> <KubernetesNode>node</KubernetesNode> must support `ImageVolume`: `rc` mounts <RcKube />, `tini`, and `env-tools` into <KubernetesPod>Pods</KubernetesPod> as <KubernetesImageVolume>image volumes</KubernetesImageVolume> with no fallback.

</Prerequisite>
<Prerequisite title="containerd 2.1 or later, or CRI-O with ImageVolume, on every Linux node" command="kubectl get nodes -o wide">

Check the `CONTAINER-RUNTIME` column.

</Prerequisite>
<Prerequisite title="A CSI StorageClass with Immediate binding and PVC cloning" command="kubectl get storageclass">

`VOLUMEBINDINGMODE` must be `Immediate`. Cloning support is not listed in `kubectl` output; verify it in your <KubernetesCSI>CSI driver</KubernetesCSI> documentation. See [StorageClass requirements](../operate/storage-volumes.md#storageclass-requirements).

</Prerequisite>
<Prerequisite title="kubectl and Helm on your machine" command="kubectl version --client
helm version">

Required only for <TechHelm /> installations.

</Prerequisite>
<Prerequisite title="Permission to install CRDs and cluster RBAC" command="kubectl auth can-i create customresourcedefinitions">

Returns `yes` for a cluster administrator.

</Prerequisite>
</Prerequisites>

> [!WARNING]
> A `StorageClass` with `volumeBindingMode: WaitForFirstConsumer` is unsupported. <RcWorkspace /> provisioning fails with `StorageReady=False` (`WaitForFirstConsumerUnsupported`). Kind's default `standard` (`local-path`) class uses `WaitForFirstConsumer` and lacks <KubernetesPVC /> cloning. For local clusters, use [Try locally with Kind](#try-locally-with-kind).

On <TechLinux />, `rc` attaches <RcWorktree>Worktrees</RcWorktree> to running Workspaces without restarting the Pod (Worktree hot-mount) through the <RcNode /> node plugin. The Workspace namespace needs no privileged Pods or `hostPath` volumes for this ([Isolation](../operate/security/isolation.md#hot-mount-node-plugin)).

## Install with Helm {#install-with-helm}

The `charts/rc` <TechHelm /> chart installs the <KubernetesCRD>CRDs</KubernetesCRD>, RBAC, `rc-controller-manager` <KubernetesDeployment />, `rc-manager-config` <KubernetesConfigMap />, and optionally the <RcSandboxGateway /> and community subcharts. Full chart documentation: [Helm Chart](../../configuration/helm.md).

### 1. Choose a values file {#_1-choose-a-values-file}

Author a values file (see the [Deployment Guide](README.md)) or start from a [Helm preset](README.md#start-from-a-helm-preset) in `charts/rc/examples/`.

### 2. Install or upgrade the release {#_2-install-or-upgrade-the-release}

Install from the published OCI chart:

```sh
helm upgrade --install rc oci://ghcr.io/nekomeowww/rc/charts/rc \
  --namespace rc-system --create-namespace \
  -f my-cluster-values.yaml
```

To install with a preset from a local checkout:

```sh
helm upgrade --install rc oci://ghcr.io/nekomeowww/rc/charts/rc \
  --namespace rc-system --create-namespace \
  -f charts/rc/examples/values-kind.yaml
```

> [!NOTE]
> The published OCI chart bundles its optional subcharts. When installing from a local <TechGit /> checkout with subcharts enabled, run `make sync-helm-deps` (`helm dependency build charts/rc`) and `make sync-helm-crds` first.

Wait for the controller <KubernetesDeployment /> to roll out:

```sh
kubectl rollout status deployment/rc-controller-manager -n rc-system
```

### 3. Decide who manages the CRDs {#_3-decide-who-manages-the-crds}

By default, the chart installs and upgrades <KubernetesCRD>CRDs</KubernetesCRD>, and `helm uninstall` retains them ([CRD lifecycle](../../configuration/helm.md#crd-lifecycle)). For GitOps or manual CRD management, pass `--set crds.enabled=false` and apply the CRDs with server-side apply before installing or upgrading the controller:

```sh
kubectl apply --server-side -f config/crd/bases/
```

See [Helm CRD lifecycle](../operate/registries-and-upgrades.md#helm-crd-lifecycle) for upgrade details.

## Install with Kustomize {#install-with-kustomize}

Use the release manifest or Kustomize overlay when deploying without <TechHelm />.

<details>
<summary>Install the release manifest or a Kustomize overlay</summary>

### Release manifest (`install.yaml`) {#release-manifest-install-yaml}

Each release publishes a single `install.yaml` containing the <KubernetesCRD>CRDs</KubernetesCRD>, RBAC, and controller:

```sh
kubectl apply --server-side -f https://github.com/nekomeowww/rc/releases/latest/download/install.yaml
kubectl rollout status deployment/rc-controller-manager -n rc-system
```

To pin a specific release, replace `latest/download` with `download/v<version>`.

### Kustomize overlay and `rc-manager-config` {#kustomize-overlay-and-rc-manager-config}

Apply `config/default` together with an `rc-manager-config` <KubernetesConfigMap /> in `rc-system`. See [`config/manager/manager_config.example.yaml`](../../../../../config/manager/manager_config.example.yaml) for the full `config.rc.ayaka.io/v1alpha1` schema:

```sh
kubectl apply --server-side -k config/default
kubectl apply -f config/manager/manager_config.example.yaml
kubectl rollout status deployment/rc-controller-manager -n rc-system
```

> [!IMPORTANT]
> The Kustomize <KubernetesDeployment /> passes manager flags (such as `--runner-image`) that take precedence over the ConfigMap. Remove a flag to manage that setting in `rc-manager-config`. See [Which value wins](../../configuration/manager-config.md#which-value-wins).

</details>

## Verify the install {#verify-the-install}

Create a smoke <RcWorkspace />, confirm <RcKube /> mounts and runs from the <KubernetesImageVolume />, and clean up. Replace `<version>` with the deployed controller version (or `latest` for local testing). Omit `--storage-class` if `defaults.workspace.storage` is configured.

```sh
kubectl create namespace development --dry-run=client -o yaml | kubectl apply -f -

rcctl -n development workspace create smoke \
  --image ghcr.io/nekomeowww/rc/runner:<version> \
  --storage-class csi-hostpath-sc

# rc-kube comes from the ImageVolume at /opt/rc/bin
rcctl -n development exec smoke -- sh -c 'uname -a && /opt/rc/bin/rc-kube --version'

rcctl -n development workspace delete smoke
```

If the Workspace fails to become ready, diagnose with `rcctl -n development doctor` ([Doctor](../operate/doctor.md)).

## Published container images {#published-container-images}

Stable releases publish images under `ghcr.io/nekomeowww/rc/` tagged with `<version>` (e.g., `0.64.0`), `<major>.<minor>`, and `latest`. Pin an exact `<version>` in production so controller and <RcRunnerImage>runner images</RcRunnerImage> upgrade together.

<details>
<summary>All images under <code>ghcr.io/nekomeowww/rc/</code></summary>

| Image | Platforms | Purpose |
| --- | --- | --- |
| `controller` | `linux/amd64`, `linux/arm64` | Controller manager and the `data-plane-gateway` binary |
| `rc-kube` | `linux/amd64`, `linux/arm64` | <TechLinux /> process supervisor and `tini`, mounted with `ImageVolume` |
| `env-tools` | `linux/amd64`, `linux/arm64` | Read-only build tools (`pixi`, `proto`, `mise`, CA bundle), mounted with `ImageVolume` at `/opt/rc/env-tools` |
| `block-archive` | `linux/amd64`, `linux/arm64` | `partclone.ext4` and `zstd` archiver for raw `Block` <KubernetesPVC>PVCs</KubernetesPVC> (`ext4-block` format) |
| `runner` | `linux/amd64`, `linux/arm64` | Default Linux <RcWorkspace /> runner |
| `runner-wayland` | `linux/amd64` | Headless Wayland GUI and Computer Use runner |
| `device-x86sim` | `linux/amd64` | Rootless `x86sim` Apple simulator runtime for <RcDevice /> <KubernetesPod>Pods</KubernetesPod> |
| `runner-windows` | `windows/amd64` | Experimental <TechWindows /> Workspace runner (set with `spec.image` or `runtime.windowsRunnerImage`) |

Releases also publish CLI images: `openai-codex-cli`, `claude-code`, and `agy` for Linux `amd64` and `arm64`, and `openai-codex-cli-windows` for Windows `amd64`, each tagged `rc-<rc-version>`, `<tool-version>-rc.<rc-version>`, and `latest`.

</details>

For private registries or air-gapped mirrors, see [Mirror images to a private registry](../operate/registries-and-upgrades.md#mirror-images-to-a-private-registry).

## Install `rcctl` {#install-rcctl}

Install <Rcctl /> via Homebrew, a signed release archive, or `go install` ([Command Line Interface](../cli/README.md#install)). Match the `rcctl` version to the release deployed in your cluster.

## Install Agent Skills {#install-agent-skills}

Install coding agent skills via the [Skills CLI](https://www.skills.sh/docs), which prompts for the skills to add:

```sh
pnpm dlx skills add nekomeowww/rc
```

Or with `npx`:

```sh
npx skills add nekomeowww/rc
```

Keep account mappings, private endpoints, and credential caches local to the access device rather than in shared skills. See [local access and migration](../../../../../skills/use-rc/references/local-access.md).

## Try locally with Kind {#try-locally-with-kind}

Create a disposable local cluster on <TechMacOS /> or <TechLinux /> using <TechDocker /> and [Kind](https://kind.sigs.k8s.io/).

<details>
<summary>Create a Kind cluster with <code>csi-driver-host-path</code></summary>

```sh
git clone https://github.com/nekomeowww/rc.git
cd rc
make setup-kind KIND_CLUSTER=rc-dev
kubectl config use-context kind-rc-dev
kubectl create namespace development --dry-run=client -o yaml | kubectl apply -f -
```

`make setup-kind` deploys a pinned release of SIG Storage `csi-driver-host-path` and creates the `csi-hostpath-sc` <KubernetesStorageClass />.

> [!WARNING]
> Volumes are stored inside the Kind <KubernetesNode>node</KubernetesNode> and clones perform full file copies. Recreating the cluster or the driver <KubernetesPod /> destroys all data. Use this setup for disposable testing only.

Install the chart with `charts/rc/examples/values-kind.yaml` as shown in [Install with Helm](#install-with-helm).

</details>

## Deploy a development build {#deploy-a-development-build}

Build and load images from a local checkout.

<details>
<summary>Build images and deploy them to Kind</summary>

`make docker-build` produces three coupled images: the controller, `rc-kube`, and `env-tools`. Always deploy matching tags together.

```sh
make docker-build IMG=rc-controller:dev RC_KUBE_IMG=rc-kube:dev ENV_TOOLS_IMG=rc-env-tools:dev
make docker-build-runner RUNNER_IMG=rc-runner:dev
kind load docker-image rc-controller:dev rc-kube:dev rc-env-tools:dev rc-runner:dev --name rc-dev
make deploy IMG=rc-controller:dev RC_KUBE_IMG=rc-kube:dev ENV_TOOLS_IMG=rc-env-tools:dev RUNNER_IMG=rc-runner:dev
```

Push to a cluster-reachable registry:

```sh
make docker-build docker-push \
  IMG=registry.example.com/rc/controller:TAG \
  RC_KUBE_IMG=registry.example.com/rc/rc-kube:TAG \
  ENV_TOOLS_IMG=registry.example.com/rc/env-tools:TAG
make docker-build-runner docker-push-runner RUNNER_IMG=registry.example.com/rc/runner:TAG
```

Render a single manifest at `dist/install.yaml`:

```sh
make build-installer IMG=rc-controller:dev RC_KUBE_IMG=rc-kube:dev ENV_TOOLS_IMG=rc-env-tools:dev RUNNER_IMG=rc-runner:dev
kubectl apply --server-side -f dist/install.yaml
```

</details>

## Uninstall {#uninstall}

> [!WARNING]
> Deleting the <KubernetesCRD>CRDs</KubernetesCRD> removes every `rc` custom resource in the cluster. Before uninstalling a production cluster, verify <KubernetesStorageClass /> reclaim policies and <TechS3 /> archive retention.

<details>
<summary>Remove the controller and the CRDs</summary>

Delete any `rc` custom resources whose persistent volumes are no longer needed, then remove the controller and CRDs.

For a <TechHelm /> install (`helm uninstall` retains CRDs when `crds.keep: true`):

```sh
helm uninstall rc -n rc-system
kubectl delete -f config/crd/bases/
```

For a Kustomize or release-manifest install:

```sh
kubectl delete -f https://github.com/nekomeowww/rc/releases/latest/download/install.yaml
```

</details>

## Next steps {#next-steps}

- [Quick Start](../get-started/quick-start.md): create your first <RcWorkspace />.
- [Support Matrix](support-matrix.md): verify OS, runtime, and storage combinations.
- [Operations](../operate/README.md): upgrades, rollouts, metrics, and diagnostics.
