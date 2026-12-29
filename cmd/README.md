# cmd

Entry points for the three binaries shipped by `rc`.

| Binary | Directory | Runs where | Responsibility |
| --- | --- | --- | --- |
| **`rc-manager`** | `cmd/rc-manager/` | Cluster (`rc-system` Deployment) | Runs all Kubernetes CRD reconcilers, watches `rc-manager-config`, serves Prometheus/OTel metrics, and optionally hosts `rc-data-plane-gateway` (SPIFFE mTLS ingress for SSH, E2B `envd`, and OpenSandbox `execd`). |
| **`rc-kube`** | `cmd/rc-kube/` | Inside every Workspace Pod (injected via `ImageVolume` on Linux; native binary on Windows/macOS) | Supervises interactive and background processes, transcripts, resident services, modules (`dockerd`, `gpu-cdi`), block mounts, opt-in `envd`/`execd`/SSH servers, and `enva` environment build/switch commands. |
| **`rcctl`** | `cmd/rcctl/` | Developer laptop, CI runner, or coding-agent host | Day-to-day CLI over `kubeconfig` for repositories, worktrees, environments, workspaces, credentials, devices, file copy, process attach/logs, and `doctor` diagnostics. |

## Building locally

Build all three binaries into `bin/`:

```sh
make build
```

Cross-platform runtime builds for non-Linux Workspace hosts:

```sh
make build-windows   # Windows amd64 rc-kube
make build-darwin    # macOS arm64 rc-kube
```

Run the controller manager locally against the active kubeconfig context:

```sh
make run
```

## Generated CLI reference docs

Each command directory contains a `refdocs.go` hook used by `pkg/refdoc/clidoc` (`make docs-reference`) to keep the Cobra flag and subcommand pages in [`docs/content/en/reference/cli/`](../docs/content/en/reference/cli/README.md) in sync with the binaries.
