<script setup>
import Step from '../../../../.vitepress/components/steps/Step.vue'
import Steps from '../../../../.vitepress/components/steps/Steps.vue'
</script>

# End-to-End Tests

End-to-end suites spin up an isolated Kind cluster, deploy rc from the current working tree, run specs, and tear down the cluster on completion.

> [!WARNING]
> Run e2e suites only against the isolated Kind clusters they create—never against a shared, development, or production cluster. The suites install and remove <KubernetesCRD>CRDs</KubernetesCRD>, RBAC, and the <RcManager>manager</RcManager>; deleting a CRD wipes every custom resource of that kind.

## Two suites {#two-suites}

<Cards min="18rem">

<Card icon="i-lucide-container" title="Runtime suite" :badges="['make test-e2e']">

`test/e2e`, build tag `e2e`. Real containers on the real Kind <KubernetesNode />.

Covers manager deployment and metrics, idle activity, resident services, maximum run, <KubernetesPod /> metadata, priority, admission rejection, resume, the <TechDocker /> sidecar, and <RcDevice>Devices</RcDevice>.

</Card>

<Card icon="i-lucide-ghost" title="kwok suite" :badges="['make test-e2e-kwok']">

`test/e2e/kwok`, build tag `e2e_kwok`. Simulated <KubernetesNode>Nodes</KubernetesNode> via [kwok](https://kwok.sigs.k8s.io).

Covers controller behavior only: placement, <KubernetesPod /> metadata, priority, admission rejection, maximum run without a supervisor, <RcRuntimeDefinition>RuntimeDefinitions</RcRuntimeDefinition> and <KubernetesDRA /> claims, and bulk <RcWorkspace>Workspaces</RcWorkspace>.

</Card>

</Cards>

How the two suites differ:

- **Runtime suite:** Builds the <RcManager>manager</RcManager> image, <RcKube /> image, and a shell-only <RcRunnerImage>runner image</RcRunnerImage> (`test/e2e/Dockerfile.runner`), then installs the <KubernetesCSI /> hostpath driver for <KubernetesCSIVolumeClone />. Because the manager injects `rc-kube` and `tini` from your checkout into each runtime <KubernetesPod />, every spec also exercises binary injection. Shortened clocks keep the full run to several minutes.
- **kwok suite:** Installs a pinned kwok release (`KWOK_VERSION`) into a Kind cluster without a CSI driver. kwok marks runtime <KubernetesPod>Pods</KubernetesPod> `Running` and `Ready` without starting containers, so Pod exec is unavailable and specs cannot exercise `rc-kube`-dependent features (activity tracking, services, <RcWorkspaceExec />, or process history).

## Run a suite {#run-a-suite}

<Steps>

<Step title="Install the tools" icon="i-lucide-wrench">

Requires <TechDocker />, <KubernetesKubectl />, and [Kind](https://kind.sigs.k8s.io/). Ginkgo executes via `go run` and needs no separate install.

</Step>

<Step title="Keep your kubeconfig clean" icon="i-lucide-shield">

`kind create cluster` writes the new context into whichever kubeconfig `KUBECONFIG` points to. Point `KUBECONFIG` at a temporary file to leave your default kubeconfig untouched. The suites deploy from a temporary copy of `config/`, so `config/manager/kustomization.yaml` stays unmodified.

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

`make test-e2e` and `make test-e2e-kwok` run `manifests`, `generate`, `fmt`, and `vet` first; the `-run` variants (`make test-e2e-run`, `make test-e2e-kwok-run`) skip those prerequisites.

</Step>

<Step title="Clean up after a failed run" icon="i-lucide-trash-2">

Interrupted or failed runs may leave a Kind cluster behind. Delete that exact cluster:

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

## Variables {#variables}

| Variable | Default | Effect |
| --- | --- | --- |
| `KIND_CLUSTER` | `rc-test-e2e` | Cluster name for the runtime suite |
| `KWOK_KIND_CLUSTER` | `rc-test-e2e-kwok` | Cluster name for the kwok suite |
| `E2E_PROCS` | `3` | Parallel Ginkgo worker processes |
| `E2E_SKIP_CLEANUP` | unset | `1` or `true` retains the cluster after completion |
| `E2E_SKIP_IMAGE_BUILD` | unset | `1` or `true` reuses already-built images |
| `E2E_IMAGE_TAG` | short commit SHA | Tag for built and loaded images; a dirty tree appends a diff hash |
| `KIND_CONFIG` | empty | Custom Kind cluster config passed to `kind create cluster` |
| `KWOK_VERSION` | `v0.8.0` | kwok release installed by the kwok suite |
| `CERT_MANAGER_INSTALL_SKIP` | unset | `true` skips cert-manager installation |
| `KUBECTL_KUBERC` | unset | `true` re-enables `kubectl` kuberc (disabled by default for isolation) |

Timeouts: `--timeout=45m` for the runtime suite and `--timeout=30m` for the kwok suite.

## What CI runs {#what-ci-runs}

The **E2E Tests** workflow (`.github/workflows/test-e2e.yml`) runs on every pull request and push to `main` across two `ubuntu-latest` jobs:

| Job | Builds | Runs |
| --- | --- | --- |
| Run on Ubuntu | Controller, <RcKube />, and e2e runner images via Buildx | `make test-e2e-run` |
| Run on kwok fake Nodes | Controller image | `make test-e2e-kwok-run` |

Both jobs install the latest Kind and set `E2E_SKIP_IMAGE_BUILD=1`, `E2E_IMAGE_TAG=v0.0.1`, and `E2E_SKIP_CLEANUP=1` because images are prebuilt and ephemeral CI runners are discarded after the job.

## datad SDK tests {#data-plane-sdk-tests}

`test/e2e/dataplane/` contains a cluster-free emulator and SDK conformance suite:

- **Local stack:** Boots the Supervisor, `execdserver`, `envdserver`, and <RcSandboxGateway /> (<RcDatad />) directly without <Kubernetes />.
- **TypeScript checks:** `test/e2e/dataplane/run.sh` runs `pnpm typecheck` and `pnpm test:run`.

## When to run e2e {#when-to-run-e2e}

Run `make test-e2e` before opening a pull request that touches controllers, RBAC, deployments, or cluster integration. For other changes, lint, unit tests, and `envtest` integration tests suffice. The <RcWorkspace /> lifecycle benchmark reuses these same suites ([Benchmarks](benchmarks.md)).
