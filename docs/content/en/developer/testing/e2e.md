<script setup>
import Step from '../../../../.vitepress/components/steps/Step.vue'
import Steps from '../../../../.vitepress/components/steps/Steps.vue'
</script>

# End-to-End Tests

The e2e suites deploy rc into a fresh Kind cluster and test it there. Each
suite creates its own cluster, uses it, and deletes it.

> [!WARNING]
> Run e2e tests only against an isolated Kind cluster that the suite creates.
> Never run them against a development or production cluster. The suites
> install CRDs, RBAC, and the manager, and removing CRDs deletes every
> matching custom resource.

## Two suites

<Cards min="18rem">

<Card icon="i-lucide-container" title="Runtime suite" :badges="['make test-e2e']">

`test/e2e`, build tag `e2e`. Real containers on the real Kind Node.

Covers manager deployment and metrics, idle activity, resident services,
maximum run, Pod metadata, priority, admission rejection, resume, the Docker
sidecar, and Devices.

</Card>

<Card icon="i-lucide-ghost" title="kwok suite" :badges="['make test-e2e-kwok']">

`test/e2e/kwok`, build tag `e2e_kwok`. [kwok](https://kwok.sigs.k8s.io) fake
Nodes.

Covers controller behavior only: placement, Pod metadata, priority, admission
rejection, maximum run without a supervisor, RuntimeDefinitions and DRA
claims, and many Workspaces at once.

</Card>

</Cards>

The **runtime suite** builds the manager image, the `rc-kube` image, and a
minimal runner image from `test/e2e/Dockerfile.runner`, which holds only a
shell. The manager injects `rc-kube` and `tini` from your checkout into each
runtime Pod, so every spec also tests the injection. It installs the CSI
hostpath driver for PVC cloning. The specs use short clocks, so the suite
takes several minutes.

The **kwok suite** installs a pinned kwok release (`KWOK_VERSION`) into a Kind
cluster without the CSI driver. kwok marks a runtime Pod Running and Ready,
but no container starts and Pod exec does not work. So it cannot test
anything that needs `rc-kube`: activity, services, WorkspaceExec, or history.

## Run a suite

<Steps>

<Step title="Install the tools" icon="i-lucide-wrench">

You need Docker, `kubectl`, and [Kind](https://kind.sigs.k8s.io/). Ginkgo runs
through `go run`, so you do not install it.

</Step>

<Step title="Keep your kubeconfig clean" icon="i-lucide-shield">

`kind create cluster` writes the new context to the kubeconfig that
`KUBECONFIG` selects. To leave your default kubeconfig unchanged, point
`KUBECONFIG` at a temporary file for the command. The suites deploy from a
temporary copy of `config/`, so a run does not change
`config/manager/kustomization.yaml`.

</Step>

<Step title="Run the suite" icon="i-lucide-play">

::: code-group

```sh [runtime]
make test-e2e
# With a different isolated cluster name:
make test-e2e KIND_CLUSTER=rc-test-local
```

```sh [kwok]
make test-e2e-kwok
# With a different isolated cluster name:
make test-e2e-kwok KWOK_KIND_CLUSTER=rc-test-kwok-local
```

:::

`make test-e2e` and `make test-e2e-kwok` run `manifests`, `generate`, `fmt`,
and `vet` first. The `-run` variants (`make test-e2e-run`,
`make test-e2e-kwok-run`) skip that step.

</Step>

<Step title="Clean up after a failed run" icon="i-lucide-trash-2">

A failed or interrupted run can leave its cluster behind. Delete that exact
cluster:

::: code-group

```sh [runtime]
make cleanup-test-e2e KIND_CLUSTER=rc-test-local
```

```sh [kwok]
make cleanup-test-e2e-kwok KWOK_KIND_CLUSTER=rc-test-kwok-local
```

:::

</Step>

</Steps>

## Variables

| Variable | Default | Effect |
| --- | --- | --- |
| `KIND_CLUSTER` | `rc-test-e2e` | Cluster name of the runtime suite |
| `KWOK_KIND_CLUSTER` | `rc-test-e2e-kwok` | Cluster name of the kwok suite |
| `E2E_PROCS` | `3` | Parallel Ginkgo processes |
| `E2E_SKIP_CLEANUP` | unset | `1` or `true` keeps the cluster after the run |
| `E2E_SKIP_IMAGE_BUILD` | unset | `1` or `true` uses images that are already built |
| `E2E_IMAGE_TAG` | short commit SHA | Tag of the images the suite builds and loads; a dirty tree adds a hash of the changes |
| `KIND_CONFIG` | empty | A Kind cluster configuration file for `kind create cluster` |
| `KWOK_VERSION` | `v0.8.0` | kwok release of the kwok suite |
| `CERT_MANAGER_INSTALL_SKIP` | unset | `true` skips the cert-manager install |
| `KUBECTL_KUBERC` | unset | `true` turns kubectl kuberc back on; the suite turns it off for isolation |

The runtime suite runs with `--timeout=45m`, the kwok suite with
`--timeout=30m`.

## What CI runs

The **E2E Tests** workflow (`.github/workflows/test-e2e.yml`) runs on every
pull request and on pushes to `main`. It has two jobs on `ubuntu-latest`:

| Job | Builds | Runs |
| --- | --- | --- |
| Run on Ubuntu | Controller, `rc-kube`, and e2e runner images with Buildx | `make test-e2e-run` |
| Run on kwok fake Nodes | Controller image | `make test-e2e-kwok-run` |

Both jobs install the latest Kind and set `E2E_SKIP_IMAGE_BUILD=1`,
`E2E_IMAGE_TAG=v0.0.1`, and `E2E_SKIP_CLEANUP=1`, because the images are
already built and the runner is thrown away.

## datad SDK tests {#data-plane-sdk-tests}

`test/e2e/dataplane/` holds an emulator and SDK conformance tests. The
emulator starts a local datad stack (the Supervisor, `execdserver`,
`envdserver`, and the Sandbox Gateway) without a Kubernetes cluster.
`test/e2e/dataplane/run.sh` runs the TypeScript checks with `pnpm typecheck`
and `pnpm test:run`.

## When to run e2e

Run `make test-e2e` before a pull request that changes a controller, RBAC,
deployment, or cluster integration. For other changes, lint, unit tests, and
integration tests are enough. The Workspace lifecycle benchmark runs on the
same suites; see [Benchmarks](benchmarks.md).
