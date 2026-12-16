# rc Documentation

Start with the section that matches what you are doing with `rc`.

## Getting Started

Install `rc`, set up a local cluster, and learn the core CLI and environment workflows.

- [Installation & cluster prerequisites](guides/installation.md) — Kubernetes `>= 1.35` / `ImageVolume` compatibility matrix, Helm (`charts/rc`) and Kustomize deployment, `rcctl`, Agent Skills, disposable Kind clusters, and uninstall.
- [Using `rcctl`](guides/rcctl.md) — credentials, repositories, worktrees, workspaces, `run` / `exec`, process management, lifetimes, and npm caching.
- [Workspace Environments](guides/environments.md) — reusable environments defined by EnvSpecs: building, recording edit sessions, Home and Prefix environments, switching with `enva shell` / `enva run`, and the EnvSpec reference.

## Deployment

Compose a production or self-hosted `rc` deployment from atomic features and platform target guides.

- [Composable Deployment Hub](guides/deployment/README.md) — 5-question scoping checklist, capability compatibility matrix, Helm composition workflow, and pre-assembled OOTB reference bundles (`values-kind.yaml`, `values-baremetal-kata.yaml`, `values-eks-production.yaml`).

### Composable Features (`guides/deployment/features/`)

- [Runtimes & Isolation](guides/deployment/features/runtimes.md) — `runc` vs `gVisor` vs `Kata CLH`, lazy Docker-in-Docker, `podLevelResources`, `kata-deploy` tuning, and Kata `limits.memory` node sizing.
- [Storage & S3 Archival](guides/deployment/features/storage-and-archival.md) — `Filesystem` vs raw `Block` (`virtio-blk`) PVCs, TopoLVM placement invariants, and `kopia` vs `ext4-block` S3 archiving.
- [Data Plane & SPIFFE mTLS](guides/deployment/features/data-plane-and-spiffe.md) — `rc-data-plane-gateway`, why `spire-agent.sock` fails on Kata, and `PodCertificateRequest` + `ClusterTrustBundle` setup.
- [Warm Pools & Rollouts](guides/deployment/features/warm-pools-and-rollouts.md) — sub-second fresh creates with `WorkspaceWarmPool` and cohort/canary rollouts with `rollouts.*` and CEL `when` rules.
- [Registries & Upgrades](guides/deployment/features/registries-and-upgrades.md) — `ImageVolume` prerequisites, private registry mirroring (all 9 images), `docker.registryMirror`, Helm CRD lifecycle, and upgrade/rollback verification.
- [LXCFS for Linux Workspaces](guides/deployment/features/lxcfs.md) — optional `runc`-only container-scoped CPU, memory, uptime, and load metrics (omit on Kata/gVisor-only clusters).

### Platform Targets (`guides/deployment/targets/`)

- [macOS Workspaces](guides/deployment/targets/for-macos-cluster.md) — run `spec.os: darwin` Workspaces on `macOS-vz-kubelet` VM Pods.
- [Windows Workspaces](guides/deployment/targets/for-windows-11-cluster.md) — run `spec.os: windows` Workspaces with ConPTY and Job Objects.
- [Experimental Windows 11 worker node](guides/deployment/targets/for-windows-11-worker.md) — attach a Windows 11 worker to a Kubernetes cluster.

## Use Cases

Build agent sandboxes, GUI/Computer Use workflows, and reusable developer environments on top of `rc`.

- [Use Cases Index](guides/use-cases/README.md) — overview of common workload guides.
- [Run GUI Applications](guides/use-cases/run-gui-apps.md) — headless Wayland GUI applications, browsers, and Computer Use / AUV workflows on Linux.
- [Workspace Data Plane (`execd` & `envd`)](guides/data-plane.md) — enable `spec.dataPlane`, deploy the mTLS Data Plane Gateway, and connect with `@alibaba-group/opensandbox` (`execd`), `e2b` (`envd`), or plain HTTP/Connect clients.
- [Workspace Environments](guides/environments.md) — multi-toolchain developer and agent environments via `WorkspaceEnvironment` and `enva`.

## Operations & Troubleshooting

Day-2 cluster operations, diagnostics, and custom images.

- [Operations & Custom Images](guides/operations.md) — `rc-manager-config` reference, production pitfalls, upgrade/rollback runbook, `ImageVolume` `rc-kube` injection, custom Linux images, GPUs, and scheduling.
- [Doctor](doctor.md) — read-only diagnostics (`rcctl doctor`) for storage, runtime health, references, and deletion blockers.

## Architecture & Design

Shared domain vocabulary, decision records, component specifications, and contributor documentation.

- [Terms and Concepts](TERMS_AND_CONCEPTS.md) — canonical vocabulary for Repositories, Worktrees, Credentials, Workspaces, Environments, Setups, and needy Actors.
- [Architecture Decision Records (`docs/adr/`)](adr/) — why `rc` models storage, runtimes, lifetimes ([ADR 0007](adr/0007-workspace-lifetimes.md)), resident services ([ADR 0009](adr/0009-resident-workspace-services.md)), image injection, and the data plane the way it does.
- [Design Specifications (`docs/design/`)](design/) — detailed specifications for repository sync, worktree storage planning, execution history, runtime recovery, and Data Plane compatibility.
- [Contributing Guide](../CONTRIBUTING.md) — Kind development loop, unit/integration/e2e test suites, code generation, and pull request checklist.
- [AI & Engineering Reference Index (`docs/ai/references/INDEX.md`)](ai/references/INDEX.md) — durable design notes, specs, plans, handoffs, and reproducible evidence organized by responsibility folder.
- [Explanations (`docs/ai/explanations/`)](ai/explanations/) — walkthroughs, tutorials, and conceptual explainers.

## Layout

```text
docs/
├── README.md                 <- you are here
├── TERMS_AND_CONCEPTS.md     <- shared vocabulary
├── doctor.md                 <- rcctl doctor diagnostics
├── guides/                   <- user, SDK, and operator guides
│   ├── deployment/
│   │   ├── README.md         <- 5-question scoping checklist, matrix & OOTB bundles
│   │   ├── features/         <- atomic composable features & tuning modules
│   │   └── targets/          <- OS & worker-node target guides (macOS, Windows)
│   └── use-cases/            <- task & workload guides (GUI apps, SDKs, environments)
├── adr/                      <- accepted & superseded Architecture Decision Records
├── design/                   <- durable component design specifications
├── research/                 <- exploratory background research notes
├── ai/
│   ├── references/           <- active & durable design / spec / plan / evidence notes
│   │   ├── INDEX.md          <- responsibility-folder index
│   │   └── <responsibility>/ <- e.g. architecture/, workspaces/, envspec/, data-plane/, cli/
│   │       └── INDEX.md
│   └── explanations/         <- walkthroughs, tutorials, and diagrams
└── notes/<owner>/            <- personal drafts (do not commit by default)
```

## Where to put what

| Document type | Location | Purpose |
| --- | --- | --- |
| Front door & overview | [`README.md`](../README.md) | Orientation, architecture at a glance, quick start, and links into `docs/` |
| Deployment features & targets | `docs/guides/deployment/{features,targets}/` | Atomic composable Helm/config modules and OS/node target guides |
| Workload & use-case guides | `docs/guides/use-cases/` | End-to-end task guides (GUI apps, Computer Use, SDK workflows) |
| Core user & operator guides | `docs/guides/` | Installation, `rcctl`, environments, Data Plane SDKs, and operations |
| Diagnostics reference | [`docs/doctor.md`](doctor.md) | `rcctl doctor` checks and status mapping |
| Shared vocabulary | [`docs/TERMS_AND_CONCEPTS.md`](TERMS_AND_CONCEPTS.md) | Canonical domain terms and terms to avoid |
| Architecture decisions | `docs/adr/` | Accepted and superseded design decisions with rationale |
| Design specifications | `docs/design/` | Detailed component contracts and behavior specs |
| Reference notes, specs, plans & evidence | `docs/ai/references/<responsibility>/YYYY-MM-DD-<slug>-<type>.md` | Durable working designs, specs, handoffs, and reproducible evidence |
| Walkthroughs & explainers | `docs/ai/explanations/` | Tutorials, walkthroughs, and conceptual diagrams |
| Personal drafts | `docs/notes/<owner>/` | Exploratory scratch material (do not commit unless requested) |
| Agent skills | [`skills/`](../skills/) | Installable agent skills for `rcctl`, cluster setup, and remote access |

After adding a reference note under `docs/ai/references/`, add one line to the folder's `INDEX.md` and, for a new folder, one row to [`ai/references/INDEX.md`](ai/references/INDEX.md).
