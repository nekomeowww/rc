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

Five ready-to-use overlay files live under `charts/rc/examples/`:

| Preset | File | Target Environment |
| --- | --- | --- |
| Local Kind | `charts/rc/examples/values-kind.yaml` | Local Kind / single-node dev; zero cloud dependencies, minimal CPU/memory |
| Bare-Metal Kata | `charts/rc/examples/values-baremetal-kata.yaml` | Homelab / bare metal with externally managed `kata-clh-runtime-rs`, raw `Block` PVCs, lazy DinD, `podLevelResources: true` |
| Bare-Metal Full Stack | `charts/rc/examples/values-baremetal-full-stack.yaml` | Single-release umbrella enabling NFD, `kata-deploy`, `spire`, `ClusterSPIFFEID`s, SPIRE PCR signer, and optional CSI drivers |
| Sysbox + DRA GPU | `charts/rc/examples/values-sysbox-dra-gpu.yaml` | Kubernetes >= 1.35 with `sysbox-runc` unprivileged DinD, Kubernetes DRA (`resource.k8s.io/v1`) GPUs, automatic nested DinD CDI, and a `RuntimeDefinition` overlay |
| EKS Production | `charts/rc/examples/values-eks-production.yaml` | AWS EKS with private ECR mirror placeholders, Kata + gVisor, `topolvm-thin`, S3 archiving (Kata `ext4-block` / gVisor `kopia` + `job` restore), bounded Kopia, `PodCertificate` SPIFFE mTLS, and OTLP telemetry |

## Optional Infrastructure Subcharts

All optional community subcharts declared in `Chart.yaml` are **disabled by default** (`enabled: false`) so `helm install rc` stays lightweight on clusters that manage prerequisites externally. Enable any combination to install and upgrade them alongside `rc` in one Helm release:

| Subchart | Toggle | Purpose |
| --- | --- | --- |
| `node-feature-discovery` | `node-feature-discovery.enabled` | Labels nodes with `feature.node.kubernetes.io/kvm=true` and hardware capabilities |
| `kata-deploy` | `kata-deploy.enabled` | Installs `kata-clh-runtime-rs` on KVM nodes with `rc`-tuned Cloud Hypervisor drop-in defaults |
| `spire` | `spire.enabled` | Installs SPIRE Server, Controller Manager, Agent, and `csi.spiffe.io` (CRDs bundled in `charts/rc/crds/` for single-release cold installs); automatically renders `rc` `ClusterSPIFFEID` entries when `dataPlaneGateway.enabled=true` |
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
<summary>All chart values (22 keys)</summary>

| Key | Default | Description |
| --- | --- | --- |
| `crds.enabled` | `true` | Render and manage `rc` CRDs via `templates/crds.yaml` on install and upgrade; set `false` when managing CRDs externally |
| `crds.keep` | `true` | Annotate rendered CRDs with `helm.sh/resource-policy: keep` so `helm uninstall` preserves them |
| `replicas` | `1` | Number of `rc-controller-manager` replicas |
| `leaderElect` | `true` | Enable leader election across manager replicas |
| `maxConcurrentReconciles` | `4` | Default maximum number of concurrent reconciles per controller (`--max-concurrent-reconciles`, must be `>= 1`) |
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
| `runtimeDefinitions` | `[]` | Optional list of cluster-scoped `RuntimeDefinition` CRs (`configs.rc.ayaka.io/v1alpha1`) rendered by the chart |
| `extraArgs` | `[]` | Additional CLI flags passed to `/manager` |
| `extraEnv` / `extraEnvFrom` | `[]` | Additional environment variables / Secret refs (for example OTLP or archive secrets) |
| `dataPlaneGateway.enabled` | `false` | Deploy the optional `rc-data-plane-gateway` Deployment and Service |
| `dataPlaneGateway.spiffe.mode` | `csi` | SPIFFE identity delivery mode: `csi` (`csi.spiffe.io`), `podCertificate`, or `none` |
| `rcNode.enabled` | `true` | Deploy the privileged `rc-node` DaemonSet, the `hotmounts.workspaces.rc.ayaka.io` CSIDriver, and their RBAC for Worktree hot mounts (runs from the rc-kube image). Also sets `managerConfig.config.runtime.hotMounts` unless you set it. rc-node must run on every node that runs Linux Workspaces |
| `rcNode.kubeletDir` / `rcNode.criEndpoint` | `/var/lib/kubelet` / `unix:///run/containerd/containerd.sock` | kubelet root directory and CRI socket on the nodes |

</details>

## Configuring GPU (Extended vs DRA) & `RuntimeDefinition`

### GPU Allocation Modes (`managerConfig.config.gpu`)

- **`mode: Extended` (default)**: Translates `Workspace.spec.gpu.{count,memory,cores}` into extended resource `requests`/`limits` using `gpu.resource`, `gpu.memoryResource` (MiB, rounded up), and `gpu.coresResource`.
- **`mode: DRA`**: Synthesizes a Workspace-owned, immutable `resource.k8s.io/v1` `ResourceClaimTemplate` per GPU Workspace and attaches the claim to both `rc-kube` and the `docker` sidecar (when Docker is enabled).
  - Set `gpu.dra.deviceClassName` (required in `DRA` mode; overridable per Workspace via `spec.gpu.deviceClassName`).
  - Set `gpu.dra.driverType` to `HostDevice` (for `runc`, `sysbox-runc`, `gvisor`) or `VFIO` (for `kata-*` VMs). The controller rejects mismatches against the RuntimeClass's GPU capability.
  - Set `gpu.dra.memoryCapacityKey` (default `memory`) and `gpu.dra.coresCapacityKey` (default `cores`) to match your DRA driver's `ResourceSlice` capacity keys.
  - Set `docker.lazy: true` to enable automatic CNCF CDI spec generation (`/etc/cdi/nvidia.yaml`) inside the DinD sidecar so nested `docker run --device nvidia.com/gpu=all` inherits the Pod's GPU allocation (including HAMi-core vGPU limits).
  - **Mixed Kata + Sysbox clusters**: Keeping `docker.storageVolumeMode: block` for Kata is safe—when a Workspace runs on a runtime whose `RuntimeDefinition` only supports `Filesystem` (such as `sysbox-*`), `rc` automatically falls back to `Filesystem` for the DinD PVC.
  - Workspaces can request DRA GPUs either via `spec.gpu.{count,memory,cores,deviceClassName}` (synthesizing a Workspace-owned `ResourceClaimTemplate`) or by attaching pre-existing claims/templates directly via `spec.resourceClaims`:
    ```yaml
    spec:
      runtimeClassName: sysbox-runc
      docker:
        enabled: true
      resourceClaims:
        - name: shared-gpu
          resourceClaimTemplateName: my-gpu-template
    ```

### `RuntimeDefinition` Schema (`runtimeDefinitions[]`)

`rc` ships built-in capability defaults inferred from the effective `RuntimeClassName` prefix:

| RuntimeClass prefix | `pod.hostUsers` | `docker` | `gpu` | `storage.volume.modes` | `storage.lxcfs` | `cpu`/`memory` resize | `trust.spiffe.modes` |
| --- | --- | --- | --- | --- | --- | --- | --- |
| `sysbox*` | `false` | `unprivileged` | `hostDevice` | `["Filesystem"]` | `false` | `rebuild` | `["CSI", "PodCertificate"]` |
| `kata*` | unset | `privileged` | `vfio` | `["Filesystem", "Block"]` | `false` | `rebuild` | `["PodCertificate"]` |
| `gvisor*` / `runsc*` | unset | `disabled` | `nvproxy` | `["Filesystem", "Block"]` | `false` | `rebuild` | `["CSI", "PodCertificate"]` |
| default (`""` / `runc`) | unset | `unsafePrivileged` | `hostDevice` | `["Filesystem", "Block"]` | `true` | `inPlace` | `["CSI", "PodCertificate"]` |

Use `runtimeDefinitions` in `values.yaml` (or apply `RuntimeDefinition` CRs directly) to overlay Pod scheduling or override capabilities. Matching definitions apply in ascending `(spec.priority, metadata.name)` order; setting any `oneof` capability union replaces that entire union atomically.

Complete `RuntimeDefinition` field reference:

```yaml
runtimeDefinitions:
  - name: sysbox-gpu
    spec:
      priority: 50                  # Lower runs first; higher overrides earlier ones (tie-break: metadata.name)
      match:                        # All specified criteria must match (empty = match all)
        runtimeClasses: ["sysbox-*"] # path.Match globs against effective RuntimeClassName ("" = default)
        namespaces: ["default"]      # path.Match globs against workload namespace
        labels: {}                   # All key=value pairs must exist on the workload
        annotations: {}              # All key=value pairs must exist on the workload
        # Optional CEL boolean expression. Available variables:
        #   name, uid, runtimeClass (string)
        #   labels, annotations (map<string, string>)
        #   hasGPU, hasResourceClaims (bool)
        #   workspace, env (map with namespace, name, uid, runtimeClass, labels, annotations, hasGPU, hasResourceClaims)
        when: "hasGPU || hasResourceClaims"
      pod:                          # Native Kubernetes corev1 scheduling/security overlays
        hostUsers: false            # Optional *bool
        nodeSelector:               # Merged with Workspace.spec.nodeSelector (overlay wins on key conflict)
          accelerator: nvidia-gpu
        affinity: {}                # corev1.Affinity (used when Workspace.spec.affinity is unset)
        tolerations: []             # []corev1.Toleration (merged and deduplicated)
      capabilities:                 # Optional capability overrides (absent fields inherit)
        docker:                     # oneof (set at most ONE key): disabled | unprivileged | privileged | unsafePrivileged
          unprivileged: {}
        trust:
          spiffe:
            modes: ["CSI", "PodCertificate"]  # Unique list of: CSI | PodCertificate
        resources:
          gpu:                      # oneof (set at most ONE key): disabled | hostDevice | nvproxy | vfio
            hostDevice: {}
          cpu:
            resizeBehavior:         # oneof (set at most ONE key): inPlace | rebuild
              rebuild: {}
          memory:
            resizeBehavior:         # oneof (set at most ONE key): inPlace | rebuild
              rebuild: {}
        storage:
          volume:
            modes: ["Filesystem"]   # Unique list of: Filesystem | Block
          lxcfs:
            supported: false
```

## Uninstalling

```bash
helm uninstall rc --namespace rc-system
```

With `crds.keep: true` (the default), CRDs carry `helm.sh/resource-policy: keep` and are preserved on uninstall to prevent accidental deletion of Workspaces and PersistentVolumeClaims.
