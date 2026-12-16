# Installation

This guide explains cluster prerequisites, Helm and Kustomize installation, post-install smoke tests, `rcctl` and Agent Skills setup, source builds, and uninstallation.

If you want to compose runtimes, storage and S3 archival, Data Plane SPIFFE mTLS, warm pools, rollouts, or private registries, start with [Composable Deployment Guides](deployment/README.md).

## Prerequisites

See the [Support Matrix](deployment/support-matrix.md) for OS, isolation runtime, and storage pairings. Every Linux cluster running `rc` `v0.52.2+` requires:

- **Kubernetes `>= 1.35` and `containerd >= 2.1`** (or CRI-O with `ImageVolume`): `rc` injects `rc-kube`, `tini`, and `env-tools` unconditionally through Kubernetes `ImageVolume` (KEP-4639). There is no `rc-kube-install` initContainer fallback.
- **Linux Worktree hot-mount (default)**: Uses a privileged mount helper and `hostPath` bind mounts to attach Worktrees to a running Linux Workspace without restarting the Pod.

> [!IMPORTANT]
> **Kata microVMs + Data Plane SPIFFE mTLS require Kubernetes `>= 1.37`** (or the `PodCertificateRequest` and `ClusterTrustBundle` feature gates with `dataPlane.podCertificateSigner`). Host `spire-agent.sock` Unix sockets cannot cross `virtio-fs`.

Storage prerequisites:

- **CSI `StorageClass` with `volumeBindingMode: Immediate` and PVC cloning**: Home storage must bind before the runtime Pod starts, and CSI cloning (`dataSource` or `dataSourceRef`) backs `Worktree` and `WorkspaceEnvironment` clones.
- **Raw `Block` PVCs (optional, recommended for Kata)**: A CSI driver supporting `volumeMode: Block` (such as TopoLVM, OpenEBS LVM, or democratic-csi iSCSI) enables direct `virtio-blk` attachment and fast `ext4-block` S3 archiving.

> [!WARNING]
> A `StorageClass` with `volumeBindingMode: WaitForFirstConsumer` fails Workspace provisioning with `StorageReady=False` (`WaitForFirstConsumerUnsupported`). Standard Kind clusters ship with a `local-path` class that uses `WaitForFirstConsumer` and lacks PVC cloning; for local development, run `make setup-kind` (see [Try locally with Kind](#try-locally-with-kind)).

## Option 1: Helm (Recommended)

The `charts/rc` Helm chart installs the `rc` CRDs, RBAC, `rc-controller-manager`, `rc-manager-config`, and optional Data Plane Gateway, and also includes optional community subcharts (all disabled by default: `node-feature-discovery`, `kata-deploy`, `spire`, `topolvm`, `tns-csi-driver`, and `csi-driver-nfs`). It includes four preset value files:

- **`charts/rc/examples/values-kind.yaml`**: Local Kind or single-node dev (`csi-hostpath-sc`, lightweight controller resources, no S3 archive).
- **`charts/rc/examples/values-baremetal-kata.yaml`**: Bare-metal or homelab (`kubeadm`, iSCSI or TopoLVM, and externally managed Kata CLH) with raw `Block` home and Docker PVCs, `docker.lazy: true`, `runtime.podLevelResources: true`, and no `lxcfsDir`.
- **`charts/rc/examples/values-baremetal-full-stack.yaml`**: Batteries-included bare-metal umbrella installing NFD, `kata-deploy` (`kata-clh-runtime-rs`), `spire` + `ClusterSPIFFEID`s + SPIRE PCR signer, and optional CSI drivers alongside `rc` in a single Helm release.
- **`charts/rc/examples/values-eks-production.yaml`**: Managed cloud or AWS EKS with Karpenter, Kata CLH and gVisor rollouts, `ext4-block` and Kopia S3 archiving, and `PodCertificateRequest` SPIFFE mTLS.

### 1. CRD lifecycle (`crds.enabled` & `crds.keep`)

The published OCI Helm chart (`oci://ghcr.io/nekomeowww/rc/charts/rc`) embeds generated CRDs from `config/crd/bases/`. By default, it sets `crds.enabled: true` and `crds.keep: true` (`helm.sh/resource-policy: keep`). `helm upgrade --install` installs and upgrades CRDs safely, and `helm uninstall` never cascade-deletes existing Workspaces. See [Helm CRD lifecycle](deployment/features/registries-and-upgrades.md#helm-crd-lifecycle) for details.

<details>
<summary>Manage CRDs out-of-band (GitOps or local chart checkout)</summary>

Pass `--set crds.enabled=false` to Helm and apply `config/crd/bases/` with server-side apply:

```sh
kubectl apply --server-side -f config/crd/bases/
```

</details>

### 2. Install or upgrade the release

Install the OCI Helm chart with your composed values file (see [Composable Deployment Guides](deployment/README.md)) or a preset from `charts/rc/examples/`:

```sh
# Install from the published OCI chart with your composed values
helm upgrade --install rc oci://ghcr.io/nekomeowww/rc/charts/rc \
  --namespace rc-system --create-namespace \
  -f my-cluster-values.yaml

# Or install using a preset values file (local checkout)
helm upgrade --install rc oci://ghcr.io/nekomeowww/rc/charts/rc \
  --namespace rc-system --create-namespace \
  -f charts/rc/examples/values-kind.yaml
```

> [!NOTE]
> The published OCI chart bundles its optional subchart dependencies automatically. When installing directly from a local Git checkout with subcharts enabled, run `make sync-helm-deps` (`helm dependency build charts/rc`) and `make sync-helm-crds` first.

Wait for the controller Deployment to become Ready:

```sh
kubectl rollout status deployment/rc-controller-manager -n rc-system
```

### 3. Post-install smoke test

Create a test namespace, launch a smoke Workspace, verify `rc-kube` execution, and clean up. Replace `<version>` with the release tag matching your installed controller (or use `:latest` for quick local testing):

```sh
kubectl create namespace development --dry-run=client -o yaml | kubectl apply -f -

# Create a smoke Workspace (omit --storage-class if your values set defaults.workspace.storage)
rcctl -n development workspace create smoke \
  --image ghcr.io/nekomeowww/rc/runner:<version> \
  --storage-class csi-hostpath-sc

# Verify rc-kube supervisor and ImageVolume injection
rcctl -n development exec smoke -- sh -c 'uname -a && /opt/rc/bin/rc-kube --version'

# Clean up
rcctl -n development workspace delete smoke
```

## Option 2: Kustomize

<details>
<summary>Install or customize without Helm (Kustomize / release <code>install.yaml</code>)</summary>

If you manage clusters without Helm, install the published release manifest directly or customize `config/default` with Kustomize.

### Release manifest (`install.yaml`)

```sh
kubectl apply --server-side -f https://github.com/nekomeowww/rc/releases/latest/download/install.yaml
kubectl rollout status deployment/rc-controller-manager -n rc-system
```

To pin a specific release, replace `latest/download` with `download/v<version>`.

### Custom Kustomize overlay + `rc-manager-config`

To manage cluster-level settings declaratively with Kustomize, apply `config/default` together with a `rc-manager-config` ConfigMap in `rc-system`. See [`config/manager/manager_config.example.yaml`](../../config/manager/manager_config.example.yaml) for the full `config.rc.ayaka.io/v1alpha1` schema:

```sh
kubectl apply --server-side -k config/default
kubectl apply -f config/manager/manager_config.example.yaml
kubectl rollout status deployment/rc-controller-manager -n rc-system
```

> [!IMPORTANT]
> Configuration precedence is `defaults < ConfigMap < explicit CLI flags / legacy env vars`. When you manage settings through `rc-manager-config`, remove conflicting `--runner-image`, `--rc-kube-image`, `--env-tools-image`, or `--lxcfs-dir` arguments from the controller Deployment so ConfigMap hot-reloads take effect without restarts.

</details>

## Published container images

Each stable release publishes matching versioned tags (`v<version>` and `:latest`) under `ghcr.io/nekomeowww/rc/`. Pin a specific `<version>` tag in production so controller and runner images upgrade together; `:latest` tracks the newest release and is suitable for quick local testing.

<details>
<summary>View all published container images under <code>ghcr.io/nekomeowww/rc/</code></summary>

- **`controller`** (`linux/amd64`, `linux/arm64`): Kubernetes controller manager and `data-plane-gateway` binary.
- **`rc-kube`** (`linux/amd64`, `linux/arm64`): Injected Linux process supervisor and `tini` (mounted via `ImageVolume`).
- **`env-tools`** (`linux/amd64`, `linux/arm64`): Read-only build tools (`pixi`, `proto`, `mise`, CA bundle) mounted via `ImageVolume` at `/opt/rc/env-tools`.
- **`block-archive`** (`linux/amd64`, `linux/arm64`): `partclone.ext4` and `zstd` block archiver and restorer for raw `Block` PVCs (`ext4-block` format).
- **`runner`** (`linux/amd64`, `linux/arm64`): Default Linux Workspace runner.
- **`runner-wayland`** (`linux/amd64`): Headless Wayland GUI and Computer Use Linux runner.
- **`runner-windows`** (`windows/amd64`): Experimental Windows Workspace runner (selected via `spec.image` or `runtime.windowsRunnerImage`).

Releases also publish derived CLI images under the same namespace (`openai-codex-cli`, `claude-code`, and `agy` for Linux `amd64`/`arm64`, and `openai-codex-cli-windows` for Windows `amd64`). Each image carries `rc-<rc-version>`, `<tool-version>-rc.<rc-version>`, and `latest` tags.

</details>

If your cluster pulls through a private registry or air-gapped mirror (such as AWS ECR), see the [Private registry mirroring checklist](deployment/features/registries-and-upgrades.md#private-registry-mirroring-all-9-images) for all 9 runtime and helper images.

## Install `rcctl`

### Homebrew (macOS and Linux)

```sh
brew install --cask nekomeowww/rc/rcctl
```

Homebrew adds the `nekomeowww/rc` tap automatically when you pass the full cask name. Each stable `rc` release updates the cask.

### Release binaries or Go

Download signed archives for macOS, Linux, or Windows from [GitHub Releases](https://github.com/nekomeowww/rc/releases), or install from source with Go:

```sh
go install github.com/nekomeowww/rc/cmd/rcctl@latest
```

### Kubeconfig resolution

`rcctl` resolves kubeconfig the same way as `kubectl`. Every command accepts `--kubeconfig`, `--context`, and `--namespace` (`-n`):

```sh
rcctl --context kind-rc-dev -n development repo list
```

## Install Agent Skills

`rc` provides reusable skills for coding agents through the [Skills CLI](https://www.skills.sh/docs). The CLI prompts you to select the skills that match your workflow:

```sh
pnpm dlx skills add nekomeowww/rc
```

With `npx`:

```sh
npx skills add nekomeowww/rc
```

Keep account mappings, private endpoints, and credential caches on the access device outside shared skills. See [local access and migration](../../skills/use-rc/references/local-access.md).

## Try locally with Kind

<details>
<summary>Create a disposable Kind cluster with <code>csi-driver-host-path</code></summary>

To create a disposable local cluster on macOS or Linux, install Docker and [Kind](https://kind.sigs.k8s.io/). Then create a single-node cluster with the SIG Storage `csi-driver-host-path` driver:

```sh
git clone https://github.com/nekomeowww/rc.git
cd rc
make setup-kind KIND_CLUSTER=rc-dev
kubectl config use-context kind-rc-dev
kubectl create namespace development --dry-run=client -o yaml | kubectl apply -f -
```

`make setup-kind` installs a pinned `csi-driver-host-path` release and creates the `csi-hostpath-sc` StorageClass. Volumes live inside the Kind node, cloning performs a full file copy, and recreating the cluster or driver Pod deletes all data. Do not use it for production data.

See [Composable Deployment Guides](deployment/README.md) to compose a production configuration, or start from `charts/rc/examples/values-kind.yaml`.

</details>

## Deploy a development build

<details>
<summary>Build and deploy images from a local checkout</summary>

To build and deploy images from a local checkout into Kind:

```sh
make docker-build IMG=rc-controller:dev RC_KUBE_IMG=rc-kube:dev
make docker-build-runner RUNNER_IMG=rc-runner:dev
kind load docker-image rc-controller:dev rc-kube:dev rc-runner:dev --name rc-dev
make deploy IMG=rc-controller:dev RC_KUBE_IMG=rc-kube:dev RUNNER_IMG=rc-runner:dev
```

`make docker-build` builds both the controller image and the `rc-kube` image that it injects. Deploy matching versions together.

To publish images to a registry reachable by your cluster:

```sh
make docker-build docker-push IMG=REGISTRY/rc/controller:TAG RC_KUBE_IMG=REGISTRY/rc/rc-kube:TAG
make docker-build-runner docker-push-runner RUNNER_IMG=REGISTRY/rc/runner:TAG
```

To generate a single distributable manifest:

```sh
make build-installer IMG=rc-controller:dev RC_KUBE_IMG=rc-kube:dev RUNNER_IMG=rc-runner:dev
kubectl apply --server-side -f dist/install.yaml
```

</details>

## Uninstall

<details>
<summary>Remove the operator and CRDs</summary>

If persistent volumes are no longer needed, delete `rc` custom resources first. Then remove the operator and CRDs.

If you installed `rc` with Helm:

```sh
helm uninstall rc -n rc-system
kubectl delete -f config/crd/bases/
```

If you installed `rc` with Kustomize or the release manifest:

```sh
kubectl delete -f https://github.com/nekomeowww/rc/releases/latest/download/install.yaml
```

> [!WARNING]
> Removing the CRDs deletes all `rc` custom resources in the cluster. Review your `StorageClass` reclaim policy and S3 archive retention before you uninstall a production deployment.

</details>
