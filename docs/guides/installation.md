# Installation

This guide covers cluster prerequisites, deploying the `rc` operator via Helm or Kustomize, running a post-install smoke test, installing `rcctl` and Agent Skills, building from source, and uninstalling.

For atomic, composable deployment guides (runtimes, storage & S3 archival, Data Plane SPIFFE mTLS, warm pools & rollouts, and private registries), start with [Composable Deployment Guides](deployment/README.md).

## Prerequisites & compatibility matrix

| Requirement | Minimum version / capability | Why it is required |
| --- | --- | --- |
| **Kubernetes** | `>= 1.35` | `rc` `v0.52.2+` injects `rc-kube` and `tini` into every Linux Workspace Pod unconditionally via Kubernetes `ImageVolume` (KEP-4639) — there is no `rc-kube-install` initContainer fallback. `WorkspaceEnvironment` builds also mount `env-tools` via `ImageVolume` with `subPath`. |
| **Container runtime** | `containerd >= 2.1` (or CRI-O with `ImageVolume` support) | Required for `ImageVolume` mounts on Linux worker nodes. |
| **Kubernetes (Kata + Data Plane)** | `>= 1.37` (or `PodCertificateRequest` + `ClusterTrustBundle` feature gates enabled) | Required when combining **Kata microVMs** with **Data Plane SPIFFE mTLS** (`dataPlane.podCertificateSigner`). Host-side `spire-agent.sock` Unix domain sockets cannot cross `virtio-fs` into a Kata guest. |
| **CSI StorageClass (Worktrees & Envs)** | CSI volume cloning (`dataSource` / `dataSourceRef` of kind `PersistentVolumeClaim`) | Used for `Repository` → `Worktree` checkouts and `WorkspaceEnvironment` → `Workspace` clones. |
| **Volume binding mode** | `volumeBindingMode: Immediate` | Workspace home storage must bind before the runtime Pod is created. A `WaitForFirstConsumer` class reports `StorageReady=False` (`WaitForFirstConsumerUnsupported`). |
| **Raw `Block` PVCs (optional, recommended for Kata)** | CSI driver supporting `volumeMode: Block` (e.g., TopoLVM, OpenEBS LVM, democratic-csi iSCSI) | Enables direct `virtio-blk` attachment for Kata home and Docker volumes, avoiding `virtio-fs` overhead and enabling fast `ext4-block` S3 archiving. |
| **Linux Worktree hot-mount (default)** | Privileged mount helper + `hostPath` bind mounts | Allows attaching Worktrees to a running Linux Workspace without restarting the Pod. |

> [!NOTE]
> The default `local-path` StorageClass in a standard Kind cluster does not support PVC cloning and uses `WaitForFirstConsumer`. Use `make setup-kind` (see [Try locally with Kind](#try-locally-with-kind)) for local development.

## Option 1: Helm (Recommended, OOTB)

The `charts/rc` Helm chart installs the `rc` CRDs, RBAC, `rc-controller-manager`, `rc-manager-config`, and optional Data Plane Gateway, and ships three out-of-the-box (OOTB) preset value files:

| Preset file | Target environment | Highlights |
| --- | --- | --- |
| `charts/rc/examples/values-kind.yaml` | Local Kind / single-node dev | `csi-hostpath-sc` default StorageClass, lightweight controller resources, no S3 archive |
| `charts/rc/examples/values-baremetal-kata.yaml` | Bare-metal / homelab (`kubeadm` + iSCSI/TopoLVM + Kata CLH) | `Block` home & Docker PVCs, `docker.lazy: true`, `runtime.podLevelResources: true`, no `lxcfsDir` |
| `charts/rc/examples/values-eks-production.yaml` | Managed Cloud / AWS EKS | Karpenter + Kata CLH + gVisor rollouts, `ext4-block` + Kopia S3 archiving, `PodCertificateRequest` SPIFFE mTLS |

### 1. CRD lifecycle (`crds.enabled` & `crds.keep`)

The released OCI Helm chart (`oci://ghcr.io/nekomeowww/rc/charts/rc`) embeds generated CRDs from `config/crd/bases/` at release time and manages them with `crds.enabled: true` and `crds.keep: true` (`helm.sh/resource-policy: keep`) by default, so `helm upgrade --install` installs and upgrades CRDs safely while `helm uninstall` never cascade-deletes existing Workspaces.

If you manage CRDs out-of-band (for example with GitOps or a local chart checkout), pass `--set crds.enabled=false` and apply `config/crd/bases/` with server-side apply:

```sh
kubectl apply --server-side -f config/crd/bases/
```

See [Helm CRD lifecycle](deployment/features/registries-and-upgrades.md#helm-crd-lifecycle) for details.

### 2. Install or upgrade the release

Install the OCI Helm chart with your composed values file (see [Composable Deployment Guides](deployment/README.md)) or one of the OOTB reference bundles from `charts/rc/examples/`:

```sh
# Install from the published OCI chart with your composed values
helm upgrade --install rc oci://ghcr.io/nekomeowww/rc/charts/rc \
  --namespace rc-system --create-namespace \
  -f my-cluster-values.yaml

# Or install using an OOTB reference bundle (local checkout)
helm upgrade --install rc oci://ghcr.io/nekomeowww/rc/charts/rc \
  --namespace rc-system --create-namespace \
  -f charts/rc/examples/values-kind.yaml
```

Wait for the controller to become Ready:

```sh
kubectl rollout status deployment/rc-controller-manager -n rc-system
```

### 3. Post-install smoke test

Create a test namespace, launch a smoke Workspace, verify `rc-kube` execution, and clean up:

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

For clusters managed without Helm, install the published release bundle directly, or customize `config/default` with Kustomize.

### Release manifest (`install.yaml`)

```sh
kubectl apply --server-side -f https://github.com/nekomeowww/rc/releases/latest/download/install.yaml
kubectl rollout status deployment/rc-controller-manager -n rc-system
```

(To pin a specific release, replace `latest/download` with `download/v<version>`.)

### Custom Kustomize overlay + `rc-manager-config`

To manage cluster-level settings declaratively with Kustomize, apply `config/default` together with a `rc-manager-config` ConfigMap in `rc-system` (see [`config/manager/manager_config.example.yaml`](../../config/manager/manager_config.example.yaml) for the full `config.rc.ayaka.io/v1alpha1` schema):

```sh
kubectl apply --server-side -k config/default
kubectl apply -f config/manager/manager_config.example.yaml
kubectl rollout status deployment/rc-controller-manager -n rc-system
```

> [!IMPORTANT]
> Configuration precedence is `defaults < ConfigMap < explicit CLI flags / legacy env vars`. When managing settings through `rc-manager-config`, remove conflicting `--runner-image`, `--rc-kube-image`, `--env-tools-image`, or `--lxcfs-dir` arguments from the controller Deployment so ConfigMap hot-reloads take effect without restarts.

## Published container images

Each stable release publishes matching versions of these public images under `ghcr.io/nekomeowww/rc/`:

| Image | Platforms | Role |
| --- | --- | --- |
| `ghcr.io/nekomeowww/rc/controller` | `linux/amd64`, `linux/arm64` | Kubernetes controller manager and `data-plane-gateway` binary |
| `ghcr.io/nekomeowww/rc/rc-kube` | `linux/amd64`, `linux/arm64` | Injected Linux process supervisor and `tini` (mounted via `ImageVolume`) |
| `ghcr.io/nekomeowww/rc/env-tools` | `linux/amd64`, `linux/arm64` | Read-only build tools (`pixi`, `proto`, `mise`, CA bundle) mounted via `ImageVolume` at `/opt/rc/env-tools` |
| `ghcr.io/nekomeowww/rc/block-archive` | `linux/amd64`, `linux/arm64` | `partclone.ext4` + `zstd` block archiver/restorer for raw `Block` PVCs (`ext4-block` format) |
| `ghcr.io/nekomeowww/rc/runner` | `linux/amd64`, `linux/arm64` | Default Linux Workspace runner |
| `ghcr.io/nekomeowww/rc/runner-wayland` | `linux/amd64` | Headless Wayland GUI + Computer Use Linux runner |
| `ghcr.io/nekomeowww/rc/runner-windows` | `windows/amd64` | Experimental Windows Workspace runner (select via `spec.image` or `runtime.windowsRunnerImage`) |

Releases also publish derived CLI images under the same namespace (`openai-codex-cli`, `claude-code`, and `agy` for Linux `amd64`/`arm64`, and `openai-codex-cli-windows` for Windows `amd64`) tagged with `rc-<rc-version>`, `<tool-version>-rc.<rc-version>`, and `latest`.

If your cluster pulls through a private registry or air-gapped mirror (such as AWS ECR), see the [Private registry mirroring checklist](deployment/features/registries-and-upgrades.md#private-registry-mirroring-all-9-images) for all 9 runtime and helper images.

## Install `rcctl`

### Homebrew (macOS and Linux)

```sh
brew install --cask nekomeowww/rc/rcctl
```

Homebrew adds the `nekomeowww/rc` tap automatically when using the fully qualified cask name. Each stable `rc` release updates the cask.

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

`rc` ships reusable skills for coding agents, installed through the [Skills CLI](https://www.skills.sh/docs). The CLI prompts you to select the skills that fit your workflow:

```sh
pnpm dlx skills add nekomeowww/rc
```

With `npx`:

```sh
npx skills add nekomeowww/rc
```

Keep account mappings, private endpoints, and credential caches on the access device outside shared skills. See [local access and migration](../../skills/use-rc/references/local-access.md).

## Try locally with Kind

For a disposable local cluster on macOS or Linux, install Docker and [Kind](https://kind.sigs.k8s.io/), then create a single-node cluster with the SIG Storage `csi-driver-host-path` driver:

```sh
git clone https://github.com/nekomeowww/rc.git
cd rc
make setup-kind KIND_CLUSTER=rc-dev
kubectl config use-context kind-rc-dev
kubectl create namespace development --dry-run=client -o yaml | kubectl apply -f -
```

`make setup-kind` installs a pinned `csi-driver-host-path` release and creates the `csi-hostpath-sc` StorageClass. Volumes live inside the Kind node, cloning performs a full file copy, and all data is lost when the cluster or driver Pod is recreated. Do not use it for production data.

See [Composable Deployment Guides](deployment/README.md) to compose a production configuration or start from `charts/rc/examples/values-kind.yaml`.

## Deploy a development build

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

## Uninstall

Delete `rc` custom resources first if their persistent volumes are no longer needed, then remove the operator and CRDs.

If installed via Helm:

```sh
helm uninstall rc -n rc-system
kubectl delete -f config/crd/bases/
```

If installed via Kustomize / release manifest:

```sh
kubectl delete -f https://github.com/nekomeowww/rc/releases/latest/download/install.yaml
```

> [!WARNING]
> Removing the CRDs deletes all `rc` custom resources in the cluster. Review your `StorageClass` reclaim policy and S3 archive retention before uninstalling a production deployment.
