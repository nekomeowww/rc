# Registries, `ImageVolume` & Upgrades

This guide covers `ImageVolume` node prerequisites, mirroring all 9 runtime and helper images to a private registry, accelerating Docker-in-Docker pulls with `docker.registryMirror`, Helm CRD lifecycle management, and safe upgrades/rollbacks.

## `ImageVolume` Prerequisites (`v0.52.2+`)

> [!WARNING]
> **Breaking requirement in `v0.52.2+`**: `rc` injects `rc-kube` and `tini` into every Linux `Workspace` Pod (and `env-tools` into `WorkspaceEnvironment` build Pods) unconditionally via Kubernetes `ImageVolume` (KEP-4639), with no legacy `rc-kube-install` initContainer fallback. Every Linux worker node must run **Kubernetes `>= 1.35`** and **`containerd >= 2.1`** (or CRI-O with `ImageVolume` support) before upgrading `rc` to `v0.52.2+`.

- **Failure symptom on older nodes**: Pods stay in `ContainerCreating` with kubelet errors about unsupported `image` volume sources or `subPath` on image volumes. Upgrade kubelet and `containerd` on worker nodes before upgrading `rc`.

## Private Registry Mirroring (All 9 Images)

In production or air-gapped clusters, mirror all **9** images into your private registry (for example `123456789012.dkr.ecr.us-east-1.amazonaws.com/rc/...`) so autoscaling nodes never hit public registry rate limits during scale-out:

1. `ghcr.io/nekomeowww/rc/controller:<version>`: Controller manager + Data Plane Gateway (`image.repository` + `image.tag`).
2. `ghcr.io/nekomeowww/rc/rc-kube:<version>`: Injected `rc-kube` + `tini` via `ImageVolume` (`managerConfig.config.runtime.rcKubeImage`).
3. `ghcr.io/nekomeowww/rc/env-tools:<version>`: `WorkspaceEnvironment` build tools via `ImageVolume` (`managerConfig.config.runtime.envToolsImage`).
4. `ghcr.io/nekomeowww/rc/block-archive:<version>`: `ext4-block` (`partclone.ext4` + `zstd`) archiver (`managerConfig.config.storageArchive.blockArchiveImage`).
5. `ghcr.io/nekomeowww/rc/runner:<version>`: Default Linux Workspace runner (`managerConfig.config.runtime.runnerImage`).
6. `ghcr.io/nekomeowww/rc/runner-wayland:<version>`: Headless Wayland GUI + Computer Use runner, optional (`Workspace.spec.image`).
7. `docker.io/library/docker:28-dind`: Docker-in-Docker sidecar (`managerConfig.config.docker.dindImage`).
8. `docker.io/kopia/kopia:0.22.3`: Kopia file-level archive/restore Jobs (`managerConfig.config.storageArchive.kopia.image`).
9. `registry.k8s.io/pause:3.10`: Holds node-local PVC during archive Jobs (`managerConfig.config.storageArchive.holdImage`).

<details>
<summary>Full private mirror + <code>docker.registryMirror</code> Helm values</summary>

```yaml
image:
  repository: 123456789012.dkr.ecr.us-east-1.amazonaws.com/rc/controller
  tag: "<version>"

managerConfig:
  config:
    runtime:
      runnerImage: 123456789012.dkr.ecr.us-east-1.amazonaws.com/rc/runner:<version>
      rcKubeImage: 123456789012.dkr.ecr.us-east-1.amazonaws.com/rc/rc-kube:<version>
      envToolsImage: 123456789012.dkr.ecr.us-east-1.amazonaws.com/rc/env-tools:<version>
    docker:
      dindImage: 123456789012.dkr.ecr.us-east-1.amazonaws.com/rc/docker:28-dind
      # Optional: pull-through registry mirror passed to dockerd inside DinD sidecars.
      registryMirror: http://registry-mirror.rc-system.svc.cluster.local:5000
    storageArchive:
      blockArchiveImage: 123456789012.dkr.ecr.us-east-1.amazonaws.com/rc/block-archive:<version>
      holdImage: 123456789012.dkr.ecr.us-east-1.amazonaws.com/rc/pause:3.10
      kopia:
        image: 123456789012.dkr.ecr.us-east-1.amazonaws.com/rc/kopia:0.22.3
```

</details>

## Helm CRD Lifecycle

The `charts/rc` OCI chart (`oci://ghcr.io/nekomeowww/rc/charts/rc`) follows the cert-manager CRD pattern. Release CI packages the generated CRDs from `config/crd/bases/` into the chart automatically (Git keeps a single source of truth in `config/crd/bases/`).

```yaml
crds:
  # Install and upgrade rc CRDs automatically on `helm upgrade --install`.
  # Set to false when managing CRDs out-of-band (for example GitOps or kubectl apply).
  enabled: true
  # Annotate CRDs with `helm.sh/resource-policy: keep` so `helm uninstall` never
  # deletes CRDs and cascade-deletes existing Workspaces, Repositories, or Worktrees.
  keep: true
```

- **Standard Helm installs (recommended)**: Keep `crds.enabled: true` and `crds.keep: true` (the defaults). Running `helm upgrade --install` upgrades CRDs safely and protects them on `helm uninstall`.
- **GitOps / external CRD management**: Set `--set crds.enabled=false` and apply `config/crd/bases/` with `kubectl apply --server-side -f config/crd/bases/` before upgrading the controller.

## Upgrade, Verification & Rollback

### 1. Back up current state

```sh
kubectl -n rc-system get configmap rc-manager-config -o yaml > rc-manager-config.backup.yaml
kubectl -n rc-system get deployment rc-controller-manager \
  -o jsonpath='{.spec.template.spec.containers[0].image}{"\n"}' > rc-controller-image.backup.txt
```

Then run the `rcctl` of the target release against the cluster. It checks the current RuntimeDefinitions, Workspaces, Devices, and manager config with the new rules, and reports ties, conflicts, definitions that relied on stacking, and removed manager config fields. Fix them before you upgrade (see [Doctor](../../../doctor.md)):

```sh
rcctl doctor -A
```

### 2. Upgrade the Helm release

```sh
helm upgrade --install rc oci://ghcr.io/nekomeowww/rc/charts/rc \
  --namespace rc-system --create-namespace \
  -f my-cluster-values.yaml

kubectl rollout status deployment/rc-controller-manager -n rc-system
```

Verify `rc-manager-config` reloaded cleanly (no `ConfigReloadFailed` warnings):

```sh
kubectl -n rc-system get events \
  --field-selector involvedObject.name=rc-manager-config \
  --sort-by=.lastTimestamp | tail -n 5
```

### 3. Smoke-test every active runtime

Run a smoke Workspace on each runtime tier configured in your cluster (e.g. `runc`, `kata-clh-runtime-rs`, `gvisor`):

```sh
kubectl create namespace smoke-test --dry-run=client -o yaml | kubectl apply -f -

rcctl -n smoke-test workspace create upgrade-smoke
rcctl -n smoke-test exec upgrade-smoke -- /opt/rc/bin/rc-kube --version
rcctl -n smoke-test doctor
rcctl -n smoke-test workspace delete upgrade-smoke
```

### 4. Roll back (if needed)

> [!WARNING]
> Never delete CRDs during a rollback. CRD schemas are additive across minor versions, and deleting CRDs cascade-deletes all `Workspace`, `Repository`, `Worktree`, and `WorkspaceEnvironment` objects.

<details>
<summary>Rollback commands (Helm and Kustomize)</summary>

```sh
# 1. Restore the previous ConfigMap
kubectl apply -f rc-manager-config.backup.yaml

# 2. Roll back the Helm release (or Deployment if using Kustomize)
helm rollback rc -n rc-system
# Kustomize alternative:
# kubectl -n rc-system rollout undo deployment/rc-controller-manager

kubectl rollout status deployment/rc-controller-manager -n rc-system
```

</details>

See [Observability & Metrics](../../operations/observability.md#key-metrics) for the Prometheus/OpenTelemetry metrics to monitor during rollouts.
