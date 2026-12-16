# rc Helm Chart

Official Helm chart for [`rc`](https://github.com/nekomeowww/rc) — the Kubernetes operator for managed Remote Code Workspaces, Repositories, Worktrees, Actors, and the optional Data Plane Gateway.

## Prerequisites

- Kubernetes >= 1.35 (`containerd >= 2.1`) for `ImageVolume` (`v0.52.2+`), and Kubernetes >= 1.37 (or `PodCertificateRequest` + `ClusterTrustBundle` feature gates) for Kata + Data Plane SPIFFE mTLS
- Helm 3.14+

## Quick Install

Install `rc` into the `rc-system` namespace with out-of-the-box defaults:

```bash
helm install rc charts/rc \
  --namespace rc-system \
  --create-namespace
```

Verify the installation:

```bash
kubectl -n rc-system rollout status deployment/rc-controller-manager
kubectl -n rc-system get configmap rc-manager-config -o yaml
kubectl get crd | grep rc.ayaka.io
```

## Upgrading (Including CRDs)

Helm installs CustomResourceDefinitions from `config/crd/bases/` on initial `helm install`, but does **not** update CRDs during `helm upgrade`. Before upgrading to a new `rc` version, apply the CRDs with server-side apply:

```bash
kubectl apply --server-side -f config/crd/bases/
helm upgrade rc charts/rc \
  --namespace rc-system \
  -f your-values.yaml
```

> **Maintainers**: Run `make sync-helm-crds` (or `./hack/sync-helm-crds.sh`) after `make manifests` to keep `config/crd/bases/` synchronized with `config/crd/bases/`.

## Ready-to-Use Presets

Three ready-to-use overlay files live under `charts/rc/examples/`:

| Preset | File | Target Environment |
| --- | --- | --- |
| Local Kind | `charts/rc/examples/values-kind.yaml` | Local Kind / single-node dev; zero cloud dependencies, minimal CPU/memory |
| Bare-Metal Kata | `charts/rc/examples/values-baremetal-kata.yaml` | Homelab / bare metal with `kata-clh-runtime-rs`, raw `Block` PVCs, lazy DinD, `podLevelResources: true` |
| EKS Production | `charts/rc/examples/values-eks-production.yaml` | AWS EKS with private ECR mirror placeholders, Kata + gVisor, `topolvm-thin`, S3 archiving (Kata `ext4-block` / gVisor `kopia` + `job` restore), bounded Kopia, `PodCertificate` SPIFFE mTLS, and OTLP telemetry |

Install with any preset:

```bash
helm upgrade --install rc charts/rc \
  --namespace rc-system \
  --create-namespace \
  -f charts/rc/examples/values-baremetal-kata.yaml
```

## Key Configuration Values

| Key | Default | Description |
| --- | --- | --- |
| `replicas` | `1` | Number of `rc-controller-manager` replicas |
| `leaderElect` | `true` | Enable leader election across manager replicas |
| `image.repository` | `ghcr.io/nekomeowww/rc/controller` | Controller manager image repository |
| `image.tag` | `""` (defaults to `Chart.appVersion`) | Controller manager image tag |
| `needyKvmGroup` | `0` | Optional host GID for `/dev/kvm` supplemental group (`--needy-kvm-group`) |
| `serviceAccount.create` | `true` | Create the controller manager ServiceAccount |
| `serviceAccount.annotations` | `{}` | Annotations on the ServiceAccount (for example AWS IRSA) |
| `rbac.create` | `true` | Create ClusterRole, leader-election Role, config-reader Role, and bindings |
| `metrics.enabled` | `true` | Expose Prometheus metrics and create the metrics Service |
| `metrics.secure` | `true` | Serve metrics over HTTPS (`:8443`) with Kubernetes authn/authz |
| `metrics.serviceMonitor.enabled` | `false` | Create a Prometheus Operator `ServiceMonitor` |
| `managerConfig.enabled` | `true` | Render the hot-reloaded `rc-manager-config` ConfigMap (`config.rc.ayaka.io/v1alpha1`) |
| `managerConfig.required` | `true` | Pass `--configmap-required` so the manager fails fast if the ConfigMap is missing |
| `managerConfig.config` | See `values.yaml` | Structured `config.rc.ayaka.io/v1alpha1` fields (`runtime`, `lifecycle`, `docker`, `needy`, `storageArchive`, `gpu`, `dataPlane`, `defaults`, `rollouts`) |
| `extraArgs` | `[]` | Additional CLI flags passed to `/manager` |
| `extraEnv` / `extraEnvFrom` | `[]` | Additional environment variables / Secret refs (for example OTLP or archive secrets) |
| `dataPlaneGateway.enabled` | `false` | Deploy the optional `rc-data-plane-gateway` Deployment and Service |
| `dataPlaneGateway.spiffe.mode` | `csi` | SPIFFE identity delivery mode: `csi` (`csi.spiffe.io`), `podCertificate`, or `none` |

## Uninstalling

```bash
helm uninstall rc --namespace rc-system
```

CRDs are preserved on uninstall by Helm to prevent accidental deletion of Workspaces and PersistentVolumeClaims.
