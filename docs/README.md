# rc Documentation

`rc` runs persistent, Kubernetes-native development workspaces and agent sandboxes.

## What's inside `rc`

| Component | Role | How you interact with it |
| --- | --- | --- |
| **`rc-controller`** | Reconciles `Repository`, `Worktree`, `WorkspaceEnvironment`, `Workspace`, `WorkspaceExec`, `WorkspaceWarmPool`, and `Credential` CRDs | Helm (`charts/rc`), `rc-manager-config`, Kubernetes API |
| **`rc-kube`** | In-Pod process supervisor, transcript store, and runtime server injected into Linux Pods via `ImageVolume` | Managed automatically inside every Workspace Pod |
| **`rcctl`** | Developer and operator CLI for repos, worktrees, environments, workspaces, credentials, file copy, and diagnostics | `rcctl exec`, `ps`, `attach`, `cp`, `env`, `doctor` |
| **`rc-data-plane-gateway`** *(internal pkg/metrics: `datad` / `rc.datad.*`)* | Optional SPIFFE/SPIRE mTLS ingress proxy exposing per-Workspace HTTP/ConnectRPC/WebSocket/SSH without Pod exec | E2B SDK (`envd:49983`), OpenSandbox SDK (`execd:44772`), SSH (`:2222`) |
| **`WorkspaceEnvironment` & `enva`** | Versioned Home/Prefix toolchains (`EnvSpec`) and the in-Workspace `enva` CLI (symlinked next to `rc-kube`, replacing legacy `rc-env`) | `rcctl env build/edit/commit` · inside Pods: `enva list/shell/run` |

---

## Getting Started

- [Installation & prerequisites](guides/installation.md) — Kubernetes `>= 1.35` / `ImageVolume` compatibility, Helm and Kustomize install, `rcctl`, Agent Skills, and Kind dev clusters.
- [Workspace Environments](guides/environments.md) — reusable Home & Prefix environments (`EnvSpec`), interactive edit/commit sessions, and per-shell switching with `enva`.

## Connect to Workspaces

- [Connect Overview](guides/connect/README.md) — choosing between `rcctl`, E2B SDK, and OpenSandbox SDK.
- [Using `rcctl`](guides/connect/rcctl.md) — repositories, worktrees, credentials, workspaces, process supervision, lifetimes, and npm caching.
- [Connect with E2B SDK (`envd`)](guides/connect/e2b.md) — `e2b` SDK and HTTP/ConnectRPC access via `rc-data-plane-gateway` (`:49983`).
- [Connect with OpenSandbox SDK (`execd`)](guides/connect/opensandbox.md) — `@alibaba-group/opensandbox` via `rc-data-plane-gateway` (`:44772`).

## Deployment

- [Composable Deployment Hub](guides/deployment/README.md) — 5-question scoping picker, capability compatibility matrix, Helm composition, and OOTB reference bundles.
- [Support Matrix](guides/deployment/support-matrix.md) — Kubernetes/containerd minimums, OS & isolation runtime compatibility, and storage/archival pairings.
- **Features**: [Runtimes & Isolation](guides/deployment/features/runtimes.md) · [Storage & S3 Archival](guides/deployment/features/storage-and-archival.md) · [Warm Pools](guides/deployment/features/warm-pools.md) · [Registries & Upgrades](guides/deployment/features/registries-and-upgrades.md) · [LXCFS (`runc`-only)](guides/deployment/features/lxcfs.md)
- **Platform Targets**: [macOS Workspaces](guides/deployment/targets/for-macos-cluster.md) · [Windows Workspaces](guides/deployment/targets/for-windows-11-cluster.md) · [Windows 11 Worker (experimental)](guides/deployment/targets/for-windows-11-worker.md)

## Use Cases

- [Use Cases Index](guides/use-cases/README.md) — workload patterns built on `rc`.
- [Run GUI Applications](guides/use-cases/run-gui-apps.md) — headless Wayland GUI apps, browsers, and Computer Use / AUV workflows on Linux.

## Operations & Troubleshooting

- [Operations & Custom Images](guides/operations/README.md) — operational pitfalls, image upgrades, custom Linux images (`ImageVolume`), scheduling, and GPUs.
- [Performance & Tuning](guides/operations/performance.md) — reference latency envelopes (`gVisor`, `Kata CLH`, `WorkspaceWarmPool`, S3 archival), ranked tuning levers, and cluster measurement.
- [Observability & Metrics](guides/operations/observability.md) — `:8443/metrics` `ServiceMonitor`, OpenTelemetry (`OTEL_EXPORTER_OTLP_*`), verified metric catalog, PromQL, and alerting ideas.
- [`rc-manager-config` Reference](guides/operations/manager-config.md) — full `config.rc.ayaka.io/v1alpha1` schema (`runtime`, `lifecycle`, `docker`, `needy`, `storageArchive`, `gpu`, `dataPlane`, `defaults`, `rollouts`).
- [Sandbox Data Plane Gateway & SPIFFE mTLS](guides/operations/sandbox-gateway.md) — `rc-data-plane-gateway` deployment, `PodCertificateRequest` vs `csi.spiffe.io`, and troubleshooting.
- [Progressive Rollouts](guides/operations/rollout.md) — cohort/percentage `rollouts.*`, CEL `when` rules, and canary/rollback runbook.
- [Doctor](doctor.md) — read-only `rcctl doctor` storage, runtime, and deletion-blocker diagnostics.

---

**Architecture & contributing**: [Terms & Concepts](TERMS_AND_CONCEPTS.md) · [ADRs](adr/) · [Design Specs](design/) · [Contributing Guide](../CONTRIBUTING.md)
