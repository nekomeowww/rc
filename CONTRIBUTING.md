# Contributing to rc

Thanks for contributing to rc. This guide covers the local development loop,
Kind-based integration testing, code generation, and deployment of development
images.

## Prerequisites

- Go 1.26 or newer, matching `go.mod`
- Docker with BuildKit support
- `kubectl`
- [Kind](https://kind.sigs.k8s.io/)

The Makefile downloads project-scoped versions of Kustomize,
controller-gen, setup-envtest, and golangci-lint into `bin/` as needed.

## Clone and build

```sh
git clone https://github.com/nekomeowww/rc.git
cd rc
make build
```

`make build` regenerates manifests and Go code, formats and vets the source, and
builds the following binaries under `bin/`:

- `manager`, the Kubernetes controller manager
- `rcctl`, the user-facing CLI
- `rc-kube`, the in-Pod process supervisor

Run `make help` to list the available targets.

## Development with Kind

Kind provides an isolated Kubernetes API for controller development and e2e
tests. Create a reusable single-node development cluster with:

```sh
make setup-kind KIND_CLUSTER=rc-dev
kubectl cluster-info --context kind-rc-dev
```

### Local storage

rc needs PVC cloning for Repository-to-Worktree and
Environment-to-Workspace flows. For local macOS and Linux development,
`setup-kind` installs the SIG Storage
[`csi-driver-host-path`](https://github.com/kubernetes-csi/csi-driver-host-path)
and creates the `csi-hostpath-sc` StorageClass.

To add the driver to an existing Kind cluster, run:

```sh
make setup-csi-hostpath KIND_CLUSTER=rc-dev
```

Keep these local-development constraints in mind:

- Use a single-node Kind cluster.
- The driver is for tests only; do not use it for production data.
- A clone is a full file copy, so large repositories take more time and space.
- Volumes are lost when the Kind cluster or driver Pod is recreated.

Production deployments must provide a CSI StorageClass that supports PVC
cloning.

Make sure `kubectl` points at `kind-rc-dev` before using Make targets that act on
the current context:

```sh
kubectl config use-context kind-rc-dev
make install
make run
```

`make run` starts the controller on the host and uses the current kubeconfig.
Keep it running in one terminal, then use another terminal for resources and
`rcctl` commands:

```sh
go run ./cmd/rcctl --context kind-rc-dev -n default repo list
kubectl get repositories,worktrees,workspaces,workspaceexecs -A
```

The setup commands derive a kubeconfig for the named Kind cluster before
installing the driver, so they do not depend on the current `kubectl` context.

When finished, delete the development cluster:

```sh
make cleanup-kind KIND_CLUSTER=rc-dev
```

## Run tests

Run ordinary tests on Linux, macOS, or Windows without Kubernetes binaries:

```sh
go test ./...
# Or collect coverage:
make test
```

Controller tests that start a Kubernetes API server use the `integration` build
tag. Run them separately on Linux or macOS:

```sh
make test-integration
```

This target regenerates manifests and DeepCopy code, formats and vets Go source,
downloads matching envtest binaries, and runs `go test -tags=integration
./internal/controller/...`. Fake-client controller tests remain in the default
suite. CI runs ordinary tests on both Linux and Windows, with a separate Linux
job for envtest. Kind E2E tests require the existing `e2e` build tag.

Run lint separately:

```sh
make lint
```

The toolchains are part of the immutable images. Workspace processes should
not use sudo, Chocolatey, winget, or another runtime installer to provide these
system dependencies.

The e2e suite creates an isolated Kind cluster, installs the CSI hostpath driver,
builds and loads the manager image, deploys rc, runs the tests, and removes the
cluster:

```sh
make test-e2e
```

Use a different isolated cluster name when needed:

```sh
make test-e2e KIND_CLUSTER=rc-test-local
```

If a failed or interrupted run leaves the cluster behind, clean up that exact
cluster explicitly:

```sh
make cleanup-test-e2e KIND_CLUSTER=rc-test-local
```

Do not run the e2e suite against a development or production Kubernetes cluster.

### Two e2e suites

rc has two Kind-based e2e suites. Each creates, uses, and deletes its own
cluster.

| Suite | Command | Nodes | Covers |
| --- | --- | --- | --- |
| Runtime | `make test-e2e` | The real Kind Node | Manager deployment and metrics, idle activity, resident services, maximum run, Pod metadata, priority, admission rejection, resume |
| kwok | `make test-e2e-kwok` | [kwok](https://kwok.sigs.k8s.io) fake Nodes | Controller behavior only: placement, Pod metadata, priority, admission rejection, maximum run without a supervisor, many Workspaces at once |

The runtime suite (`test/e2e`, build tag `e2e`) runs real containers. It
builds the manager image, the rc-kube image, and a minimal runner image from
`test/e2e/Dockerfile.runner`, which contains only a shell. The manager injects
`rc-kube` and `tini` from this checkout into each runtime Pod, so every spec
also checks the injection. The full `docker/images/runner/Dockerfile` is not needed because
the specs use only `rc-kube` and `sh`. The specs use short clocks, so the suite
takes several minutes.

The kwok suite (`test/e2e/kwok`, build tag `e2e_kwok`) installs a pinned kwok
release (`KWOK_VERSION`) into a Kind cluster without the CSI driver. It adds a
fake Node and binds Workspace homes to pre-created PersistentVolumes. kwok marks
a runtime Pod Running and Ready, but no container starts and Pod exec does not
work. So this suite cannot test anything that needs `rc-kube`: activity,
services, WorkspaceExec, or history. On a fake Node the idle activity query
fails, and idle suspension fails closed by design. Only `maxRunDuration`
suspends such a Workspace, and the suite checks this.

```sh
make test-e2e-kwok
make test-e2e-kwok KWOK_KIND_CLUSTER=rc-test-kwok-local
make cleanup-test-e2e-kwok KWOK_KIND_CLUSTER=rc-test-kwok-local
```

The suites deploy the manager from a temporary copy of `config/`, so a run
does not change `config/manager/kustomization.yaml`. `kind create cluster`
writes the new context to the kubeconfig that `KUBECONFIG` selects. To keep
your default kubeconfig unchanged, set `KUBECONFIG` to a temporary file for the
command.

## Test development images in Kind

Build the controller, rc-kube, and runner images and load them into an
existing Kind cluster. `make docker-build` builds the controller image and the
rc-kube image that the controller injects into Linux runtime Pods:

```sh
export KIND_CLUSTER=rc-dev
export IMG=rc-controller:dev
export RC_KUBE_IMG=rc-kube:dev
export RUNNER_IMG=rc-runner:dev

make docker-build IMG="$IMG" RC_KUBE_IMG="$RC_KUBE_IMG"
make docker-build-runner RUNNER_IMG="$RUNNER_IMG"
kind load docker-image "$IMG" "$RC_KUBE_IMG" "$RUNNER_IMG" --name "$KIND_CLUSTER"
make deploy IMG="$IMG" RC_KUBE_IMG="$RC_KUBE_IMG" RUNNER_IMG="$RUNNER_IMG"
```

Check the deployed controller with:

```sh
kubectl rollout status deployment/rc-controller-manager -n rc-system
kubectl logs -n rc-system deployment/rc-controller-manager -c manager -f
```

Use `make undeploy` to remove the manager and `make uninstall` to remove the
CRDs. Removing CRDs also removes every corresponding custom resource, so delete
only from the intended Kind cluster.

## Code generation

Kubebuilder owns part of the repository layout. Preserve all
`// +kubebuilder:scaffold:*` markers and use Kubebuilder commands when adding
APIs or webhooks.

After editing API types or Kubebuilder markers, run:

```sh
make manifests
make generate
```

Do not edit generated outputs directly:

- `config/crd/bases/*.yaml`
- `config/rbac/role.yaml`
- `config/webhook/manifests.yaml`
- `**/zz_generated.*.go`
- `PROJECT`

For Go changes, run the repository's standard fix and verification sequence:

```sh
make lint-fix
make test
```

## Release Homebrew cask

Stable releases publish the `rcctl` cask to
[`nekomeowww/homebrew-rc`](https://github.com/nekomeowww/homebrew-rc). Before
the first release with Homebrew support:

1. Create a fine-grained GitHub personal access token with read and write
   `Contents` permission for that repository.
2. Add the token to this repository as the Actions secret
   `HOMEBREW_TAP_GITHUB_TOKEN`.

GoReleaser creates `Casks/rcctl.rb` from the macOS and Linux release archives.
The workflow preserves it as an artifact, waits for every release image to
succeed, publishes the draft GitHub Release, and then commits the cask to the
tap. The tap update is serialized across releases. A missing cross-repository
credential fails before the draft release becomes public.

## Release signing

Stable releases sign and notarize the macOS `rcctl` binaries before GoReleaser
creates their archives, checksums, and release metadata. Configure these GitHub
Actions secrets before publishing a release:

- `APPLE_DEVELOPER_ID_APPLICATION_CERTIFICATE`: Base64-encoded Developer ID
  Application `.p12` certificate.
- `APPLE_DEVELOPER_ID_APPLICATION_CERTIFICATE_PASSWORD`: Password for the
  `.p12` certificate.
- `MACOS_NOTARY_KEY`: Base64-encoded App Store Connect API key (`.p8`).
- `MACOS_NOTARY_KEY_ID`: Key ID for the App Store Connect API key.
- `MACOS_NOTARY_ISSUER_ID`: Issuer ID shown on the App Store Connect
  Integrations page. This is not the Apple Developer Team ID.

GoReleaser uses its cross-platform macOS notarization support, so the release
job remains on Linux. Apple ID credentials (`APPLE_ID`, `APPLE_TEAM_ID`, and
`APPLE_APP_SPECIFIC_PASSWORD`) used by native `notarytool` workflows are not
used by this release path. The release fails before building if any required
signing credential is missing.

## Project layout

rc uses Kubebuilder's multi-group layout for Repository and Workspace APIs,
while configuration APIs remain in the original API package:

```text
cmd/                                    manager, rcctl, and rc-kube entry points
apis/kubernetes/v1alpha1/               Credential and AgentCredential APIs
apis/kubernetes/repositories/v1alpha1/  Repository, Worktree, and RepositoryExec APIs
apis/kubernetes/workspaces/v1alpha1/    Environment, Workspace, and WorkspaceExec APIs
internal/controllers/                   reconciliation logic by API group
internal/objects/, internal/models/     domain logic and Kubernetes data access
internal/common/                        wire contract shared by the manager, rc-kube, and rcctl
internal/rckube/                        in-Pod process supervisor and rc-kube helpers
internal/datad/                         Data Plane Gateway and Pod-side data plane servers
internal/k8s/                           Pod rendering and the Pod exec client
internal/rcctl/                         rcctl command implementation
config/                                 generated and hand-written Kubernetes manifests
docs/                                   architecture decisions and runtime design
test/e2e/                               isolated Kind e2e suite
```

Read [`docs/design/workspace-runtime.md`](docs/design/workspace-runtime.md)
before changing Workspace lifecycle, credential projection, process retention,
or PVC cloning behavior. The ADRs under [`docs/adr/`](docs/adr/) record the
Repository and Worktree storage decisions.

## Code style

`make lint-fix` covers formatting, but not how a long literal wraps. When a
composite literal (map, slice, or struct) does not fit on one line, put each
element or field on its own line. Do not pack several elements onto lines that
also wrap:

```go
// Avoid: several entries per line, wrapped.
var failedReasons = map[string]struct{}{
	"SyncFailed": {}, "BootstrapFailed": {},
	"CredentialNotFound": {},
}

// Prefer: one entry per line once the literal wraps.
var failedReasons = map[string]struct{}{
	"SyncFailed":         {},
	"BootstrapFailed":    {},
	"CredentialNotFound": {},
}
```

A literal that fits on one line may stay on one line. Some older code still
packs entries; reformat it when you change it.

### Controller package layout

Each controller package under `internal/controllers/<group>/<obj>/` uses the
same file names, so you learn them once. These are the only single-word file
names:

| File | What it holds |
| --- | --- |
| `controller.go` | Read this first. The reconciler type, the condition set, the phase table (`reconcilex.NewController`), `SetupWithManager`, and reconciler options. |
| `pass.go` | The pass state type and its constructor. |
| `watches.go` | Field indexes, watch mappers, and predicates. |
| `metrics.go` | Metrics, observability, and metering. |
| `finalizer.go` | The finalizer and deletion cleanup. |
| `doc.go` | Optional. The package doc with a map of the files. Larger packages have one. |

Name every other file `${mechanism}_${part}.go`: first the mechanism it
belongs to (for example `runtime`, `storage`, `mount`, `retention`, `replica`,
`holdset`), then the part. `ls` then groups the files by mechanism. One file
may hold several phases of the same mechanism, and helpers that are not
phases also take the name of the mechanism that uses them. Use the same
mechanism word in different packages when the mechanism is the same. Tests
pair with their source file (`runtime_pod_test.go` tests `runtime_pod.go`).

The Workspace controller looks like this:

```text
$ ls internal/controllers/workspaces/workspace | grep -v _test.go
controller.go
doc.go
exec_history.go
finalizer.go
metrics.go
mount_worktrees.go
needy_leases.go
pass.go
retention_idle_clock.go
retention_policy.go
runtime_definition.go
runtime_dependencies.go
runtime_pod.go
runtime_resize.go
runtime_update.go
runtime_warm_pool.go
storage_home.go
storage_resize.go
suspend_archive.go
watches.go
```

## Writing docs

Docs, ADRs, skills, code comments, and test fixtures describe rc, not one
deployment or one work session. Do not include:

- Names of real clusters, nodes, hosts, namespaces, or resources from a
  deployment. Use placeholders such as `<node>` or generic examples such as
  `rc-dev` and `kind-rc-dev`.
- Local paths, branch names, commit hashes of unmerged work, or internal task
  identifiers.
- Counts or timings measured in one environment, unless the doc explains how
  to reproduce them. Prefer the general behavior ("thousands of records").
- Validation logs ("tests passed", "no cluster was changed"). Put those in the
  pull request description instead.

## Pull requests

Before opening a pull request:

1. Keep the change focused and explain the user-visible behavior.
2. Add or update tests for changed behavior.
3. Regenerate manifests and DeepCopy code when API types or markers change.
4. Run `make lint`, `make test`, and `make test-integration`.
5. Run `make test-e2e` for controller, RBAC, deployment, or cluster integration
   changes.
6. Update README, samples, design docs, or ADRs when commands, APIs, lifecycle
   rules, or operational requirements change.

When reporting a storage-related test result, include the Kubernetes version,
CSI driver, StorageClass, access modes, and whether PVC cloning was exercised.
