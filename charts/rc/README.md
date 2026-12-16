# rc Helm Chart

Official Helm chart for [`rc`](https://github.com/nekomeowww/rc), the Kubernetes operator for managed Remote Code Workspaces, Repositories, Worktrees, Actors, and the optional Data Plane Gateway.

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

## CRD Lifecycle & Upgrading

CRDs are rendered as templated resources via `templates/crds.yaml` (following the cert-manager pattern) rather than Helm's static `crds/` directory:

- `crds.enabled: true` (default) installs and **automatically upgrades** `rc` CRDs on both `helm install` and `helm upgrade` for released OCI chart packages.
- `crds.keep: true` (default) annotates every CRD with `helm.sh/resource-policy: keep` so `helm uninstall` preserves CRDs and does not cascade-delete existing Workspaces or PersistentVolumeClaims.
- Git keeps a single source of truth in `config/crd/bases/`; CI runs `./hack/sync-helm-crds.sh` at release time to embed those CRDs into `charts/rc/files/crds/` inside the published OCI chart package.

Upgrading a released OCI chart upgrades CRDs automatically:

```bash
helm upgrade rc oci://ghcr.io/nekomeowww/rc/charts/rc \
  --namespace rc-system \
  -f your-values.yaml
```

> [!NOTE]
> When installing or upgrading directly from a local Git checkout, populate `charts/rc/files/crds/` first with `make sync-helm-crds` (or `./hack/sync-helm-crds.sh`). To manage CRDs externally (for example via GitOps or `kubectl apply --server-side -f config/crd/bases/`), pass `--set crds.enabled=false`.

## Ready-to-Use Presets

Three ready-to-use overlay files live under `charts/rc/examples/`:

| Preset | File | Target Environment |
| --- | --- | --- |
| Local Kind | `charts/rc/examples/values-kind.yaml` | Local Kind / single-node dev; zero cloud dependencies, minimal CPU/memory |
| Bare-Metal Kata | `charts/rc/examples/values-baremetal-kata.yaml` | Homelab / bare metal with externally managed `kata-clh-runtime-rs`, raw `Block` PVCs, lazy DinD, `podLevelResources: true` |
| Bare-Metal Full Stack | `charts/rc/examples/values-baremetal-full-stack.yaml` | Single-release umbrella enabling NFD, `kata-deploy`, `spire-crds` + `spire`, `ClusterSPIFFEID`s, SPIRE PCR signer, and optional CSI drivers |
| EKS Production | `charts/rc/examples/values-eks-production.yaml` | AWS EKS with private ECR mirror placeholders, Kata + gVisor, `topolvm-thin`, S3 archiving (Kata `ext4-block` / gVisor `kopia` + `job` restore), bounded Kopia, `PodCertificate` SPIFFE mTLS, and OTLP telemetry |

## Optional Infrastructure Subcharts

All optional community subcharts declared in `Chart.yaml` are **disabled by default** (`enabled: false`) so `helm install rc` stays lightweight on clusters that manage prerequisites externally. Enable any combination to install and upgrade them alongside `rc` in one Helm release:

| Subchart | Toggle | Purpose |
| --- | --- | --- |
| `node-feature-discovery` | `node-feature-discovery.enabled` | Labels nodes with `feature.node.kubernetes.io/kvm=true` and hardware capabilities |
| `kata-deploy` | `kata-deploy.enabled` | Installs `kata-clh-runtime-rs` on KVM nodes with `rc`-tuned Cloud Hypervisor drop-in defaults |
| `spire-crds` | `spire-crds.enabled` | Installs SPIRE CRDs (`ClusterSPIFFEID`, `ClusterStaticEntry`, `ClusterFederatedTrustDomain`) |
| `spire` | `spire.enabled` | Installs SPIRE Server, Controller Manager, Agent, and `csi.spiffe.io`; automatically renders `rc` `ClusterSPIFFEID` entries when `dataPlaneGateway.enabled=true` |
| `topolvm` | `topolvm.enabled` | Node-local NVMe raw `Block` CSI driver with CSI volume cloning |
| `tns-csi-driver` | `tns-csi-driver.enabled` | TrueNAS iSCSI/NVMe-oF raw `Block` CSI driver with CSI cloning and snapshots |
| `csi-driver-nfs` | `csi-driver-nfs.enabled` | Shared NFS filesystem CSI driver |

When installing from a local Git checkout with subcharts enabled, run `make sync-helm-deps` (or `helm dependency build charts/rc`) before `helm install` / `helm upgrade`. Released OCI chart packages bundle the subchart dependencies automatically.

Install with any preset:

```bash
helm upgrade --install rc charts/rc \
  --namespace rc-system \
  --create-namespace \
  -f charts/rc/examples/values-baremetal-kata.yaml
```

## Key Configuration Values

<details>
<summary>All chart values (20 keys)</summary>

| Key | Default | Description |
| --- | --- | --- |
| `crds.enabled` | `true` | Render and manage `rc` CRDs via `templates/crds.yaml` on install and upgrade; set `false` when managing CRDs externally |
| `crds.keep` | `true` | Annotate rendered CRDs with `helm.sh/resource-policy: keep` so `helm uninstall` preserves them |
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

</details>

## Uninstalling

```bash
helm uninstall rc --namespace rc-system
```

With `crds.keep: true` (the default), CRDs carry `helm.sh/resource-policy: keep` and are preserved on uninstall to prevent accidental deletion of Workspaces and PersistentVolumeClaims.
