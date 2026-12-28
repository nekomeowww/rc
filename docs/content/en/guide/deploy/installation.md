# Installation

This page helps you install `rc` on a <Kubernetes /> cluster and check that it works.

Use it when you set up `rc` for the first time. It covers the <TechHelm>Helm chart</TechHelm> (recommended), the Kustomize manifests, a smoke test, the `rcctl` CLI, Agent Skills, a local Kind cluster, development builds, and uninstall. To choose runtimes, storage, <TechS3 /> archival, the <RcSandboxGateway />, or <RcWorkspaceWarmPool>warm pools</RcWorkspaceWarmPool> first, read the [Deployment Guide](README.md).

## Prerequisites {#prerequisites}

Run these read-only checks from your machine before you install.

<Prerequisites check="kubectl version
kubectl get nodes -o wide
kubectl get storageclass
helm version
kubectl auth can-i create customresourcedefinitions">
<Prerequisite title="Kubernetes 1.35 or later" command="kubectl version">

The server version must meet the [Support Matrix](support-matrix.md#kubernetes-and-cluster-requirements). <TechLinux /> <KubernetesNode>nodes</KubernetesNode> must support `ImageVolume`, because `rc` mounts `rc-kube`, `tini`, and `env-tools` into <KubernetesPod>Pods</KubernetesPod> as <KubernetesImageVolume>image volumes</KubernetesImageVolume>. There is no fallback.

</Prerequisite>
<Prerequisite title="containerd 2.1 or later, or CRI-O with ImageVolume, on every Linux node" command="kubectl get nodes -o wide">

Read the `CONTAINER-RUNTIME` column.

</Prerequisite>
<Prerequisite title="A CSI StorageClass with Immediate binding and PVC cloning" command="kubectl get storageclass">

`VOLUMEBINDINGMODE` must be `Immediate`. Cloning support is not shown here; check your <KubernetesCSI>CSI driver</KubernetesCSI>. See [StorageClass requirements](../operate/storage-volumes.md#storageclass-requirements).

</Prerequisite>
<Prerequisite title="kubectl and Helm on your machine" command="kubectl version --client
helm version">

Helm is only needed for a <TechHelm /> install.

</Prerequisite>
<Prerequisite title="Permission to install CRDs and cluster RBAC" command="kubectl auth can-i create customresourcedefinitions">

Prints `yes` for a cluster administrator.

</Prerequisite>
</Prerequisites>

> [!WARNING]
> A `StorageClass` with `volumeBindingMode: WaitForFirstConsumer` does not work. <RcWorkspace /> provisioning fails with `StorageReady=False` and reason `WaitForFirstConsumerUnsupported`. The default `standard` (`local-path`) class of Kind uses `WaitForFirstConsumer` and has no <KubernetesPVC /> cloning. For local tests, use [Try locally with Kind](#try-locally-with-kind).

On Linux, `rc` attaches <RcWorktree>Worktrees</RcWorktree> to a running Workspace without a Pod restart (Worktree hot-mount). It does this with a privileged mount helper and `hostPath` bind mounts.

## Install with Helm

The `charts/rc` <TechHelm /> chart is the recommended install. It installs the `rc` <KubernetesCRD>CRDs</KubernetesCRD>, RBAC, the `rc-controller-manager` <KubernetesDeployment />, the `rc-manager-config` <KubernetesConfigMap />, and, optionally, the <RcSandboxGateway /> and community subcharts. [Helm Chart](../../configuration/helm.md) explains every part and value.

### 1. Choose a values file

Write your own values file (see the [Deployment Guide](README.md)), or start from a [Helm preset](README.md#start-from-a-helm-preset) in `charts/rc/examples/`.

### 2. Install or upgrade the release

The chart is published at `oci://ghcr.io/nekomeowww/rc/charts/rc`:

```sh
helm upgrade --install rc oci://ghcr.io/nekomeowww/rc/charts/rc \
  --namespace rc-system --create-namespace \
  -f my-cluster-values.yaml
```

To use a preset from a local checkout, pass it with `-f`:

```sh
helm upgrade --install rc oci://ghcr.io/nekomeowww/rc/charts/rc \
  --namespace rc-system --create-namespace \
  -f charts/rc/examples/values-kind.yaml
```

> [!NOTE]
> The published OCI chart includes its optional subcharts. If you install from a local <TechGit /> checkout with subcharts enabled, run `make sync-helm-deps` (`helm dependency build charts/rc`) and `make sync-helm-crds` first.

Wait for the controller Deployment to become ready:

```sh
kubectl rollout status deployment/rc-controller-manager -n rc-system
```

### 3. Decide who manages the CRDs

By default, the chart installs and upgrades the CRDs, and `helm uninstall` keeps them ([CRD lifecycle](../../configuration/helm.md#crd-lifecycle)). Keep the defaults for a standard Helm install. If you manage CRDs with GitOps or `kubectl`, set `--set crds.enabled=false` and apply the CRDs with server-side apply before you install or upgrade the controller:

```sh
kubectl apply --server-side -f config/crd/bases/
```

See [Helm CRD lifecycle](../operate/registries-and-upgrades.md#helm-crd-lifecycle) for details.

## Install with Kustomize

Use this path if you do not use <TechHelm />.

<details>
<summary>Install the release manifest or a Kustomize overlay</summary>

### Release manifest (`install.yaml`)

Each release publishes one `install.yaml` with the <KubernetesCRD>CRDs</KubernetesCRD>, RBAC, and the controller:

```sh
kubectl apply --server-side -f https://github.com/nekomeowww/rc/releases/latest/download/install.yaml
kubectl rollout status deployment/rc-controller-manager -n rc-system
```

To pin a release, replace `latest/download` with `download/v<version>`.

### Kustomize overlay and `rc-manager-config`

Apply `config/default` and an `rc-manager-config` <KubernetesConfigMap /> in `rc-system`. [`config/manager/manager_config.example.yaml`](../../../../../config/manager/manager_config.example.yaml) is a complete example of the `config.rc.ayaka.io/v1alpha1` schema:

```sh
kubectl apply --server-side -k config/default
kubectl apply -f config/manager/manager_config.example.yaml
kubectl rollout status deployment/rc-controller-manager -n rc-system
```

> [!IMPORTANT]
> The Kustomize <KubernetesDeployment /> passes manager flags, such as `--runner-image`, that win over the ConfigMap. Remove a flag to manage its setting in `rc-manager-config`. See [Which value wins](../../configuration/manager-config.md#which-value-wins).

</details>

## Verify the install

Create a smoke <RcWorkspace />, run `rc-kube` in it, and delete it. Replace `<version>` with the release of your controller (or use `latest` for a quick local test). Omit `--storage-class` if your values set `defaults.workspace.storage`.

```sh
kubectl create namespace development --dry-run=client -o yaml | kubectl apply -f -

rcctl -n development workspace create smoke \
  --image ghcr.io/nekomeowww/rc/runner:<version> \
  --storage-class csi-hostpath-sc

# rc-kube comes from the ImageVolume at /opt/rc/bin
rcctl -n development exec smoke -- sh -c 'uname -a && /opt/rc/bin/rc-kube --version'

rcctl -n development workspace delete smoke
```

If the Workspace does not become ready, run `rcctl -n development doctor`. See [Doctor](../operate/doctor.md).

## Published container images

Each stable release publishes images under `ghcr.io/nekomeowww/rc/`. Tags are `<version>` (for example `0.64.0`), `<major>.<minor>`, and `latest`. In production, pin one `<version>` so the controller and runner images upgrade together. `latest` follows the newest release.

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

Releases also publish CLI images: `openai-codex-cli`, `claude-code`, and `agy` for Linux `amd64` and `arm64`, and `openai-codex-cli-windows` for Windows `amd64`. Each one has the tags `rc-<rc-version>`, `<tool-version>-rc.<rc-version>`, and `latest`.

</details>

If your cluster pulls through a private registry or an air-gapped mirror, see [Mirror images to a private registry](../operate/registries-and-upgrades.md#mirror-images-to-a-private-registry).

## Install `rcctl`

`rcctl` is the `rc` command line client. Install it with Homebrew, a signed release archive, or `go install`, as [Command Line Interface](../cli/README.md#install) shows, and use the `rcctl` of the release your cluster runs.

## Install Agent Skills

`rc` provides skills for coding agents through the [Skills CLI](https://www.skills.sh/docs). The CLI asks you which skills to install:

```sh
pnpm dlx skills add nekomeowww/rc
```

Or with `npx`:

```sh
npx skills add nekomeowww/rc
```

Keep account mappings, private endpoints, and credential caches on the access device, not in shared skills. See [local access and migration](../../../../../skills/use-rc/references/local-access.md).

## Try locally with Kind

Use this to get a disposable local cluster on <TechMacOS /> or <TechLinux />. You need <TechDocker /> and [Kind](https://kind.sigs.k8s.io/).

<details>
<summary>Create a Kind cluster with <code>csi-driver-host-path</code></summary>

```sh
git clone https://github.com/nekomeowww/rc.git
cd rc
make setup-kind KIND_CLUSTER=rc-dev
kubectl config use-context kind-rc-dev
kubectl create namespace development --dry-run=client -o yaml | kubectl apply -f -
```

`make setup-kind` installs a pinned release of the SIG Storage `csi-driver-host-path` driver and creates the `csi-hostpath-sc` <KubernetesStorageClass />.

> [!WARNING]
> Volumes live inside the Kind <KubernetesNode>node</KubernetesNode>. A clone is a full file copy. If you recreate the cluster or the driver <KubernetesPod />, all data is lost. Do not use this setup for data you need.

Then install with `charts/rc/examples/values-kind.yaml` as shown in [Install with Helm](#install-with-helm).

</details>

## Deploy a development build

Use this to run images that you build from a local checkout.

<details>
<summary>Build images and deploy them to Kind</summary>

`make docker-build` builds three images: the controller, the `rc-kube` image that it injects, and the `env-tools` image that its builds mount. Deploy matching versions together.

```sh
make docker-build IMG=rc-controller:dev RC_KUBE_IMG=rc-kube:dev ENV_TOOLS_IMG=rc-env-tools:dev
make docker-build-runner RUNNER_IMG=rc-runner:dev
kind load docker-image rc-controller:dev rc-kube:dev rc-env-tools:dev rc-runner:dev --name rc-dev
make deploy IMG=rc-controller:dev RC_KUBE_IMG=rc-kube:dev ENV_TOOLS_IMG=rc-env-tools:dev RUNNER_IMG=rc-runner:dev
```

To push images to a registry that your cluster can reach:

```sh
make docker-build docker-push \
  IMG=registry.example.com/rc/controller:TAG \
  RC_KUBE_IMG=registry.example.com/rc/rc-kube:TAG \
  ENV_TOOLS_IMG=registry.example.com/rc/env-tools:TAG
make docker-build-runner docker-push-runner RUNNER_IMG=registry.example.com/rc/runner:TAG
```

To generate one manifest at `dist/install.yaml`:

```sh
make build-installer IMG=rc-controller:dev RC_KUBE_IMG=rc-kube:dev ENV_TOOLS_IMG=rc-env-tools:dev RUNNER_IMG=rc-runner:dev
kubectl apply --server-side -f dist/install.yaml
```

</details>

## Uninstall

> [!WARNING]
> Deleting the <KubernetesCRD>CRDs</KubernetesCRD> deletes every `rc` custom resource in the cluster. Before you uninstall a production deployment, check the reclaim policy of your <KubernetesStorageClass>StorageClasses</KubernetesStorageClass> and the retention of your <TechS3 /> archives.

<details>
<summary>Remove the controller and the CRDs</summary>

If you no longer need the persistent volumes, delete the `rc` custom resources first. Then remove the controller and the CRDs.

If you installed with <TechHelm /> (`helm uninstall` keeps the CRDs when `crds.keep: true`):

```sh
helm uninstall rc -n rc-system
kubectl delete -f config/crd/bases/
```

If you installed with Kustomize or the release manifest:

```sh
kubectl delete -f https://github.com/nekomeowww/rc/releases/latest/download/install.yaml
```

</details>

## Next steps

- [Quick Start](../get-started/quick-start.md): create your first <RcWorkspace />.
- [Support Matrix](support-matrix.md): check OS, runtime, and storage combinations.
- [Operations](../operate/README.md): upgrades, rollouts, metrics, and diagnosis.
