# internal

Application packages for `rc-manager`, `rc-kube`, and `rcctl`.

Every package under `internal/` belongs to a **process zone** enforced by [`test/arch/boundaries_test.go`](../test/arch/boundaries_test.go) (`make lint-arch`, checked across `linux`, `darwin`, and `windows` build tags). This keeps the in-Pod `rc-kube` binary small and prevents control-plane, CLI, and runtime code from tangling.

## Process zones

```text
                       ┌────────────────────┐
                       │  common / version  │  wire contract (types, constants, codec)
                       └─────────▲──────────┘
         ┌───────────────────────┼───────────────────────┐
         │                       │                       │
  ┌──────┴──────┐        ┌───────┴───────┐        ┌──────┴──────┐
  │   rckube    │        │      k8s      │        │    rcctl    │
  │  (in-Pod)   │        │ (Pod rendering│        │    (CLI)    │
  └──────▲──────┘        │  & Pod exec)  │        └──────┬──────┘
         │               └───────▲───────┘               │
  ┌──────┴──────┐                │                       │
  │  datad/*    │        ┌───────┴───────────────────────▼──────┐
  │ (Pod-side)  │        │  domain: controllers / objects /     │
  └─────────────┘        │  models / managerconfig / metrics    │
                         └───────────────────▲──────────────────┘
                                             │
                                    ┌────────┴────────┐
                                    │  datad/gateway  │
                                    │ (manager-side)  │
                                    └─────────────────┘
```

## Directory map

| Directory | Zone | Responsibility |
| --- | --- | --- |
| `common/` | `common` | Wire contract shared by `rc-manager`, `rc-kube`, and `rcctl`: `podlayout`, `podmanifest`, `lifecycle`, `process` (`processwire`). No process, network, or K8s client code. |
| `version/` | `common` | Build version metadata populated via `-ldflags -X`. |
| `controllers/` | `domain` | `reconcilex`-based Kubernetes reconcilers organized by API group (`configs`, `devices`, `needy`, `repositories`, `workspaces`). Package naming is `package <obj>ctrl`. |
| `objects/` | `domain` | Domain planning and multi-subsystem aggregates scoped by API group (`configs`, `devices`, `repositories`, `workspaces`). |
| `models/` | `domain` | Stateless role-based Kubernetes data access and object builders (`homepvcs`, `runtimepods`, `warmpods`, etc.). Models never import `objects`, `controllers`, or sibling models. |
| `managerconfig/` | `domain` | Layered manager configuration store (`cfval`), defaults, and per-workload rollout resolution. |
| `metrics/` | `domain` | Manager-only OpenTelemetry metrics and recording helpers. |
| `k8s/` | `k8s` | Manager-side and `rcctl` Kubernetes helpers that understand the `rc` wire contract (`podspec` rendering, `podexec` bridge client). |
| `rckube/` | `rckube` | In-Pod runtime daemon: `supervisor` (`rcsupervisor`), `module` host, `dockerd`, `gpucdi`, `actions`, `blockmount`, `editsession`, `install`, `osprocess`, `shell`. |
| `datad/` | `datad-pod` / `datad-manager` | Data plane: Pod-side servers (`sandbox`, `envdserver`, `execdserver`, `sshserver`, `deviceserver`, `dataplane`) and manager-side `gateway`. |
| `rcctl/` | `rcctl` | CLI implementation: `commands/<noun>`, `cli`, `client/<noun>`, `cluster`, `kubeconfig`, `progress`, `audit`. May import `objects`, but not `controllers`, `models`, or `managerconfig`. |
| `testutil/` | `testutil` | Shared unit-test fixtures (fake clients, schemes, call counters). |

## Controller package conventions

Every reconciler under `internal/controllers/<group>/<obj>/` follows the standard layout documented in [`CONTRIBUTING.md`](../CONTRIBUTING.md#controller-package-layout):

- `controller.go` — reconciler type, condition set, phase table, `SetupWithManager`
- `pass.go` — per-pass shared state
- `watches.go` — field indexes, watch mappers, predicates
- `metrics.go` — observability and metering
- `finalizer.go` — deletion cleanup
- `${mechanism}_${part}.go` — domain phases grouped by mechanism (`runtime_*`, `storage_*`, `mount_*`, `retention_*`)

## Verifying boundaries

```sh
make lint-arch
```
