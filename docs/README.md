# rc Documentation

`rc` runs persistent, Kubernetes-native development workspaces and agent sandboxes.

## Components of `rc`

```mermaid
flowchart LR
  User["rcctl CLI"] -->|K8s API| Ctrl["rc-controller"]
  SDK["E2B / OpenSandbox / SSH"] -->|HTTPS / SSH| GW["rc-data-plane-gateway (datad)"]
  Ctrl -->|Reconciles| Pod["Workspace Pod (rc-kube + enva via ImageVolume)"]
  GW -->|SPIFFE mTLS| Pod
  Pod --- PVC["Persistent Home PVC (Filesystem or Block)"]
  PVC -.->|Idle S3 Archive| S3["S3 (kopia / ext4-block)"]
```

- **`rc-controller`**: Reconciles `Repository`, `Worktree`, `WorkspaceEnvironment`, `Workspace`, `WorkspaceExec`, `WorkspaceWarmPool`, and `Credential` CRDs. You configure it with Helm (`charts/rc`) and `rc-manager-config`.
- **`rc-kube`**: Runs inside every Linux Workspace Pod as the process supervisor, transcript store, and runtime server. The controller injects it via `ImageVolume`.
- **`rcctl`**: Provides the developer and operator CLI (`exec`, `ps`, `attach`, `cp`, `env`, `doctor`) for repositories, worktrees, environments, workspaces, credentials, and diagnostics.
- **`rc-data-plane-gateway`** *(internal package and metrics: `datad` / `rc.datad.*`)*: Serves as an optional SPIFFE/SPIRE mTLS ingress proxy. It exposes per-Workspace E2B (`envd:49983`), OpenSandbox (`execd:44772`), and SSH (`:2222`) endpoints without Pod `exec`.
- **`WorkspaceEnvironment` & `enva`**: Manages versioned Home and Prefix toolchains (`EnvSpec` via `rcctl env build/edit/commit`) and the in-Workspace `enva` CLI (`enva list/shell/run`, symlinked next to `rc-kube`, replacing legacy `rc-env`).

---

## Getting Started

- [Installation & prerequisites](guides/installation.md): Kubernetes `>= 1.35` and `ImageVolume` compatibility, Helm and Kustomize install, `rcctl`, Agent Skills, and Kind dev clusters.
- [Workspace Environments](guides/environments.md): Reusable Home and Prefix environments (`EnvSpec`), interactive edit and commit sessions, and per-shell switching with `enva`.

## Connect to Workspaces

- [Connect Overview](guides/connect/README.md): Choose between `rcctl`, E2B SDK, and OpenSandbox SDK.
- [Using `rcctl`](guides/connect/rcctl.md): Manage repositories, worktrees, credentials, workspaces, process supervision, lifetimes, and npm caching.
- [Connect with E2B SDK (`envd`)](guides/connect/e2b.md): Connect with the `e2b` SDK and HTTP or ConnectRPC through `rc-data-plane-gateway` (`:49983`).
- [Connect with OpenSandbox SDK (`execd`)](guides/connect/opensandbox.md): Connect with `@alibaba-group/opensandbox` through `rc-data-plane-gateway` (`:44772`).

## Deployment

- [Composable Deployment Hub](guides/deployment/README.md): Five-question scoping guide, capability compatibility matrix, Helm composition, and reference value presets.
- [Support Matrix](guides/deployment/support-matrix.md): Kubernetes and `containerd` minimums, OS and isolation runtime compatibility, and storage and archival pairings.
- **Features**: [Runtimes & Isolation](guides/deployment/features/runtimes.md) · [Storage & S3 Archival](guides/deployment/features/storage-and-archival.md) · [Warm Pools](guides/deployment/features/warm-pools.md) · [Registries & Upgrades](guides/deployment/features/registries-and-upgrades.md) · [LXCFS (`runc`-only)](guides/deployment/features/lxcfs.md)
- **Platform Targets**: [macOS Workspaces](guides/deployment/targets/for-macos-cluster.md) · [Windows Workspaces](guides/deployment/targets/for-windows-11-cluster.md) · [Windows 11 Worker (experimental)](guides/deployment/targets/for-windows-11-worker.md)

## Use Cases

- [Use Cases Index](guides/use-cases/README.md): Workload patterns built on `rc`.
- [Run GUI Applications](guides/use-cases/run-gui-apps.md): Headless Wayland GUI apps, browsers, and Computer Use or AUV workflows on Linux.

## Operations & Troubleshooting

- [Operations & Custom Images](guides/operations/README.md): Operational pitfalls, image upgrades, custom Linux images (`ImageVolume`), scheduling, and GPUs.
- [Performance & Tuning](guides/operations/performance.md): Benchmark methodology, reference latency baselines (`gVisor`, `Kata CLH`, `WorkspaceWarmPool`, S3 archival), cluster measurement, and tuning levers.
- [Observability & Metrics](guides/operations/observability.md): `:8443/metrics` `ServiceMonitor`, OpenTelemetry (`OTEL_EXPORTER_OTLP_*`), verified metric catalog, PromQL queries, and alerting rules.
- [`rc-manager-config` Reference](guides/operations/manager-config.md): Full `config.rc.ayaka.io/v1alpha1` schema (`runtime`, `lifecycle`, `docker`, `needy`, `storageArchive`, `gpu`, `dataPlane`, `defaults`, `rollouts`).
- [Sandbox Data Plane Gateway & SPIFFE mTLS](guides/operations/sandbox-gateway.md): `rc-data-plane-gateway` deployment, `PodCertificateRequest` vs `csi.spiffe.io`, and troubleshooting.
- [Progressive Rollouts](guides/operations/rollout.md): Cohort and percentage `rollouts.*`, CEL `when` rules, and canary and rollback runbook.
- [Doctor](doctor.md): Read-only `rcctl doctor` storage, runtime, and deletion-blocker diagnostics.

---

**Architecture & contributing**: [Terms & Concepts](TERMS_AND_CONCEPTS.md) · [ADRs](adr/) · [Design Specs](design/) · [Contributing Guide](../CONTRIBUTING.md)
