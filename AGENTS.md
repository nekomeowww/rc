# rc - AI Agent Guide

## Project Structure

**Single-group layout (default):**
```
cmd/rc-manager/*               Manager entry & CLI flags (registers controllers/webhooks + data-plane-gateway)
cmd/rc-kube/*                  In-Pod runtime daemon entry & subcommands
cmd/rc-node/*                  Node plugin entry (hot-mount CSI driver DaemonSet, ADR 0018)
cmd/rcctl/main.go              CLI entry
apis/kubernetes/<group>/<version>/*  CRD schemas (+kubebuilder markers) & generated SDKs
apis/metadata/*.yaml           Label and annotation registry (generates apis/kubernetes/metadata)
pkg/k8s/*                      Native Kubernetes / controller-runtime primitives (reconcilex, conditions, holdset, volumeclaim)
internal/controllers/*         Control plane reconcilers (configs, devices, repositories, workspaces, needy), built on pkg/k8s/reconcilex
internal/objects/*             Domain object logic & lifecycle helpers scoped by API group and object
  repositories/volumeaccess    Repository volume access gate (hold set on a labeled Lease)
  repositories/worktree        Worktree ownership, mount access hold set, bootstrap, and clone storage planning
  workspaces/archive           Workspace storage archive planning; s3archive holds the only AWS SDK client
  workspaces/needy             needy Actor daemon, bridge, and runner specs and daemon demand
internal/models/*              Stateless role-based Kubernetes data access, getters, and builders (controller-runtime clients)
internal/managerconfig/*       Manager configuration store, layering, and per-workload resolution
internal/common/*              Wire contract shared by rc-manager, rc-kube, and rcctl: types, constants, pure encode/decode
  podlayout                    rc-kube filesystem and endpoint layout per GOOS
  podmanifest                  Ports, paths, and subcommand names the manager writes into Pods and rc-kube reads
  lifecycle                    Lifecycle action wire form
  process                      Process, activation, environment, and service wire types (alias processwire)
internal/rckube/*              Everything rc-kube runs in the Pod
  supervisor                   Process Supervisor, control socket, history, services (alias rcsupervisor)
  module                       Module host (Runner), Registration, Probes, and Claims for rc-kube Modules
  dockerd, gpucdi              The docker Module (dockerd supervision, lazy socket) and the gpu-cdi Module
  actions, blockmount, editsession, install, osprocess, shell   Leaf helpers of rc-kube subcommands
internal/rcnode/*              Everything rc-node runs on a node: CSI Identity and Node services of the hot-mount bus, Worktree hot mounts, carrier release
  hotmount                     Hot-mount reconciler (package hotmountctrl): attach, detach, mount conditions, carrier release
  csiserver                    CSI Identity and Node services that publish and unpublish the bus volumes
  nodestate                    Pod and volume records and bus directories below the rc-node state directory
  hostmount                    Host mount table boundary over pkg/safemount; in-memory fake in hostmounttest
internal/datad/*               Data plane
  gateway                      Manager-side Data Plane Gateway
  sandbox, envdserver, execdserver, sshserver, deviceserver, dataplane   Pod-side servers in rc-kube and their wiring
internal/k8s/*                 Manager-side and rcctl Kubernetes code that knows the rc wire contract
  podspec                      Pod rendering and OS placement (features/blockmount: Block volume wiring)
  podexec                      Pod exec client of the rc-kube process bridge
internal/rcctl/*               rcctl: commands/<noun> command groups, cli shared helpers, client/<noun> client wrappers, cluster, kubeconfig, progress, audit
internal/version/*             Build version, set with -ldflags -X in the image Dockerfiles
internal/metrics/*             Manager-only OpenTelemetry metrics
internal/testutil/*            Shared unit-test fixtures (k8stest scheme, fake client, call counters)
config/crd/bases/*             Generated CRDs (DO NOT EDIT)
config/rbac/role.yaml          Generated RBAC (DO NOT EDIT)
config/samples/*               Example CRs (edit these)
Makefile                       Build/test/deploy commands
PROJECT                        Kubebuilder metadata Auto-generated (DO NOT EDIT)
```

**Package naming across the three internal tiers:**
- `internal/controllers/<group>/<obj>` uses `package <obj>ctrl` (for example `workspacectrl`, `environmentctrl`, `execctrl`, `warmpoolctrl`, `worktreectrl`) so callers import controllers without ad-hoc aliases and exported reconciler names do not stutter. Helpers shared by the controllers of one group live next to them under a plain name (for example `internal/controllers/repositories/oneshot` and `repoindex`).
- File names in `internal/controllers/<group>/<obj>` follow "Controller package layout" in `CONTRIBUTING.md`: the standard files `controller.go`, `pass.go`, `watches.go`, `metrics.go`, `finalizer.go`, and `doc.go`, and `${mechanism}_${part}.go` for everything else.
- `internal/objects/<group>` uses `package <group>` (without API version subdirectories; API versions live strictly in `apis/`) for shared group-scoped planning and helpers, imported with canonical aliases `configobj`, `deviceobj`, `repoobj`, and `workspaceobj`.
- `internal/objects/<group>/<obj>` uses singular `package <obj>` (for example `package workspace`, `package runtimedefinition`) for dedicated multi-subsystem domain aggregates and lifecycle logic.
- `internal/models/<objs>` uses plural `package <objs>` (for example `package homepvcs`, `package runtimepods`) for stateless Kubernetes data access and builders. Model functions take a cached `client.Client` and, only where a read must bypass the cache, a live `client.Reader`; they never import `objects`, `controllers`, or a sibling model (`test/arch/boundaries_test.go`).
- **Process zones.** Every package belongs to one zone by path: `common` (`internal/common`, `internal/version`), `rckube`, `rcnode`, Pod-side `datad`, manager-side `datad/gateway`, `k8s`, domain (`controllers`, `objects`, `models`, `managerconfig`, `metrics`), `rcctl`, and public (`pkg`, `apis`). `common` imports only `common` and public packages and holds no process, network, or Kubernetes client code; `rckube` and `rcnode` each import only `common`, their own zone, and public packages; Pod-side `datad` adds `rckube`; `k8s` imports only `common`, `k8s`, and public packages; domain packages never import `rckube`, `datad`, or `rcctl`; rcctl may import `objects` but not controllers, models, or the manager configuration; rc-kube links only `common`, `rckube`, Pod-side `datad`, and public packages; rc-node links only `common`, `rcnode`, and public packages. `test/arch/boundaries_test.go` holds the zones, rules, and exceptions as data and runs in `make lint`; a new top-level `internal/` directory needs a zone there, and an exception needs a reason.

**Multi-group layout** (for projects with multiple API groups):
```
api/<group>/<version>/*_types.go       CRD schemas by group
internal/controller/<group>/*          Controllers by group
internal/webhook/<group>/<version>/*   Webhooks by group and version (if present)
```

Multi-group layout organizes APIs by group name (e.g., `batch`, `apps`). Check the `PROJECT` file for `multigroup: true`.

**To convert to multi-group layout:**
1. Run: `kubebuilder edit --multigroup=true`
2. Move APIs: `mkdir -p api/<group> && mv api/<version> api/<group>/`
3. Move controllers: `mkdir -p internal/controller/<group> && mv internal/controller/*.go internal/controller/<group>/`
4. Move webhooks (if present): `mkdir -p internal/webhook/<group> && mv internal/webhook/<version> internal/webhook/<group>/`
5. Update import paths in all files
6. Fix `path` in `PROJECT` file for each resource
7. Update test suite CRD paths (add one more `..` to relative paths)

## Shared Packages (`pkg/`)

Before writing a new helper, concurrency primitive, HTTP wrapper, or protocol matcher, check whether `pkg/` already provides one. Keep `pkg/` packages self-contained, well-tested (`_test.go` with `-race`), and free of `internal/` imports.

| Package | Responsibility | When to use |
| --- | --- | --- |
| `pkg/apierrors` | Protocol-agnostic canonical `*apierrors.Error` (HTTP status, canonical `Code`, headers, cause wrapping) | Returning structured API errors before protocol-specific serialization |
| `pkg/cdi/dind/nvidia` | Zero-CGo CNCF CDI spec generator for NVIDIA GPUs and HAMi-core vGPU propagation inside DinD sidecars | Generating `/etc/cdi/nvidia.yaml` for nested Docker containers |
| `pkg/cliargs` | Stdlib-only GNU-style command line builder that always renders `--name=value`, and `Lookup` that reads a flag value back in either pflag form | Rendering or reading the rc-kube (or another cobra/pflag) command lines of Pod specs and Pod exec |
| `pkg/netx` | `Accept`, which retries a failed `net.Listener.Accept` with the `net/http.Server` delay (5ms doubling to 1s) through a `failsafe-go` retry policy | Writing a server accept loop that must not spin on an error such as EMFILE |
| `pkg/tlsmux` | TLS termination (stdlib plus `pkg/netx` for accept retries), ALPN fast-path, `PeekedConn` byte-prefix routing, `ChanListener`, and `WithHTTPFallback` | Multiplexing multiple protocols (for example SSH + HTTPS) on one TLS port |
| `pkg/echox` | Generic Echo v5 `Response` interface (`JSON[T]`, `NoContent`, `Bytes`), `Wrap` / `WrapWithErrorMapper`, and `Register` route/mux collector | Writing Echo v5 handlers or mounting Echo + ConnectRPC / `http.Handler` routes cleanly |
| `pkg/opshttp` | Operational HTTP server for `/healthz`, `/debug/pprof/`, and `/metrics` on a dedicated listener | Serving probes and diagnostics without exec probes or sharing the data plane listener |
| `pkg/blockdev` | ext4 format, mount, resize, and unmount helpers for raw Block PVC devices | Preparing a Block volume filesystem inside a Pod or microVM |
| `pkg/safemount` | Linux fd-based path resolution (`openat2` without symlinks or mount crossings), detached bind mounts (`open_tree`, `mount_setattr`, `move_mount`), lazy unmount, mount-safe recursive removal, and `/proc` holder scans | Mounting, unmounting, or deleting below a directory that a tenant can write to |
| `pkg/syncx` | `Semaphore`, close-safe `Queue[T]`, and singleflight-coalesced `Poller[T]` | Limiting concurrency, bridging close-safe queues, or coalescing readiness polling |
| `pkg/envd` | E2B `envd` wire constants, REST payload types, `NewErrorFromAPIError`, signed file URL helpers, and `IsSimilarToHTTPRequest` heuristic | Implementing or routing E2B `envd` requests |
| `pkg/execd` | OpenSandbox `execd` wire constants, SSE/command/file payload types, `NewErrorFromAPIError`, glob helpers, and `IsSimilarToHTTPRequest` heuristic | Implementing or routing OpenSandbox `execd` requests |
| `pkg/sshproto` | Shared mTLS SSH Data Plane constants (`DefaultPort`, `ProtocolALPN`, `ErrUnauthorized`) and OpenSSH host/authorized-key helpers | Sharing SSH wire constants and key helpers between Gateway and in-Pod SSH server |
| `pkg/aws` | S3 archive client: prefix-scoped STS credentials and prefix deletion | Only through `internal/objects/workspaces/archive/s3archive`, so binaries other than the manager do not link the AWS SDK |
| `pkg/cfval` | Typed configuration values that keep their origin (default, explicit, observed), plus the `cfvalgen` generator | Layering configuration and reporting where a value came from |
| `pkg/metadatagen` | Loads the `apis/metadata` label and annotation registry and generates Go constants, catalogs, and Markdown reference docs | Adding or changing a label or annotation (`make generate`) |
| `pkg/refdoc` | VitePress-safe Markdown escaping, plus `crddoc` (CRD OpenAPI schemas), `clidoc` (cobra command trees), and `helmdoc` (`values.yaml` comments) reference page renderers | Generating the docs Reference pages (`make docs-reference`, run by `make generate`) |
| `pkg/pki/zerotrust` | Provider-agnostic workload identity mTLS abstractions and reloading external TLS configs | Serving or dialing mTLS between the Gateway and workloads |
| `pkg/ratelimit` | Bandwidth limiters, throttled writers, and client IP extraction | Throttling streamed transfers |
| `pkg/telemetry` | OpenTelemetry SDK bootstrap, environment configuration, and W3C `traceparent` helpers | Starting tracing or propagating trace context |
| `pkg/k8s/reconcilex` | Phase-table reconciler: condition sets, one status write per pass, expectations, watch indexes, `RequeueAt` deadlines | Writing or changing any controller (see "Reconcile Rules" below) |
| `pkg/k8s/conditions` | Pure Kubernetes `metav1.Condition` helpers and `BlockedError` (`Block`, `BlockFor`, `AsBlockedError`) | Reading/updating status conditions, or reporting a blocking condition from a domain helper, without `rc` CRD coupling |
| `pkg/k8s/devicedef` | Device driver configurations, endpoint declarations, ImageVolume assets, and form factors as `oneof`-compatible unions | Modeling DeviceDefinitions without CRD coupling |
| `pkg/k8s/podspec` | Pure Kubernetes builders for PodSpecs, Jobs, volume and device attachments, and security audits | Building Pods or Jobs without CRD coupling |
| `pkg/k8s/holdset` | Annotation-backed CAS holder sets and irreversible deletion fences | Serializing shared K8s object admission against deletion |
| `pkg/k8s/k8sutils` | Pure Kubernetes DNS-1123 name formatting (`FormatDNS1123With`, `FormatDNS1123WithSuffix`) and generic `DeepCopySlice` | Truncating/normalizing K8s names or deep-copying K8s struct slices |
| `pkg/k8s/podresize` | Pure Kubernetes Pod in-place resize and container QoS helpers | Comparing, applying, or classifying resizable vs non-resizable Pod resources |
| `pkg/k8s/resourceclaim` | Pure Kubernetes DRA (`resource.k8s.io/v1`) `ResourceClaimTemplate`, Pod/Container claim merging, attachment, and hashing | Building or attaching DRA claims without CRD coupling |
| `pkg/k8s/runtimedef` | Protobuf `oneof`-compatible RuntimeClass capability definitions, built-in presets, validation, and zero-reflection overrides | Modeling or merging RuntimeClass capabilities and Pod requirements |
| `pkg/k8s/volumeclaim` | Pure Kubernetes PVC helpers | Working with PersistentVolumeClaims across controllers and CLI |
| `pkg/filecopy` | Stdlib tar-stream file and directory copy utilities | Streaming files between `rcctl` and `rc-kube` |
| `pkg/needy` | Runtime environment dependency profile definitions and installers | Managing sandbox toolchain/runtime dependencies |
| `pkg/x86sim` | Typed CLI command builder, state/cache helpers, and process-boundary client for rootless `x86sim` Apple simulators | Driving `x86sim` CLI operations without raw command assembly or `internal/` coupling |
| `pkg/output` | CLI structured output formatting (tables, JSON, YAML) | Rendering `rcctl` CLI command output |
| `pkg/utils/digest` | Deterministic canonical-JSON SHA-256 helpers (`SHA256JSON`, `SHA256JSONHex`, `SHA256JSONHexPrefix`) | Hashing specs or topologies without hand-rolled `json.Marshal` + `sha256` |
| `pkg/utils/humantime` | Human-readable duration/time formatting | Formatting durations in CLI output and logs |
| `pkg/utils/yamlx` | Sorted, stable YAML marshaling of named entries | Writing YAML that diffs cleanly |

## Environment Builder Module (`enva/`)

`enva/` is a separate Go module (`github.com/nekomeowww/rc/enva`) that detects, plans, builds, and activates Workspace environments (EnvSpecs) and is meant to leave this repository as its own project. Keep it self-contained: it must not import anything from rc. rc requires it through a `replace` directive in `go.mod` and the root `go.work`; run `make fmt vet test lint`, which cover both modules (`GO_MODULES` in the `Makefile`; `./...` in one module never reaches the other). Its commands run inside `rc-kube` (`rc-kube env ...` and the `enva` subcommands in `cmd/rc-kube/`); `enva/` has no `cmd/` of its own.

| Package | Responsibility |
| --- | --- |
| `enva/pkg/envspec` | EnvSpec schema, validation, devcontainer.json import (`NewFromDevcontainer`), build keys |
| `enva/pkg/devcontainer` | Dev Container configuration model |
| `enva/pkg/detect`, `enva/pkg/toolchains` | Toolchain detectors and running them over a repository |
| `enva/pkg/plan`, `enva/pkg/install`, `enva/pkg/activation` | What a repository installs, installing each unit, and how a shell activates it |
| `enva/pkg/builder` | The prepare, run, and publish stages, step planning, overlays, secret redaction |
| `enva/pkg/fslayer` | Root filesystem snapshot, diff, and OCI layer writer |
| `enva/pkg/feature` | Dev Container Feature fetching, validation, ordering, extraction |
| `enva/pkg/registry` | OCI registry reads and pushes |
| `enva/pkg/report` | BuildResult, progress events, and the termination log the controller reads |
| `enva/pkg/fsproposal` | Proposing an EnvSpec from the files an edit session changed |

## Critical Rules

### Never Edit These (Auto-Generated)
- `config/crd/bases/*.yaml` - from `make manifests`
- `config/rbac/role.yaml` - from `make manifests`
- `config/webhook/manifests.yaml` - from `make manifests`
- `**/zz_generated.*.go` - from `make generate`
- `PROJECT` - from `kubebuilder [OPTIONS]`

### Never Remove Scaffold Markers
Do NOT delete `// +kubebuilder:scaffold:*` comments. CLI injects code at these markers.

### Keep Project Structure
Do not move files around. The CLI expects files in specific locations.

### Always Use CLI Commands
Always use `kubebuilder create api` and `kubebuilder create webhook` to scaffold. Do NOT create files manually.

### One Element per Line in Wrapped Literals
When a map, slice, or struct literal spans several lines, put each element or field on its own line. Never pack several entries onto wrapped lines. See "Code style" in `CONTRIBUTING.md`.

### Keep Deployment Details Out of the Repository
Never write real cluster, node, host, namespace, or resource names, local paths, internal task IDs, environment-specific measurements, or validation logs into docs, ADRs, skills, comments, or fixtures. Use placeholders or generic examples. See "Writing docs" in `CONTRIBUTING.md`.

### E2E Tests Require an Isolated Kind Cluster
The e2e tests are designed to validate the solution in an isolated environment (similar to GitHub Actions CI).
Ensure you run them against a dedicated [Kind](https://kind.sigs.k8s.io/) cluster (not your “real” dev/prod cluster).

## After Making Changes

**After editing `*_types.go` or markers:**
```
make manifests  # Regenerate CRDs/RBAC from markers
make generate   # Regenerate DeepCopy methods
```

**After editing `*.go` files:**
```
make lint-fix   # Auto-fix code style
make test       # Run unit tests
```

## CLI Commands Cheat Sheet

### Create API (your own types)
```bash
kubebuilder create api --group <group> --version <version> --kind <Kind>
```

### Deploy Image Plugin (scaffold to deploy/manage ANY container image)

Generate a controller that deploys and manages a container image (nginx, redis, memcached, your app, etc.):

```bash
# Example: deploying memcached
kubebuilder create api --group example.com --version v1alpha1 --kind Memcached \
  --image=memcached:alpine \
  --plugins=deploy-image.go.kubebuilder.io/v1-alpha
```

Scaffolds good-practice code: reconciliation logic, status conditions, finalizers, RBAC. Use as a reference implementation.


### Create Webhooks
```bash
# Validation + defaulting
kubebuilder create webhook --group <group> --version <version> --kind <Kind> \
  --defaulting --programmatic-validation

# Conversion webhook (for multi-version APIs)
kubebuilder create webhook --group <group> --version v1 --kind <Kind> \
  --conversion --spoke v2
```

### Controller for Core Kubernetes Types
```bash
# Watch Pods
kubebuilder create api --group core --version v1 --kind Pod \
  --controller=true --resource=false

# Watch Deployments
kubebuilder create api --group apps --version v1 --kind Deployment \
  --controller=true --resource=false
```

### Controller for External Types (e.g., from other operators)

Watch resources from external APIs (cert-manager, Argo CD, Istio, etc.):

```bash
# Example: watching cert-manager Certificate resources
kubebuilder create api \
  --group cert-manager --version v1 --kind Certificate \
  --controller=true --resource=false \
  --external-api-path=github.com/cert-manager/cert-manager/pkg/apis/certmanager/v1 \
  --external-api-domain=io \
  --external-api-module=github.com/cert-manager/cert-manager
```

**Note:** Use `--external-api-module=<module>@<version>` only if you need a specific version. Otherwise, omit `@<version>` to use what's in go.mod.

### Webhook for External Types

```bash
# Example: validating external resources
kubebuilder create webhook \
  --group cert-manager --version v1 --kind Issuer \
  --defaulting \
  --external-api-path=github.com/cert-manager/cert-manager/pkg/apis/certmanager/v1 \
  --external-api-domain=io \
  --external-api-module=github.com/cert-manager/cert-manager
```

## Testing & Development

```bash
make test              # Run unit tests (uses envtest: real K8s API + etcd)
make run               # Run locally (uses current kubeconfig context)
```

Tests use **Ginkgo + Gomega** (BDD style). Check `suite_test.go` for setup.

## Deployment Workflow

```bash
# 1. Regenerate manifests
make manifests generate

# 2. Build & deploy
export IMG=<registry>/<project>:tag
make docker-build docker-push IMG=$IMG  # Or: kind load docker-image $IMG --name <cluster>
make deploy IMG=$IMG

# 3. Test
kubectl apply -k config/samples/

# 4. Debug
kubectl logs -n <project>-system deployment/<project>-controller-manager -c manager -f
```

### API Design

**Key markers for** `api/<version>/*_types.go`:

```go
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Namespaced
// +kubebuilder:printcolumn:name="Status",type=string,JSONPath=".status.conditions[?(@.type=='Ready')].status"

// On fields:
// +kubebuilder:validation:Required
// +kubebuilder:validation:Minimum=1
// +kubebuilder:validation:MaxLength=100
// +kubebuilder:validation:Pattern="^[a-z]+$"
// +kubebuilder:default="value"
```

- **Use** `metav1.Condition` for status (not custom string fields)
- **Use predefined types**: `metav1.Time` instead of `string` for dates
- **Follow K8s API conventions**: Standard field names (`spec`, `status`, `metadata`)

### Controller Design

**RBAC markers in** `internal/controller/*_controller.go`:

```go
// +kubebuilder:rbac:groups=mygroup.example.com,resources=mykinds,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=mygroup.example.com,resources=mykinds/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=mygroup.example.com,resources=mykinds/finalizers,verbs=update
// +kubebuilder:rbac:groups=events.k8s.io,resources=events,verbs=create;patch
// +kubebuilder:rbac:groups=apps,resources=deployments,verbs=get;list;watch;create;update;patch;delete
```

**Implementation rules:**
- **Idempotent reconciliation**: Safe to run multiple times
- **Re-fetch before updates**: `r.Get(ctx, req.NamespacedName, obj)` before `r.Update` to avoid conflicts
- **Structured logging**: `log := log.FromContext(ctx); log.Info("msg", "key", val)`
- **Owner references**: Enable automatic garbage collection (`SetControllerReference`)
- **Watch secondary resources**: Use `.Owns()` or `.Watches()`, not just `RequeueAfter`
- **Finalizers**: Clean up external resources (buckets, VMs, DNS entries)

### Reconcile Rules

Every rc controller runs on `pkg/k8s/reconcilex`. The rules come from [ADR 0017](docs/adr/0017-reconcile-with-watches-cache-and-one-status-write.md); the [reconcilex README](pkg/k8s/reconcilex/README.md) shows how to write a controller.

- **Phase tables.** A controller declares its condition set and a phase table. Each phase owns at most one condition; `Observe` reads, `Act` writes and runs only when its `Needs` are healthy. `Ready` is derived, never owned.
- **One status write per pass.** Phases change `pass.Object().Status` in memory; the reconciler writes status once at the end. Use `WriteAhead` only when a later act must not happen before the status is stored.
- **Watches, not polls.** Wake a controller with `Owns`, `Watches`, and field indexes on what it reads. Do not return `RequeueAfter` to check again later.
- **A `NOTICE:` on every `RequeueAt`.** `RequeueAt` is for a real deadline (a timeout, retention, a backoff) that no watch can report. The comment says why no watch covers it.
- **Cached reads by default; uncached reads only before an irreversible act** (deleting storage, admitting a consumer, releasing a holder), each with a `NOTICE:`. Read your own writes through the `Pass` (`Get`, `List`), which overlays expectations on the cache.
- **A `NOTICE:` at the call, not only on the constant.** A backoff or admission retry that calls `RequeueAt` is still a deadline and needs its own `NOTICE:`. A missing one is the most frequent `k8s/watch-cache-exceptions` finding.
- **Check ownership of a child found by name.** Before a phase uses a child's status or runs a command in it, check `metav1.IsControlledBy`, as `Pass.Create` callers already do before a delete.
- **Do not shadow `runtime` or `pod`.** No package or import alias named `runtime` or `pod` (ADR 0017); name the package or alias after what it models, such as `rckube` or `workspacepod`.
- **Domain helpers take plain clients.** `internal/objects` and `internal/models` take `client.Client` and `client.Reader`, and report a blocking condition with `conditions.BlockedError`.

### Logging

**Follow Kubernetes logging message style guidelines:**

- Start from a capital letter
- Do not end the message with a period
- Active voice: subject present (`"Deployment could not create Pod"`) or omitted (`"Could not create Pod"`)
- Past tense: `"Could not delete Pod"` not `"Cannot delete Pod"`
- Specify object type: `"Deleted Pod"` not `"Deleted"`
- Balanced key-value pairs

```go
log.Info("Starting reconciliation")
log.Info("Created Deployment", "name", deploy.Name)
log.Error(err, "Failed to create Pod", "name", name)
```

**Reference:** https://github.com/kubernetes/community/blob/master/contributors/devel/sig-instrumentation/logging.md#message-style-guidelines

### Webhooks
- **Create all types together**: `--defaulting --programmatic-validation --conversion`
- **When`--force`is used**: Backup custom logic first, then restore after scaffolding
- **For multi-version APIs**: Use hub-and-spoke pattern (`--conversion --spoke v2`)
  - Hub version: Usually oldest stable version (v1)
  - Spoke versions: Newer versions that convert to/from hub (v2, v3)
  - Example: `--group crew --version v1 --kind Captain --conversion --spoke v2` (v1 is hub, v2 is spoke)

### Learning from Examples

The **deploy-image plugin** scaffolds a complete controller following good practices. Use it as a reference implementation:

```bash
kubebuilder create api --group example --version v1alpha1 --kind MyApp \
  --image=<your-image> --plugins=deploy-image.go.kubebuilder.io/v1-alpha
```

Generated code includes: status conditions (`metav1.Condition`), finalizers, owner references, events, idempotent reconciliation.

## Distribution Options

### Option 1: YAML Bundle (Kustomize)

```bash
# Generate dist/install.yaml from Kustomize manifests
make build-installer IMG=<registry>/<project>:tag
```

**Key points:**
- The `dist/install.yaml` is generated from Kustomize manifests (CRDs, RBAC, Deployment)
- Commit this file to your repository for easy distribution
- Users only need `kubectl` to install (no additional tools required)

**Example:** Users install with a single command:
```bash
kubectl apply -f https://raw.githubusercontent.com/<org>/<repo>/<tag>/dist/install.yaml
```

### Option 2: Helm Chart

```bash
kubebuilder edit --plugins=helm/v2-alpha                      # Generates dist/chart/ (default)
kubebuilder edit --plugins=helm/v2-alpha --output-dir=charts  # Generates charts/chart/
```

**For development:**
```bash
make helm-deploy IMG=<registry>/<project>:<tag>          # Deploy manager via Helm
make helm-deploy IMG=$IMG HELM_EXTRA_ARGS="--set ..."    # Deploy with custom values
make helm-status                                         # Show release status
make helm-uninstall                                      # Remove release
make helm-history                                        # View release history
make helm-rollback                                       # Rollback to previous version
```

**For end users/production:**
```bash
helm install my-release ./<output-dir>/chart/ --namespace <ns> --create-namespace
```

**Important:** If you add webhooks or modify manifests after initial chart generation:
1. Backup any customizations in `<output-dir>/chart/values.yaml` and `<output-dir>/chart/manager/manager.yaml`
2. Re-run: `kubebuilder edit --plugins=helm/v2-alpha --force` (use same `--output-dir` if customized)
3. Manually restore your custom values from the backup

### Publish Container Image

```bash
export IMG=<registry>/<project>:<version>
make docker-build docker-push IMG=$IMG
```

## Shared Vocabulary

- Use [`docs/TERMS_AND_CONCEPTS.md`](docs/TERMS_AND_CONCEPTS.md) as the shared domain vocabulary for Repositories, Worktrees, Credentials, Workspaces, Environments, Setups, and needy Actors.
- When a design introduces or changes a core term, update `docs/TERMS_AND_CONCEPTS.md` instead of defining the term only inside a transient spec. Mark terms that have no API in the code yet as **proposed**, and link each group of terms to the ADR, design, or reference note that owns it.

## Scope Discipline

Public capability claims must name an evidence level and link to current evidence. A live probe is not a support claim, and compilation is not behavior.

Before editing, classify the change as one of: bug fix, test-only, docs-only, narrow refactor, or approved feature. If none fits, ask for a smaller slice.

Some missing pieces are intentional deferrals, some are incomplete work, and some are real bugs. Do not guess which one you are looking at. Classify the gap from evidence, failing tests, owner instructions, or existing reference docs before implementing anything.

Scope rules:
- Do not implement TODOs, roadmap notes, or future-phase designs unless the owner names that slice.
- Do not run broad repository scans and turn the findings into drive-by changes. Search only to understand the assigned slice.
- Do not mix unrelated cleanup into behavior changes. Mention cleanup opportunities as follow-up candidates instead.
- Cross-layer changes are allowed when they are the approved contract slice, with a clear dependency direction (for example: CRD type -> controller -> `rc-kube` -> `rcctl` test).
- Avoid ad-hoc compatibility shims unless the migration boundary and tests are explicit.

Owner approval means the owner named the function/module/behavior, accepted a concrete proposal, or asked for a specific next slice. A doc mentioning a future feature, a TODO marker, or a change that feels like "the obvious next thing" is not approval.

When a good idea appears mid-task, do not implement it inline. Record it as a candidate next slice with one sentence explaining why it matters, then finish the current slice.

### Code Markers (`TODO:` / `REVIEW:` / `NOTICE:` / `WORKAROUND:`)

When you decide *not* to implement something that a reader could plausibly expect — a field, an enum variant, a branch, an algorithm stage, an API surface, or a fallback path — leave a `TODO:` or `NOTICE:` marker at the type or call site where the deferral lives so a future reader can distinguish *not yet, on purpose* from *forgot to write it*.

A useful deferral marker names three things in one short comment: the gap, the reason it is deferred, and the trigger that unlocks it (or cites the owning reference doc under `docs/ai/references/`).

Use markers consistently:
- `TODO:` follow-up work intentionally left for later.
- `REVIEW:` concerns needing another maintainer or design pass.
- `NOTICE:` magic numbers, platform quirks, generated-code constraints, security boundaries, or important external context (for example Go stdlib `net/http.Server` requiring a bare `*tls.Conn` for HTTP/2).
- `WORKAROUND:` code that exists only because something else is broken or missing (an upstream bug, a tool limitation, a version skew). It must say how to remove it.

Write a `WORKAROUND:` (or a `NOTICE:` that explains a quirk) in this shape, so the reason survives after the author is gone:

```go
// WORKAROUND: why this code is needed.
// Root cause: what actually goes wrong, and where.
// Reference: `file`, command, issue, or pinned URL that shows it.
// Remove when: the condition that makes this code unnecessary.
```

Skip lines that would only repeat the code. Do not add markers to code that is simply finished.

### Test Names and Regression Tests

- Name a test function after the unit or behavior group (`TestPrepare`, `TestOverlayMountPath`), and put the specific case in `t.Run` subtest names or table entries written as short sentences (`"rejects a nested mount path"`). Avoid test function names that are whole sentences.
- Put every unit test of `x.go` in one `x_test.go` in the same directory, and its envtest tests in `x_integration_test.go`. Do not split a source file's tests into topic files; a test belongs to the file that holds the function or reconcile step it exercises, even when that file is in another package.
- Besides those, a package may only have `suite_test.go`, `main_test.go`, one `helpers_test.go` (and `helpers_integration_test.go`), `example_test.go`, `export_test.go`, `doc_test.go`, and `x_<os>_test.go` (`unix`, `windows`, `linux`, `darwin`) for platform-specific tests of `x.go` or `x_<os>.go`. Test-only directories such as the e2e suites under `test/` may keep scenario files.
- `make lint` runs `hack/check-test-layout.sh`, which fails on any other test file name. Add a file to its allowlist only with a comment that gives the reason.
- For a bug, write the reproducing test first and watch it fail for the reported reason before you fix the code.
- Above a regression test, record the root cause so the test still explains itself later:

  ```go
  // ROOT CAUSE:
  //
  // What went wrong, and in which code path.
  // Behavior before the fix.
  //
  // How the fix changes it.
  // Reference: issue, PR, or review link when one exists.
  ```

## Go API Design

Exported Go APIs follow the shape of [grpc-go](https://pkg.go.dev/google.golang.org/grpc#NewClient): `grpc.NewClient(target, grpc.WithTransportCredentials(creds))`. The `api-shape`, `responsibility-boundaries`, and `idiomatic-go-taste` alint rules review this; revive's `exported` check rejects stutter.

- **Nouns are cheap getters; everything else is a verb.** A noun name (`Name()`, `Kind()`) returns state the value already holds and cannot fail. A function that computes, hashes, validates, does I/O, or returns an error names the action: `ComputeBuildKey`, `ResolveImageRef`, `FetchImageLabels`.
- **Constructors are `New`, `NewX`, or `NewXFromY`.** They take required inputs as parameters and optional configuration as `opts ...Option`, with `WithX(...)` functions declared next to the type. Do not add positional booleans, long parameter lists, or exported mutable package variables for configuration. **Exception:** plain data or config structs (including CRD and Protobuf-shaped value structs) do not need `With*` functional options—construct them with composite literals and `new(T)` for empty struct pointers.
- **Avoid inconsistent stutter in resource-named packages.** Inside a package named after a resource (for example `pkg/k8s/resourceclaim`), prefer consistent `${package}.${Verb|Preposition}...` names (`MergeForPod`, `ForContainers`, `AttachToContainer`, `HashForPod`) rather than mixing partial resource prefixes across sibling functions.
- **Conversions name their direction and live on the target.** The target constructs itself from the source (`envspec.NewFromDevcontainer(cfg, opts...)`) or the source converts itself to a named target (`ToOCI`). A format or source package never imports the model it is converted into.
- **Dependencies point from the specific to the general.** A data model or format package describes only itself: fields, parsing, validation. Execution (build steps, processes, I/O orchestration), specific tools or providers, and consumers depend on the model, not the other way around.
- **Methods belong to the type whose data they use; interfaces stay small** and are declared where they are consumed (see "Naming & Comments").

```go
// Before: noun names for work that can fail, positional optional settings,
// and the source package converting itself into the hub model.
func (s *EnvSpec) BuildKey(baseDigest, version string) (string, error)
func NewClient(insecure bool, caFile string, dockerConfigDir string) *Client
func (c *Config) EnvSpec() (*envspec.EnvSpec, error) // in package devcontainer

// After
func (s *EnvSpec) ComputeBuildKey(baseDigest, version string) (string, error)
func NewClient(opts ...Option) *Client // NewClient(WithInsecure(), WithCAFile(path))
func NewFromDevcontainer(cfg *devcontainer.Config, opts ...Option) (*EnvSpec, error) // in package envspec
```

Kubernetes API types under `apis/` keep the conventions their generators expect.

Code also has to read top to bottom: a reader sees which options go in, what work happens, and what comes out without following a chain of helpers.

- **Options are data.** An `Option` only records a value. Work that can fail or does I/O (reading a file, building a transport, dialing) happens in the constructor or in the action that needs it and returns its error there. Do not store an error on the value for later methods to check.
- **Methods are straight lines:** parse and validate, act, map the result, with early returns. Build a call's configuration once, in the constructor, instead of re-assembling it in a private helper on every call. Add a private helper only when it names a real concept or removes real duplication.
- **Repeated mechanics get one utility.** Environment maps (merge, resolve, flatten to `KEY=value`), archive handling, and similar low-level work repeated across call sites belong in one named, tested helper, so domain code reads as domain steps.
- **Use `github.com/samber/lo` for collection transforms** (`lo.Map`, `lo.Filter`, `lo.Keys`, `lo.Values`, `lo.GroupBy`, `lo.EveryBy`, `lo.Uniq`, `lo.FindOrElse`) when it states the intent better than a loop. Keep the loop when early returns, several outputs, ordering, or error handling make it clearer.
- **A membership map is a set.** Use `set.Set[K]` from `golang.org/x/exp/collection/set` (`set.Of`, `set.Collect`, `Insert`, `Contains`, `Intersection`) for a `map[K]bool` or `map[K]struct{}` that only answers "is this key present?". A map whose values carry data stays a map.
- **Build empty maps and slices with `make`.** Write `make(map[K]V)` and `make([]T, 0)`, not `map[K]V{}` or `[]T{}`. A literal with elements, a struct literal, and a deliberate `var x []T` nil slice are fine.
- **No `fmt` for plain conversion.** When the only formatting is string concatenation or an integer, use `+`, `strconv.Itoa`, `strconv.FormatInt`, `strconv.Quote`, and `errors.New(...)`. Keep `fmt` for `%w`, `%v` of structs, `%x`, width, or precision.
- **Trust your own constructors.** Do not nil-check a receiver or parameter that only the package's constructor can produce: a nil there is a programmer error and should panic. Nil checks stay for values that are nil by design (optional dependencies, a nil map meaning "none", API results) and where a nil would otherwise panic later on a hot path instead of at startup.

`perfsprint` in `.golangci.yml` reports single-verb `fmt` calls. The `revive` `enforce-map-style` and `enforce-slice-style` rules are configured there but stay disabled until the existing empty literals are converted. The `design/go-*` alint rules review the rest.

### Kubernetes Struct Merging, Validation & Controller Planning

- **Layered field merging without reflection:** Do not use `reflect` or reflection-based merge libraries (`mergo`) for CRD/config overlays. Use tiny generic combinators (`mergeSub`, `overrideUnion`, `overridePtr`) together with `controller-gen`'s `DeepCopy()` so merge semantics are explicit at the call site. Replace `oneof` unions atomically (never merge branches), keep override vs default precedence uniform within a layer, and evaluate per-field fallbacks independently (never tie unrelated fields in a single `if/else if`).
- **Complete deep-copy in config layering & direct builder parameterization:** When a config-layering or clone method (`With*`, `Merge*`) deep-copies one nested field, deep-copy every sibling pointer, slice, and map field (`DeepCopy()`, `slices.Clone`, `k8sutils.DeepCopySlice`) so mutations never silently alias the source. In Pod/Job builders, pass varying identities and policies (container names, `RestartPolicy`, tolerations) directly at construction time rather than hardcoding one variant and immediately renaming or overwriting it via `OverrideContainer` or a second setter (`design/idiomatic-go-taste` enforces both).
- **CRD OpenAPI/CEL vs Go `field.ErrorList` validation:** Enforce `oneof` exclusivity, closed `+kubebuilder:validation:Enum`, `+listType=set`, and `+listType=map` + `+listMapKey=...` on CRD types so invalid manifests fail at admission. Validate CEL expressions, glob patterns, and cross-field/cross-object invariants in `Validate(fldPath *field.Path) field.ErrorList` (never silently swallow CEL compile errors). Expose typed enum `Mode()` getters on `oneof` structs so controllers switch on typed enums instead of chaining nil checks across nested pointers.
- **Single Layer-1 pure planner before I/O:** Run all pure runtime, capability, and resource planning in one pass *before* claiming WarmPool pods or creating PVCs so incompatible configurations fail fast without side effects. Share one immutable plan and topology fingerprint across `Workspace` and `WorkspaceWarmPool` rather than duplicating planning logic or adding `*Planned bool` fallback flags.
- **Reconciler & watch hygiene:** Cache compiled CEL programs keyed by expression string rather than recompiling per reconcile; guard `.Watches()` on policy CRDs with `predicate.GenerationChangedPredicate{}` and pre-filter by namespace/labels where possible; gate GC of owned objects (such as `ResourceClaimTemplate`) on live `APIReader.Get` absence rather than cached `Status` fields. Never hand-edit `config/rbac/role.yaml`—always add `+kubebuilder:rbac` markers and run `make manifests`.

```go
// Before: the option does I/O and defers its error; every call re-checks it
// and rebuilds its options in a helper.
func WithCAFile(path string) Option {
	return func(c *Client) {
		t, err := newCATransport(path)
		if err != nil {
			c.optErr = err
			return
		}
		c.remoteOpts = append(c.remoteOpts, remote.WithTransport(t))
	}
}

func (c *Client) Head(ctx context.Context, ref string) (string, error) {
	if c.optErr != nil {
		return "", c.optErr
	}
	desc, err := remote.Head(c.parse(ref), c.options(ctx)...)
	// ...
}

// After: the option records data, the constructor does the work and fails
// once, and the method reads input, action, result.
func WithCAFile(path string) Option {
	return func(o *options) { o.caFile = path }
}

func New(opts ...Option) (*Client, error) {
	o := applyOptions(opts)
	transport, err := newTransport(o.caFile)
	if err != nil {
		return nil, fmt.Errorf("create registry transport: %w", err)
	}

	return &Client{transport: transport, keychain: o.keychain}, nil
}

func (c *Client) Head(ctx context.Context, ref string) (string, error) {
	parsed, err := name.ParseReference(ref)
	if err != nil {
		return "", fmt.Errorf("parse image ref %q: %w", ref, err)
	}
	desc, err := remote.Head(
		parsed,
		remote.WithContext(ctx),
		remote.WithTransport(c.transport),
		remote.WithAuthFromKeychain(c.keychain),
	)
	if err != nil {
		return "", fmt.Errorf("registry HEAD %q: %w", ref, err)
	}

	return desc.Digest.String(), nil
}
```

## Naming & Comments

Go naming follows [Effective Go](https://go.dev/doc/effective_go#names) and the [Uber Go Style Guide](https://github.com/uber-go/guide/blob/37c45b52bf9adf36ccff5db54187cdf4d45e0cc9/style.md#L2602-L2621).

- Keep third-party names intact. When renaming first-party terms, migrate producers, consumers, CRD/proto fields, tests, and current documentation together; add a migration notice to older design notes instead of rewriting historical evidence.
- Prefer names that rely on the package boundary for context instead of repeating product, platform, or transport prefixes inside every symbol. Callers read the package name with every exported identifier, so avoid stutter (`syncx.Queue`, not `syncx.SyncQueue`) and let a well-named package keep exported functions short and action-first. Repeat the larger context only when an identifier crosses a boundary where that context is no longer obvious.
- Name functions after the domain operation they perform, not after the layer that happens to contain them. Whether the name is a noun or a verb follows "Go API Design" above.
- When a function derives a policy, configuration, selector, or decision from an object or request, name the domain result explicitly so callers see which decision is made.
- Avoid identifiers that encode several layers of ownership. If a name needs several qualifiers to be understandable, reconsider the package boundary or introduce a clearer local concept.
- Inject dependencies (a small interface defined where it is consumed, or a function field) only at real external boundaries: the Kubernetes API client, filesystem, process execution, clock, environment, OS APIs, container runtimes and registries, and the network. Do not introduce `Deps` structs or single-implementation interfaces for internal functions that only call sibling helpers or forward parameters.
- Add clear, concise comments for utilities, parsing, OS interaction, wire formats, scheduling, persistence, and reconciliation steps when the intent, invariant, or platform constraint is not obvious from names and local context. Do not add comments that merely repeat what the code already says.
- Keep existing comments intact when moving, refactoring, fixing, or updating code, and move them with the code. Remove a comment only when it is wrong or when the surrounding code fully preserves its context; otherwise replace it with a clearer one.
- Choose the comment by what it carries:
  - Doc comment on an exported identifier: what it is or does, and its contract (inputs, guarantees, errors). Do not describe its history or its implementation steps.
  - Inline comment: why the code is written this way, when the reason is not obvious (a constraint, an invariant, an ordering requirement). Do not narrate what the next line does.
  - Marker comment: deferrals, open questions, quirks, and workarounds. See "Code Markers" above.
  - `ROOT CAUSE:` comment: above a regression test. See "Test Names and Regression Tests" above.
- When you change behavior, update or delete every comment that describes it in the same change. A comment that contradicts the code is a bug.

## Provenance of Hard-coded and Copied Data

rc implements other projects' protocols and formats, so it carries values that come from somewhere else: E2B `envd` and OpenSandbox `execd` wire constants and payloads, Kubernetes and OCI media types and annotations, Dev Container schema fields, image references and digests, on-disk filesystem and binary layouts (byte offsets, bitmasks, magic numbers), kernel and syscall constants, upstream quirks, and copied community specifications, designs, guidelines, test fixtures, and tables.

Before hand-coding an external format, on-disk layout, or OS/kernel interface, prefer a vetted library or standard-library implementation first. When a hard-coded external value, layout, or copied design is still required, a reader must be able to tell where each one came from and verify it directly.

Every such value, table, file, or copied snippet carries its provenance where it is defined: a comment directly above it, a header comment in a data file, or a `SOURCES.md` next to a directory of fixtures.

- **Permalink**: a URL pinned to an immutable revision, with line anchors where the format allows (`https://github.com/<org>/<repo>/blob/<commit>/<path>#L10-L24`), a tagged release, a versioned specification section, or a dated archive snapshot when the page has no versions. Never link a moving branch (`main`, `master`).
- **Reference link**: the human-readable page that explains the value (specification section, man page, upstream documentation).
- **For machine-captured data**: the exact command, the machine by role and hardware only (see [Private Data](#private-data)), the capture date, and what was removed or changed.
- **For derived values**: how they were derived from the source, so a reviewer can redo it.

Format in Go:

```go
// Source: https://github.com/<org>/<repo>/blob/<commit>/<path>#L40-L58
// Reference: <specification or documentation section>
// NOTICE: why the value is what it is, when that is not obvious.
const exampleHeader = "X-Example-Header"
```

In YAML, JSON, and other data files, use the file's comment syntax (or a sibling `SOURCES.md` when the format has no comments) at the top of the file or the entry. If a source has no stable permalink, say so and give the retrieval date. A value without provenance is a review finding; when you touch one, add its provenance or a `TODO:` marker naming what is missing.

## Documentation Workflow

- Write active specs, plans, handoffs, and reproducible evidence under `docs/ai/references/<responsibility>/` (see [`docs/ai/references/INDEX.md`](docs/ai/references/INDEX.md)).
- Do not create `docs/plans/`, `docs/superpowers/specs/`, or `docs/superpowers/plans/`. If a skill suggests those locations, this guide overrides it.
- Naming convention for reference notes: `<responsibility>/YYYY-MM-DD-<descriptive-slug>-<doc-type>.md` (`design`, `spec`, `plan`, `handoff`, `evidence`, `review`, `note`).
- After adding a reference note, add one line to the folder's `INDEX.md` (and for a new folder, one row to `docs/ai/references/INDEX.md`).
- Keep `docs/ai/explanations/` for committed tutorials, walkthroughs, and diagrams.
- Keep `docs/notes/<owner>/` for personal or exploratory scratch material; do not commit it unless explicitly requested.
- When an implementation lands, fold durable contracts into `docs/adr/`, `docs/design/`, or the user guides under `docs/content/en/` and keep `docs/ai/references/` updated with migration notices if superseded.
- `docs/` is the VitePress package `@rc-js/docs` (`pnpm --filter @rc-js/docs dev`), deployed to Cloudflare Workers by `.github/workflows/deploy-cloudflare-workers*.yml`. Only `docs/content/` is published (`en/` and `zh-Hans/` locales, with each folder page kept as `README.md`); relative links that leave it are rewritten to GitHub URLs at build time, so keep linking ADRs, design notes, and sources with relative paths.

## Private Data

- Do not put private data in the repository or on GitHub (code, tests, fixtures, docs, comments, commit messages, PR/issue text, or review replies).
- Private data is data about a real person, device, deployment, or network: real cluster, node, and namespace names, SSH host aliases, host names, private domains/IPs, cloud account IDs, local filesystem paths, device names, usernames/emails, tokens, internal task IDs, and recorded content.
- If a value looks private, treat it as private. A host alias from `~/.ssh/config`, a kubeconfig context, or a path from the user's machine is private. Do not copy values from the user's configuration, logs, traces, or command output into a commit.
- Use reserved placeholders in examples, tests, and evidence notes: `example.com`, `registry.example.com`, `user@example.com`, `192.0.2.0/24`, `198.51.100.0/24`, `/home/user`, `/Users/user`. Describe machines by role and hardware only (for example, "a Linux Kubernetes GPU node with RTX 3090, CUDA UMD 13.3"), never by hostname.
- Before committing or pushing, scan the diff and commit message for private data.
- If private data is already on GitHub, stop and tell the user. Do not rewrite pushed history without approval.

## Skills

Repository skills for agents working on rc live in `.agents/skills/`; `.claude/skills` is a symlink to that directory so Claude Code loads the same skills. The installable skills under `skills/` are for rc users (`rcctl`, cluster setup, remote access), not for changing this repository.

- Use `create-pr` when preparing or updating PRs, or when auditing specified revisions for caller-visible changes (Go APIs, CRD fields, CLI commands, wire formats).
- Use `use-buf` and `use-buf-plugins` when changing `apis/proto/` or the `buf*.yaml` configuration.
- Use `use-testify` when writing or reviewing Go tests that use `testify`.

## References

### Essential Reading
- **Kubebuilder Book**: https://book.kubebuilder.io (comprehensive guide)
- **controller-runtime FAQ**: https://github.com/kubernetes-sigs/controller-runtime/blob/main/FAQ.md (common patterns and questions)
- **Good Practices**: https://book.kubebuilder.io/reference/good-practices.html (why reconciliation is idempotent, status conditions, etc.)
- **Logging Conventions**: https://github.com/kubernetes/community/blob/master/contributors/devel/sig-instrumentation/logging.md#message-style-guidelines (message style, verbosity levels)

### API Design & Implementation
- **API Conventions**: https://github.com/kubernetes/community/blob/master/contributors/devel/sig-architecture/api-conventions.md
- **Operator Pattern**: https://kubernetes.io/docs/concepts/extend-kubernetes/operator/
- **Markers Reference**: https://book.kubebuilder.io/reference/markers.html

### Go Style
- **Effective Go**: https://go.dev/doc/effective_go
- **Uber Go Style Guide** (pinned): https://github.com/uber-go/guide/blob/37c45b52bf9adf36ccff5db54187cdf4d45e0cc9/style.md
- **Keeping Your Modules Compatible**: https://go.dev/blog/module-compatibility

### Tools & Libraries
- **controller-runtime**: https://github.com/kubernetes-sigs/controller-runtime
- **controller-tools**: https://github.com/kubernetes-sigs/controller-tools
- **Kubebuilder Repo**: https://github.com/kubernetes-sigs/kubebuilder
