# rc Documentation

`rc` runs persistent, Kubernetes-native development workspaces and agent sandboxes.

## Where to start

- **Installing `rc` or setting up a local Kind cluster?** Start with [Installation](content/en/guide/deploy/installation.md) and the [Support Matrix](content/en/guide/deploy/support-matrix.md).
- **Deploying `rc` in production (Kata, gVisor, S3 archival, warm pools, rollouts)?** Use the [Composable Deployment Hub](content/en/guide/deploy/README.md).
- **Using Workspaces from your terminal or building reusable toolchains?** See [Command Line Interface](content/en/guide/cli/README.md) and [Workspace Environments](content/en/guide/environments/README.md).
- **Connecting external agent SDKs (`e2b`, `opensandbox`)?** Read [Connect Overview](content/en/guide/connect/README.md) and [Sandbox Data Plane Gateway & SPIFFE mTLS](content/en/guide/operate/security/sandbox-gateway.md).
- **Debugging a cluster or tuning performance?** Check [Doctor](content/en/guide/operate/doctor.md), [Operations & Custom Images](content/en/guide/operate/README.md), and [Performance & Tuning](content/en/guide/operate/performance.md).

## Architecture at a glance

```mermaid
flowchart LR
  User["rcctl CLI"] -->|K8s API| Ctrl["rc-controller"]
  SDK["E2B / OpenSandbox / SSH"] -->|HTTPS / SSH| GW["rc-data-plane-gateway"]
  Ctrl -->|Reconciles| Pod["Workspace Pod (rc-kube + enva via ImageVolume)"]
  GW -->|SPIFFE mTLS| Pod
  Pod --- PVC["Persistent Home PVC (Filesystem or Block)"]
  PVC -.->|Idle S3 Archive| S3["S3 (kopia / ext4-block)"]
```

- **`rc-controller`**: Reconciles `rc` CRDs (`Repository`, `Worktree`, `WorkspaceEnvironment`, `Workspace`, `WorkspaceExec`, `WorkspaceWarmPool`, `Credential`).
- **`rc-kube` & `enva`**: In-Pod process supervisor and per-shell environment switcher injected via `ImageVolume`.
- **`rcctl`**: Developer and operator CLI over the Kubernetes API.
- **`rc-data-plane-gateway`**: Optional SPIFFE/SPIRE mTLS ingress proxy for E2B (`envd:49983`), OpenSandbox (`execd:44772`), and SSH (`:2222`).

## Getting Started

- [Installation & prerequisites](content/en/guide/deploy/installation.md): Kubernetes `>= 1.35` and `ImageVolume` compatibility, Helm and Kustomize install, `rcctl`, Agent Skills, and Kind dev clusters.
- [Workspace Environments](content/en/guide/environments/README.md): Reusable Home and Prefix environments (`EnvSpec`), interactive edit and commit sessions, and per-shell switching with `enva`.

## Connect to Workspaces

- [Connect Overview](content/en/guide/connect/README.md): Choose between `rcctl`, E2B SDK, and OpenSandbox SDK.
- [Command Line Interface](content/en/guide/cli/README.md): Manage repositories, worktrees, credentials, workspaces, process supervision, lifetimes, and npm caching.
- [Connect with E2B SDK (`envd`)](content/en/guide/connect/e2b.md): Connect with the `e2b` SDK and HTTP or ConnectRPC through `rc-data-plane-gateway` (`:49983`).
- [Connect with OpenSandbox SDK (`execd`)](content/en/guide/connect/opensandbox.md): Connect with `@alibaba-group/opensandbox` through `rc-data-plane-gateway` (`:44772`).

## Deployment

- [Composable Deployment Hub](content/en/guide/deploy/README.md): Five-question scoping guide, capability compatibility matrix, Helm composition, and reference value presets.
- [Support Matrix](content/en/guide/deploy/support-matrix.md): Kubernetes and `containerd` minimums, OS and isolation runtime compatibility, and storage and archival pairings.
- **Runtimes**: [Choose a Runtime](content/en/guide/deploy/runtimes/README.md) · [runc](content/en/guide/deploy/runtimes/runc.md) · [gVisor](content/en/guide/deploy/runtimes/gvisor.md) · [Kata Containers](content/en/guide/deploy/runtimes/kata.md) · [Sysbox](content/en/guide/deploy/runtimes/sysbox.md)
- **Operate**: [GPUs](content/en/guide/deploy/features/gpu.md) · [Storage Volumes](content/en/guide/operate/storage-volumes.md) · [Storage Archives](content/en/guide/operate/storage-archive.md) · [Warm Pools](content/en/guide/operate/warm-pools.md) · [Registries & Upgrades](content/en/guide/operate/registries-and-upgrades.md) · [LXCFS (`runc`-only)](content/en/guide/deploy/features/lxcfs.md)
- **Platform Targets**: [macOS Workspaces](content/en/guide/deploy/targets/for-macos-cluster.md) · [Windows Workspaces](content/en/guide/deploy/targets/for-windows-11-cluster.md) · [Windows Hyper-V VM Workspaces](content/en/guide/deploy/targets/for-windows-hyperv-cluster.md) · [Windows 11 Worker (experimental)](content/en/guide/deploy/targets/for-windows-11-worker.md)

## Use Cases

- [Use Cases Index](content/en/use-cases/README.md): Workload patterns built on `rc`.
- [Run GUI Applications](content/en/use-cases/run-gui-apps.md): Headless Wayland GUI apps, browsers, and Computer Use or AUV workflows on Linux.

## Operations & Troubleshooting

- [Operations & Custom Images](content/en/guide/operate/README.md): Operational pitfalls, image upgrades, custom Linux images (`ImageVolume`), scheduling, and GPUs.
- [Performance & Tuning](content/en/guide/operate/performance.md): Benchmark methodology, reference latency baselines (`gVisor`, `Kata CLH`, `WorkspaceWarmPool`, S3 archival), cluster measurement, and tuning levers.
- [Observability & Metrics](content/en/guide/operate/observability.md): `:8443/metrics` `ServiceMonitor`, OpenTelemetry (`OTEL_EXPORTER_OTLP_*`), verified metric catalog, PromQL queries, and alerting rules.
- [`rc-manager-config` Reference](content/en/configuration/manager-config.md): Full `config.rc.ayaka.io/v1alpha1` schema (`runtime`, `lifecycle`, `docker`, `needy`, `storageArchive`, `gpu`, `dataPlane`, `defaults`, `rollouts`).
- [Kubernetes Labels & Annotations Reference](content/en/reference/labels-and-annotations.md): Generated catalog of all `rc.ayaka.io/` and `*.rc.ayaka.io/` labels and annotations.
- [Sandbox Data Plane Gateway & SPIFFE mTLS](content/en/guide/operate/security/sandbox-gateway.md): `rc-data-plane-gateway` deployment, `PodCertificateRequest` vs `csi.spiffe.io`, and troubleshooting.
- [Progressive Rollouts](content/en/configuration/rollouts.md): Cohort and percentage `rollouts.*`, CEL `when` rules, and canary and rollback runbook.
- [Doctor](content/en/guide/operate/doctor.md): Read-only `rcctl doctor` storage, runtime, and deletion-blocker diagnostics.

**Architecture & contributing**: [Terms & Concepts](TERMS_AND_CONCEPTS.md) · [ADRs](adr/) · [Design Specs](design/) · [Contributing Guide](../CONTRIBUTING.md)
